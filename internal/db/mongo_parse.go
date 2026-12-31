package db

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// mongoPlan is what a statement asks the server to do.
type mongoPlan struct {
	database string
	command  bson.D
	reply    mongoReply
	// source is set if the rows are whole documents, or plain fields of them, so that they can be edited.
	source *mongoSource
}

type mongoReply int

const (
	mongoOther  mongoReply = iota // one document
	mongoCursor                   // many documents
	mongoCount                    // a cursor with one document, or none for zero
	mongoValues                   // from distinct
	mongoWrite                    // how many documents changed
	mongoDone                     // nothing worth showing
)

// mongoCall is one part of a statement such as db.users.find({}).
type mongoCall struct {
	name   string
	called bool
	args   []any
}

// mongoParse reads a statement as mongosh would, but only calls with constant values.
func mongoParse(stmt, database string) (*mongoPlan, error) {
	p := &mongoParser{text: stmt}
	calls, err := p.statement()
	if err != nil {
		return nil, err
	}
	plan := &mongoPlan{database: database}
	var path []string
	for i, call := range calls {
		if !call.called {
			path = append(path, call.name)
			continue
		}
		if len(path) == 0 && (call.name == "getSiblingDB" || call.name == "getCollection") {
			name, err := call.text(0, "a name")
			if err == nil {
				err = call.atMost(1)
			}
			if err != nil {
				return nil, err
			}
			if call.name == "getSiblingDB" {
				plan.database = name
			} else {
				path = []string{name}
			}
			continue
		}
		if len(path) == 0 {
			err = plan.onDatabase(call)
		} else {
			err = plan.onCollection(strings.Join(path, "."), call)
		}
		if err != nil {
			return nil, err
		}
		return plan, plan.modify(call.name, calls[i+1:])
	}
	return nil, errors.New("This names something but does nothing. Call a method on it, as in db.users.find().")
}

func (c mongoCall) atMost(n int) error {
	if len(c.args) > n {
		return fmt.Errorf("%s takes no more than %d values here.", c.name, n)
	}
	return nil
}

func (c mongoCall) text(i int, what string) (string, error) {
	if i < len(c.args) {
		if s, ok := c.args[i].(string); ok && s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("%s needs %s in quotes.", c.name, what)
}

// document returns argument i, or an empty document if it is absent and optional.
func (c mongoCall) document(i int, what string, optional bool) (bson.D, error) {
	if i >= len(c.args) && optional {
		return bson.D{}, nil
	}
	if i < len(c.args) {
		if d, ok := c.args[i].(bson.D); ok {
			return d, nil
		}
	}
	return nil, fmt.Errorf("%s needs %s, written as {name: value}.", c.name, what)
}

func (c mongoCall) pipeline(i int) (bson.A, error) {
	if i < len(c.args) {
		switch v := c.args[i].(type) {
		case bson.A:
			return v, nil
		case bson.D:
			return bson.A{v}, nil
		}
	}
	return nil, fmt.Errorf("%s needs a list of stages, written as [{$match: {}}].", c.name)
}

func (p *mongoPlan) onDatabase(c mongoCall) error {
	var err error
	most := 1
	switch c.name {
	case "runCommand", "adminCommand":
		if name, ok := append(c.args, nil)[0].(string); ok {
			p.command = bson.D{{Key: name, Value: 1}}
		} else if p.command, err = c.document(0, "a command", false); err == nil && len(p.command) == 0 {
			err = errors.New("The command is empty.")
		}
		if c.name == "adminCommand" {
			p.database = "admin"
		}
		if err == nil && slices.Contains([]string{"find", "aggregate", "listCollections", "listIndexes"}, p.command[0].Key) && !hasKey(p.command, "explain") {
			p.reply = mongoCursor
		}
	case "aggregate":
		return p.aggregate(1, c)
	case "createCollection":
		most = 2
		var name string
		var options bson.D
		if name, err = c.text(0, "a name"); err == nil {
			options, err = c.document(1, "options", true)
		}
		p.command, p.reply = append(bson.D{{Key: "create", Value: name}}, options...), mongoDone
	case "createView":
		most = 3
		var name, source string
		var stages bson.A
		if name, err = c.text(0, "a name"); err == nil {
			if source, err = c.text(1, "the collection it reads"); err == nil {
				stages, err = c.pipeline(2)
			}
		}
		p.command, p.reply = bson.D{{Key: "create", Value: name}, {Key: "viewOn", Value: source}, {Key: "pipeline", Value: stages}}, mongoDone
	case "dropDatabase":
		most = 0
		p.command, p.reply = bson.D{{Key: "dropDatabase", Value: 1}}, mongoDone
	case "getCollectionNames":
		most = 0
		p.command, p.reply = bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}}, mongoCursor
	default:
		return fmt.Errorf("%s is not supported on a database. Use db.runCommand({…}) with the command it stands for.", c.name)
	}
	if err != nil {
		return err
	}
	return c.atMost(most)
}

