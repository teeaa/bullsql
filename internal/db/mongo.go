package db

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

var mongoSyntax = syntax{backslashes: true, javascript: true, risk: mongoRisk, changesSchema: mongoChangesSchema, words: mongoWords}

// mongoConn is its own Session: nothing it runs leaves state behind on the server.
type mongoConn struct {
	client   *mongo.Client
	database string // empty: all of them, and db means test, as in mongosh

	mu    sync.Mutex
	views map[[2]string]bool // from the last Schema call
}

// mongoSource says where the rows of a result can be found again.
type mongoSource struct {
	collection string
	projection bson.D
	calculated bool // some field is not shown as it is stored
	ids        []any
}

// mongoURI returns the address without a login. Host may be a whole address, as hosting providers give it.
func mongoURI(c Connection) (string, error) {
	if !strings.Contains(c.Host, "://") {
		return "mongodb://" + net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) + "/?directConnection=true", nil
	}
	if strings.Contains(c.Host, "@") {
		return "", errors.New("Remove the user and password from the address, and write them in their own fields.")
	}
	return c.Host, nil
}

func openMongo(ctx context.Context, c Connection, password string) (*mongoConn, error) {
	uri, err := mongoURI(c)
	if err != nil {
		return nil, err
	}
	if c.User != "" { // in the address, because an authSource there only counts together with a user
		uri = strings.Replace(uri, "://", "://"+url.UserPassword(c.User, password).String()+"@", 1)
	}
	opts := options.Client().ApplyURI(uri).SetServerSelectionTimeout(connectTimeout).SetConnectTimeout(connectTimeout)
	if opts.AppName == nil { // the address can have one
		opts.SetAppName(appName)
	}
	switch c.TLS {
	case "disable":
		opts.SetTLSConfig(nil)
	case "require":
		opts.SetTLSConfig(&tls.Config{InsecureSkipVerify: true})
	case "verify-full":
		opts.SetTLSConfig(&tls.Config{})
	default:
		if !strings.Contains(c.Host, "://") && speaksTLS(ctx, net.JoinHostPort(c.Host, strconv.Itoa(c.Port))) {
			opts.SetTLSConfig(&tls.Config{InsecureSkipVerify: true})
		}
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, err
	}
	m := &mongoConn{client: client, database: c.Database}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := client.Ping(ctx, nil); err != nil {
		m.Close()
		return nil, mongoConnectError(err)
	}
	// Ping works without a login, and so does nothing else.
	if err := client.Database(m.home()).RunCommand(ctx, bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}, {Key: "authorizedCollections", Value: true}}).Err(); err != nil {
		if command, ok := errors.AsType[mongo.CommandError](err); ok && command.Code == 13 && c.User == "" {
			m.Close()
			return nil, errors.New("This server needs a user and password.")
		}
	}
	return m, nil
}

func speaksTLS(ctx context.Context, address string) bool {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := (&tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}).DialContext(ctx, "tcp", address)
	if err == nil {
		conn.Close()
	}
	return err == nil
}

var mongoLastError = regexp.MustCompile(`Last error: (.*?) \}`)

func mongoConnectError(err error) error {
	if strings.Contains(err.Error(), "AuthenticationFailed") {
		return errors.New("The server did not accept this login. Check the user and password. If the user belongs to another database than admin, write the address as mongodb://host:port/?authSource=database.")
	}
	if m := mongoLastError.FindStringSubmatch(err.Error()); m != nil { // the rest describes the driver's search for a server
		return errors.New(m[1])
	}
	return err
}

func (m *mongoConn) home() string {
	if m.database == "" {
		return "test"
	}
	return m.database
}

func (m *mongoConn) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return m.client.Disconnect(ctx)
}

func (m *mongoConn) Session() Session { return mongoSession{m} }

type mongoSession struct{ *mongoConn }

func (mongoSession) Close() {}

