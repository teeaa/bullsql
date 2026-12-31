package db

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestRisk(t *testing.T) {
	for _, tc := range []struct {
		engine, sql string
		risky       bool
	}{
		{Postgres, "delete from t", true},
		{Postgres, "DELETE FROM t WHERE id = 1", false},
		{Postgres, "-- where\ndelete from t -- where", true},
		{MySQL, "delete from t # where", true},
		{MySQL, `delete from t where a = 'it\'s'`, false},
		{MySQL, `update t set a = 'x\' where '`, true},
		{Postgres, `update "where" set a = 'where'`, true},
		{Postgres, "update t set a = (select b from u where u.id = 1)", true},
		{Postgres, "update t set a = (select b from u) where id = 1", false},
		{Postgres, "with gone as (delete from t returning *) select * from gone where id = 1", true},
		{Postgres, "with x as (select 1) delete from t", true},
		{Postgres, "with x as (select 1) delete from t where id in (select * from x)", false},
		{Postgres, "explain analyze delete from t", true},
		{Postgres, "explain analyze verbose delete from t", true},
		{Postgres, "explain analyse update t set a = 1", true},
		{Postgres, "explain analyze verbose delete from t where id = 1", false},
		{Postgres, "explain verbose delete from t", false}, // does not run it
		{Postgres, "explain analyze verbose select * from t for update", false},
		{MySQL, "analyze format=json delete from t", true}, // MariaDB
		{Postgres, "select * from t for update", false},
		{Postgres, "insert into t values (1) on conflict (id) do update set a = 1", false},
		{MySQL, "insert into t values (1) on duplicate key update a = 1", false},
		{Postgres, "create table a (b int references c on delete cascade on update cascade)", false},
		{Postgres, "drop table t", true},
		{Postgres, "truncate t", true},
		{Postgres, "alter table t drop column a", true},
		{Postgres, "alter table t alter column a drop not null", false},
		{SQLite, "select [delete from] from t", false},
		{Dynamo, `UPDATE "t" SET a = 1 WHERE pk = 'x'`, false},
		{SQLServer, "delete from [a]] where]", true},
		{SQLServer, "select 1\ndelete from t", true},
		{SQLServer, "delete from t\nselect * from a where id = 1", true},
		{SQLServer, "delete from t where id = 1\nselect * from a", false},
		{SQLServer, "if exists (select 1 from a where b = 1) delete from t", true},
		{SQLServer, "declare @x int = 1; update t set a = @x; select 1 from b where c = 1", true},
		{SQLServer, "update t set a = case when b = 1 then 2 else 3 end where id = 1", false},
		{SQLServer, "delete t from t join (select id from a) x on x.id = t.id where t.b = 1", false},
		{SQLServer, "select 1 drop table t", true},
		{SQLServer, "begin tran truncate table t", true},
		{SQLServer, "alter table t alter column a int alter table t drop column b", true},
		{SQLServer, "alter table t drop constraint c", false},
		{SQLServer, "create table a (b int references c on delete cascade on update cascade)", false},
		{SQLServer, "merge t using s on t.id = s.id when matched then update set a = 1 when not matched by source then delete;", false},
		{SQLServer, "grant select, delete on t to u", false},
		{SQLServer, "declare @delete int; update statistics t", false},
		{SQLServer, "create or alter procedure p as delete from t", false},
		{SQLServer, "create view v as select 1 as a", false},
		{DuckDB, `update t set a = e'x\' where '`, true},
		{DuckDB, `delete from t where a like'\'`, false},
		{DuckDB, "create or replace table t (a int)", true},
		{DuckDB, "create or replace view v as select 1", false},
		{DuckDB, "from t select a", false},
		{MongoDB, "db.t.deleteMany({})", true},
		{MongoDB, "db.t.deleteMany({a: {$exists: true}})", false},
		{MongoDB, "db.t.deleteOne({})", false},
		{MongoDB, "db.t.updateMany({ /* a: 1 */ }, {$set: {b: 1}})", true},
		{MongoDB, "db.t.updateOne({}, {$set: {b: 1}})", false},
		{MongoDB, "db.t.drop()", true},
		{MongoDB, "db.getSiblingDB('x').dropDatabase()", true},
		{MongoDB, "db.t.aggregate([{$match: {}}, {$out: 'u'}])", true},
		{MongoDB, "db.t.aggregate([{$match: {a: '$out'}}])", false},
		{MongoDB, "db.runCommand({delete: 't', deletes: [{q: {a: 1}, limit: 1}, {q: {}, limit: 0}]})", true},
		{MongoDB, "db.runCommand({update: 't', updates: [{q: {}, u: {$set: {a: 1}}, multi: true}]})", true},
		{MongoDB, "db.adminCommand({renameCollection: 'a.b', to: 'a.c', dropTarget: true})", true},
		{MongoDB, "db.t.find({a: 'drop'})", false},
		{Redis, "-- all of it\n flushall ASYNC", true},
		{Redis, `"FLUSHDB"`, true},
		{Redis, "SET FLUSHDB 1", false},
		{Redis, "function flush async", true},
		{Redis, "FUNCTION LIST", false},
		{Redis, "GET a -- drop", false},
		{Redis, "REPLICAOF other 6379", true},
		{Redis, "REPLICAOF NO ONE", false},
		{Redis, "REPLICAOF NO 6379", true}, // a host called NO
		{Postgres, "/* a /* b */ c */ delete from t", true},
		{Postgres, "delete from t /* a /* b */ where */", true},
		{DuckDB, "/* a /* b */ c */ delete from t", true},
		{SQLServer, "/* a /* b */ c */ delete from t", true},
		{MySQL, "/* a /* b */ delete from t", true},
		{SQLite, "delete from t /* where", true},
		{Postgres, "delete from t returning $x$ where $x$", true},
		{DuckDB, "delete from t returning $x$ where $x$", true},
		{Postgres, "delete from t where a = $1 and b = $2", false},
		{Postgres, "select $x$ $$ $x$, a$$b from t", false},
		{MySQL, "/*! delete from t */", true},
		{MySQL, "/*!50000 drop table t */", true},
		{MySQL, "/*M!100100 truncate t */", true},
		{MySQL, "/*! delete from t where id = 1 */", false},
		{MySQL, "delete /*! quick */ from t where id = 1", false},
		{MySQL, "delete from t /*!99999 where id = 1 */", true}, // an older server skips this WHERE
		{MySQL, "/*!40101 set names utf8 */", false},
		{MySQL, "update t set a = 5--3 where id = 1", false},
		{Postgres, "/*! delete from t */ select 1", false},
		{Postgres, "do $$ begin delete from t; end $$", true},
		{Postgres, "do $$ begin delete from t where id = 1; end $$", false},
		{Postgres, "do $$ begin delete from t; delete from u where id = 1; end $$", true},
		{Postgres, "do language 'plpgsql' $x$ declare a int; begin if a = 1 then drop table t; end if; end $x$", true},
		{Postgres, "do 'begin loop update t set a = ''b''; end loop; end'", true},
		{Postgres, "do $$ begin for r in delete from t returning id loop update u set a = 1 where id = r.id; end loop; end $$", true},
		{Postgres, "do $$ begin update t set a = case when b then 1 else 2 end where id = 1; end $$", false},
		{Postgres, "do $$ begin insert into t values (1) on conflict (id) do update set a = 1; end $$", false},
		{Postgres, "do $$ begin raise notice 'delete from t'; end $$", false},
		{Postgres, "do 'begin raise notice ''drop table t''; end'", false},
		{Postgres, "do 'begin update t set a = ''x'' where id = 1; end'", false},
		{Postgres, "do 'begin update t set a = ''x where ''; end'", true},
		{Postgres, `do e'begin update t set a = ''\\x'' where id = 1; end'`, false},
		{Postgres, `do E'begin\ndelete from t; end'`, true},
		{Postgres, `do E'begin -- note\ndrop table t; end'`, true},
		{Postgres, `do E'begin -- note\rdrop table t; end'`, true},
		{Postgres, `do E'begin raise notice \'drop table t\'; end'`, false},
		{Postgres, `do E'begin raise notice ''a\\nb; drop table t''; end'`, false},
		{Postgres, "create function f() returns void language sql as $$ delete from t $$", false},
		{Postgres, "", false},
	} {
		if got := Risk(tc.engine, tc.sql); (got != "") != tc.risky {
			t.Errorf("%s: %q", tc.sql, got)
		}
	}
	for sql, want := range map[string]string{"drop index i": "an index", "drop table t": "a table", "drop user u": "a user"} {
		if got := Risk(Postgres, sql); got != "Permanently removes "+want+"." {
			t.Errorf("%s: %q", sql, got)
		}
	}
	if got := Pick(Postgres, "select 1; delete from t", 0, 0, true); got[0].Risk != "" || got[1].Risk == "" {
		t.Errorf("Pick: %+v", got)
	}
}