func (p *mongoPlan) onCollection(name string, c mongoCall) error {
	var err error
	most := 0
	switch c.name {
	case "find", "findOne":
		most = 2
		var filter, projection bson.D
		if filter, err = c.document(0, "a filter", true); err == nil {
			projection, err = c.document(1, "a list of fields", true)
		}
		p.command, p.reply = bson.D{{Key: "find", Value: name}, {Key: "filter", Value: filter}}, mongoCursor
		p.source = &mongoSource{collection: name, projection: bson.D{}}
		p.project(projection)
		if c.name == "findOne" {
			p.command = append(p.command, bson.E{Key: "limit", Value: 1})
		}
	case "aggregate":
		return p.aggregate(name, c)
	case "countDocuments":
		most = 1
		var filter bson.D
		filter, err = c.document(0, "a filter", true)
		p.command, p.reply = bson.D{{Key: "aggregate", Value: name}, {Key: "pipeline", Value: bson.A{
			bson.D{{Key: "$match", Value: filter}}, bson.D{{Key: "$count", Value: "count"}}}}, {Key: "cursor", Value: bson.D{}}}, mongoCount
	case "estimatedDocumentCount":
		p.command = bson.D{{Key: "count", Value: name}}
	case "distinct":
		most = 2
		var field string
		var filter bson.D
		if field, err = c.text(0, "the name of a field"); err == nil {
			filter, err = c.document(1, "a filter", true)
		}
		p.command, p.reply = bson.D{{Key: "distinct", Value: name}, {Key: "key", Value: field}, {Key: "query", Value: filter}}, mongoValues
	case "insertOne", "insertMany":
		most = 2
		var documents bson.A
		var options bson.D
		if c.name == "insertOne" {
			var one bson.D
			one, err = c.document(0, "a document", false)
			documents = bson.A{one}
		} else if list, ok := append(c.args, nil)[0].(bson.A); ok {
			documents = list
		} else {
			err = errors.New("insertMany needs a list of documents, written as [{name: value}].")
		}
		if err == nil {
			options, err = c.document(1, "options", true)
		}
		p.command, p.reply = append(bson.D{{Key: "insert", Value: name}, {Key: "documents", Value: documents}}, options...), mongoWrite
	case "updateOne", "updateMany", "replaceOne":
		most = 3
		var filter, options bson.D
		if filter, err = c.document(0, "a filter", false); err == nil {
			options, err = c.document(2, "options", true)
		}
		// Without a $ operator, the server would replace the document and lose its other fields.
		change := append(c.args, nil, nil)[1]
		document, isDocument := change.(bson.D)
		_, isPipeline := change.(bson.A)
		operators := len(document) > 0 && !slices.ContainsFunc(document, func(e bson.E) bool { return !strings.HasPrefix(e.Key, "$") })
		if err == nil && c.name == "replaceOne" && (!isDocument || len(document) > 0 && strings.HasPrefix(document[0].Key, "$")) {
			err = errors.New("replaceOne needs a whole document. Use updateOne to change some of its fields.")
		} else if err == nil && c.name != "replaceOne" && !operators && !isPipeline {
			err = fmt.Errorf("%s needs operators that say what to change, such as {$set: {name: value}}.", c.name)
		}
		own, options := mongoOptions(options, "upsert", "collation", "arrayFilters", "hint", "sort")
		p.command, p.reply = append(bson.D{{Key: "update", Value: name}, {Key: "updates", Value: bson.A{
			append(bson.D{{Key: "q", Value: filter}, {Key: "u", Value: change}, {Key: "multi", Value: c.name == "updateMany"}}, own...)}}}, options...), mongoWrite
	case "deleteOne", "deleteMany":
		most = 2
		var filter, options bson.D
		if filter, err = c.document(0, "a filter", false); err == nil {
			options, err = c.document(1, "options", true)
		}
		limit := 0
		if c.name == "deleteOne" {
			limit = 1
		}
		own, options := mongoOptions(options, "collation", "hint")
		p.command, p.reply = append(bson.D{{Key: "delete", Value: name}, {Key: "deletes", Value: bson.A{
			append(bson.D{{Key: "q", Value: filter}, {Key: "limit", Value: limit}}, own...)}}}, options...), mongoWrite
	case "createIndex":
		most = 2
		var keys, options bson.D
		if keys, err = c.document(0, "the fields to index", false); err == nil {
			options, err = c.document(1, "options", true)
		}
		index := append(bson.D{{Key: "key", Value: keys}}, options...)
		if !hasKey(options, "name") {
			var parts []string
			for _, key := range keys {
				parts = append(parts, key.Key, fmt.Sprint(key.Value))
			}
			index = append(index, bson.E{Key: "name", Value: strings.Join(parts, "_")})
		}
		p.command, p.reply = bson.D{{Key: "createIndexes", Value: name}, {Key: "indexes", Value: bson.A{index}}}, mongoDone
	case "dropIndex":
		most = 1
		var index string
		index, err = c.text(0, "the name of an index")
		p.command, p.reply = bson.D{{Key: "dropIndexes", Value: name}, {Key: "index", Value: index}}, mongoDone
	case "getIndexes":
		p.command, p.reply = bson.D{{Key: "listIndexes", Value: name}}, mongoCursor
	case "drop":
		p.command, p.reply = bson.D{{Key: "drop", Value: name}}, mongoDone
	default:
		return fmt.Errorf("%s is not supported on a collection. Use db.runCommand({…}) with the command it stands for.", c.name)
	}
	if err != nil {
		return err
	}
	return c.atMost(most)
}

