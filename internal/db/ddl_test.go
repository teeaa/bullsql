package db

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// change loads a table, edits it as the designer would, and applies the plan.
func change(t *testing.T, c *sqlConn, table string, edit func(*TableDef)) *TableDef {
	t.Helper()
	def, err := c.TableDef(t.Context(), schemaName(c), table)
	if err != nil {
		t.Fatal(err)
	}
	want := throughJSON(t, *def)
	edit(&want)
	plan, err := c.Plan(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Apply(t.Context(), plan); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(plan, ";\n"))
	}
	got, err := c.TableDef(t.Context(), schemaName(c), want.Name)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := c.Plan(t.Context(), throughJSON(t, *got)); err != nil || len(again) != 0 {
		t.Errorf("an unchanged table gives a plan: %v %q", err, again)
	}
	return got
}

// throughJSON drops the unexported fields, as the copy in the table designer does.
func throughJSON(t *testing.T, def TableDef) (out TableDef) {
	t.Helper()
	data, err := json.Marshal(def)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func column(def *TableDef, name string) *ColumnDef {
	for i := range def.Columns {
		if def.Columns[i].Name == name {
			return &def.Columns[i]
		}
	}
	return &ColumnDef{}
}

func TestMySQLDefaultsThatLookLikeBits(t *testing.T) {
	for _, tc := range [][3]string{{"b'1'", "bit(1)", "b'1'"}, {"b'1'", "varchar(9)", "'b''1'''"}, {"0x00ff", "varbinary(9)", "0x00ff"}, {"0x00ff", "varchar(9)", "'0x00ff'"}} {
		if got := (&mysqlDialect{}).defaultSQL(tc[0], tc[1], ""); got != tc[2] {
			t.Errorf("%s in %s became %s", tc[0], tc[1], got)
		}
	}
}

func TestDesigner(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		s := c.Session()
		defer s.Close()
		schema := schemaName(c)
		create := func(def TableDef) {
			t.Helper()
			def.Schema = schema
			plan, err := c.Plan(t.Context(), def)
			if err == nil {
				err = c.Apply(t.Context(), plan)
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, strings.Join(plan, ";\n"))
			}
		}
		idType := map[string]string{Postgres: "integer", MySQL: "int", SQLite: "INTEGER", SQLServer: "int", DuckDB: "INTEGER"}[c.engine]
		onDelete, clear := "CASCADE", "SET NULL"
		if c.engine == DuckDB { // which has neither
			onDelete, clear = "NO ACTION", "NO ACTION"
		}
		create(TableDef{Name: "team", Columns: []ColumnDef{{Name: "id", Type: idType}}, PrimaryKey: []string{"id"}})
		create(TableDef{Name: "person", PrimaryKey: []string{"id"},
			Columns:     []ColumnDef{{Name: "id", Type: idType, AutoInc: true}, {Name: "a", Type: "varchar(20)", Default: "'it''s'"}, {Name: "b", Type: "varchar(20)", Nullable: true}, {Name: "team", Type: idType, Nullable: true}},
			Indexes:     []IndexDef{{Columns: []string{"a", "b"}, Unique: true}},
			ForeignKeys: []ForeignKey{{Columns: []string{"team"}, RefSchema: refSchema(c), RefTable: "team", RefColumns: []string{"id"}, OnDelete: onDelete, OnUpdate: "NO ACTION"}}})
		run(t, s, "INSERT INTO team VALUES (1)")
		run(t, s, "INSERT INTO person (b, team) VALUES ('one', 1)")
		run(t, s, "INSERT INTO person (a, b, team) VALUES ('5', 'two', 1)")

		// Swap two names, rename the table, add a column: data must follow its column.
		def := change(t, c, "person", func(d *TableDef) {
			d.Name = "people"
			column(d, "a").Name = "tmp"
			column(d, "b").Name = "a"
			column(d, "tmp").Name = "b"
			d.Indexes[0].Columns = []string{"b", "a"}
			d.Columns = append(d.Columns, ColumnDef{Name: "extra", Type: "varchar(10)", Nullable: true})
		})
		if got := rowsJSON(t, run(t, s, "SELECT * FROM people ORDER BY id")); got != `{ "id": 1, "b": "it's", "a": "one", "team": 1, "extra": null }`+"\n"+`{ "id": 2, "b": "5", "a": "two", "team": 1, "extra": null }`+"\n" {
			t.Errorf("after renames:\n%s", got)
		}
		if len(def.Indexes) == 0 || len(def.ForeignKeys) != 1 {
			t.Errorf("indexes or keys were lost: %+v", def)
		}

		// Change type, nullability and default, drop a column, change the index.
		run(t, s, "UPDATE people SET b = '7' WHERE id = 1")
		def = change(t, c, "people", func(d *TableDef) {
			b := column(d, "b")
			b.Type, b.Nullable, b.Default = idType, true, "42"
			d.Columns = d.Columns[:len(d.Columns)-1]
			d.Indexes[0].Unique = false
			d.Indexes[0].Columns = []string{"b"}
			d.ForeignKeys[0].OnDelete = clear
		})
		if b := column(def, "b"); !b.Nullable || b.Default != "42" || !strings.HasPrefix(strings.ToLower(b.Type), "int") {
			t.Errorf("column b: %+v", *b)
		}
		if ix := def.Indexes[0]; ix.Unique || !reflect.DeepEqual(ix.Columns, []string{"b"}) {
			t.Errorf("index: %+v", ix)
		}
		run(t, s, "INSERT INTO people (a) VALUES ('three')")
		if clear != "SET NULL" {
			run(t, s, "UPDATE people SET team = NULL")
		}
		run(t, s, "DELETE FROM team")
		if got := rowsJSON(t, run(t, s, "SELECT * FROM people ORDER BY id")); got != `{ "id": 1, "b": 7, "a": "one", "team": null }`+"\n"+`{ "id": 2, "b": 5, "a": "two", "team": null }`+"\n"+`{ "id": 3, "b": 42, "a": "three", "team": null }`+"\n" {
			t.Errorf("after changes:\n%s", got)
		}

		// A change that existing rows violate must not lose anything.
		want := throughJSON(t, *def)
		column(&want, "team").Nullable = false
		plan, err := c.Plan(t.Context(), want)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Apply(t.Context(), plan); err == nil {
			t.Error("NOT NULL was accepted over NULLs")
		}
		if n := len(run(t, s, "SELECT * FROM people").Rows); n != 3 {
			t.Errorf("%d rows left", n)
		}

		def = change(t, c, "people", func(d *TableDef) {
			d.PrimaryKey = []string{"a"}
			column(d, "id").AutoInc = c.engine == SQLServer // which cannot turn it off
			column(d, "a").Nullable = false
		})
		if !reflect.DeepEqual(def.PrimaryKey, []string{"a"}) {
			t.Errorf("primary key: %v", def.PrimaryKey)
		}
	})
}

