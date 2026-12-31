package db

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sqlServer(t *testing.T) *sqlConn {
	t.Helper()
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	return fresh(t, "sqlserver", 1)[0]
}

func TestSQLServerBatches(t *testing.T) {
	c := sqlServer(t)
	s := c.Session()
	defer s.Close()
	count := func() string { return cellText(run(t, s, "SELECT COUNT(*) FROM t").Rows[0][0]) }
	runAll(t, c, "CREATE TABLE t (id int PRIMARY KEY, x int); INSERT INTO t SELECT value, 0 FROM GENERATE_SERIES(1, 5000)")

	// Reaching the limit must not cancel what comes after the query.
	r, err := s.Run(t.Context(), "SELECT * FROM t ORDER BY id\nDELETE FROM t WHERE id > 100\nSELECT 'second'", 10)
	if err != nil || len(r.Rows) != 10 || !r.Truncated || len(r.Columns) != 2 || !strings.Contains(r.Notice, "2 results") {
		t.Errorf("%v %+v", err, r)
	}
	if n := count(); n != "100" {
		t.Errorf("%s rows left", n)
	}
	// An error after the first result must not get lost.
	if _, err := s.Run(t.Context(), "SELECT 1\nINSERT INTO t VALUES (1, 1)", 10); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Errorf("got %v", err)
	}
	if r := run(t, s, "MERGE t USING (VALUES (1), (999)) s (id) ON s.id = t.id WHEN MATCHED THEN UPDATE SET x = 1 WHEN NOT MATCHED THEN INSERT VALUES (s.id, 1)"); r.Affected != 2 {
		t.Errorf("affected %d", r.Affected)
	}
	run(t, s, "BEGIN TRANSACTION")
	if r, err := s.Run(t.Context(), "SELECT * FROM t\nCOMMIT", 10); err != nil || !r.Truncated {
		t.Errorf("%v %+v", err, r)
	}
	if n := cellText(run(t, s, "SELECT @@TRANCOUNT").Rows[0][0]); n != "0" {
		t.Errorf("COMMIT did not run: %s", n)
	}
	runAll(t, c, "CREATE PROCEDURE p @n int AS\nBEGIN\n  UPDATE t SET x = 2 WHERE id <= @n;\n  SELECT @n AS n;\nEND\nGO\nDECLARE @a int = 3;\nEXEC p @a;")
	if n := cellText(run(t, s, "SELECT COUNT(*) FROM t WHERE x = 2").Rows[0][0]); n != "3" {
		t.Errorf("the procedure changed %s rows", n)
	}
	if _, err := s.Run(t.Context(), "SELECT 1\nFROM missing", 10); err == nil || err.Error() != "Invalid object name 'missing'. (line 2)\nError 208" && !strings.HasPrefix(err.Error(), "Invalid object name 'missing'.") {
		t.Errorf("got %v", err)
	}
	run(t, s, "SELECT TOP 5 * FROM t")
}

func TestVariantsHoldNumbersOrBytes(t *testing.T) {
	for text, isNumber := range map[string]bool{"1.50": true, "-7": true, "true": false, "null": false, "{}": false, `"a"`: false} {
		if _, ok := mssqlValue([]byte(text), "SQL_VARIANT").(json.Number); ok != isNumber {
			t.Errorf("%s is a number: %v", text, ok)
		}
	}
}