// mongoOptions takes out the options with these names, which belong to one update or delete. The others are for the
// whole command, where the server refuses those it does not know.
func mongoOptions(options bson.D, names ...string) (own, others bson.D) {
	for _, e := range options {
		if slices.Contains(names, e.Key) {
			own = append(own, e)
		} else {
			others = append(others, e)
		}
	}
	return own, others
}

// aggregate takes a collection, or 1 for the whole database.
func (p *mongoPlan) aggregate(on any, c mongoCall) error {
	stages, err := c.pipeline(0)
	if err != nil {
		return err
	}
	options, err := c.document(1, "options", true)
	if err != nil {
		return err
	}
	p.command = bson.D{{Key: "aggregate", Value: on}, {Key: "pipeline", Value: stages}}
	if !hasKey(options, "cursor") {
		p.command = append(p.command, bson.E{Key: "cursor", Value: bson.D{}})
	}
	p.command = append(p.command, options...)
	if !hasKey(options, "explain") {
		p.reply = mongoCursor
	}
	return c.atMost(2)
}

func (p *mongoPlan) project(projection bson.D) {
	if len(projection) == 0 {
		return
	}
	p.command = append(p.command, bson.E{Key: "projection", Value: projection})
	if len(p.source.projection) > 0 || slices.ContainsFunc(projection, func(e bson.E) bool {
		switch e.Value.(type) {
		case bool, int32, int64, float64:
			return strings.Contains(e.Key, "$")
		}
		return true // the field is calculated
	}) {
		p.source.calculated = true
	}
	p.source.projection = projection
}

