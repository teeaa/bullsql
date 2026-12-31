package db

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

var dynamoSyntax = syntax{
	reserved: standardReserved, words: standardWords,
	tokens:    tokenRE([]string{dashComment, blockComment}, []string{plainString}, []string{quotedName}),
	backticks: true, dotsNest: true,
}

// dynamoConn is its own Session: DynamoDB keeps no state between requests.
type dynamoConn struct {
	client *dynamodb.Client

	mu   sync.Mutex
	keys map[string][]string // table to key attributes
}

func openDynamo(ctx context.Context, c Connection, secret string) (*dynamoConn, error) {
	opts := []func(*config.LoadOptions) error{config.WithRegion(c.Region)}
	if c.Profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(c.Profile))
	}
	if c.User != "" {
		opts = append(opts, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(c.User, secret, "")))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	d := &dynamoConn{keys: map[string][]string{}, client: dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) {
		if c.Endpoint != "" {
			o.BaseEndpoint = &c.Endpoint
		}
	})}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	_, err = d.client.ListTables(ctx, &dynamodb.ListTablesInput{Limit: aws.Int32(1)})
	return d, err
}

func (d *dynamoConn) Close() error     { return nil }
func (d *dynamoConn) Session() Session { return dynamoSession{d} }

type dynamoSession struct{ *dynamoConn }

func (dynamoSession) Close() {}

func (d *dynamoConn) Schema(ctx context.Context) ([]Schema, error) {
	tables := []Table{}
	pages := dynamodb.NewListTablesPaginator(d.client, &dynamodb.ListTablesInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, name := range page.TableNames {
			tables = append(tables, Table{Name: name, Columns: []ColumnInfo{}})
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 10)
	for i := range tables {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			// Without permission to describe a table, list it without its keys.
			if cols, err := d.describe(ctx, tables[i].Name); err == nil {
				tables[i].Columns = cols
			}
		})
	}
	wg.Wait()
	return []Schema{{Name: "Tables", Tables: tables}}, ctx.Err()
}

func (d *dynamoConn) describe(ctx context.Context, table string) ([]ColumnInfo, error) {
	out, err := d.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &table})
	if err != nil {
		return nil, err
	}
	cols, keys := []ColumnInfo{}, []string{}
	for _, key := range out.Table.KeySchema {
		for _, attr := range out.Table.AttributeDefinitions {
			if *attr.AttributeName == *key.AttributeName {
				kind := map[types.ScalarAttributeType]string{"S": "string", "N": "number", "B": "binary"}[attr.AttributeType]
				cols = append(cols, ColumnInfo{Name: *key.AttributeName, Type: kind + ", " + strings.ToLower(string(key.KeyType)) + " key", PK: true})
			}
		}
		keys = append(keys, *key.AttributeName)
	}
	d.mu.Lock()
	d.keys[table] = keys
	d.mu.Unlock()
	return cols, nil
}

func (d *dynamoConn) Browse(ctx context.Context, req BrowseRequest) (*Result, error) {
	return d.Run(ctx, `SELECT * FROM "`+req.Table+`"`, req.Limit)
}

var fromRE = regexp.MustCompile(`(?i)\bfrom\s+"?([\w.-]+)`)