func TestSQLServerDesigner(t *testing.T) {
	c := sqlServer(t)
	s := c.Session()
	defer s.Close()
	runAll(t, c, `CREATE TABLE t (id int IDENTITY CONSTRAINT pk PRIMARY KEY NONCLUSTERED, s varchar(10) COLLATE Latin1_General_BIN NOT NULL CONSTRAINT df DEFAULT ('(a)'), n int NULL DEFAULT 1,
			twice AS (1 + 1), rv rowversion, CONSTRAINT uq UNIQUE (s));
		CREATE INDEX plain ON t (n);
		CREATE INDEX special ON t (id DESC);
		INSERT INTO t (s) VALUES ('x')`)
	def := change(t, c, "t", func(d *TableDef) {
		if column(d, "s").Default != "'(a)'" || column(d, "twice").Locked == "" || column(d, "rv").Locked == "" {
			t.Errorf("columns: %+v", d.Columns)
		}
		d.Indexes = d.Indexes[:len(d.Indexes)-2] // special and uq; only plain is left
		column(d, "id").Type = "bigint"
		column(d, "s").Type = "varchar(30)"
		column(d, "n").Nullable = false
	})
	if len(def.Indexes) != 1 || def.Indexes[0].Name != "plain" || def.pkName != "pk" || def.pkKind != "NONCLUSTERED" {
		t.Errorf("indexes: %+v, key %s %s", def.Indexes, def.pkName, def.pkKind)
	}
	if id, str := column(def, "id"), column(def, "s"); !id.AutoInc || id.Type != "bigint" || str.collation != "Latin1_General_BIN" || str.defaultName != "df" {
		t.Errorf("columns: %+v %+v", id, str)
	}
	def = change(t, c, "t", func(d *TableDef) { // a column with a default, and one with an odd name
		d.Columns = d.Columns[:2]
		d.Indexes = nil
		column(d, "s").Name = "a.b]'c"
	})
	if got := rowsJSON(t, run(t, s, "SELECT * FROM t")); got != `{ "id": 1, "a.b]'c": "x" }`+"\n" {
		t.Errorf("got %s", got)
	}
	want := throughJSON(t, *def)
	want.Columns[0].AutoInc = false
	if _, err := c.Plan(t.Context(), want); err == nil || !strings.Contains(err.Error(), "auto-increment") {
		t.Errorf("got %v", err)
	}
	want.ForeignKeys = []ForeignKey{{Columns: []string{"id"}, RefTable: "t", OnDelete: "RESTRICT"}}
	if _, err := c.Plan(t.Context(), want); err == nil || !strings.Contains(err.Error(), "NO ACTION") {
		t.Errorf("got %v", err)
	}
}

func TestSQLServerTransfers(t *testing.T) {
	c := sqlServer(t)
	s := c.Session()
	defer s.Close()
	path := filepath.Join(t.TempDir(), "x")

	// CSV keeps the values of an identity column, and NULLs next to binary data.
	runAll(t, c, "CREATE TABLE t (id int IDENTITY PRIMARY KEY, b varbinary(5), f float, o datetimeoffset, ok bit); INSERT INTO t VALUES (0x01, 0.1, '2024-02-29 23:59:59.1234567 +05:30', 1), (NULL, NULL, NULL, NULL); DELETE FROM t WHERE id = 0")
	before := run(t, s, "SELECT * FROM t")
	req := TransferRequest{Format: "csv", Schema: "dbo", Tables: []string{"t"}, EmptyAsNull: true}
	export(t, c, path, req)
	run(t, s, "DELETE FROM t WHERE 1 = 1")
	if err := c.Import(t.Context(), path, req, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if after := run(t, s, "SELECT * FROM t"); !reflect.DeepEqual(before.Rows, after.Rows) {
		t.Errorf("before %v\nafter %v", before.Rows, after.Rows)
	}

	// More rows than one INSERT takes.
	run(t, s, "INSERT INTO t (f) SELECT value FROM GENERATE_SERIES(1, 2500)")
	sql, _ := export(t, c, path, TransferRequest{Format: "sql"})
	if n := strings.Count(sql, "INSERT INTO"); n != 3 {
		t.Errorf("%d INSERTs", n)
	}
	run(t, s, "DROP TABLE t")
	if err := c.Import(t.Context(), path, TransferRequest{Format: "sql"}, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if n := cellText(run(t, s, "SELECT COUNT(*) FROM t").Rows[0][0]); n != "2502" {
		t.Errorf("%s rows", n)
	}

	for script, want := range map[string]string{
		"CREATE TABLE left_open (x int)\nBEGIN TRAN": "does not end",
		"CREATE TABLE ended (x int)\nCOMMIT":         "ended the transaction",
	} {
		if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.Import(t.Context(), path, TransferRequest{Format: "sql"}, func(int64) {}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v", script, err)
		}
	}
	if _, err := s.Run(t.Context(), "SELECT * FROM left_open", 1); err == nil {
		t.Error("the open transaction was kept")
	}
}