// modify applies what follows a call, such as .sort({}).
func (p *mongoPlan) modify(after string, calls []mongoCall) error {
	for _, c := range calls {
		if !c.called {
			return fmt.Errorf("%s was not expected after %s(…).", c.name, after)
		}
		if (c.name == "toArray" || c.name == "pretty") && len(c.args) == 0 && p.reply == mongoCursor {
			continue
		}
		if after != "find" || len(c.args) != 1 || !slices.Contains([]string{"sort", "limit", "skip", "hint", "collation", "projection"}, c.name) {
			return fmt.Errorf("%s cannot be used like this here. After find, sort, limit, skip, projection, hint and collation can follow, each with one value.", c.name)
		}
		if hasKey(p.command, c.name) {
			return fmt.Errorf("%s is there twice.", c.name)
		}
		if c.name == "projection" {
			fields, err := c.document(0, "a list of fields", false)
			if err != nil {
				return err
			}
			p.project(fields)
			continue
		}
		p.command = append(p.command, bson.E{Key: c.name, Value: c.args[0]})
	}
	return nil
}

func lookupKey(d bson.D, key string) any {
	for _, e := range d {
		if e.Key == key {
			return e.Value
		}
	}
	return nil
}

func hasKey(d bson.D, key string) bool {
	return slices.ContainsFunc(d, func(e bson.E) bool { return e.Key == key })
}

func mongoRisk(stmt string) string {
	plan, err := mongoParse(stmt, "")
	if err != nil { // then it does not run either
		return ""
	}
	// every reports whether one of the parts has an empty filter and applies to all it matches.
	every := func(list string, all func(bson.D) bool) bool {
		parts, _ := lookupKey(plan.command, list).(bson.A)
		return slices.ContainsFunc(parts, func(part any) bool {
			d, _ := part.(bson.D)
			filter, _ := lookupKey(d, "q").(bson.D)
			return len(filter) == 0 && all(d)
		})
	}
	switch strings.ToLower(plan.command[0].Key) {
	case "drop":
		return "Permanently removes a collection, with its documents."
	case "dropdatabase":
		return "Permanently removes the whole database."
	case "dropindexes":
		return "Permanently removes an index."
	case "shutdown":
		return "Stops the server."
	case "delete":
		if every("deletes", func(d bson.D) bool { return fmt.Sprint(lookupKey(d, "limit")) != "1" }) {
			return "Deletes every document: the filter is empty."
		}
	case "update":
		if every("updates", func(d bson.D) bool { return lookupKey(d, "multi") != nil && lookupKey(d, "multi") != false }) {
			return "Changes every document: the filter is empty."
		}
	case "renamecollection":
		if drop, ok := lookupKey(plan.command, "dropTarget").(bool); !ok && hasKey(plan.command, "dropTarget") || drop {
			return "Permanently removes the collection that has the new name."
		}
	case "aggregate":
		stages, _ := lookupKey(plan.command, "pipeline").(bson.A)
		if slices.ContainsFunc(stages, func(stage any) bool {
			d, _ := stage.(bson.D)
			return hasKey(d, "$out")
		}) {
			return "Replaces every document of the collection that $out names."
		}
	}
	return ""
}

func mongoChangesSchema(stmt string) bool {
	plan, err := mongoParse(stmt, "")
	return err == nil && slices.Contains([]string{"create", "drop", "dropdatabase", "renamecollection"}, strings.ToLower(plan.command[0].Key))
}

type mongoParser struct {
	text string
	at   int
}