func (d *dynamoConn) Run(ctx context.Context, stmt string, limit int) (*Result, error) {
	started := time.Now()
	r := &Result{Statement: stmt, Columns: []Column{}}
	query := stmt
	if s := Split(Dynamo, stmt); len(s) == 1 {
		query = s[0].body()
	}
	in := &dynamodb.ExecuteStatementInput{Statement: &query, ReturnConsumedCapacity: types.ReturnConsumedCapacityTotal}
	if firstWord(query) != "SELECT" {
		r.Affected = -1
	} else {
		r.Rows = [][]any{}
		if limit > 0 {
			in.Limit = aws.Int32(int32(limit) + 1) // one more tells whether there are more
		}
	}
	var items []map[string]types.AttributeValue
	var units float64
	for {
		out, err := d.client.ExecuteStatement(ctx, in)
		if ctx.Err() != nil {
			return nil, errors.New("Cancelled.")
		}
		if err != nil {
			return nil, dynamoError(err)
		}
		items = append(items, out.Items...)
		if out.ConsumedCapacity != nil {
			units += aws.ToFloat64(out.ConsumedCapacity.CapacityUnits)
		}
		if limit > 0 && len(items) >= limit && (out.NextToken != nil || len(items) > limit) {
			r.Truncated = true
			items = items[:limit]
			break
		}
		if in.NextToken = out.NextToken; in.NextToken == nil {
			break
		}
	}
	if units > 0 {
		r.Notice = fmt.Sprintf("Used %g capacity units.", units)
	}

	// Key attributes first, then the rest by name.
	attrs := map[string]bool{}
	for _, item := range items {
		for name := range item {
			attrs[name] = true
		}
	}
	var names []string
	if m := fromRE.FindStringSubmatch(query); m != nil {
		d.mu.Lock()
		for _, key := range d.keys[m[1]] {
			if attrs[key] {
				names = append(names, key)
				delete(attrs, key)
			}
		}
		d.mu.Unlock()
	}
	names = append(names, slices.Sorted(maps.Keys(attrs))...)
	for _, name := range names {
		r.Columns = append(r.Columns, Column{Name: name})
	}
	for _, item := range items {
		row := make([]any, len(names))
		for i, name := range names {
			v, err := dynamoCell(item[name])
			if err != nil {
				return nil, err
			}
			row[i] = v
		}
		r.Rows = append(r.Rows, row)
	}
	r.DurationMS = time.Since(started).Milliseconds()
	return r, nil
}

// dynamoError drops the request metadata the SDK puts around the message.
func dynamoError(err error) error {
	if api, ok := errors.AsType[interface {
		error
		ErrorCode() string
		ErrorMessage() string
	}](err); ok && api.ErrorMessage() != "" {
		return fmt.Errorf("%s\n%s", api.ErrorMessage(), api.ErrorCode())
	}
	return err
}

// dynamoCell keeps scalars as they are and turns nested values into JSON.
func dynamoCell(v types.AttributeValue) (any, error) {
	plain := dynamoPlain(v)
	switch plain.(type) {
	case map[string]any, []any:
		data, err := marshal(plain)
		return json.RawMessage(data), err
	}
	return plain, nil
}

func dynamoPlain(v types.AttributeValue) any {
	list := []any{}
	switch v := v.(type) {
	case *types.AttributeValueMemberS:
		return v.Value
	case *types.AttributeValueMemberN:
		return number(v.Value)
	case *types.AttributeValueMemberBOOL:
		return v.Value
	case *types.AttributeValueMemberB:
		return v.Value
	case *types.AttributeValueMemberM:
		m := make(map[string]any, len(v.Value))
		for name, value := range v.Value {
			m[name] = dynamoPlain(value)
		}
		return m
	case *types.AttributeValueMemberL:
		for _, value := range v.Value {
			list = append(list, dynamoPlain(value))
		}
	case *types.AttributeValueMemberSS:
		for _, s := range v.Value {
			list = append(list, s)
		}
	case *types.AttributeValueMemberNS:
		for _, n := range v.Value {
			list = append(list, number(n))
		}
	case *types.AttributeValueMemberBS:
		for _, b := range v.Value {
			list = append(list, b)
		}
	default: // NULL, or the item has no such attribute
		return nil
	}
	return list
}

// dynamoLine is one line of an export, the format AWS uses for exports to S3.
type dynamoLine struct{ Item json.RawMessage }