// Most engines take a and A for the same name, so one has to be out of the way before a column gets the other.
func TestRenamingToANameInAnotherCase(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE t (a INT, b INT, c INT); INSERT INTO t VALUES (1, 2, 3)")
		change(t, c, "t", func(d *TableDef) { d.Columns[0].Name, d.Columns[1].Name, d.Columns[2].Name = "B", "d", "C" })
		change(t, c, "t", func(d *TableDef) { d.Columns[0].Name, d.Columns[1].Name = "D", "b" })
		s := c.Session()
		defer s.Close()
		if got := rowsJSON(t, run(t, s, "SELECT * FROM t")); got != `{ "D": 1, "b": 2, "C": 3 }`+"\n" {
			t.Errorf("got %s", got)
		}
	})
}

func TestPostgresCountsOnFromNegativeNumbers(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		if c.engine != Postgres {
			t.Skip()
		}
		s := c.Session()
		defer s.Close()
		for table, first := range map[string]string{"empty": "1", "negative": "1", "positive": "8"} {
			runAll(t, c, "CREATE TABLE "+table+" (id INT, x INT)")
			if row := map[string]string{"negative": "-5", "positive": "7"}[table]; row != "" {
				run(t, s, "INSERT INTO "+table+" VALUES ("+row+")")
			}
			change(t, c, table, func(d *TableDef) { d.Columns[0].AutoInc, d.Columns[0].Nullable = true, false })
			if got := cellText(run(t, s, "INSERT INTO "+table+" (x) VALUES (1) RETURNING id").Rows[0][0]); got != first {
				t.Errorf("%s: the next number is %s, not %s", table, got, first)
			}
		}
	})
}

