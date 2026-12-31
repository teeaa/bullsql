package db

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func texts(stmts []Statement) []string {
	out := []string{}
	for _, s := range stmts {
		out = append(out, s.Text)
	}
	return out
}

func TestSplit(t *testing.T) {
	for _, tc := range []struct {
		name, engine, in string
		want             []string
	}{
		{"plain", Postgres, "select 1; select 2", []string{"select 1", "select 2"}},
		{"empty and comment only", Postgres, ";;\n-- nothing\n;", []string{}},
		{"strings", Postgres, `select 'a;''b;', "x;y"; select 2;`, []string{`select 'a;''b;', "x;y"`, "select 2"}},
		{"comments", Postgres, "select 1 -- a;b\n, 2 /* ; /* ; */ ; */; select 3", []string{"select 1 -- a;b\n, 2 /* ; /* ; */ ; */", "select 3"}},
		{"backslash is literal", Postgres, `select 'a\'; select 2`, []string{`select 'a\'`, "select 2"}},
		{"escape string", Postgres, `select E'a\';b'; select 2`, []string{`select E'a\';b'`, "select 2"}},
		{"doubled quote in an escape string", Postgres, `select E'a''b\'; drop table t; --'; select '''', '', 'a''\'; select 2`, []string{`select E'a''b\'; drop table t; --'`, `select '''', '', 'a''\'`, "select 2"}},
		{"identifier ending in e", Postgres, `select type'a\'; select 2`, []string{`select type'a\'`, "select 2"}},
		{"dollar quotes", Postgres, "do $x$ begin; $$ ; end $x$; select $1; select 2", []string{"do $x$ begin; $$ ; end $x$", "select $1", "select 2"}},
		{"atomic body", Postgres, "create or replace function f() returns int begin atomic select case when true then 1 end; select 2; end; select 3", []string{"create or replace function f() returns int begin atomic select case when true then 1 end; select 2; end", "select 3"}},
		{"transaction", Postgres, "begin; select 1; end;", []string{"begin", "select 1", "end"}},
		{"psql restrict", Postgres, "\\restrict abc\nselect 1;\n\\unrestrict abc\n", []string{"select 1"}},
		{"mysql escapes", MySQL, `select 'a\';b', "c\";d"; select 2`, []string{`select 'a\';b', "c\";d"`, "select 2"}},
		{"mysql comments", MySQL, "# x;\nselect 5--3; select 2 -- ;\n", []string{"# x;\nselect 5--3", "select 2 -- ;"}},
		{"mysql conditional", MySQL, "/*!40101 SET NAMES utf8 */; /* no */;", []string{"/*!40101 SET NAMES utf8 */"}},
		{"dollar delimiter", MySQL, "delimiter $$\ncreate procedure p() begin a; end$$\ncreate function f() returns int return 2$$\ndelimiter ;\nselect a$b;", []string{"create procedure p() begin a; end", "create function f() returns int return 2", "select a$b"}},
		{"delimiter", MySQL, "select 1;\nDELIMITER ;;\ncreate trigger t begin a; b; end;;\ndelimiter ;\nselect 2;", []string{"select 1", "create trigger t begin a; b; end", "select 2"}},
		{"sqlite trigger", SQLite, "create temp trigger t after insert on a begin select case when 1 then 2 end; delete from b; end; select 1", []string{"create temp trigger t after insert on a begin select case when 1 then 2 end; delete from b; end", "select 1"}},
		{"sqlite identifiers", SQLite, "select [a;b], `c;d`; select 2", []string{"select [a;b], `c;d`", "select 2"}},
		{"invalid utf8 is kept", SQLite, "select '\xff;'; select 2", []string{"select '\xff;'", "select 2"}},
		{"duckdb", DuckDB, `select {'a;': [1]}, $$;$$, e'\';'; from t; select '\';`, []string{`select {'a;': [1]}, $$;$$, e'\';'`, "from t", `select '\'`}},
		{"go", SQLServer, "select 1\nGO\n\n go -- done\r\nselect 2 -- x\ngo\r\nselect 'a\ngo\n', 1 as going\nGo", []string{"select 1", "-- done\r\nselect 2 -- x", "select 'a\ngo\n', 1 as going"}},
		{"go with a count is not skipped", SQLServer, "select 1;\nGO 5", []string{"select 1", "GO 5"}},
		{"go with a count far away", SQLServer, "select 1;\nGO" + strings.Repeat(" ", 600) + "5", []string{"select 1", "GO" + strings.Repeat(" ", 600) + "5"}},
		{"go with a long comment", SQLServer, "select 1\nGO --" + strings.Repeat("-", 600) + "\nselect 2", []string{"select 1", "--" + strings.Repeat("-", 600) + "\nselect 2"}},
		{"go elsewhere", Postgres, "select 1\ngo\n", []string{"select 1\ngo"}},
		{"doubled bracket", SQLServer, "select [a]];b], [c]; select 2", []string{"select [a]];b], [c]", "select 2"}},
		{"backslash is literal in T-SQL", SQLServer, `select N'a\'; select 2`, []string{`select N'a\'`, "select 2"}},
		{"variables last until go", SQLServer, "select 0; set nocount on declare @x int = 1; select @x;\ngo\nselect 2", []string{"select 0", "set nocount on declare @x int = 1; select @x;", "select 2"}},
		{"module", SQLServer, "create or alter proc p as select 1; select 2;\ngo\nalter table t add x int; select 3", []string{"create or alter proc p as select 1; select 2;", "alter table t add x int", "select 3"}},
		{"blocks and transactions", SQLServer, "begin tran; select 1; commit; begin transaction; if 1 = 1 begin select 1; end; select 2", []string{"begin tran", "select 1", "commit", "begin transaction", "if 1 = 1 begin select 1; end; select 2"}},
		{"begin alone", SQLServer, "print 1 begin; select 1; end", []string{"print 1 begin; select 1; end"}},
		{"drop if exists", SQLServer, "drop table if exists t; select 1", []string{"drop table if exists t", "select 1"}},
		{"mongodb", MongoDB, "db.a.find({x: /[/;']\\/;/i, y: 'a\\';'}); // it's; \n/* ; */ db.b.find()\n.limit(1) ;", []string{"db.a.find({x: /[/;']\\/;/i, y: 'a\\';'})", "// it's; \n/* ; */ db.b.find()\n.limit(1)"}},
		{"slashes that divide", MongoDB, "db.a.find({x: 1 / 2, y: '/'}); db.b.drop()", []string{"db.a.find({x: 1 / 2, y: '/'})", "db.b.drop()"}},
		{"redis lines", Redis, "\n  SET a 'x;y'\r\n-- note\n\nMATCH /* it's\nGET a", []string{"  SET a 'x;y'", "-- note\n\nMATCH /* it's", "GET a"}},
		{"redis comments only", Redis, "-- nothing\n\n", []string{}},
		{"unterminated", Postgres, "select 'abc; select 2", []string{"select 'abc; select 2"}},
	} {
		if got := texts(Split(tc.engine, tc.in)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestReadsOnly(t *testing.T) {
	for _, tc := range []struct {
		engine, sql string
		want        bool
	}{
		{Postgres, "select 'delete', \"update\" from t -- insert", true},
		{Postgres, "(select 1) union (select 2)", true},
		{Postgres, "with a as (delete from t returning *) select * from a", false},
		{Postgres, "with a as (select $$'$$ as x), b as (delete from t where name = 'foo' returning *) select * from b", false},
		{Postgres, `with a as (select E'\'' as x), b as (delete from t where name = 'foo' returning *) select * from b`, false},
		{Postgres, "/* a /* b */ select */ drop table t", false},
		{SQLServer, "select * from t /* a /* b */ ' */ delete from u where name = 'x'", false},
		{SQLServer, "select [delete] from t", true},
		{Postgres, "", false},
	} {
		if got := readsOnly(tc.engine, tc.sql); got != tc.want {
			t.Errorf("%s: %v", tc.sql, got)
		}
	}
}

func TestPick(t *testing.T) {
	// "|" marks the cursor.
	for _, tc := range []struct{ in, want string }{
		{"selec|t 1; select 2", "select 1"},
		{"select 1;| select 2", "select 1"},
		{"select 1; |select 2", "select 2"},
		{"select 1; -- note|\ndelete from t;", "select 1"},
		{"select 1;\n-- about| two\nselect 2;", "-- about two\nselect 2"},
		{"select 1;\n\n|\n\nselect 2;", "select 1"},
		{"|\n\nselect 1;", "select 1"},
		{"select '😀'; selec|t 2", "select 2"},
		{"select 1;\n\n|", "select 1"},
		{"|", ""},
	} {
		before, after, _ := strings.Cut(tc.in, "|")
		at := utf8.RuneCountInString(before)
		if got := strings.Join(texts(Pick(Postgres, before+after, at, at, false)), " + "); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := texts(Pick(Postgres, "😀; select 1; select 2; select 3", 3, 21, false)); !reflect.DeepEqual(got, []string{"select 1", "select 2"}) {
		t.Errorf("selection: %q", got)
	}
}

func TestPickLine(t *testing.T) {
	const text = "SET a 😀\n-- note\nGET a\n\nGET b"
	for at, want := range map[int]string{0: "SET a 😀", 7: "SET a 😀", 8: "-- note\nGET a", 16: "-- note\nGET a", 21: "-- note\nGET a", 23: "GET b"} {
		if got := strings.Join(texts(Pick(Redis, text, at, at, false)), " + "); got != want {
			t.Errorf("%d: got %q, want %q", at, got, want)
		}
	}
}

func TestBody(t *testing.T) {
	if got := Split(Dynamo, "-- 😀\n/* x */ select 1;")[0].body(); got != "select 1" {
		t.Errorf("got %q", got)
	}
}

func TestReadsStdin(t *testing.T) {
	for stmt, want := range map[string]bool{
		"COPY users FROM stdin": true,
		"-- note\ncopy public.users (id, name)\nfrom STDIN (FORMAT csv)": true,
		"COPY users FROM '/tmp/stdin'":                                   false,
		"COPY users TO stdout":                                           false,
		"COPY (SELECT 'from stdin') TO stdout":                           false,
		"SELECT 1 AS copy FROM stdin":                                    false,
	} {
		if got := readsStdin(stmt); got != want {
			t.Errorf("%s: got %v", stmt, got)
		}
	}
}