func (d *dynamoConn) Export(ctx context.Context, path string, req TransferRequest, progress func(int64)) ([]string, error) {
	if len(req.Tables) != 1 {
		return nil, errors.New("Choose one table to export.")
	}
	err := writeFile(path, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		pages := dynamodb.NewScanPaginator(d.client, &dynamodb.ScanInput{TableName: &req.Tables[0], ConsistentRead: aws.Bool(true)})
		var n int64
		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)
			if err != nil {
				return dynamoError(err)
			}
			for _, item := range page.Items {
				data, err := attributevalue.MarshalMapJSON(item)
				if err != nil {
					return err
				}
				if err := enc.Encode(dynamoLine{data}); err != nil {
					return err
				}
			}
			n += int64(len(page.Items))
			progress(n)
		}
		return nil
	})
	if err != nil && ctx.Err() != nil {
		err = errors.New("Cancelled.")
	}
	return nil, err
}

func (d *dynamoConn) Import(ctx context.Context, path string, req TransferRequest, progress func(int64)) error {
	if len(req.Tables) != 1 {
		return errors.New("Choose the table to import into.")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(f))
	var done int64
	for batch, eof := []types.WriteRequest{}, false; !eof; batch = batch[:0] {
		for len(batch) < 25 { // the most BatchWriteItem takes
			var line dynamoLine
			err := dec.Decode(&line)
			if errors.Is(err, io.EOF) {
				eof = true
				break
			}
			at := done + int64(len(batch)) + 1
			if err != nil {
				return fmt.Errorf("Item %d: %w\nThe first %d items were imported.", at, err, done)
			}
			if line.Item == nil {
				return fmt.Errorf("Item %d has no \"Item\" field. Each line has to be one object, written as {\"Item\": {…}}.\nThe first %d items were imported.", at, done)
			}
			item, err := attributevalue.UnmarshalMapJSON(line.Item)
			if err != nil {
				return fmt.Errorf("Item %d: %w\nThe first %d items were imported.", at, err, done)
			}
			batch = append(batch, types.WriteRequest{PutRequest: &types.PutRequest{Item: item}})
		}
		if len(batch) == 0 {
			break
		}
		if err := d.write(ctx, req.Tables[0], batch); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("Cancelled. At least the first %d items were imported.", done)
			}
			return fmt.Errorf("%w\nThe first %d items were imported.", dynamoError(err), done)
		}
		done += int64(len(batch))
		progress(done)
	}
	return nil
}