func (m *mongoConn) Schema(ctx context.Context) ([]Schema, error) {
	names := []string{m.database}
	if m.database == "" {
		var err error
		if names, err = m.client.ListDatabaseNames(ctx, bson.D{{Key: "name", Value: bson.D{{Key: "$nin", Value: bson.A{"admin", "config", "local"}}}}}); err != nil {
			return nil, mongoError(ctx, err)
		}
		slices.Sort(names)
	}
	schemas := make([]Schema, len(names))
	views := map[[2]string]bool{}
	for i, name := range names {
		found, err := m.client.Database(name).ListCollectionSpecifications(ctx, bson.D{}, options.ListCollections().SetNameOnly(true).SetAuthorizedCollections(true))
		if err != nil {
			return nil, mongoError(ctx, err)
		}
		schemas[i] = Schema{Name: name, Tables: []Table{}}
		for _, c := range found {
			if !strings.HasPrefix(c.Name, "system.") {
				schemas[i].Tables = append(schemas[i].Tables, Table{Name: c.Name, View: c.Type == "view", Columns: []ColumnInfo{}})
				views[[2]string{name, c.Name}] = c.Type == "view"
			}
		}
		slices.SortFunc(schemas[i].Tables, func(a, b Table) int { return strings.Compare(a.Name, b.Name) })
	}
	m.mu.Lock()
	m.views = views
	m.mu.Unlock()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 10)
	for _, s := range schemas {
		for i := range s.Tables {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				s.Tables[i].Columns = m.sample(ctx, s.Name, s.Tables[i].Name)
			})
		}
	}
	wg.Wait()
	return schemas, ctx.Err()
}

// Definition returns the command that creates a view. createView has no place for every option, such as a collation.
func (m *mongoConn) Definition(ctx context.Context, _, schema, name, _ string) (string, error) {
	found, err := m.client.Database(schema).ListCollectionSpecifications(ctx, bson.D{{Key: "name", Value: name}, {Key: "type", Value: "view"}})
	if err != nil {
		return "", mongoError(ctx, err)
	}
	if len(found) == 0 {
		return definitionOf(name, "")
	}
	var options bson.D
	if err := bson.Unmarshal(found[0].Options, &options); err != nil {
		return "", err
	}
	command, err := mongoText(append(bson.D{{Key: "create", Value: name}}, options...), "\n")
	if err != nil {
		return "", err
	}
	quoted, err := marshal(schema)
	return "db.getSiblingDB(" + string(quoted) + ").runCommand(" + command + ");", err
}

// mongoText writes a value as mongoParse and mongosh read it. Each line after the first starts with indent.
func mongoText(v any, indent string) (string, error) {
	call := func(name string, args ...any) (string, error) {
		data, err := marshal(args)
		return name + "(" + strings.Trim(string(data), "[]") + ")", err
	}
	parts, ends := []string{}, "[]"
	switch v := v.(type) {
	case bson.D:
		ends = "{}"
		for _, e := range v {
			key, err := marshal(e.Key)
			if err != nil {
				return "", err
			}
			text, err := mongoText(e.Value, indent+"  ")
			if err != nil {
				return "", err
			}
			parts = append(parts, string(key)+": "+text)
		}
	case bson.A:
		for _, item := range v {
			text, err := mongoText(item, indent+"  ")
			if err != nil {
				return "", err
			}
			parts = append(parts, text)
		}
	case int64:
		return call("NumberLong", strconv.FormatInt(v, 10))
	case float64:
		switch {
		case math.IsNaN(v):
			return "NaN", nil
		case math.IsInf(v, 0):
			return strings.TrimPrefix(fmt.Sprintf("%+f", v), "+") + "inity", nil
		}
		text := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(text, ".e") { // or it would come back as a whole number
			text += ".0"
		}
		return text, nil
	case bson.Decimal128:
		return call("NumberDecimal", v.String())
	case bson.ObjectID:
		return call("ObjectId", v.Hex())
	case bson.DateTime:
		return call("ISODate", v.Time().UTC().Format("2006-01-02T15:04:05.999Z07:00"))
	case bson.Regex:
		return call("RegExp", v.Pattern, v.Options)
	case bson.Binary:
		return call("BinData", v.Subtype, v.Data)
	case bson.Timestamp:
		return call("Timestamp", v.T, v.I)
	case bson.MinKey:
		return "MinKey()", nil
	case bson.MaxKey:
		return "MaxKey()", nil
	default: // the rest is as in JSON
		data, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: v}}, false, false)
		if err != nil {
			return "", err
		}
		return string(data[len(`{"v":`) : len(data)-1]), nil
	}
	if len(parts) == 0 {
		return ends, nil
	}
	return ends[:1] + indent + "  " + strings.Join(parts, ","+indent+"  ") + indent + ends[1:], nil
}