func TestChangesSchema(t *testing.T) {
	for _, tc := range []struct {
		engine, sql string
		changes     bool
	}{
		{Postgres, "create table t (a int)", true},
		{Postgres, "-- note\ncreate table t (a int)", true},
		{Postgres, "/* a /* b */ c */ ALTER TABLE t ADD b int", true},
		{SQLite, "/* note */ drop view v", true},
		{MySQL, "# note\nrename table a to b", true},
		{MySQL, "/*!50000 create table t (a int) */", true},
		{MySQL, "show create table t", false},
		{Postgres, "-- create table t\nselect 1", false},
		{Postgres, "select 'create' as \"drop\"", false},
		{Postgres, "insert into t values (1)", false},
		{Postgres, "", false},
		{SQLServer, "-- note\ndeclare @a int = 1\ncreate table t (a int)", true},
		{SQLServer, "if 1 = 1 begin drop table t end", true},
		{SQLServer, "create or alter procedure p as select 1", true},
		{SQLServer, "select 1\nselect 2", false},
		{MongoDB, "// note\ndb.createCollection('t')", true},
		{MongoDB, "db.getSiblingDB('x').dropDatabase()", true},
		{MongoDB, "db.t.drop()", true},
		{MongoDB, "db.runCommand({create: 'v', viewOn: 't', pipeline: []})", true},
		{MongoDB, "db.t.find({a: 'db.t.drop()'})", false},
		{Redis, "-- note\nfunction load 'x'", true},
		{Redis, "SET function 1", false},
	} {
		if got := changesSchema(tc.engine, tc.sql); got != tc.changes {
			t.Errorf("%s: %s: got %v", tc.engine, tc.sql, got)
		}
	}
	if got := Pick(Postgres, "select 1; -- note\ncreate table t (a int)", 0, 0, true); got[0].ChangesSchema || !got[1].ChangesSchema {
		t.Errorf("Pick: %+v", got)
	}
}