// write retries what DynamoDB leaves unprocessed when it throttles.
func (d *dynamoConn) write(ctx context.Context, table string, batch []types.WriteRequest) error {
	pending := map[string][]types.WriteRequest{table: batch}
	for wait := 50 * time.Millisecond; ; wait = min(2*wait, 5*time.Second) {
		out, err := d.client.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{RequestItems: pending})
		if err != nil {
			return err
		}
		if pending = out.UnprocessedItems; len(pending) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (d *dynamoConn) source(ctx context.Context, r *Result) (table string, keys []int, err error) {
	path := sourceTable(Dynamo, r.Statement)
	if len(path) != 1 { // two parts are a table and an index
		return "", nil, errNoSource
	}
	cols, err := d.describe(ctx, path[0])
	if err != nil {
		return "", nil, dynamoError(err)
	}
	var names []string
	for _, c := range cols {
		names = append(names, c.Name)
	}
	keys, err = r.keyColumns(names, func(a, b string) bool { return a == b })
	return path[0], keys, err
}

// dynamoKind returns a value of the type that new text for a cell gets, or why the cell cannot be edited.
func dynamoKind(r *Result, keys []int, column int, value any) (like any, locked string) {
	if slices.Contains(keys, column) {
		return nil, "DynamoDB cannot change the key of an item"
	}
	like = value
	if value == nil { // an empty cell takes the type the column has elsewhere
		for _, row := range r.Rows {
			if like == nil {
				like = row[column]
			}
			if row[column] != nil && reflect.TypeOf(row[column]) != reflect.TypeOf(like) {
				return nil, "This column holds values of several types, so an empty one can only be changed with a query"
			}
		}
	}
	if _, nested := like.(json.RawMessage); nested {
		return nil, "Lists, maps and sets can only be changed with a query"
	}
	return like, ""
}

func (d *dynamoConn) Fields(ctx context.Context, r *Result, row int) ([]Field, error) {
	_, keys, err := d.source(ctx, r)
	if err != nil {
		return nil, err
	}
	return r.fields(row, keys, func(column int, value any) string {
		_, locked := dynamoKind(r, keys, column, value)
		return locked
	})
}

// dynamoValue gives text the type of the value it replaces.
func dynamoValue(like any, text string) (types.AttributeValue, error) {
	switch like.(type) {
	case json.Number:
		if _, ok := number(text).(json.Number); !ok {
			return nil, errors.New("This must be a number.")
		}
		return &types.AttributeValueMemberN{Value: text}, nil
	case bool:
		if text != "true" && text != "false" {
			return nil, errors.New("This must be true or false.")
		}
		return &types.AttributeValueMemberBOOL{Value: text == "true"}, nil
	case []byte:
		data, err := parseHex(text)
		return &types.AttributeValueMemberB{Value: data}, err
	}
	return &types.AttributeValueMemberS{Value: text}, nil
}

func (d *dynamoConn) UpdateRow(ctx context.Context, r *Result, row int, changes []Change) ([]any, error) {
	table, keys, err := d.source(ctx, r)
	if err != nil {
		return nil, err
	}
	old, err := r.row(row)
	if err != nil {
		return nil, err
	}
	quote := func(column int) string { return `"` + strings.ReplaceAll(r.Columns[column].Name, `"`, `""`) + `"` }
	var set, where []string
	var setTo, whereIs []types.AttributeValue
	match := func(column int) error {
		v, err := dynamoValue(old[column], cellText(old[column]))
		where, whereIs = append(where, quote(column)+" = ?"), append(whereIs, v)
		return err
	}
	for _, key := range keys {
		if err := match(key); err != nil {
			return nil, err
		}
	}
	for _, c := range changes {
		if c.Column < 0 || c.Column >= len(old) {
			return nil, fmt.Errorf("Column %d is not in this result.", c.Column)
		}
		name := r.Columns[c.Column].Name
		like, locked := dynamoKind(r, keys, c.Column, old[c.Column])
		if locked != "" {
			return nil, fmt.Errorf("%s: %s.", name, locked)
		}
		// Fails if someone else changed it since.
		if old[c.Column] == nil {
			where = append(where, "("+quote(c.Column)+" IS MISSING OR "+quote(c.Column)+" IS NULL)")
		} else if err := match(c.Column); err != nil {
			return nil, err
		}
		var v types.AttributeValue = &types.AttributeValueMemberNULL{Value: true}
		if c.Value != nil {
			if v, err = dynamoValue(like, *c.Value); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		set, setTo = append(set, "SET "+quote(c.Column)+" = ?"), append(setTo, v)
	}
	if len(set) == 0 {
		return old, nil
	}
	stmt := `UPDATE "` + strings.ReplaceAll(table, `"`, `""`) + `" ` + strings.Join(set, " ") + " WHERE " + strings.Join(where, " AND ") + " RETURNING ALL NEW *"
	out, err := d.client.ExecuteStatement(ctx, &dynamodb.ExecuteStatementInput{Statement: &stmt, Parameters: append(setTo, whereIs...)})
	if _, failed := errors.AsType[*types.ConditionalCheckFailedException](err); failed {
		return nil, errStale
	}
	if err != nil {
		return nil, dynamoError(err)
	}
	if len(out.Items) != 1 {
		return nil, errors.New("The change was saved, but the item could not be read again. Run the query again to see it.")
	}
	next := make([]any, len(old))
	for i, c := range r.Columns {
		if next[i], err = dynamoCell(out.Items[0][c.Name]); err != nil {
			return nil, err
		}
	}
	return next, nil
}
