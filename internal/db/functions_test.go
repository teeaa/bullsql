package db

import (
	"os"
	"strings"
	"testing"
)

// TestDefinitions lists views and functions, drops them, and makes them again from their definitions.
func TestDefinitions(t *testing.T) {
	type want struct{ name, kind, args, call string }
	engines := map[string]struct {
		script string
		want   []want
		check  map[string]string // calls and their results
		drop   string
	}{
		"sqlite": {},
		"duckdb": {
			script: `CREATE MACRO twice(a, "b c") AS a * 2, (a INTEGER) AS a * 2; CREATE MACRO plain() AS 'it''s'; CREATE MACRO above(low) AS TABLE SELECT id FROM t WHERE id > low;
				CREATE MACRO loud(x INTEGER) AS x + 1, (x VARCHAR) AS x || '!';`,
			want: []want{
				{"above", TableFunction, "low", `SELECT * FROM "main"."above"(/* low */);`},
				{"loud", ScalarFunction, "x INTEGER", `SELECT "main"."loud"(/* x INTEGER */);`},
				{"loud", ScalarFunction, "x VARCHAR", `SELECT "main"."loud"(/* x VARCHAR */);`},
				{"plain", ScalarFunction, "", `SELECT "main"."plain"();`},
				{"twice", ScalarFunction, "a INTEGER", `SELECT "main"."twice"(/* a INTEGER */);`},
				{"twice", ScalarFunction, "a, b c", `SELECT "main"."twice"(/* a */, /* b c */);`},
			},
			check: map[string]string{"SELECT twice(4) AS x": `{ "x": 8 }`, "SELECT twice(5, 0) AS x": `{ "x": 10 }`, "SELECT plain() AS x": `{ "x": "it's" }`, "SELECT * FROM above(1)": `{ "id": 2 }`},
			drop:  "DROP MACRO twice; DROP MACRO loud; DROP MACRO plain; DROP MACRO TABLE above;",
		},
		"postgres": {
			script: `CREATE FUNCTION above(low int, OUT id int) RETURNS SETOF int LANGUAGE sql AS $$ SELECT id FROM t WHERE id > low; $$;
				CREATE PROCEDURE add(INOUT n int, "odd */ name" text DEFAULT 'x;') LANGUAGE plpgsql AS $$ BEGIN INSERT INTO t VALUES (n); n := n + 1; END; $$;
				CREATE FUNCTION changed() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN new; END; $$;
				CREATE FUNCTION twice(a int) RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT a * 2; END;
				CREATE FUNCTION twice(a text) RETURNS text LANGUAGE sql RETURN a || a;
				CREATE AGGREGATE total(int) (sfunc = int4pl, stype = int);`,
			want: []want{
				{"above", TableFunction, "low integer", `SELECT * FROM "public"."above"(/* low integer */);`},
				{"add", Procedure, "INOUT n integer, odd */ name text", `CALL "public"."add"(/* INOUT n integer */, /* odd * / name text */);`},
				{"changed", TriggerFunction, "", ""},
				{"twice", ScalarFunction, "a integer", `SELECT "public"."twice"(/* a integer */);`},
				{"twice", ScalarFunction, "a text", `SELECT "public"."twice"(/* a text */);`},
			},
			check: map[string]string{"SELECT twice(4) AS x": `{ "x": 8 }`, "SELECT twice('a') AS x": `{ "x": "aa" }`, "SELECT * FROM above(1)": `{ "id": 2 }`, "CALL add(0)": `{ "n": 1 }`},
			drop:  "DROP FUNCTION above; DROP PROCEDURE add; DROP FUNCTION changed; DROP FUNCTION twice(int); DROP FUNCTION twice(text);",
		},
		"mysql": {
			script: "CREATE FUNCTION twice(a INT) RETURNS INT DETERMINISTIC RETURN a * 2;\nDELIMITER //\n" +
				"CREATE PROCEDURE twice(IN low INT, OUT n INT) BEGIN IF low > 0 THEN SELECT id FROM t WHERE id > low; END IF; SET n = low; END//\nDELIMITER ;",
			want: []want{
				{"twice", ScalarFunction, "a int", "SELECT `DB`.`twice`(/* a int */);"},
				{"twice", Procedure, "low int, OUT n int", "CALL `DB`.`twice`(/* low int */, /* OUT n int */);"},
			},
			check: map[string]string{"SELECT twice(4) AS x": `{ "x": 8 }`, "CALL twice(1, @n)": `{ "id": 2 }`},
			drop:  "DROP FUNCTION twice; DROP PROCEDURE twice;",
		},
		"sqlserver": {
			script: "CREATE FUNCTION above(@low int) RETURNS TABLE AS RETURN SELECT id FROM t WHERE id > @low;\nGO\n" +
				"CREATE PROCEDURE one @low int, @n decimal(10,2) OUTPUT AS\nBEGIN\n  SET @n = @low;\n  SELECT id FROM t WHERE id > @low;\nEND\nGO\n" +
				"CREATE FUNCTION twice(@a int) RETURNS int AS\nBEGIN\n  DECLARE @b int = @a * 2;\n  RETURN @b;\nEND\nGO\n",
			want: []want{
				{"above", TableFunction, "@low int", "SELECT * FROM [dbo].[above](/* @low int */);"},
				{"one", Procedure, "@low int, @n decimal(10,2) OUTPUT", "EXEC [dbo].[one] @low = /* int */, @n = /* decimal(10,2) OUTPUT */;"},
				{"twice", ScalarFunction, "@a int", "SELECT [dbo].[twice](/* @a int */);"},
			},
			check: map[string]string{"SELECT dbo.twice(4) AS x": `{ "x": 8 }`, "SELECT * FROM above(1)": `{ "id": 2 }`, "EXEC one @low = 1, @n = 0": `{ "id": 2 }`},
			drop:  "DROP FUNCTION above; DROP PROCEDURE one; DROP FUNCTION twice;",
		},
	}
	engines["mariadb"] = engines["mysql"]
	eachEngine(t, func(t *testing.T, name string) {
		c, e := fresh(t, name, 1)[0], engines[name]
		runAll(t, c, "CREATE TABLE t (id INT); INSERT INTO t VALUES (1), (2);")
		runAll(t, c, "CREATE VIEW v AS SELECT id FROM t WHERE id > 1")
		runAll(t, c, e.script)
		s := c.Session()
		defer s.Close()
		check := func() {
			t.Helper()
			for call, want := range e.check {
				if got := rowsJSON(t, run(t, s, call)); got != want+"\n" {
					t.Errorf("%s: got %s", call, got)
				}
			}
		}
		check()

		schemas, err := c.Schema(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		found := schemas[0].Functions
		if len(found) != len(e.want) {
			t.Fatalf("got %+v", found)
		}
		view, err := c.Definition(t.Context(), View, schemas[0].Name, "v", "")
		if err != nil {
			t.Fatal(err)
		}
		var definitions []string
		for i, f := range found {
			w := e.want[i]
			if call := strings.ReplaceAll(w.call, "DB", c.database); f.Name != w.name || f.Kind != w.kind || !strings.HasPrefix(f.Args, w.args) || f.Call != call {
				// MariaDB still gives integers a width
				if strings.ReplaceAll(f.Args+f.Call, "int(11)", "int") != w.args+call {
					t.Errorf("got %+v, want %+v", f, w)
				}
			}
			text, err := c.Definition(t.Context(), f.Kind, schemas[0].Name, f.Name, f.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(Split(c.engine, text)) != 1 {
				t.Errorf("this is not one statement: %s", text)
			}
			if len(definitions) == 0 || definitions[len(definitions)-1] != text { // DuckDB makes all versions of a macro at once
				definitions = append(definitions, text)
			}
		}
		run(t, s, "DROP VIEW v")
		runAll(t, c, e.drop)
		if _, err := c.Definition(t.Context(), View, schemas[0].Name, "v", ""); err == nil {
			t.Error("a view that is gone has no definition")
		}
		runAll(t, c, view)
		for _, text := range definitions {
			runAll(t, c, text)
		}
		check()
		if got := rowsJSON(t, run(t, s, "SELECT * FROM v")); !strings.HasPrefix(got, `{ "id": 2 }`) {
			t.Errorf("the view gives %s", got)
		}
	})
}

func TestMySQLDefinitionsNameTheDatabase(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	c, all := fresh(t, "mysql", 1)[0], open(t, servers["mysql"])
	runAll(t, c, "CREATE FUNCTION f() RETURNS INT DETERMINISTIC RETURN 1")
	if got, err := all.Definition(t.Context(), ScalarFunction, c.database, "f", ""); err != nil || !strings.HasPrefix(got, "USE `"+c.database+"`;\nDELIMITER $$\nCREATE ") {
		t.Errorf("%v %s", err, got)
	}
}

func TestPostgresViewOptionsStay(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	c := fresh(t, "postgres", 1)[0]
	runAll(t, c, "CREATE VIEW v WITH (security_barrier = true) AS SELECT 1 AS x; CREATE MATERIALIZED VIEW m AS SELECT 1 AS x")
	for name, want := range map[string]string{"v": "CREATE OR REPLACE VIEW public.v WITH (security_barrier=true) AS", "m": "CREATE MATERIALIZED VIEW public.m AS"} {
		if got, err := c.Definition(t.Context(), View, "public", name, ""); err != nil || !strings.HasPrefix(got, want) {
			t.Errorf("%v %s", err, got)
		}
	}
}
