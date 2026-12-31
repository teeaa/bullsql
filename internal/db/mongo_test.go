package db

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

var mongoServer = Connection{Engine: MongoDB, Host: "127.0.0.1", Port: 27019, User: "root", TLS: "prefer"}

// freshMongo returns a session on a database of its own.
func freshMongo(t *testing.T) *mongoConn {
	t.Helper()
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	c := mongoServer
	c.Database = fmt.Sprintf("t%d", time.Now().UnixNano())
	m, err := openMongo(t.Context(), c, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.client.Database(m.database).Drop(context.Background()); err != nil { // t.Context() has ended
			t.Error(err)
		}
		m.Close()
	})
	return m
}

func TestMongoParse(t *testing.T) {
	d := func(pairs ...any) bson.D {
		out := bson.D{}
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, bson.E{Key: pairs[i].(string), Value: pairs[i+1]})
		}
		return out
	}
	oid, _ := bson.ObjectIDFromHex("65a000000000000000000001")
	for in, want := range map[string]any{
		`1`: int32(1), `-2147483649`: int64(-2147483649), `9223372036854775807`: int64(9223372036854775807), `1.0`: 1.0, `0x1F`: int32(31), `-.5e1`: -5.0,
		`'it\'s "\n\u00e9\x41\ud83d\ude00\u{1F600}\u{0001F600}'`: "it's \"\néA😀😀😀", `"a\
b"`: "ab",
		`{a: 1, 'b.c': [true, null, ], "$gt": {}, 5: 'x',}`: d("a", int32(1), "b.c", bson.A{true, nil}, "$gt", bson.D{}, "5", "x"),
		`[ /* ] */ 1, // ]
		2]`: bson.A{int32(1), int32(2)},
		`/a[/;'"]\/b/mi`:                               bson.Regex{Pattern: `a[/;'"]\/b`, Options: "im"},
		`ObjectId("65a000000000000000000001")`:         oid,
		`ISODate("2024-02-29T23:59:59.5Z")`:            bson.DateTime(1709251199500),
		`new Date('2024-02-29')`:                       bson.DateTime(1709164800000),
		`new Date(5)`:                                  bson.DateTime(5),
		`NumberLong("5")`:                              int64(5),
		`Double(5)`:                                    5.0,
		`BinData(0, "AP8=")`:                           bson.Binary{Data: []byte{0, 255}},
		`UUID("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")`: bson.Binary{Subtype: 4, Data: []byte{0xa0, 0xee, 0xbc, 0x99, 0x9c, 0x0b, 0x4e, 0xf8, 0xbb, 0x6d, 0x6b, 0xb9, 0xbd, 0x38, 0x0a, 0x11}},
		`Timestamp(1, 2)`:                              bson.Timestamp{T: 1, I: 2},
	} {
		p := &mongoParser{text: in}
		if got, err := p.value(0); err != nil || !reflect.DeepEqual(got, want) || p.at != len(in) {
			t.Errorf("%s: %#v %v", in, got, err)
		}
	}
	for in, want := range map[string]struct {
		database string
		first    bson.E
	}{
		`db.users.find()`:                   {"home", bson.E{Key: "find", Value: "users"}},
		`db.a.b.find()`:                     {"home", bson.E{Key: "find", Value: "a.b"}},
		`db["my-users"].countDocuments({})`: {"home", bson.E{Key: "aggregate", Value: "my-users"}},
		"-- note\ndb\n  .getSiblingDB('x') // y\n  .getCollection('b').drop() ;": {"x", bson.E{Key: "drop", Value: "b"}},
		`db.adminCommand({ping: 1})`: {"admin", bson.E{Key: "ping", Value: int32(1)}},
		`db.runCommand("ping")`:      {"home", bson.E{Key: "ping", Value: 1}},
	} {
		if plan, err := mongoParse(in, "home"); err != nil || plan.database != want.database || !reflect.DeepEqual(plan.command[0], want.first) {
			t.Errorf("%s: %+v %v", in, plan, err)
		}
	}
	for in, want := range map[string]string{
		`show dbs`:                                           "Expected db",
		`db.users`:                                           "does nothing",
		`db.users.find({a: 1)`:                               "a comma or }",
		`db.users.find({a: b})`:                              "a value",
		`db.users.find({a: 1}) db.b.find()`:                  "the end of the statement",
		`db.users.find({a: 1, a: 2})`:                        "twice",
		`db.users.find({}, {}, {})`:                          "no more than 2",
		`db.users.find({}).limit(5).limit(6)`:                "twice",
		`db.users.find({}).forEach(1)`:                       "cannot be used",
		`db.users.aggregate([]).limit(5)`:                    "cannot be used",
		`db.users.frobnicate()`:                              "not supported",
		`db.users.deleteMany()`:                              "needs a filter",
		`db.users.updateOne({})`:                             "needs operators",
		`db.users.updateOne({a: 1}, {b: 2})`:                 "needs operators",
		`db.users.updateOne({a: 1}, {$set: {a: 1}, b: 2})`:   "needs operators",
		`db.users.replaceOne({a: 1}, {$set: {b: 2}})`:        "whole document",
		`db.users.find({_id: ObjectId("x")})`:                "24 hexadecimal",
		`db.users.find({a: 123456789012345678901234567890})`: "",
		`db.runCommand({})`:                                  "empty",
		`db.users.find({a: "x)`:                              "a value",
		`db.users.find({a: RegExp("x", 1)})`:                 "second value",
		`db.users.find({a: BinData(0, 1)})`:                  "second value",
		`db.x.find(` + strings.Repeat("[", 200):              "too deeply",
		``:                                                   "Expected db",
	} {
		if _, err := mongoParse(in, "home"); want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestMongoRun(t *testing.T) {
	m := freshMongo(t)
	s := m.Session()
	if r := run(t, s, `db.t.insertMany([
		{_id: 1, name: "é", n: 9007199254740993, dec: NumberDecimal("1.50"), at: ISODate("2024-02-29T23:59:59.120Z"), bin: BinData(0, "AP8="), ok: true, tags: ["a", {b: 1}], f: 0.1},
		{_id: 2, name: null, n: 5, extra: UUID("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"), f: NaN},
		{_id: 3, name: 7}])`); r.Affected != 3 || len(r.Columns) != 0 {
		t.Errorf("%+v", r)
	}
	r := run(t, s, "db.t.find().sort({_id: 1})")
	if got, want := rowsJSON(t, r), `{ "_id": 1, "name": "é", "n": 9007199254740993, "dec": 1.50, "at": "2024-02-29T23:59:59.12Z", "bin": "0x00ff", "ok": true, "tags": [ "a", { "b": 1 } ], "f": 0.1, "extra": null }
{ "_id": 2, "name": null, "n": 5, "dec": null, "at": null, "bin": null, "ok": null, "tags": null, "f": "NaN", "extra": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11" }
{ "_id": 3, "name": 7, "n": null, "dec": null, "at": null, "bin": null, "ok": null, "tags": null, "f": null, "extra": null }
`; got != want {
		t.Errorf("got %s", got)
	}
	if r.Columns[1].Type != "mixed" || r.Columns[3].Type != "decimal" {
		t.Errorf("%+v", r.Columns)
	}
	for stmt, want := range map[string]string{
		`db.t.countDocuments({n: {$gt: 5}})`:                    `{ "count": 1 }`,
		`db.t.countDocuments({n: 77})`:                          `{ "count": 0 }`,
		`db.t.distinct("name", {_id: 1})`:                       `{ "name": "é" }`,
		`db.t.findOne({name: /^É/i}, {_id: 1})`:                 `{ "_id": 1 }`,
		`db.t.aggregate([{$group: {_id: null, n: {$sum: 1}}}])`: `{ "_id": null, "n": 3 }`,
		`db.runCommand({find: "t", filter: {_id: 3}})`:          `{ "_id": 3, "name": 7 }`,
		`db.runCommand("ping")`:                                 `{ "ok": 1 }`,
		`db.getCollectionNames()`:                               `{ "name": "t", "type": "collection" }`,
	} {
		if got := rowsJSON(t, run(t, s, stmt)); got != want+"\n" {
			t.Errorf("%s: %s", stmt, got)
		}
	}
	for stmt, want := range map[string]int64{
		`db.t.updateMany({_id: {$lt: 3}}, {$set: {n: 5}})`:                                                                 1, // the other has it already
		`db.t.updateOne({_id: 9}, {$set: {n: 1}}, {upsert: true})`:                                                         1,
		`db.t.updateOne({_id: 3}, [{$set: {name: {$add: ["$name", 1]}}}])`:                                                 1,
		`db.t.updateOne({_id: 3}, {$set: {ok: "$$x"}}, {let: {x: 1}, comment: "c", writeConcern: {w: 1}, hint: {_id: 1}})`: 1,
		`db.t.deleteOne({_id: 1000})`:                                                                                      0,
		`db.t.deleteMany({_id: 1000}, {comment: "c", writeConcern: {w: 1}, collation: {locale: "en"}})`:                    0,
		`db.t.createIndex({name: 1, n: -1}, {unique: true})`:                                                               -1,
		`db.createCollection("other")`:                                                                                     -1,
		`db.createView("v", "t", [{$match: {_id: 1}}])`:                                                                    -1,
	} {
		if r := run(t, s, stmt); r.Affected != want || len(r.Columns) != 0 {
			t.Errorf("%s: %+v", stmt, r)
		}
	}
	for stmt, want := range map[string]string{
		`db.t.insertOne({_id: 1})`:                                "duplicate key",
		`db.t.updateOne({_id: 1}, {$set: {n: 1}}, {multi: true})`: "multi",
		`db.t.updateOne({_id: 1}, {$set: {n: 1}}, {updates: []})`: "updates",
		`db.t.deleteOne({_id: 1}, {limit: 0})`:                    "limit",
		`db.t.find({$nope: 1})`:                                   "$nope",
		`db.runCommand({nope: 1})`:                                "nope",
		`db.t.updateOne({}, {$set: {_id: 5}})`:                    "_id",
	} {
		if _, err := s.Run(t.Context(), stmt, 5); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", stmt, err)
		}
	}
	if r, err := s.Run(t.Context(), "db.t.find()", 2); err != nil || len(r.Rows) != 2 || !r.Truncated {
		t.Errorf("limit: %v %+v", err, r)
	}
	if r, err := s.Run(t.Context(), "db.t.find().limit(2)", 2); err != nil || len(r.Rows) != 2 || r.Truncated {
		t.Errorf("exactly the limit: %v %+v", err, r)
	}

	if r := run(t, s, `db.t.find({name: "nobody"})`); r.Rows == nil || len(r.Rows) != 0 {
		t.Errorf("a search without matches: %+v", r)
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute) // the app sets a deadline, which changes what the driver sends
	defer cancel()
	schemas, err := m.Schema(ctx)
	if err != nil || len(schemas) != 1 || len(schemas[0].Tables) != 3 || schemas[0].Tables[1].Name != "t" || !schemas[0].Tables[2].View || len(schemas[0].Tables[1].Columns) == 0 || !schemas[0].Tables[1].Columns[0].PK {
		t.Fatalf("%v %+v", err, schemas)
	}
	view, err := m.Definition(t.Context(), View, m.database, "v", "")
	if err != nil {
		t.Fatal(err)
	}
	run(t, s, "db.v.drop()")
	if _, err := m.Definition(t.Context(), View, m.database, "v", ""); err == nil {
		t.Error("a view that is gone has no definition")
	}
	run(t, s, view)
	if got, err := m.Definition(t.Context(), View, m.database, "v", ""); err != nil || got != view || !strings.Contains(got, "$match") {
		t.Errorf("%v: got %s, want %s", err, got, view)
	}
	req := BrowseRequest{Schema: m.database, Table: "t", Limit: 1, Offset: 1}
	if r, err := s.Browse(t.Context(), req); err != nil || !r.Truncated || cellText(r.Rows[0][0]) != "2" {
		t.Errorf("%v %+v", err, r)
	}
	req.OrderBy, req.Desc, req.Offset = "_id", true, 0
	if r, err := s.Browse(t.Context(), req); err != nil || cellText(r.Rows[0][0]) != "9" {
		t.Errorf("%v %+v", err, r)
	}
}