var (
	mongoSpace  = regexp.MustCompile(`^(?:\s|\x{FEFF}|//[^\n]*|--[^\n]*|(?s:/\*.*?\*/))+`)
	mongoName   = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]*`)
	mongoNumber = regexp.MustCompile(`^[-+]?(?:0[xX][0-9a-fA-F]+|(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?)`)
	mongoString = regexp.MustCompile(`^(?s:"((?:\\.|[^"\\])*)"|'((?:\\.|[^'\\])*)')`)
	mongoRegex  = regexp.MustCompile(`^/((?:\\.|\[(?:\\.|[^\]\\\n])*\]|[^/\\\[\n])+)/([a-z]*)`)
	mongoEscape = regexp.MustCompile(`\\(?s:x[0-9a-fA-F]{2}|u[dD][89abAB][0-9a-fA-F]{2}\\u[dD][c-fC-F][0-9a-fA-F]{2}|u[0-9a-fA-F]{4}|u\{[0-9a-fA-F]+\}|\r\n|.)`)
)

func (p *mongoParser) fail(expected string) error {
	near := "the end"
	if p.at < len(p.text) {
		near = "“" + shorten(p.text[p.at:min(len(p.text), p.at+40)]) + "”"
		near = strings.ToValidUTF8(near, "")
	}
	return fmt.Errorf("Expected %s at %s. Write statements like db.users.find({age: 5}), and end each with a semicolon.", expected, near)
}

func (p *mongoParser) match(re *regexp.Regexp) []string {
	m := re.FindStringSubmatch(p.text[p.at:])
	if m != nil {
		p.at += len(m[0])
	}
	return m
}

// take skips spaces and comments, then consumes what is given if it is there.
func (p *mongoParser) take(text string) bool {
	p.match(mongoSpace)
	found := strings.HasPrefix(p.text[p.at:], text)
	if found {
		p.at += len(text)
	}
	return found
}

func (p *mongoParser) name() string {
	p.match(mongoSpace)
	if m := p.match(mongoName); m != nil {
		return m[0]
	}
	return ""
}

func (p *mongoParser) statement() ([]mongoCall, error) {
	if p.name() != "db" {
		p.at = 0
		p.match(mongoSpace)
		return nil, p.fail("db")
	}
	var calls []mongoCall
	for {
		switch {
		case p.take("."):
			name := p.name()
			if name == "" {
				return nil, p.fail("a name")
			}
			calls = append(calls, mongoCall{name: name})
		case p.take("["):
			name, err := p.value(0)
			if err != nil {
				return nil, err
			}
			text, ok := name.(string)
			if !ok || !p.take("]") {
				return nil, p.fail("a name in quotes and ]")
			}
			calls = append(calls, mongoCall{name: text})
		case len(calls) > 0 && !calls[len(calls)-1].called && p.take("("):
			args, err := p.list(")", 0)
			if err != nil {
				return nil, err
			}
			calls[len(calls)-1].called, calls[len(calls)-1].args = true, args
		default:
			for p.take(";") {
			}
			if p.at < len(p.text) {
				return nil, p.fail("the end of the statement")
			}
			return calls, nil
		}
	}
}

// list reads values up to the closing bracket.
func (p *mongoParser) list(end string, depth int) (bson.A, error) {
	out := bson.A{}
	for !p.take(end) {
		if len(out) > 0 && !p.take(",") {
			return nil, p.fail("a comma or " + end)
		}
		if len(out) > 0 && p.take(end) { // after a trailing comma
			break
		}
		v, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (p *mongoParser) value(depth int) (any, error) {
	if depth > 100 { // as many levels as the server takes
		return nil, errors.New("This is nested too deeply.")
	}
	p.match(mongoSpace)
	if m := p.match(mongoString); m != nil {
		return mongoUnescape(m[1] + m[2]), nil
	}
	if m := p.match(mongoNumber); m != nil {
		return mongoLiteral(m[0])
	}
	if m := p.match(mongoRegex); m != nil {
		return mongoPattern(m[1], m[2])
	}
	switch {
	case p.take("["):
		return p.list("]", depth+1)
	case p.take("{"):
		return p.object(depth + 1)
	case p.take("-"):
		if p.name() == "Infinity" {
			return math.Inf(-1), nil
		}
		return nil, p.fail("a number")
	}
	start := p.at
	name := p.name()
	if name == "new" {
		name = p.name()
	}
	switch name {
	case "true", "false":
		return name == "true", nil
	case "null":
		return nil, nil
	case "Infinity":
		return math.Inf(1), nil
	case "NaN":
		return math.NaN(), nil
	case "MinKey", "MaxKey":
		if p.take("(") && !p.take(")") {
			return nil, p.fail(")")
		}
		if name == "MinKey" {
			return bson.MinKey{}, nil
		}
		return bson.MaxKey{}, nil
	}
	if name == "" || !p.take("(") {
		p.at = start
		return nil, p.fail("a value")
	}
	args, err := p.list(")", depth+1)
	if err != nil {
		return nil, err
	}
	v, err := mongoConstruct(name, args)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.text[start:p.at], err)
	}
	return v, nil
}