// sample guesses the fields of a collection from its first documents, because nothing declares them.
func (m *mongoConn) sample(ctx context.Context, database, collection string) []ColumnInfo {
	cols := []ColumnInfo{}
	// A slow view must not hold up the rest. The driver sends the deadline as maxTimeMS, and the server refuses a second one.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cursor, err := m.client.Database(database).RunCommandCursor(ctx, bson.D{{Key: "find", Value: collection}, {Key: "limit", Value: 20}})
	if err != nil {
		return cols
	}
	var docs []bson.D
	if cursor.All(ctx, &docs) != nil {
		return cols
	}
	for _, c := range mongoColumns(docs) {
		cols = append(cols, ColumnInfo{Name: c.Name, Type: c.Type, PK: c.Name == "_id"})
	}
	return cols
}

func (m *mongoConn) Browse(ctx context.Context, req BrowseRequest) (*Result, error) {
	quote := func(s string) string {
		data, _ := marshal(s) // a string always works
		return string(data)
	}
	stmt := "db.getSiblingDB(" + quote(req.Schema) + ").getCollection(" + quote(req.Table) + ").find()"
	order, direction := req.OrderBy, 1
	if req.Desc {
		direction = -1
	}
	m.mu.Lock()
	if order == "" && !m.views[[2]string{req.Schema, req.Table}] { // pages need a stable order, but a view has no index for it
		order, direction = "_id", 1
	}
	m.mu.Unlock()
	if order != "" {
		sort := fmt.Sprintf("%s: %d", quote(order), direction)
		if order != "_id" && req.Limit > 0 { // or pages repeat and skip documents that have the same value
			sort += fmt.Sprintf(`, "_id": %d`, direction)
		}
		stmt += ".sort({" + sort + "})"
	}
	if req.Offset > 0 {
		stmt += fmt.Sprintf(".skip(%d)", req.Offset)
	}
	return m.Run(ctx, stmt, req.Limit)
}

// closeCursor also works after ctx was cancelled, but does not wait for a server that no longer answers.
func closeCursor(ctx context.Context, cursor *mongo.Cursor) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = cursor.Close(ctx) // the server drops it by itself after a while
}

func (m *mongoConn) Run(ctx context.Context, stmt string, limit int) (*Result, error) {
	started := time.Now()
	plan, err := mongoParse(stmt, m.home())
	if err != nil {
		return nil, err
	}
	r := &Result{Statement: stmt, Columns: []Column{}}
	db := m.client.Database(plan.database)
	if plan.reply == mongoCursor || plan.reply == mongoCount {
		if limit > 0 && plan.command[0].Key == "find" && !hasKey(plan.command, "limit") { // sorting is faster if the server knows
			plan.command = append(plan.command, bson.E{Key: "limit", Value: int64(limit) + 1})
		}
		cursor, err := db.RunCommandCursor(ctx, plan.command)
		if err != nil {
			return nil, mongoError(ctx, err)
		}
		defer closeCursor(ctx, cursor)
		var docs []bson.D
		for cursor.Next(ctx) {
			if limit > 0 && len(docs) == limit {
				r.Truncated = true
				break
			}
			var doc bson.D
			if err := cursor.Decode(&doc); err != nil {
				return nil, err
			}
			docs = append(docs, doc)
		}
		if err := cursor.Err(); err != nil {
			return nil, mongoError(ctx, err)
		}
		if plan.reply == mongoCount && len(docs) == 0 {
			docs = []bson.D{{{Key: "count", Value: int32(0)}}}
		}
		if err := r.documents(docs); err != nil {
			return nil, err
		}
		if s := plan.source; s != nil && !s.calculated && slices.ContainsFunc(r.Columns, func(c Column) bool { return c.Name == "_id" }) {
			for _, doc := range docs {
				s.ids = append(s.ids, lookupKey(doc, "_id"))
			}
		}
		r.mongo = plan.source
		r.DurationMS = time.Since(started).Milliseconds()
		return r, nil
	}

	var reply bson.D
	if err := db.RunCommand(ctx, plan.command).Decode(&reply); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("Cancelled. The server may still finish this command.")
		}
		return nil, mongoError(ctx, err)
	}
	switch plan.reply {
	case mongoWrite:
		count := func(key string) int64 {
			n, _ := strconv.ParseInt(fmt.Sprint(lookupKey(reply, key)), 10, 64) // absent is 0
			return n
		}
		r.Affected = count("n")
		if hasKey(reply, "nModified") {
			added, _ := lookupKey(reply, "upserted").(bson.A)
			r.Affected = count("nModified") + int64(len(added))
			if found := count("n"); found != r.Affected {
				r.Notice = fmt.Sprintf("The filter matches %d. Those that already had these values were not changed.", found)
			}
		}
	case mongoDone:
		r.Affected, r.Notice = -1, "OK"
	case mongoValues:
		values, _ := lookupKey(reply, "values").(bson.A)
		r.Columns = []Column{{Name: plan.command[1].Value.(string)}}
		for _, v := range values {
			if limit > 0 && len(r.Rows) == limit {
				r.Truncated = true
				break
			}
			cell, err := mongoCell(v)
			if err != nil {
				return nil, err
			}
			r.Rows = append(r.Rows, []any{cell})
		}
	default:
		reply = slices.DeleteFunc(reply, func(e bson.E) bool { return e.Key == "$clusterTime" || e.Key == "operationTime" })
		if err := r.documents([]bson.D{reply}); err != nil {
			return nil, err
		}
	}
	r.DurationMS = time.Since(started).Milliseconds()
	return r, nil
}