func TestSourceTable(t *testing.T) {
	for _, tc := range []struct {
		engine, sql, want string // want is joined with |
	}{
		{Postgres, "select * from Users", "users"},
		{Postgres, `select u.id, "Na""me" from public."Users" as u where id in (select 1) order by 1 limit 5`, "public|Users"},
		{Postgres, "select u.* from users u", "users"},
		{MySQL, "select * from `a``b`.T limit 5", "a`b|T"},
		{SQLite, "select [id], `x` from \"t\" -- join b", "t"},
		{Dynamo, `SELECT * FROM "shop-users" WHERE email = 'a'`, "shop-users"},
		{Dynamo, `SELECT pk, "a.b" FROM "t"`, "t"},
		{Dynamo, `SELECT pk, a.b FROM "t"`, ""},
		{Dynamo, `SELECT pk, t.b FROM "t"`, ""},
		{DuckDB, "select id, s.a from t", ""},
		{DuckDB, "select id, t.s.a from t", ""},
		{DuckDB, "select id, T.a, main.t.b from main.t", "main|t"},
		{Postgres, "select t.id from t u", ""},
		{SQLServer, "select [a]]b], c from [my db].[a]]b] with_alias where c = N'x'", "my db|a]b"},
		{SQLServer, "select top 5 * from t", "t"},
		{SQLServer, "select top (5) a.* from dbo.t a order by id", "dbo|t"},
		{SQLServer, "select top 5 percent * from t", ""},
		{SQLServer, "select * from t delete from t where id = 1", ""},
		{DuckDB, "select * from main.T limit 5", "main|T"},
		{DuckDB, "select * from 'a.parquet'", ""},
		{DuckDB, "select * exclude (a) from t", ""},
		{DuckDB, "select * from t using sample 5", ""},
		{Postgres, "select id as name, name as id from t", ""},
		{Postgres, "select id name from t", ""},
		{Postgres, "select id, upper(name) from t", ""},
		{Postgres, "select id, 1 from t", ""},
		{MySQL, `select "id" from t`, ""},
		{Postgres, "select distinct id from t", ""},
		{Postgres, "select * from a, b", ""},
		{Postgres, "select * from a join b using (id)", ""},
		{Postgres, "select * from a natural join b", ""},
		{Postgres, "select * from a x left join b on true", ""},
		{Postgres, "select id from a where true union all select id from b", ""},
		{Postgres, "select * from (select 1 as id) t", ""},
		{Postgres, "select * from f(1)", ""},
		{Postgres, "with t as (select 1) select * from t", ""},
		{Postgres, "select id from t group by id", ""},
		{Postgres, "select", ""},
		{Postgres, "select * from", ""},
		{Postgres, "update t set a = 1", ""},
	} {
		if got := strings.Join(sourceTable(tc.engine, tc.sql), "|"); got != tc.want {
			t.Errorf("%s: %q", tc.sql, got)
		}
	}
}