func refSchema(c *sqlConn) string {
	if c.engine == SQLite {
		return ""
	}
	return schemaName(c)
}

func TestMySQLKeepsColumnAttributes(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		if c.engine != MySQL {
			t.Skip()
		}
		runAll(t, c, `CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(10) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'a\\b''c' COMMENT 'it''s',
			ts TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3), g INT GENERATED ALWAYS AS (id + 1) VIRTUAL, KEY pre (s(3)))`)
		change(t, c, "t", func(d *TableDef) { column(d, "s").Type = "varchar(30)"; column(d, "ts").Nullable = true })
		s := c.Session()
		defer s.Close()
		sql := strings.ToLower(cellText(run(t, s, "SHOW CREATE TABLE t").Rows[0][1]))
		for _, part := range []string{"varchar(30)", "latin1_bin", `default 'a\\b''c'`, "comment 'it''s'", "on update current_timestamp(3)", "generated always", "(`s`(3))"} {
			if !strings.Contains(sql, part) {
				t.Errorf("lost %s in\n%s", part, sql)
			}
		}
	})
}

func TestSQLiteRebuildKeepsEverything(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	s := c.Session()
	defer s.Close()
	runAll(t, c, `
CREATE TABLE p (id INTEGER PRIMARY KEY AUTOINCREMENT, x TEXT, y TEXT UNIQUE);
CREATE TABLE kid (pid INTEGER REFERENCES p(id) ON DELETE CASCADE);
CREATE TABLE log (m);
CREATE INDEX part ON p (x) WHERE x > 'a';
CREATE TRIGGER trg AFTER INSERT ON p BEGIN INSERT INTO log VALUES (new.x); END;
CREATE VIEW v AS SELECT x FROM p;
INSERT INTO p (x) VALUES ('a'), ('b'), ('c');
INSERT INTO kid VALUES (1), (2);
DELETE FROM p WHERE id = 3;`)
	change(t, c, "p", func(d *TableDef) { column(d, "x").Default = "'dflt'" })
	run(t, s, "INSERT INTO p (y) VALUES ('new')")
	if got := rowsJSON(t, run(t, s, "SELECT id, x FROM p ORDER BY id")); got != `{ "id": 1, "x": "a" }`+"\n"+`{ "id": 2, "x": "b" }`+"\n"+`{ "id": 4, "x": "dflt" }`+"\n" {
		t.Errorf("rows or the id counter were lost:\n%s", got)
	}
	if n := len(run(t, s, "SELECT * FROM kid").Rows); n != 2 {
		t.Errorf("rebuilding deleted child rows: %d left", n)
	}
	run(t, s, "DELETE FROM p WHERE id = 1")
	if n := len(run(t, s, "SELECT * FROM kid").Rows); n != 1 {
		t.Error("the foreign key no longer points at the table")
	}
	if n := cellText(run(t, s, "SELECT count(*) FROM log").Rows[0][0]); n != "4" {
		t.Errorf("the trigger is gone or ran during the rebuild: %s", n)
	}
	run(t, s, "SELECT * FROM v")
	if got := cellText(run(t, s, "SELECT sql FROM sqlite_schema WHERE name = 'part'").Rows[0][0]); !strings.Contains(got, "WHERE") {
		t.Errorf("partial index: %s", got)
	}

	runAll(t, c, "CREATE TABLE checked (a INT CHECK (a > 0), b INT)")
	def, err := c.TableDef(t.Context(), "main", "checked")
	if err != nil {
		t.Fatal(err)
	}
	def.Columns[1].Type = "TEXT"
	if _, err := c.Plan(t.Context(), *def); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Errorf("a CHECK would be lost silently: %v", err)
	}
}