// mongoError drops what the driver puts around the message of the server.
func mongoError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errors.New("Cancelled.")
	}
	if e, ok := errors.AsType[mongo.CommandError](err); ok && e.Message != "" {
		return fmt.Errorf("%s\n%s", e.Message, e.Name)
	}
	if e, ok := errors.AsType[mongo.WriteException](err); ok {
		var lines []string
		for _, w := range e.WriteErrors {
			lines = append(lines, w.Message)
		}
		if e.WriteConcernError != nil {
			lines = append(lines, "The change was made, but not confirmed as asked: "+e.WriteConcernError.Message)
		}
		if len(lines) > 0 {
			return errors.New(strings.Join(lines, "\n"))
		}
	}
	return err
}

// mongoColumns lists every field of the documents, in the order they turn up.
func mongoColumns(docs []bson.D) []Column {
	cols, at := []Column{}, map[string]int{}
	for _, doc := range docs {
		for _, e := range doc {
			i, seen := at[e.Key]
			if !seen {
				i = len(cols)
				at[e.Key] = i
				cols = append(cols, Column{Name: e.Key})
			}
			if kind := mongoType(e.Value); kind != "null" && kind != cols[i].Type {
				if cols[i].Type != "" {
					kind = "mixed"
				}
				cols[i].Type = kind
			}
		}
	}
	return cols
}

// documents fills in the result. A field that is missing looks like one that is null.
func (r *Result) documents(docs []bson.D) error {
	r.Columns, r.Rows = mongoColumns(docs), make([][]any, 0, len(docs))
	for _, doc := range docs {
		row, err := mongoRow(doc, r.Columns)
		if err != nil {
			return err
		}
		r.Rows = append(r.Rows, row)
	}
	return nil
}

func mongoRow(doc bson.D, cols []Column) (row []any, err error) {
	row = make([]any, len(cols))
	for i, c := range cols {
		if row[i], err = mongoCell(lookupKey(doc, c.Name)); err != nil {
			return nil, err
		}
	}
	return row, nil
}

// mongoType names a type as $type does, apart from uuid.
func mongoType(v any) string {
	switch v := v.(type) {
	case nil, bson.Null, bson.Undefined:
		return "null"
	case string:
		return "string"
	case int32:
		return "int"
	case int64:
		return "long"
	case float64:
		return "double"
	case bson.Decimal128:
		return "decimal"
	case bool:
		return "bool"
	case bson.DateTime:
		return "date"
	case bson.ObjectID:
		return "objectId"
	case bson.D:
		return "object"
	case bson.A:
		return "array"
	case bson.Binary:
		if v.Subtype == bson.TypeBinaryUUID && len(v.Data) == 16 {
			return "uuid"
		}
		return "binData"
	case bson.Regex:
		return "regex"
	case bson.Timestamp:
		return "timestamp"
	}
	return "other"
}

// mongoExponent finds the large numbers in the JSON of the driver, which writes an exponent from 1E+06. It matches strings to skip them.
var mongoExponent = regexp.MustCompile(`"(?:\\.|[^"\\])*"|-?\d+(?:\.\d+)?E\+\d+`)