func text(s string) *string { return &s }

func TestUpdateRow(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		runAll(t, c, awkward[c.engine])
		s := c.Session()
		defer s.Close()
		table := map[string]string{Postgres: `"Odd Schema"."Weird ""Name"`, MySQL: "`weird ``name`", SQLite: `"weird ""name"`, DuckDB: `"Odd Schema"."Weird ""Name"`, SQLServer: "[Odd Schema].[weird ]]name]"}[c.engine]
		query := "SELECT * FROM " + table + " ORDER BY id"
		r := run(t, s, query)
		column := map[string]int{}
		for i, col := range r.Columns {
			column[col.Name] = i
		}

		fields, err := s.Fields(t.Context(), r, 0)
		if err != nil || !fields[column["id"]].Key || fields[column["t"]].Key || *fields[column["b"]].Value != "0x00ff27" {
			t.Fatalf("%v %+v", err, fields)
		}
		tricky := `it's \' "x" \x -- é😀\` + "\nnext"
		id := cellText(r.Rows[0][column["id"]])
		row, err := s.UpdateRow(t.Context(), r, 0, []Change{
			{column["t"], &tricky}, {column["b"], text("0x0102")}, {column["big"], text("9007199254740993")}, {column["d"], nil}})
		if err != nil {
			t.Fatal(err)
		}
		after := run(t, s, query)
		if !reflect.DeepEqual(after.Rows[0], row) || !reflect.DeepEqual(after.Rows[1], r.Rows[1]) {
			t.Errorf("returned %v\nstored %v\nother row %v", row, after.Rows[0], after.Rows[1])
		}
		if row[column["t"]] != tricky || cellText(row[column["b"]]) != "0x0102" || cellText(row[column["big"]]) != "9007199254740993" || row[column["d"]] != nil {
			t.Errorf("got %v", row)
		}

		if _, err := s.UpdateRow(t.Context(), r, 0, []Change{{column["t"], text("lost")}}); !errors.Is(err, errStale) {
			t.Errorf("an old row must not overwrite a newer one: %v", err)
		}
		if _, err := s.UpdateRow(t.Context(), after, 0, []Change{{column["b"], text("nonsense")}}); err == nil {
			t.Error("bad binary was accepted")
		}
		if _, err := s.UpdateRow(t.Context(), after, 5, nil); err == nil {
			t.Error("a missing row was accepted")
		}
		// An exact match on a two-column key, which also changes that key.
		parent := run(t, s, "SELECT b, a FROM parent ORDER BY a DESC")
		run(t, s, "DELETE FROM "+table)
		if row, err := s.UpdateRow(t.Context(), parent, 0, []Change{{1, text("7")}}); err != nil || cellText(row[1]) != "7" || row[0] != `y;'\` {
			t.Errorf("%v %v", err, row)
		}
		if got := rowsJSON(t, run(t, s, "SELECT a FROM parent ORDER BY a")); got != "{ \"a\": 1 }\n{ \"a\": 7 }\n" {
			t.Errorf("got %s", got)
		}

		for sql, want := range map[string]string{
			"SELECT a FROM parent":          "“b”",
			"SELECT a AS b, b FROM parent":  "straight from one table",
			"SELECT * FROM v":               "no primary key",
			"SELECT count(*) FROM parent p": "straight from one table",
		} {
			if _, err := s.Fields(t.Context(), run(t, s, sql), 0); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v (%s)", sql, err, id)
			}
		}

		// The change belongs to the transaction the session has open.
		fresh := run(t, s, "SELECT * FROM parent WHERE a = 1")
		run(t, s, c.dialect.begin())
		if _, err := s.UpdateRow(t.Context(), fresh, 0, []Change{{1, text("temporary")}}); err != nil {
			t.Error(err)
		}
		run(t, s, "ROLLBACK")
		if got := run(t, s, "SELECT * FROM parent WHERE a = 1"); !reflect.DeepEqual(got.Rows, fresh.Rows) {
			t.Errorf("not rolled back: %v", got.Rows)
		}
	})
}