func TestMongoSearchWithoutMatches(t *testing.T) {
	var r Result
	if err := r.documents(nil); err != nil || r.Rows == nil || len(r.Rows) != 0 {
		t.Errorf("%v %+v", err, r)
	}
}

func TestLargeFloatsInMongoDocumentsHaveNoExponent(t *testing.T) {
	dec, err := bson.ParseDecimal128("1E+30")
	if err != nil {
		t.Fatal(err)
	}
	got, err := mongoCell(bson.A{2500000.5, bson.D{{Key: "1E+08", Value: -100000000.5}}, 1e8, 1e300, 5.0, 1e-7, int64(100000000), `\" 1E+08`, dec, math.Inf(1)})
	if err != nil {
		t.Fatal(err)
	}
	want := `[2500000.5,{"1E+08":-100000000.5},100000000.0,1e+300,5.0,1E-07,100000000,"\\\" 1E+08",{"$numberDecimal":"1E+30"},{"$numberDouble":"Infinity"}]`
	if cellText(got) != want {
		t.Errorf("got %s, want %s", cellText(got), want)
	}
}

func TestMongoDefinitionsRunAgain(t *testing.T) {
	stage := `[{$match: {a: {$nin: [1, NumberLong(2), 5.0, 1e300, NaN, -Infinity, NumberDecimal("1.50"), ObjectId("65a000000000000000000001"), ISODate("2024-02-29T23:59:59.5Z"),
		/a\/"b/i, BinData(5, "AP8="), UUID("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"), Timestamp(1, 2), MinKey, MaxKey, "[é]\n", null, true, [], {}]}}}]`
	want, err := (&mongoParser{text: stage}).value(0)
	if err != nil {
		t.Fatal(err)
	}
	text, err := mongoText(want, "\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := (&mongoParser{text: text}).value(0); err != nil || fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", want) { // NaN does not equal itself
		t.Errorf("%v\n%#v\n%#v\n%s", err, got, want, text)
	}
	m := freshMongo(t)
	s := m.Session()
	run(t, s, `db.createView("v", "t", `+stage+`)`)
	view, err := m.Definition(t.Context(), View, m.database, "v", "")
	if err != nil {
		t.Fatal(err)
	}
	run(t, s, "db.v.drop()")
	run(t, s, view)
	if again, err := m.Definition(t.Context(), View, m.database, "v", ""); err != nil || again != view {
		t.Errorf("%v: got %s, want %s", err, again, view)
	}
}