// mongoCell keeps scalars as they are and turns nested values into JSON.
func mongoCell(v any) (any, error) {
	switch v := v.(type) {
	case nil, bson.Null, bson.Undefined:
		return nil, nil
	case string, int64, bool:
		return v, nil
	case int32:
		return int64(v), nil
	case float64:
		return normalise(v, ""), nil
	case bson.Decimal128:
		return number(v.String()), nil
	case bson.ObjectID:
		return v.Hex(), nil
	case bson.DateTime:
		return v.Time().UTC().Format("2006-01-02T15:04:05.999Z07:00"), nil
	case bson.Binary:
		if mongoType(v) == "uuid" {
			return fmt.Sprintf("%x-%x-%x-%x-%x", v.Data[:4], v.Data[4:6], v.Data[6:8], v.Data[8:10], v.Data[10:]), nil
		}
		return v.Data, nil
	}
	data, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: v}}, false, false)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(mongoExponent.ReplaceAllFunc(data[len(`{"v":`):len(data)-1], func(found []byte) []byte {
		f, err := strconv.ParseFloat(string(found), 64)
		if err != nil { // a string
			return found
		}
		text := floatText(f, 64)
		if !strings.ContainsAny(text, ".e") { // the driver marks whole floating-point numbers like this
			text += ".0"
		}
		return []byte(text)
	})), nil
}

func (m *mongoConn) Export(ctx context.Context, path string, req TransferRequest, progress func(int64)) ([]string, error) {
	if len(req.Tables) != 1 {
		return nil, errors.New("Choose one collection to export.")
	}
	err := writeFile(path, func(w io.Writer) error {
		cursor, err := m.client.Database(req.Schema).Collection(req.Tables[0]).Find(ctx, bson.D{})
		if err != nil {
			return err
		}
		defer closeCursor(ctx, cursor)
		for n := int64(1); cursor.Next(ctx); n++ {
			line, err := bson.MarshalExtJSON(cursor.Current, true, false)
			if err != nil {
				return err
			}
			if _, err := w.Write(append(line, '\n')); err != nil {
				return err
			}
			progress(n)
		}
		return cursor.Err()
	})
	if err != nil {
		err = mongoError(ctx, err)
	}
	return nil, err
}

func (m *mongoConn) Import(ctx context.Context, path string, req TransferRequest, progress func(int64)) error {
	if len(req.Tables) != 1 {
		return errors.New("Choose the collection to import into.")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(f))
	collection := m.client.Database(req.Schema).Collection(req.Tables[0])
	var done int64
	for eof := false; !eof; {
		var batch []mongo.WriteModel
		for size := 0; len(batch) < 1000 && size < 8<<20; {
			var line json.RawMessage
			err := dec.Decode(&line)
			if errors.Is(err, io.EOF) {
				eof = true
				break
			}
			var doc bson.D
			if err == nil {
				err = bson.UnmarshalExtJSON(line, false, &doc)
			}
			if err == nil && ctx.Err() != nil {
				return fmt.Errorf("Cancelled. The first %d documents were imported.", done)
			}
			if err != nil {
				return fmt.Errorf("Document %d is not one JSON object: %w\nThe first %d documents were imported.", done+int64(len(batch))+1, err, done)
			}
			size += len(line)
			if hasKey(doc, "_id") {
				batch = append(batch, mongo.NewReplaceOneModel().SetFilter(bson.D{{Key: "_id", Value: bson.D{{Key: "$eq", Value: lookupKey(doc, "_id")}}}}).SetReplacement(doc).SetUpsert(true))
			} else {
				batch = append(batch, mongo.NewInsertOneModel().SetDocument(doc))
			}
		}
		if len(batch) == 0 {
			break
		}
		if _, err := collection.BulkWrite(ctx, batch); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("Cancelled. At least the first %d documents were imported.", done)
			}
			if e, ok := errors.AsType[mongo.BulkWriteException](err); ok && len(e.WriteErrors) > 0 { // it stops at the first one
				at := done + int64(e.WriteErrors[0].Index)
				return fmt.Errorf("Document %d: %s\nThe %d documents before it were imported.", at+1, e.WriteErrors[0].Message, at)
			}
			return fmt.Errorf("%w\nAt least the first %d documents were imported.", mongoError(ctx, err), done)
		}
		done += int64(len(batch))
		progress(done)
	}
	return nil
}