func TestEditsNeverOverwriteEachOther(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE t (id INT PRIMARY KEY, n INT); INSERT INTO t VALUES (1, 0)")
		a, b := c.Session(), c.Session()
		defer a.Close()
		defer b.Close()
		n := func(s Session) string { return cellText(run(t, s, "SELECT n FROM t").Rows[0][0]) }

		// b changes the row before a does, but commits while a is saving.
		r := run(t, a, "SELECT * FROM t")
		run(t, b, c.dialect.begin())
		run(t, b, "UPDATE t SET n = 100")
		saved := make(chan error, 1)
		go func() {
			_, err := a.UpdateRow(t.Context(), r, 0, []Change{{1, text("1")}})
			saved <- err
		}()
		time.Sleep(300 * time.Millisecond)
		run(t, b, "COMMIT")
		// DuckDB has no locks to wait for. It refuses the second change itself.
		refused := func(err error) bool {
			return errors.Is(err, errStale) || c.engine == DuckDB && err != nil && strings.Contains(err.Error(), "Conflict on update")
		}
		if err := <-saved; !refused(err) {
			t.Errorf("got %v", err)
		}
		if got := n(b); got != "100" {
			t.Errorf("the change to 100 was overwritten with %s", got)
		}

		// The refused edit left no lock, and one that works is visible to others at once.
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		if _, err := b.UpdateRow(ctx, run(t, b, "SELECT * FROM t"), 0, []Change{{1, text("0")}}); err != nil {
			t.Fatal(err)
		}
		if got := n(a); got != "0" {
			t.Errorf("another session sees %s", got)
		}

		// Everyone adds 1 to what they read, so each edit that was saved has to count.
		var edits atomic.Int64
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				s := c.Session()
				defer s.Close()
				for range 25 {
					r, err := s.Run(t.Context(), "SELECT * FROM t", 0)
					if err != nil {
						t.Error(err)
						return
					}
					old, _ := strconv.Atoi(cellText(r.Rows[0][1]))
					next := strconv.Itoa(old + 1)
					if _, err := s.UpdateRow(t.Context(), r, 0, []Change{{1, &next}}); err == nil {
						edits.Add(1)
					} else if !refused(err) {
						t.Error(err)
					}
				}
			})
		}
		wg.Wait()
		if got := n(a); got != strconv.FormatInt(edits.Load(), 10) || got == "0" {
			t.Errorf("%d edits were saved, but the row counts %s", edits.Load(), got)
		}
	})
}

func TestEditThatTheDatabaseIgnores(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		trigger := map[string]string{
			"sqlite": "CREATE TRIGGER keep BEFORE UPDATE ON t BEGIN SELECT RAISE(IGNORE); END",
			"postgres": `CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NULL; END';
				CREATE TRIGGER keep BEFORE UPDATE ON t FOR EACH ROW EXECUTE FUNCTION keep()`,
		}[name]
		if trigger == "" {
			t.Skip("its triggers cannot skip a row")
		}
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE t (id INT PRIMARY KEY, n INT); INSERT INTO t VALUES (1, 0); "+trigger)
		s := c.Session()
		defer s.Close()
		if _, err := s.UpdateRow(t.Context(), run(t, s, "SELECT * FROM t"), 0, []Change{{1, text("1")}}); !errors.Is(err, errIgnored) {
			t.Errorf("got %v", err)
		}
		run(t, s, c.dialect.begin()) // SQLite refuses this if the edit left a transaction open
	})
}