func TestMongoPagesNeitherRepeatNorSkipDocuments(t *testing.T) {
	m := freshMongo(t)
	s := m.Session()
	run(t, s, `db.t.insertMany([{_id: 3, same: 7}, {_id: 1, same: 7}, {_id: 4, same: 7}, {_id: 2, same: 7}])`)
	for desc, want := range map[bool]string{false: "1234", true: "4321"} {
		got := ""
		for offset := range 4 {
			r, err := s.Browse(t.Context(), BrowseRequest{Schema: m.database, Table: "t", OrderBy: "same", Desc: desc, Limit: 1, Offset: offset})
			if err != nil {
				t.Fatal(err)
			}
			got += cellText(r.Rows[0][0])
		}
		if got != want {
			t.Errorf("descending %v: got %s, want %s", desc, got, want)
		}
	}
}

func TestUpdateMongoDocument(t *testing.T) {
	m := freshMongo(t)
	s := m.Session()
	run(t, s, `db.t.insertMany([
		{name: "x", n: 5, long: NumberLong(5), dec: NumberDecimal("1.5"), at: new Date(0), tags: ["a"], mixed: 1, hidden: "keep", f: 1.0},
		{name: "y", mixed: "b"}, {name: "z"}])`)
	column := map[string]int{}
	r := run(t, s, "db.t.find({}, {hidden: 0}).sort({name: 1})")
	for i, c := range r.Columns {
		column[c.Name] = i
	}
	change := func(name, value string) Change { return Change{column[name], &value} }
	fields, err := s.Fields(t.Context(), r, 0)
	if err != nil || !fields[column["_id"]].Key || fields[column["_id"]].Locked == "" || fields[column["tags"]].Locked == "" || fields[column["n"]].Locked != "" || fields[column["mixed"]].Locked != "" {
		t.Fatalf("%v %+v", err, fields)
	}
	if fields, err := s.Fields(t.Context(), r, 2); err != nil || fields[column["mixed"]].Locked == "" {
		t.Errorf("%v %+v", err, fields)
	}
	row, err := s.UpdateRow(t.Context(), r, 0, []Change{change("name", "it's"), change("n", "7"), change("long", "8"), change("dec", "2.50"), change("at", "2024-01-01T00:00:00Z"), change("f", "2")})
	if err != nil {
		t.Fatal(err)
	}
	if after := run(t, s, r.Statement); !reflect.DeepEqual(after.Rows[0], row) {
		t.Errorf("returned %v\nstored %v", row, after.Rows[0])
	}
	types := rowsJSON(t, run(t, s, `db.t.aggregate([{$match: {hidden: "keep"}}, {$project: {_id: 0, n: {$type: "$n"}, long: {$type: "$long"}, dec: {$type: "$dec"}, at: {$type: "$at"}, f: {$type: "$f"}}}])`))
	if types != `{ "n": "int", "long": "long", "dec": "decimal", "at": "date", "f": "double" }`+"\n" {
		t.Errorf("types changed: %s", types)
	}
	if row, err := s.UpdateRow(t.Context(), r, 1, []Change{change("n", "1"), {column["name"], nil}}); err != nil || cellText(row[column["n"]]) != "1" || row[column["name"]] != nil {
		t.Errorf("%v %v", err, row)
	}
	if _, err := s.UpdateRow(t.Context(), r, 0, []Change{change("n", "1")}); !errors.Is(err, errStale) {
		t.Errorf("an old document must not overwrite a newer one: %v", err)
	}
	for _, bad := range []Change{change("_id", "1"), change("tags", "[]"), change("mixed", "1"), change("n", "abc")} {
		if _, err := s.UpdateRow(t.Context(), r, 2, []Change{bad}); err == nil || errors.Is(err, errStale) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	all, err := s.Browse(t.Context(), BrowseRequest{Schema: m.database, Table: "t", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	name := slices.IndexFunc(all.Columns, func(c Column) bool { return c.Name == "name" })
	if row, err := s.UpdateRow(t.Context(), all, 2, []Change{{name, new("opened")}}); err != nil || row[name] != "opened" {
		t.Errorf("a document of an opened collection: %v %v", err, row)
	}
	for _, stmt := range []string{`db.t.find({}, {_id: 0})`, `db.t.find({}, {name: "$n"})`, `db.t.find({}, {name: {$toUpper: "$name"}})`, `db.t.aggregate([])`, `db.t.find({}, {name: 1}).projection({name: "$n"})`} {
		r, err := s.Run(t.Context(), stmt, 5)
		if err != nil {
			continue // the server may refuse it, too
		}
		if _, err := s.Fields(t.Context(), r, 0); err == nil {
			t.Errorf("%s can be edited", stmt)
		}
	}
}

func TestMongoTransfer(t *testing.T) {
	m := freshMongo(t)
	s := m.Session()
	run(t, s, `db.a.insertMany([{_id: 1, l: NumberLong(5), d: NumberDecimal("1.50"), i: 5, f: 5.0, nested: {at: new Date(0), r: /x/i}, "a.b": 1, n: null}, {_id: ObjectId("65a000000000000000000001")}, {_id: {x: 1}}])`)
	dir := t.TempDir()
	export := func(collection string) string {
		path := filepath.Join(dir, collection)
		if _, err := m.Export(t.Context(), path, TransferRequest{Schema: m.database, Tables: []string{collection}}, func(int64) {}); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		return string(data)
	}
	first := export("a")
	for range 2 { // the second time, it replaces them
		if err := m.Import(t.Context(), filepath.Join(dir, "a"), TransferRequest{Schema: m.database, Tables: []string{"b"}}, func(int64) {}); err != nil {
			t.Fatal(err)
		}
	}
	if second := export("b"); first != second || strings.Count(first, "\n") != 3 {
		t.Errorf("%s\n%s", first, second)
	}
	bad := filepath.Join(dir, "bad")
	os.WriteFile(bad, []byte("{\"x\": 1}\n[1]\n"), 0o600)
	if err := m.Import(t.Context(), bad, TransferRequest{Schema: m.database, Tables: []string{"b"}}, func(int64) {}); err == nil || !strings.Contains(err.Error(), "Document 2") || !strings.Contains(err.Error(), "first 0") {
		t.Errorf("got %v", err)
	}
}

func TestMongoConnect(t *testing.T) {
	if _, err := openMongo(t.Context(), Connection{Host: "mongodb://user:secret@example.com"}, ""); err == nil || !strings.Contains(err.Error(), "own fields") {
		t.Errorf("a password in the address: %v", err)
	}
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	for want, edit := range map[string]func(*Connection) string{
		"":                                  func(c *Connection) string { return "test" },
		"did not accept this login":         func(c *Connection) string { return "a:b@/%c" },
		"needs a user":                      func(c *Connection) string { c.User = ""; return "" },
		"did not accept this login. Check ": func(c *Connection) string { c.Host = "mongodb://127.0.0.1:27019/?authSource=shop"; return "test" },
	} {
		c := mongoServer
		password := edit(&c)
		m, err := openMongo(t.Context(), c, password)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", want, err)
		}
		if err == nil {
			m.Close()
		}
	}
	c := mongoServer
	c.Host = "mongodb://127.0.0.1:27019"
	m, err := openMongo(t.Context(), c, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	schemas, err := m.Schema(t.Context())
	if err != nil || len(schemas) < 2 || schemas[0].Name != "bookclub" {
		t.Errorf("%v %+v", err, schemas)
	}
}