// fetch reads a document again, and fails if it is no longer what the result shows.
func (m *mongoConn) fetch(ctx context.Context, r *Result, row int) (doc bson.D, plan *mongoPlan, err error) {
	if r.mongo == nil || r.mongo.calculated {
		return nil, nil, errors.New("Only documents that come straight from find can be modified. Calculated fields and the results of other methods cannot.")
	}
	if r.mongo.ids == nil {
		return nil, nil, errors.New("Add the field “_id” to the query to modify its documents.")
	}
	old, err := r.row(row)
	if err != nil {
		return nil, nil, err
	}
	if plan, err = mongoParse(r.Statement, m.home()); err != nil {
		return nil, nil, err
	}
	err = m.client.Database(plan.database).Collection(r.mongo.collection).FindOne(ctx, bson.D{{Key: "_id", Value: r.mongo.ids[row]}}, options.FindOne().SetProjection(r.mongo.projection)).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil, errStale
	}
	if err != nil {
		return nil, nil, mongoError(ctx, err)
	}
	now, err := mongoRow(doc, r.Columns)
	if err == nil && !reflect.DeepEqual(now, old) {
		err = errStale
	}
	return doc, plan, err
}

// mongoKind returns the type that new text for a cell gets, or why it cannot be edited.
func mongoKind(c Column, v any) (kind, locked string) {
	kind = mongoType(v)
	if kind == "null" {
		kind = c.Type // as elsewhere in the column
	}
	switch {
	case c.Name == "_id":
		return "", "MongoDB cannot change the _id of a document"
	case strings.Contains(c.Name, ".") || strings.HasPrefix(c.Name, "$"):
		return "", "Fields with a dot or a dollar sign in their name can only be changed with a query"
	case kind == "":
		return "string", ""
	case kind == "mixed":
		return "", "This column holds values of several types, so an empty one can only be changed with a query"
	case kind == "object" || kind == "array":
		return "", "Lists and nested documents can only be changed with a query"
	}
	if b, ok := v.(bson.Binary); ok && kind == "binData" && b.Subtype != bson.TypeBinaryGeneric ||
		!slices.Contains([]string{"string", "int", "long", "double", "decimal", "bool", "date", "objectId", "uuid", "binData"}, kind) {
		return "", "Values of this type can only be changed with a query"
	}
	return kind, ""
}

func (m *mongoConn) Fields(ctx context.Context, r *Result, row int) ([]Field, error) {
	doc, _, err := m.fetch(ctx, r, row)
	if err != nil {
		return nil, err
	}
	id := slices.IndexFunc(r.Columns, func(c Column) bool { return c.Name == "_id" })
	return r.fields(row, []int{id}, func(column int, _ any) string {
		_, locked := mongoKind(r.Columns[column], lookupKey(doc, r.Columns[column].Name))
		return locked
	})
}

func (m *mongoConn) UpdateRow(ctx context.Context, r *Result, row int, changes []Change) ([]any, error) {
	doc, plan, err := m.fetch(ctx, r, row)
	if err != nil {
		return nil, err
	}
	// The old values are part of the filter, so that a change made since fetch is not lost.
	filter, set := bson.D{{Key: "_id", Value: r.mongo.ids[row]}}, bson.D{}
	for _, c := range changes {
		if c.Column < 0 || c.Column >= len(r.Columns) {
			return nil, fmt.Errorf("Column %d is not in this result.", c.Column)
		}
		name := r.Columns[c.Column].Name
		old := lookupKey(doc, name)
		kind, locked := mongoKind(r.Columns[c.Column], old)
		if locked != "" {
			return nil, fmt.Errorf("%s: %s.", name, locked)
		}
		var next any
		if c.Value != nil {
			next, err = mongoTyped(kind, *c.Value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		filter, set = append(filter, bson.E{Key: name, Value: bson.D{{Key: "$eq", Value: old}}}), append(set, bson.E{Key: name, Value: next})
	}
	if len(set) == 0 {
		return r.Rows[row], nil
	}
	var saved bson.D
	err = m.client.Database(plan.database).Collection(r.mongo.collection).FindOneAndUpdate(ctx, filter, bson.D{{Key: "$set", Value: set}},
		options.FindOneAndUpdate().SetReturnDocument(options.After).SetProjection(r.mongo.projection)).Decode(&saved)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, errStale
	}
	if err != nil {
		return nil, mongoError(ctx, err)
	}
	return mongoRow(saved, r.Columns)
}
