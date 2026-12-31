package main

import (
	"slices"
	"strings"
	"testing"

	"bullsql/internal/db"
)

func testTable(name string, columns ...string) db.Table {
	t := db.Table{Name: name}
	for _, c := range columns {
		t.Columns = append(t.Columns, db.ColumnInfo{Name: c, Type: "text"})
	}
	return t
}

var testNames = names{
	schemas: []db.Schema{
		{Name: "audit", Tables: []db.Table{testTable("user_log", "at", "user_id")}},
		{Name: "public", Tables: []db.Table{testTable("menus", "title"), testTable("orders", "id", "user_id", "from_date"), testTable("Users", "id", "email"), testTable("tags", "label")}},
	},
	home:     "public",
	keywords: strings.Fields("SELF SELECT SET UNION UPDATE USING WHERE FROM ORDER ON OFFSET"),
	quote:    func(name string) string { return quoteIfNeeded(db.Postgres, name) },
}

func labels(options []suggestion) string {
	var out []string
	for _, o := range options {
		out = append(out, o.label)
	}
	return strings.Join(out, " ")
}

func TestSuggestCalls(t *testing.T) {
	n := names{home: "shop", keywords: strings.Fields("find findOne drop $match"), schemas: []db.Schema{
		{Name: "bookclub", Tables: []db.Table{testTable("books", "_id", "title")}},
		{Name: "shop", Tables: []db.Table{testTable("users", "_id", "name", "first-name"), testTable("user-log"), testTable("[raw]", "size")}},
	}}
	for _, tc := range []struct{ text, want string }{ // "|" marks the cursor
		{"db.|", "users user-log [raw] find findOne drop $match"},
		{"db.us|", "users user-log"},
		{`db.getSiblingDB("bookclub").b|`, "books"},
		{"db.users.f|", "find findOne"},
		{"db.users.find({n|", "name"},
		{`db.getSiblingDB("bookclub").getCollection("books").find({t|`, "title"},
		{`db.getCollection("[").find({s|`, ""}, // brackets are part of the name here
		{`db.getCollection("[raw]").find({s|`, "size"},
		{"db.users.drop(); db.nothing.find({n|", ""},
		{"db.users.aggregate([{$m|", "$match"},
		{"db.users.find({ |", ""},
	} {
		before, after, _ := strings.Cut(tc.text, "|")
		if _, got := suggestCalls(before, after, n, false); labels(got) != tc.want {
			t.Errorf("%s: got %q, want %q", tc.text, labels(got), tc.want)
		}
	}
	if _, got := suggestCalls("db.user-", "", n, true); len(got) == 0 {
		t.Error("asking for suggestions must give some")
	}
	if _, got := suggestCalls("db.users.find({f", "", n, false); got[0].apply != `"first-name"` {
		t.Errorf("got %+v", got)
	}
}

func TestSuggest(t *testing.T) {
	for _, tc := range []struct{ sql, want string }{ // "|" marks the cursor
		{"select * from u|", "Users user_log menus public audit"},
		{"sel|", "SELECT SELF"},
		{"select 1; u|", "UPDATE UNION USING"},
		{"select * from orders, ta|", "tags"},
		{"select * from orders wh|", "WHERE"},
		{"select * fr|", "FROM from_date"},
		{"select e| from users", "email"},
		{"select * from orders where us|", "user_id USING"},
		{"select * from orders where id = 'a from' or|", "ORDER"},
		{"select o.| from orders o join users on true", "id user_id from_date"},
		{"select * from audit.|", "user_log"},
		{"select * from [audit].|", "user_log"},
		{"select [m n].| from [public].[menus] [m n]", "title"},
		{"insert into users (e|", "email"},
		{"update users s|", "SELECT SET SELF"},
		{"select * from orders order by |", ""},
		{"select ä; -- ö;|", ""},
	} {
		before, after, _ := strings.Cut(tc.sql, "|")
		if _, got := suggest(before, after, testNames, false); labels(got) != tc.want {
			t.Errorf("%s: got %q, want %q", tc.sql, labels(got), tc.want)
		}
	}
	if _, got := suggest("select * from orders order by ", "", testNames, true); labels(got[:3]) != "id user_id from_date" {
		t.Errorf("explicit: got %q", labels(got))
	}
	if _, got := suggest("select * from ", "", testNames, false); len(got) != 7 {
		t.Errorf("every table and schema: got %q", labels(got))
	}
}

func TestSuggestInsertsNamesThatWork(t *testing.T) {
	n, got := suggest("select * from user", "", testNames, false)
	applied := []string{got[0].apply, got[1].apply}
	if n != 4 || !slices.Equal(applied, []string{`"Users"`, "audit.user_log"}) {
		t.Errorf("got %d %q", n, applied)
	}
}

func TestSuggestFunctions(t *testing.T) {
	n := testNames
	n.schemas = []db.Schema{
		{Name: "public", Tables: []db.Table{testTable("orders", "id")}, Functions: []db.Function{
			{Name: "order_total", Kind: db.ScalarFunction}, {Name: "ordered_by", Kind: db.TableFunction}, {Name: "order_all", Kind: db.Procedure}}},
		{Name: "audit", Functions: []db.Function{{Name: "order_log", Kind: db.ScalarFunction}}},
	}
	for text, want := range map[string]string{
		"select id, ord":   "order_total( audit.order_log( ORDER",
		"select * from or": "orders ordered_by(",
		"call public.ord":  "orders order_total( ordered_by( order_all(",
	} {
		var applied []string
		_, got := suggest(text, "", n, false)
		for _, o := range got {
			applied = append(applied, o.apply)
		}
		if strings.Join(applied, " ") != want {
			t.Errorf("%s: got %q, want %q", text, applied, want)
		}
	}
	n.qualify = true
	if _, got := suggest("select order_t", "", n, false); len(got) != 1 || got[0].apply != "public.order_total(" {
		t.Errorf("got %+v", got)
	}
}

func TestInsideText(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT ": false, "SELECT 'a": true, "SELECT 'it''s' ": false, "SELECT \"a": true, "-- it's\nSELECT ": false, "SELECT 1 -- no": true, "/* a */ x": false, "/* a": true,
	} {
		if got := insideText(sql); got != want {
			t.Errorf("%q: got %v", sql, got)
		}
	}
}