func (p *mongoParser) object(depth int) (bson.D, error) {
	out := bson.D{}
	for !p.take("}") {
		if len(out) > 0 && !p.take(",") {
			return nil, p.fail("a comma or }")
		}
		if len(out) > 0 && p.take("}") {
			break
		}
		p.match(mongoSpace)
		var key string
		if m := p.match(mongoString); m != nil {
			key = mongoUnescape(m[1] + m[2])
		} else if m := p.match(mongoName); m != nil {
			key = m[0]
		} else if m := p.match(mongoNumber); m != nil {
			key = m[0]
		} else {
			return nil, p.fail("the name of a field")
		}
		if hasKey(out, key) { // JavaScript would keep only the last one
			return nil, fmt.Errorf("The field %s is there twice in one document.", key)
		}
		if !p.take(":") {
			return nil, p.fail("a colon")
		}
		v, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		out = append(out, bson.E{Key: key, Value: v})
	}
	return out, nil
}

func mongoUnescape(s string) string {
	return mongoEscape.ReplaceAllStringFunc(s, func(e string) string {
		code := func(digits string) rune {
			n, _ := strconv.ParseUint(digits, 16, 32) // the pattern only lets digits through
			return rune(min(n, utf8.MaxRune+1))
		}
		switch {
		case e[1] == 'x' && len(e) > 2:
			return string(code(e[2:]))
		case e[1] == 'u' && len(e) == 12 && e[2] != '{':
			return string(utf16.DecodeRune(code(e[2:6]), code(e[8:])))
		case e[1] == 'u' && len(e) > 2:
			return string(code(strings.Trim(e[2:], "{}")))
		case e[1] == '\n' || e[1] == '\r': // the string goes on after the line break
			return ""
		}
		if at := strings.IndexByte("nrtbfv0", e[1]); at >= 0 {
			return "\n\r\t\b\f\v\x00"[at : at+1]
		}
		return e[1:]
	})
}