func TestUpdateDynamoItem(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	d, err := openDynamo(t.Context(), Connection{Engine: Dynamo, Region: "eu-west-1", User: "test", Endpoint: "http://127.0.0.1:18000"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	table := "edit-test"
	d.client.DeleteTable(t.Context(), &dynamodb.DeleteTableInput{TableName: &table}) // from an earlier run
	if _, err := d.client.CreateTable(t.Context(), &dynamodb.CreateTableInput{TableName: &table, BillingMode: types.BillingModePayPerRequest,
		KeySchema:            []types.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash}, {AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange}},
		AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS}, {AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeN}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Schema(t.Context()); err != nil { // learns the keys, which then come first
		t.Fatal(err)
	}
	s := d.Session()
	run(t, s, `INSERT INTO "edit-test" VALUE {'pk': 'a', 'sk': 1, 'age': 5, 'name': 'x', 'ok': true, 'tags': ['l']}`)
	run(t, s, `INSERT INTO "edit-test" VALUE {'pk': 'a', 'sk': 2, 'name': 'y'}`)
	r := run(t, s, `SELECT * FROM "edit-test" WHERE pk = 'a'`) // pk, sk, age, name, ok, tags
	fields, err := s.Fields(t.Context(), r, 0)
	if err != nil || fields[0].Locked == "" || fields[1].Locked == "" || fields[2].Locked != "" || fields[5].Locked == "" {
		t.Fatalf("%v %+v", err, fields)
	}
	if _, err := s.UpdateRow(t.Context(), r, 0, []Change{{2, text("6.5")}, {3, text("it's")}, {4, text("false")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateRow(t.Context(), r, 1, []Change{{2, text("7")}}); err != nil { // the column is a number elsewhere
		t.Fatal(err)
	}
	if got := rowsJSON(t, run(t, s, `SELECT pk, sk, age, name, ok, tags FROM "edit-test" WHERE pk = 'a'`)); got !=
		`{ "pk": "a", "sk": 1, "age": 6.5, "name": "it's", "ok": false, "tags": [ "l" ] }`+"\n"+`{ "pk": "a", "sk": 2, "age": 7, "name": "y", "ok": null, "tags": null }`+"\n" {
		t.Errorf("got %s", got)
	}
	if _, err := s.UpdateRow(t.Context(), r, 0, []Change{{2, text("1")}}); !errors.Is(err, errStale) {
		t.Errorf("an old item must not overwrite a newer one: %v", err)
	}
	if _, err := s.UpdateRow(t.Context(), r, 1, []Change{{2, text("8")}}); !errors.Is(err, errStale) {
		t.Errorf("a cell that was empty must not overwrite a newer value: %v", err)
	}
	if fields, err := s.Fields(t.Context(), r, 1); err != nil || fields[4].Locked != "" || fields[5].Locked == "" {
		t.Errorf("%v %+v", err, fields)
	}
	if _, err := s.UpdateRow(t.Context(), r, 1, []Change{{5, text("[]")}}); err == nil || errors.Is(err, errStale) {
		t.Errorf("an empty cell in a column of lists: %v", err)
	}
	run(t, s, `INSERT INTO "edit-test" VALUE {'pk': 'b', 'sk': 1, 'v': 1}`)
	run(t, s, `INSERT INTO "edit-test" VALUE {'pk': 'b', 'sk': 2, 'v': 'x'}`)
	run(t, s, `INSERT INTO "edit-test" VALUE {'pk': 'b', 'sk': 3, 'v': null, 'w': null}`)
	mixed := run(t, s, `SELECT pk, sk, v, w FROM "edit-test" WHERE pk = 'b'`)
	if fields, err := s.Fields(t.Context(), mixed, 2); err != nil || fields[2].Locked == "" || fields[3].Locked != "" {
		t.Errorf("%v %+v", err, fields)
	}
	if _, err := s.UpdateRow(t.Context(), mixed, 2, []Change{{3, text("new")}}); err != nil { // NULL, not missing
		t.Error(err)
	}
	for _, bad := range []Change{{0, text("b")}, {2, text("abc")}, {4, text("yes")}, {5, text("[]")}} {
		if _, err := s.UpdateRow(t.Context(), r, 0, []Change{bad}); err == nil || errors.Is(err, errStale) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestQuoteName(t *testing.T) {
	for _, tc := range [][3]string{
		{Postgres, `a"b`, `"a""b"`}, {MySQL, "a`b", "`a``b`"}, {SQLServer, "a]b[", "[a]]b[]"}, {SQLite, `a"b`, `"a""b"`}, {DuckDB, `a"b`, `"a""b"`},
		{Dynamo, `a"b`, `"a""b"`}, {"", `a"b`, `"a""b"`},
	} {
		if got := QuoteName(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%s: got %s, want %s", tc[0], got, tc[2])
		}
	}
}