func TestSQLiteRefusesForeignKeysThatRowsBreak(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	runAll(t, c, "CREATE TABLE p (id INTEGER PRIMARY KEY); CREATE TABLE kid (pid INTEGER); INSERT INTO kid VALUES (7)")
	def, err := c.TableDef(t.Context(), "main", "kid")
	if err != nil {
		t.Fatal(err)
	}
	def.ForeignKeys = []ForeignKey{{Columns: []string{"pid"}, RefTable: "p", RefColumns: []string{"id"}}}
	plan, err := c.Plan(t.Context(), *def)
	if err != nil {
		t.Fatal(err)
	}
	want := "The change would leave rows whose foreign key points to nothing.\nNothing was changed."
	if err := c.Apply(t.Context(), plan); err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}
}

// A rebuild that replaces every column has nothing to copy, but must not lose the rows.
func TestRebuildReplacesEveryColumn(t *testing.T) {
	for _, engine := range []string{"sqlite", "duckdb"} {
		t.Run(engine, func(t *testing.T) {
			c := fresh(t, engine, 1)[0]
			s := c.Session()
			defer s.Close()
			runAll(t, c, "CREATE TABLE t (a INTEGER PRIMARY KEY); INSERT INTO t VALUES (5), (6)")
			replace := func(col ColumnDef, key ...string) func(*TableDef) {
				return func(d *TableDef) { d.Columns, d.PrimaryKey = []ColumnDef{col}, key }
			}
			change(t, c, "t", replace(ColumnDef{Name: "id", Type: "INTEGER", AutoInc: true}, "id"))
			if got := rowsJSON(t, run(t, s, "SELECT * FROM t ORDER BY id")); got != `{ "id": 1 }`+"\n"+`{ "id": 2 }`+"\n" {
				t.Errorf("new ids: %s", got)
			}

			def, err := c.TableDef(t.Context(), "main", "t")
			if err != nil {
				t.Fatal(err)
			}
			replace(ColumnDef{Name: "b", Type: "INTEGER"})(def)
			plan, err := c.Plan(t.Context(), *def)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Apply(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "NOT NULL") {
				t.Errorf("a column without a value for the rows: %v", err)
			}

			change(t, c, "t", replace(ColumnDef{Name: "b", Type: "INTEGER", Default: "7"}))
			if got := rowsJSON(t, run(t, s, "SELECT * FROM t")); got != `{ "b": 7 }`+"\n"+`{ "b": 7 }`+"\n" {
				t.Errorf("the default: %s", got)
			}
		})
	}
}

func TestPlanRejectsIncompleteTables(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	for want, edit := range map[string]func(*TableDef){
		"The table needs a name.":                      func(d *TableDef) { d.Name = "" },
		"The table needs at least one column.":         func(d *TableDef) { d.Columns = nil },
		"Every column needs a name.":                   func(d *TableDef) { d.Columns[1].Name = "" },
		"Two columns are named a.":                     func(d *TableDef) { d.Columns[1].Name = "a" },
		"The primary key uses column":                  func(d *TableDef) { d.PrimaryKey = []string{"gone"} },
		"Index ix uses column":                         func(d *TableDef) { d.Indexes = []IndexDef{{Name: "ix", Columns: []string{"gone"}}} },
		"Index ix needs at least one column.":          func(d *TableDef) { d.Indexes = []IndexDef{{Name: "ix"}} },
		"Every foreign key needs a table to refer to.": func(d *TableDef) { d.ForeignKeys = []ForeignKey{{Columns: []string{"a"}}} },
		"The foreign key to p uses column":             func(d *TableDef) { d.ForeignKeys = []ForeignKey{{RefTable: "p", Columns: []string{"gone"}}} },
	} {
		def := TableDef{Schema: "main", Name: "t", Columns: []ColumnDef{{Name: "a", Type: "TEXT"}, {Name: "b", Type: "TEXT"}}}
		edit(&def)
		if _, err := c.Plan(t.Context(), def); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}