// mongoLiteral keeps whole numbers exact, where JavaScript would round large ones.
func mongoLiteral(s string) (any, error) {
	base := 10
	digits := strings.TrimPrefix(s, "+")
	if strings.Contains(strings.ToLower(s), "0x") {
		base, digits = 0, strings.ToLower(digits)
	}
	if n, err := strconv.ParseInt(digits, base, 64); err == nil {
		if int64(int32(n)) == n {
			return int32(n), nil
		}
		return n, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || base == 0 {
		return nil, fmt.Errorf("%s is not a number that fits. NumberDecimal(\"%s\") keeps more digits.", s, s)
	}
	return f, nil
}

func mongoPattern(pattern, options string) (any, error) {
	letters := strings.Split(options, "")
	slices.Sort(letters)
	if strings.Trim(options, "imsxu") != "" {
		return nil, fmt.Errorf("/%s/%s: only the options i, m, s, u and x can follow a pattern.", pattern, options)
	}
	return bson.Regex{Pattern: pattern, Options: strings.Join(letters, "")}, nil
}

func mongoConstruct(name string, args bson.A) (any, error) {
	text := ""
	if len(args) > 0 {
		switch v := args[0].(type) {
		case string:
			text = v
		case int32, int64, float64:
			text = fmt.Sprint(v)
		default:
			return nil, errors.New("This needs text or a number.")
		}
	}
	switch len(args) {
	case 0:
		switch name {
		case "ObjectId":
			return bson.NewObjectID(), nil
		case "Date", "ISODate":
			return bson.NewDateTimeFromTime(time.Now()), nil
		}
	case 1:
		switch name {
		case "ObjectId", "UUID", "NumberInt", "Int32", "NumberLong", "Long", "NumberDecimal", "Decimal128", "Double":
			kind := map[string]string{"ObjectId": "objectId", "UUID": "uuid", "NumberInt": "int", "Int32": "int", "NumberLong": "long", "Long": "long", "Double": "double"}[name]
			if kind == "" {
				kind = "decimal"
			}
			return mongoTyped(kind, text)
		case "Date", "ISODate":
			if _, isText := args[0].(string); !isText {
				ms, err := strconv.ParseInt(text, 10, 64)
				if err != nil {
					return nil, errors.New("This needs whole milliseconds.")
				}
				return bson.DateTime(ms), nil
			}
			return mongoTyped("date", text)
		case "RegExp":
			return mongoPattern(text, "")
		}
	case 2:
		second, isText := args[1].(string)
		if !isText && (name == "RegExp" || name == "BinData") {
			return nil, errors.New("The second value has to be text.")
		}
		switch name {
		case "RegExp":
			return mongoPattern(text, second)
		case "BinData":
			kind, err := strconv.ParseUint(text, 10, 8)
			if err != nil {
				return nil, errors.New("The first value has to be a number below 256.")
			}
			data, err := base64.StdEncoding.DecodeString(second)
			return bson.Binary{Subtype: byte(kind), Data: data}, err
		case "Timestamp":
			seconds, err := strconv.ParseUint(text, 10, 32)
			if err != nil {
				return nil, errors.New("This needs two whole numbers.")
			}
			counter, err := strconv.ParseUint(fmt.Sprint(args[1]), 10, 32)
			if err != nil {
				return nil, errors.New("This needs two whole numbers.")
			}
			return bson.Timestamp{T: uint32(seconds), I: uint32(counter)}, nil
		}
	}
	return nil, errors.New("This is not a value that can be used here.")
}

var mongoDates = []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05.999999999", "2006-01-02T15:04", "2006-01-02 15:04:05.999999999", "2006-01-02"}

// mongoTyped turns text into a value of a type, named as $type names it.
func mongoTyped(kind, text string) (any, error) {
	switch kind {
	case "string":
		return text, nil
	case "int", "long":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, errors.New("This must be a whole number.")
		}
		if kind == "int" && int64(int32(n)) == n {
			return int32(n), nil
		}
		return n, nil
	case "double":
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, errors.New("This must be a number.")
		}
		return f, nil
	case "decimal":
		d, err := bson.ParseDecimal128(text)
		if err != nil {
			return nil, errors.New("This must be a number.")
		}
		return d, nil
	case "bool":
		if text != "true" && text != "false" {
			return nil, errors.New("This must be true or false.")
		}
		return text == "true", nil
	case "date":
		for _, layout := range mongoDates {
			if t, err := time.Parse(layout, text); err == nil {
				return bson.NewDateTimeFromTime(t), nil
			}
		}
		return nil, errors.New("This must be a date such as 2024-02-29T23:59:59Z.")
	case "objectId":
		id, err := bson.ObjectIDFromHex(text)
		if err != nil {
			return nil, errors.New("This must be 24 hexadecimal digits.")
		}
		return id, nil
	case "uuid":
		data, err := hex.DecodeString(strings.ReplaceAll(text, "-", ""))
		if err != nil || len(data) != 16 {
			return nil, errors.New("This must be a UUID.")
		}
		return bson.Binary{Subtype: bson.TypeBinaryUUID, Data: data}, nil
	case "binData":
		data, err := parseHex(text)
		return bson.Binary{Data: data}, err
	}
	return nil, errors.New("Values of this type can only be changed with a query.")
}
