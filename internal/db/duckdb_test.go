package db

import (
	"strings"
	"testing"
)

func TestDuckDBStatements(t *testing.T) {
	c := fresh(t, "duckdb", 1)[0]
	s := c.Session()
	defer s.Close()
	run(t, s, "CREATE TABLE t (id INT, d DATE, n DECIMAL(5,2), u UUID, l INT[], made TIMESTAMP)")
	for sql, want := range map[string]string{
		`SELECT 1 AS a, 2 AS a`:  `{ "a": 1, "a_2": 2 }`,
		`SELECT 5::BIGINT Count`: `{ "Count": 5 }`,
		`FROM range(3)`:          `{ "range": 0 }` + "\n" + `{ "range": 1 }` + "\n" + `{ "range": 2 }`,
		`WITH x AS (FROM range(1)) SELECT *, replace('a', 'a', 'b') b FROM x -- end`:                                                        `{ "range": 0, "b": "b" }`,
		`INSERT INTO t VALUES (1, '2024-02-29', 1.5, 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', [1, NULL], '2024-01-01 10:00:00') RETURNING *`: `{ "id": 1, "d": "2024-02-29", "n": 1.50, "u": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "l": [ 1, null ], "made": "2024-01-01 10:00:00" }`,
		`PRAGMA database_size`: `"database_name"`,
	} {
		if got := rowsJSON(t, run(t, s, sql)); !strings.Contains(got, want) {
			t.Errorf("%s: %s", sql, got)
		}
	}
	// Reading all of this would take hours.
	if r, err := s.Run(t.Context(), "SELECT * FROM range(1000000000000)", 5); err != nil || len(r.Rows) != 5 || !r.Truncated {
		t.Errorf("the limit does not reach DuckDB: %v", err)
	}
	if r := run(t, s, "INSERT INTO t (id) SELECT * FROM range(7)"); r.Affected != 7 || len(r.Columns) != 0 {
		t.Errorf("affected %d, columns %v", r.Affected, r.Columns)
	}
	run(t, s, "BEGIN")
	if _, err := s.Run(t.Context(), "SELECT nope FROM t", 5); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("a mistake in a transaction: %v", err)
	}
	run(t, s, "ROLLBACK")
}

func TestDuckDBChangesTables(t *testing.T) {
	c := fresh(t, "duckdb", 1)[0]
	s := c.Session()
	defer s.Close()
	runAll(t, c, `
CREATE TABLE p (id INT PRIMARY KEY, x INT);
CREATE TABLE kid (id INT PRIMARY KEY, pid INT REFERENCES p (id), u INT UNIQUE, "odd ""n" TEXT DEFAULT 'a');
CREATE INDEX ix ON kid ("odd ""n", u);
INSERT INTO p VALUES (1, 1), (2, 2);
INSERT INTO kid VALUES (1, 1, 5, 'x'), (2, NULL, NULL, 'y');`)
	// The key goes away and the table gets another name, which must not break its parent.
	def := change(t, c, "kid", func(d *TableDef) {
		d.Name = "child"
		column(d, "pid").Type = "BIGINT"
		column(d, "pid").Name = "parent"
		d.ForeignKeys = nil
		d.Columns = append(d.Columns, ColumnDef{Name: "n", Type: "INTEGER", AutoInc: true})
	})
	if len(def.ForeignKeys) != 0 || len(def.Indexes) != 2 || !column(def, "n").AutoInc {
		t.Errorf("%+v", def)
	}
	if got := rowsJSON(t, run(t, s, "SELECT * FROM child ORDER BY id")); got != `{ "id": 1, "parent": 1, "u": 5, "odd \"n": "x", "n": 1 }`+"\n"+`{ "id": 2, "parent": null, "u": null, "odd \"n": "y", "n": 2 }`+"\n" {
		t.Errorf("got %s", got)
	}
	run(t, s, "DELETE FROM p WHERE id = 1")
	if _, err := s.Run(t.Context(), "INSERT INTO child (id, u) VALUES (3, 5)", 0); err == nil {
		t.Error("the unique constraint was lost")
	}

	runAll(t, c, `CREATE TABLE checked (a INT PRIMARY KEY, b INT CHECK (b > 0)); CREATE TABLE special (a INT, b INT); CREATE INDEX sum ON special ((a + b))`)
	for table, edit := range map[string]func(*TableDef){
		"checked": func(d *TableDef) { d.PrimaryKey = nil },
		"special": func(d *TableDef) { d.Columns[0].Name = "c" },
		"p":       func(d *TableDef) { d.Columns[1].AutoInc = true },
		"child": func(d *TableDef) {
			d.ForeignKeys = []ForeignKey{{Columns: []string{"id"}, RefTable: "p", OnDelete: "CASCADE"}}
		},
	} {
		def, err := c.TableDef(t.Context(), "main", table)
		if err != nil {
			t.Fatal(err)
		}
		edit(def)
		if plan, err := c.Plan(t.Context(), *def); err == nil {
			t.Errorf("%s: a change that loses something was planned: %q", table, plan)
		}
	}
	change(t, c, "special", func(d *TableDef) {
		d.Columns = append(d.Columns, ColumnDef{Name: "c", Type: "INTEGER", Nullable: true})
	})
}
