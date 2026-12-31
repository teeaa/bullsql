package db

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// SQLite and DuckDB tests always run. The others need `task test:db`, which starts the
// databases in docker-compose.yml.
var servers = map[string]Connection{
	"postgres":  {Engine: Postgres, Host: "127.0.0.1", Port: 54329, User: "postgres", TLS: "prefer"},
	"mysql":     {Engine: MySQL, Host: "127.0.0.1", Port: 33069, User: "root", TLS: "prefer"},
	"mariadb":   {Engine: MySQL, Host: "127.0.0.1", Port: 33079, User: "root", TLS: "disable"},
	"sqlserver": {Engine: SQLServer, Host: "127.0.0.1", Port: 14339, User: "sa", TLS: "prefer"},
}

// files need no server. The names hold characters that need escaping in a URL.
var files = map[string]Connection{
	"sqlite": {Engine: SQLite, File: "a b?#%.db"},
	"duckdb": {Engine: DuckDB, File: "a b#+&.duckdb"},
}

func open(t *testing.T, c Connection) *sqlConn {
	t.Helper()
	conn, err := Open(t.Context(), c, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn.(*sqlConn)
}

// fresh returns connections to n new, empty databases.
func fresh(t *testing.T, name string, n int) []*sqlConn {
	t.Helper()
	var out []*sqlConn
	for i := range n {
		if file, ok := files[name]; ok {
			file.File = filepath.Join(t.TempDir(), file.File)
			if err := os.WriteFile(file.File, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			out = append(out, open(t, file))
			continue
		}
		c := servers[name]
		admin := open(t, c)
		c.Database = fmt.Sprintf("t%d_%d", time.Now().UnixNano(), i)
		if _, err := admin.db.Exec("CREATE DATABASE " + c.Database); err != nil {
			t.Fatal(err)
		}
		if c.Engine == SQLServer { // or reading would wait for the transactions of other sessions
			if _, err := admin.db.Exec("ALTER DATABASE " + c.Database + " SET READ_COMMITTED_SNAPSHOT ON"); err != nil {
				t.Fatal(err)
			}
		}
		conn := open(t, c)
		t.Cleanup(func() {
			conn.Close()
			if _, err := admin.db.Exec("DROP DATABASE " + c.Database); err != nil {
				t.Error(err)
			}
		})
		out = append(out, conn)
	}
	return out
}

func eachEngine(t *testing.T, test func(t *testing.T, name string)) {
	for _, name := range []string{"sqlite", "duckdb", "postgres", "mysql", "mariadb", "sqlserver"} {
		t.Run(name, func(t *testing.T) {
			if _, file := files[name]; !file && os.Getenv("BULLSQL_TEST_DB") == "" {
				t.Skip("run with task test:db")
			}
			t.Parallel()
			test(t, name)
		})
	}
}

func run(t *testing.T, s Session, sql string) *Result {
	t.Helper()
	r, err := s.Run(t.Context(), sql, 1000)
	if err != nil {
		t.Fatalf("%s\n%v", sql, err)
	}
	return r
}

func runAll(t *testing.T, c *sqlConn, script string) {
	t.Helper()
	s := c.Session()
	defer s.Close()
	for _, stmt := range Split(c.engine, script) {
		run(t, s, stmt.Text)
	}
}

func rowsJSON(t *testing.T, r *Result) string {
	t.Helper()
	out, err := r.JSON(false)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	dec := json.NewDecoder(strings.NewReader(out))
	var rows []json.RawMessage
	if err := dec.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		b.WriteString(strings.Join(strings.Fields(string(row)), " ") + "\n")
	}
	return b.String()
}

func TestSessionKeepsStateAndLimits(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		fill := "INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 900) SELECT i FROM n"
		if c.engine == SQLServer {
			fill = "INSERT INTO t SELECT value FROM GENERATE_SERIES(1, 900)"
		}
		runAll(t, c, "CREATE TABLE t (id INT PRIMARY KEY); "+fill)
		a, b := c.Session(), c.Session()
		defer b.Close()

		run(t, a, c.dialect.begin())
		if r := run(t, a, "DELETE FROM t WHERE id > 800"); r.Affected != 100 || len(r.Columns) != 0 {
			t.Errorf("affected %d, columns %v", r.Affected, r.Columns)
		}
		count := func(s Session) string { return cellText(run(t, s, "SELECT count(*) FROM t").Rows[0][0]) }
		if count(a) != "800" || count(b) != "900" {
			t.Errorf("transaction leaked: %s, %s", count(a), count(b))
		}
		r, err := a.Run(t.Context(), "SELECT id FROM t ORDER BY id -- note", 10)
		if err != nil || len(r.Rows) != 10 || !r.Truncated {
			t.Fatalf("limit: %v, %+v", err, r)
		}
		if count(a) != "800" {
			t.Error("a limited query ended the transaction")
		}
		if r, err := a.Run(t.Context(), "SELECT id FROM t WHERE id <= 10", 10); err != nil || len(r.Rows) != 10 || r.Truncated {
			t.Errorf("exactly the limit: %v, truncated %v", err, r.Truncated)
		}
		a.Close() // closing a tab rolls back
		if count(b) != "900" {
			t.Error("the open transaction was not rolled back")
		}

		if _, err := b.Run(t.Context(), "SELECT nope FROM t", 10); err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("error: %v", err)
		}
		req := BrowseRequest{Schema: schemaName(c), Table: "t", Limit: 5, Offset: 895}
		if r, err := b.Browse(t.Context(), req); err != nil || len(r.Rows) != 5 || r.Truncated || cellText(r.Rows[4][0]) != "900" {
			t.Errorf("last page: %v %+v", err, r)
		}
		req.OrderBy, req.Desc, req.Offset = "id", true, 0
		if r, err := b.Browse(t.Context(), req); err != nil || !r.Truncated || cellText(r.Rows[0][0]) != "900" {
			t.Errorf("sorted: %v %+v", err, r)
		}
		req.Limit = 0
		if r, err := b.Browse(t.Context(), req); err != nil || len(r.Rows) != 900 || r.Truncated || cellText(r.Rows[0][0]) != "900" {
			t.Errorf("no limit: %v %+v", err, r)
		}
	})
}

func TestPagesFollowTheOrderOfTheKey(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		if name == "duckdb" {
			t.Skip("it never sorts by an index, so the order makes no difference")
		}
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE t (a INT, b INT, c INT, PRIMARY KEY (c, a, b))")
		s := c.Session().(*sqlSession)
		defer s.Close()
		for _, schema := range []string{schemaName(c), ""} {
			if keys, err := s.primaryKey(t.Context(), schema, "t"); err != nil || strings.Join(keys, ",") != "c,a,b" {
				t.Errorf("schema %q: %v %v", schema, keys, err)
			}
		}
	})
}

func TestPagesNeitherRepeatNorSkipRows(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		// The rows are not stored in the order of the key, or it would seem to work without one.
		runAll(t, c, `CREATE TABLE t (a INT, b INT, same INT, PRIMARY KEY (a, b));
			INSERT INTO t VALUES (2, 1, 7), (1, 3, 7), (2, 3, 7), (1, 1, 7), (2, 2, 7), (1, 2, 7), (0, 0, 8)`)
		s := c.Session() // Schema was not called, as when tabs are restored
		defer s.Close()
		for _, tc := range []struct {
			orderBy string
			desc    bool
			want    string
		}{
			{"", false, "00 11 12 13 21 22 23 "},
			{"same", false, "11 12 13 21 22 23 00 "},
			{"same", true, "00 23 22 21 13 12 11 "},
			{"a", false, "00 11 12 13 21 22 23 "}, // SQL Server refuses to sort by a column twice
			{"b", true, "23 13 22 12 21 11 00 "},
		} {
			got := ""
			for offset := 0; offset < 7; offset += 2 {
				r, err := s.Browse(t.Context(), BrowseRequest{Schema: schemaName(c), Table: "t", OrderBy: tc.orderBy, Desc: tc.desc, Limit: 2, Offset: offset})
				if err != nil {
					t.Fatal(err)
				}
				for _, row := range r.Rows {
					got += cellText(row[0]) + cellText(row[1]) + " "
				}
			}
			if got != tc.want {
				t.Errorf("sorted by %q, descending %v: got %s, want %s", tc.orderBy, tc.desc, got, tc.want)
			}
		}
		run(t, s, "CREATE VIEW v AS SELECT b, same FROM t") // has no key
		for _, orderBy := range []string{"", "same"} {
			if r, err := s.Browse(t.Context(), BrowseRequest{Schema: schemaName(c), Table: "v", OrderBy: orderBy, Limit: 2}); err != nil || len(r.Rows) != 2 {
				t.Errorf("a view sorted by %q: %v %+v", orderBy, err, r)
			}
		}
	})
}

func TestCommitNeverHidesARollback(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE t (id INT)")
		ends := []string{"COMMIT"}
		answersRollback := c.engine == Postgres || c.engine == DuckDB
		if c.engine == DuckDB {
			ends = append(ends, "END", "/* a /* b */ c */ commit")
		}
		if c.engine == Postgres {
			ends = append(ends, "END", "/* a /* b */ c */ commit work", "PREPARE TRANSACTION 'x'")
		}
		for _, end := range ends {
			s := c.Session()
			defer s.Close()
			run(t, s, c.dialect.begin())
			run(t, s, "INSERT INTO t VALUES (1)")
			if _, err := s.Run(t.Context(), "SELECT * FROM missing", 0); err == nil {
				t.Fatal("a missing table was found")
			}
			_, err := s.Run(t.Context(), end, 0)
			saved := cellText(run(t, s, "SELECT count(*) FROM t").Rows[0][0]) != "0"
			if saved == (err != nil) {
				t.Errorf("%s: saved %v, but the error is %v", end, saved, err)
			}
			if answersRollback && (err == nil || !strings.Contains(err.Error(), "was rolled back")) {
				t.Errorf("%s: %v", end, err)
			}
			// A rollback that was asked for is no error.
			run(t, s, c.dialect.begin())
			if _, err := s.Run(t.Context(), "SELECT * FROM missing", 0); err == nil {
				t.Fatal("a missing table was found")
			}
			run(t, s, "ROLLBACK")
		}
	})
}

func schemaName(c *sqlConn) string {
	switch c.engine {
	case Postgres:
		return "public"
	case SQLite, DuckDB:
		return "main"
	case SQLServer:
		return "dbo"
	}
	return c.database
}

func TestCancelStopsTheQueryAndKeepsTheSession(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		s := c.Session()
		defer s.Close()
		create, mine := "CREATE TEMPORARY TABLE ", "mine"
		if c.engine == SQLServer {
			create, mine = "CREATE TABLE ", "#mine"
		}
		run(t, s, create+mine+" (x INT)")
		slow := map[string]string{
			Postgres:  "SELECT pg_sleep(20)",
			MySQL:     "SELECT count(*) FROM information_schema.collations a, information_schema.collations b, information_schema.collations c, information_schema.collations slow_query",
			SQLite:    "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT max(i) FROM n",
			SQLServer: "WAITFOR DELAY '00:00:20'",
			DuckDB:    "SELECT count(*) FROM range(1000000) a, range(1000000) b WHERE a.range + b.range = 7",
		}[c.engine]
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		started := time.Now()
		_, err := s.Run(ctx, slow, 10)
		if err == nil || !strings.HasPrefix(err.Error(), "Cancelled.") {
			t.Fatalf("got %v", err)
		}
		if took := time.Since(started); took > 4*time.Second {
			t.Errorf("took %s", took)
		}
		run(t, s, "SELECT * FROM "+mine) // still the same session
		if c.engine == MySQL {
			if n := run(t, s, "SELECT count(*) FROM information_schema.processlist WHERE info LIKE '%slow_query%' AND id <> CONNECTION_ID()"); cellText(n.Rows[0][0]) != "0" {
				t.Error("the query still runs on the server")
			}
		}
	})
}

func TestLostSessionIsReported(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	c := fresh(t, "postgres", 1)[0]
	s := c.Session()
	defer s.Close()
	pid := cellText(run(t, s, "SELECT pg_backend_pid()").Rows[0][0])
	runAll(t, c, "SELECT pg_terminate_backend("+pid+")")
	if _, err := s.Run(t.Context(), "SELECT 1", 1); err == nil || !strings.Contains(err.Error(), "session was closed") {
		t.Errorf("got %v", err)
	}
	run(t, s, "SELECT 1")
}

// awkward holds values that exports and result grids tend to damage.
var awkward = map[string]string{
	Postgres: `
CREATE SCHEMA "Odd Schema";
CREATE TYPE mood AS ENUM ('sad', 'it''s ok');
CREATE TABLE parent (a int, b text, PRIMARY KEY (a, b));
INSERT INTO parent VALUES (1, 'x'), (2, 'y;''\');
CREATE SEQUENCE shared START 500 INCREMENT 5;
CREATE TABLE "Odd Schema"."Weird ""Name" (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, n serial, big bigint, num numeric(40,20), f float8, r real, t text DEFAULT 'a''b', b bytea, j jsonb, js json,
  arr text[], d date, ts timestamptz, iv interval, m mood DEFAULT 'sad', u uuid, bits bit(3), ok boolean NOT NULL DEFAULT true, sh int DEFAULT nextval('shared'),
  twice bigint GENERATED ALWAYS AS (big * 2) STORED, pa int, pb text, r4 int4range,
  CONSTRAINT "small n" CHECK (n < 1000), FOREIGN KEY (pa, pb) REFERENCES parent ON DELETE CASCADE);
INSERT INTO "Odd Schema"."Weird ""Name" (big, num, f, r, t, b, j, js, arr, d, ts, iv, m, u, bits, ok, pa, pb, r4) VALUES
 (4611686018427387903, 12345678901234567890.12345678901234567890, 0.1, 0.1, E'tab\tnl\n''q'' \\ ;-- /* $$ 😀', '\x00ff27', '{"a": [1, null, "é"]}', '{ "k":1 }', ARRAY['a,b', NULL, '"q"'], 'infinity', '2024-02-29 23:59:59.123456+05:30', '1 mon -2 days', 'it''s ok', 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', B'101', false, 2, E'y;''\\', '[1,5)'),
 (NULL, 'NaN', '-Infinity', NULL, '', '', 'null', NULL, '{}', '0044-03-15 BC', NULL, NULL, 'sad', NULL, NULL, true, NULL, NULL, 'empty');
CREATE UNIQUE INDEX odd_ix ON "Odd Schema"."Weird ""Name" (lower(t), big DESC) WHERE ok;
CREATE TABLE parts (k int, v text) PARTITION BY LIST (k);
CREATE TABLE parts_1 PARTITION OF parts FOR VALUES IN (1);
CREATE INDEX ON parts (v);
INSERT INTO parts VALUES (1, 'in a partition');
CREATE VIEW v AS SELECT 1;`,
	MySQL: `
CREATE TABLE parent (a INT, b VARCHAR(20), PRIMARY KEY (a, b));
INSERT INTO parent VALUES (1, 'x'), (2, 'y;''\\');
CREATE TABLE ` + "`weird ``name`" + ` (
  id BIGINT AUTO_INCREMENT PRIMARY KEY, big BIGINT UNSIGNED, num DECIMAL(40,20), f DOUBLE, r FLOAT, t TEXT, v VARCHAR(50) DEFAULT 'a''b' COMMENT 'it''s', b BLOB, vb VARBINARY(10), j JSON,
  d DATE, ts TIMESTAMP(6) NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6), dt DATETIME(3), tm TIME, m ENUM('sad','it''s ok'), bits BIT(12), ok BOOLEAN NOT NULL DEFAULT 1,
  twice DOUBLE GENERATED ALWAYS AS (f * 2) STORED, pa INT, pb VARCHAR(20), g POINT,
  KEY pre (t(10)), CONSTRAINT fk FOREIGN KEY (pa, pb) REFERENCES parent (a, b) ON DELETE CASCADE);
INSERT INTO ` + "`weird ``name`" + ` (id, big, num, f, r, t, v, b, vb, j, d, ts, dt, tm, m, bits, ok, pa, pb, g) VALUES
 (7, 18446744073709551615, 12345678901234567890.12345678901234567890, 0.1, 16777217.5, 'tab\tnl\n''q'' \\ ;-- /* # 😀', 'é', 0x00ff27, 0x00, '{"a": [1, null, "é"]}', '2024-02-29', '2024-02-29 23:59:59.123456', '2024-01-01 00:00:00.120', '-12:30:00', 'it''s ok', b'100000000001', 0, 2, 'y;''\\', ST_GeomFromText('POINT(1 2)')),
 (8, NULL, NULL, NULL, 0.1, '', NULL, '', NULL, NULL, NULL, NULL, NULL, NULL, NULL, b'0', 1, NULL, NULL, NULL);
CREATE VIEW v AS SELECT 1;`,
	SQLite: `
CREATE TABLE parent (a INT, b TEXT, PRIMARY KEY (a, b));
INSERT INTO parent VALUES (1, 'x'), (2, 'y;''\');
CREATE TABLE "weird ""name" (id INTEGER PRIMARY KEY AUTOINCREMENT, big BIGINT, f REAL, t TEXT DEFAULT 'a''b', b BLOB, d DATE, dt DATETIME, any_, twice AS (f * 2), pa INT, pb TEXT,
  FOREIGN KEY (pa, pb) REFERENCES parent ON DELETE CASCADE);
INSERT INTO "weird ""name" (id, big, f, t, b, d, dt, any_, pa, pb) VALUES
 (7, 9223372036854775807, 0.1, 'nl
''q'' \ ;-- /* 😀', x'00ff27', '2024-02-29', '2024-02-29T23:59:59.120Z', 'nul' || char(0) || 'inside', 2, 'y;''\'),
 (99, NULL, 1e300, '', x'', 'not a date', 1700000000, 1.5, NULL, NULL);
DELETE FROM "weird ""name" WHERE id = 99;
INSERT INTO "weird ""name" (id, f, any_) VALUES (8, -0.5, x'01');
CREATE INDEX odd_ix ON "weird ""name" (lower(t), big DESC) WHERE f > 0;
CREATE TABLE log (x);
CREATE TRIGGER trg AFTER INSERT ON parent BEGIN INSERT INTO log VALUES (CASE WHEN new.a > 1 THEN 'big;' ELSE 'small' END); END;
CREATE VIEW v AS SELECT * FROM log;`,
	DuckDB: `
CREATE SCHEMA "Odd Schema";
CREATE TYPE mood AS ENUM ('sad', 'it''s ok');
CREATE TABLE parent (a INT, b TEXT, PRIMARY KEY (a, b));
INSERT INTO parent VALUES (1, 'x'), (2, 'y;''\');
CREATE SEQUENCE shared START 500 INCREMENT 5;
CREATE TABLE "Odd Schema".zone (a INT, b TEXT, PRIMARY KEY (a, b));
INSERT INTO "Odd Schema".zone FROM parent;
CREATE TABLE "Odd Schema"."Weird ""Name" (
  id BIGINT DEFAULT nextval('shared') PRIMARY KEY, big HUGEINT, ub UBIGINT, num DECIMAL(38,20), f DOUBLE, r FLOAT, t TEXT DEFAULT 'a''b', b BLOB, j JSON, ok BOOLEAN NOT NULL DEFAULT true,
  arr TEXT[], st STRUCT(x INT, "Y z" BLOB[]), mp MAP(TEXT, DECIMAL(3,1)), d DATE, ts TIMESTAMP, tz TIMESTAMPTZ, tm TIME, iv INTERVAL, m mood DEFAULT 'sad', u UUID, bits BIT,
  twice AS (f * 2), pa INT, pb TEXT, CONSTRAINT "small f" CHECK (f < 1000), FOREIGN KEY (pa, pb) REFERENCES "Odd Schema".zone (a, b));
INSERT INTO "Odd Schema"."Weird ""Name" (big, ub, num, f, r, t, b, j, ok, arr, st, mp, d, ts, tz, tm, iv, m, u, bits, pa, pb) VALUES
 (170141183460469231731687303715884105727, 18446744073709551615, 123456789012345678.12345678901234567890, 0.1, 0.1, E'tab\tnl\n''q'' \\ ;-- /* $$ 😀' || chr(0) || '\x', from_hex('00ff27'), '{"a": [1, null, "é"]}', false,
  ['a,b', NULL, '"q"', 'it''s'], {'x': 1, 'Y z': [from_hex('00ff')]}, MAP {'k''1': 1.5}, 'infinity', '2024-02-29 23:59:59.123456', '2024-02-29 23:59:59.123456+05:30', '12:30:00.5', '1 mon -2 days', 'it''s ok', 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', '101', 2, 'y;''\'),
 (NULL, NULL, NULL, '-inf', 'nan', '', '', NULL, true, [], NULL, NULL, '0044-03-15 (BC)', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL);
CREATE UNIQUE INDEX odd_ix ON "Odd Schema"."Weird ""Name" (lower(t), big);
CREATE INDEX plain ON parent (b, a);
CREATE VIEW v AS SELECT 1 AS x;
CREATE MACRO twice(a) AS a * 2;`,
	SQLServer: `
CREATE SCHEMA [Odd Schema];
GO
CREATE SEQUENCE shared AS int START WITH 500 INCREMENT BY 5;
CREATE TYPE Phone FROM varchar(20);
CREATE TABLE parent (a int, b nvarchar(20), PRIMARY KEY (a, b));
INSERT INTO parent VALUES (1, 'x'), (2, 'y;''\');
CREATE TABLE versions (n int, rv rowversion);
INSERT INTO versions (n) VALUES (1);
CREATE TABLE emptied (id int IDENTITY, x int UNIQUE);
INSERT INTO emptied (x) VALUES (1), (2);
DELETE FROM emptied WHERE 1 = 1;
CREATE TABLE [Odd Schema].[weird ]]name] (
  id bigint IDENTITY(7, 2) CONSTRAINT [pk ]]odd] PRIMARY KEY NONCLUSTERED, big bigint, num decimal(38,20), f float, r real, t nvarchar(max) CONSTRAINT [d t] DEFAULT 'a''b', old varchar(20) COLLATE Cyrillic_General_CI_AS,
  b varbinary(max), fixed binary(3), x xml, u uniqueidentifier, m money, d date, dt datetime, dt2 datetime2, o datetimeoffset(3), tm time(0), ok bit NOT NULL DEFAULT 1, sh int DEFAULT NEXT VALUE FOR shared,
  phone Phone, h hierarchyid, twice AS (f * 2) PERSISTED, pa int, pb nvarchar(20), va sql_variant,
  CONSTRAINT [small f] CHECK (f < 1000), FOREIGN KEY (pa, pb) REFERENCES parent ON DELETE CASCADE);
INSERT INTO [Odd Schema].[weird ]]name] (big, num, f, r, t, old, b, fixed, x, u, m, d, dt, dt2, o, tm, ok, phone, h, pa, pb) VALUES
 (9223372036854775807, 123456789012345678.12345678901234567890, 0.1, 0.1, N'tab	nl
''q'' ＇ \ ;-- /* [😀' + NCHAR(0) + N'\' + NCHAR(10) + N'x\' + NCHAR(13) + NCHAR(10) + N'GO' + NCHAR(10), N'Привет', 0x00ff27, 0x01, N'<a> <b>it''s</b></a>', 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', -0.0005,
  '2024-02-29', '2024-02-29T23:59:59.120', '2024-02-29 23:59:59.1234567', '2024-02-29 23:59:59.123 +05:30', '23:59:59', 0, '555', '/1/2/', 2, N'y;''\'),
 (NULL, NULL, -1.2345678901234567e300, NULL, '', NULL, 0x, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, 1, NULL, NULL, NULL, NULL);
CREATE UNIQUE INDEX odd_ix ON [Odd Schema].[weird ]]name] (dt DESC, big) INCLUDE (d) WHERE ok = 1;
CREATE CLUSTERED INDEX heap_no_more ON [Odd Schema].[weird ]]name] (d);
ALTER TABLE [Odd Schema].[weird ]]name] NOCHECK CONSTRAINT [small f];
GO
CREATE VIEW v AS SELECT 1 AS x;`,
}

var dateLine = regexp.MustCompile(`(?m)^-- BullSQL export.*$`)

func export(t *testing.T, c *sqlConn, path string, req TransferRequest) (string, []string) {
	t.Helper()
	notes, err := c.Export(t.Context(), path, req, func(int64) {})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return dateLine.ReplaceAllString(string(data), ""), notes
}

func TestExportImportRoundTrip(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		dbs := fresh(t, name, 2)
		from, to := dbs[0], dbs[1]
		runAll(t, from, awkward[from.engine])
		dir := t.TempDir()
		req := TransferRequest{Format: "sql"}
		first, notes := export(t, from, filepath.Join(dir, "1.sql"), req)
		again, skipped := "CREATE VIEW v AS SELECT 1 AS x", "views: v" // what the file leaves out
		switch from.engine {
		case SQLite:
			again, skipped = "", ""
		case DuckDB:
			again, skipped = "CREATE MACRO twice(a) AS a * 2", "macros: twice"
		}
		if !strings.Contains(strings.Join(notes, "\n"), skipped) {
			t.Errorf("%s was not reported as skipped: %q", skipped, notes)
		}
		if err := to.Import(t.Context(), filepath.Join(dir, "1.sql"), req, func(int64) {}); err != nil {
			t.Fatalf("%v\n%s", err, first)
		}
		runAll(t, to, again) // so that the headers match
		second, _ := export(t, to, filepath.Join(dir, "2.sql"), req)
		if from.engine == Postgres { // partitions became plain tables
			first = regexp.MustCompile(`(?m)^-- Not included: partitions.*\n`).ReplaceAllString(first, "")
		}
		if from.engine == SQLServer { // columns got the types that those are based on
			first = regexp.MustCompile(`(?m)^-- Not included: user-defined types.*\n`).ReplaceAllString(first, "")
		}
		if first != second {
			t.Errorf("the copy differs\n--- first\n%s\n--- second\n%s", first, second)
		}
		tables := []string{"parent", map[string]string{Postgres: `"Odd Schema"."Weird ""Name"`, MySQL: "`weird ``name`", SQLite: `"weird ""name"`, DuckDB: `"Odd Schema"."Weird ""Name"`, SQLServer: "[Odd Schema].[weird ]]name]"}[from.engine]}
		a, b := from.Session(), to.Session()
		defer a.Close()
		defer b.Close()
		for _, table := range tables {
			x, y := run(t, a, "SELECT * FROM "+table), run(t, b, "SELECT * FROM "+table)
			if len(x.Rows) != 2 || !reflect.DeepEqual(x.Rows, y.Rows) {
				t.Errorf("%s differs:\n%s\n%s", table, rowsJSON(t, x), rowsJSON(t, y))
			}
		}
	})
}

// What a table needs from another schema has to be in the file, and its numbers have to go on.
func TestExportingOneTableBringsWhatItNeeds(t *testing.T) {
	scripts := map[string][2]string{ // the schema of the table, and what makes it
		"duckdb":   {"other", `CREATE SCHEMA other; CREATE TYPE mood AS ENUM ('a'); CREATE SEQUENCE other."od d" START 5; CREATE TABLE other.t (id INT DEFAULT nextval('other."od d"'), m mood)`},
		"postgres": {"public", `CREATE SCHEMA other; CREATE SCHEMA types; CREATE TYPE types.mood AS ENUM ('a'); CREATE SEQUENCE other."od d" START 5; CREATE TABLE t (id INT DEFAULT nextval('other."od d"'), m types.mood)`},
	}
	eachEngine(t, func(t *testing.T, name string) {
		script, ok := scripts[name]
		if !ok {
			return
		}
		dbs := fresh(t, name, 2)
		insert := "INSERT INTO " + dbs[0].table(script[0], "t") + " (m) VALUES ('a')"
		runAll(t, dbs[0], script[1]+";"+insert+";"+insert)
		path, req := filepath.Join(t.TempDir(), "x.sql"), TransferRequest{Format: "sql", Schema: script[0], Tables: []string{"t"}}
		file, _ := export(t, dbs[0], path, req)
		if err := dbs[1].Import(t.Context(), path, req, func(int64) {}); err != nil {
			t.Fatalf("%v\n%s", err, file)
		}
		runAll(t, dbs[1], insert)
		s := dbs[1].Session()
		defer s.Close()
		if got := rowsJSON(t, run(t, s, "SELECT id FROM "+dbs[1].table(script[0], "t")+" ORDER BY id")); got != "{ \"id\": 5 }\n{ \"id\": 6 }\n{ \"id\": 7 }\n" {
			t.Errorf("got %s\n%s", got, file)
		}
	})
}

func TestResultsShowExactValues(t *testing.T) {
	want := map[string][]string{
		Postgres: {`"big": 4611686018427387903`, `"num": 12345678901234567890.12345678901234567890`, `"b": "0x00ff27"`, `"j": { "a": [ 1, null, "é" ] }`, `"d": "infinity"`, `"num": "NaN"`, `"ok": false`, `"f": "-Infinity"`},
		MySQL:    {`"big": 18446744073709551615`, `"num": 12345678901234567890.12345678901234567890`, `"b": "0x00ff27"`, `"ts": "2024-02-29 23:59:59.123456"`, `"r": 0.1`, `"bits": "0x0801"`, `"t": ""`, `"v": null`},
		SQLServer: {`"big": 9223372036854775807`, `"num": 123456789012345678.12345678901234567890`, `"f": 0.1`, `"r": 0.1`, `"b": "0x00ff27"`, `"u": "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"`, `"m": -0.0005`, `"d": "2024-02-29"`,
			`"dt": "2024-02-29T23:59:59.12"`, `"dt2": "2024-02-29 23:59:59.1234567"`, `"o": "2024-02-29 23:59:59.123 +05:30"`, `"tm": "23:59:59"`, `"ok": false`, `"t": ""`},
		DuckDB: {`"big": 170141183460469231731687303715884105727`, `"ub": 18446744073709551615`, `"num": 123456789012345678.12345678901234567890`, `"f": 0.1`, `"r": 0.1`, `"f": "-Inf"`, `"b": "0x00ff27"`, `"j": { "a": [ 1, null, "é" ] }`,
			`"ok": false`, `"d": "infinity"`, `"d": "0044-03-15 (BC)"`, `"ts": "2024-02-29 23:59:59.123456"`, `"tz": "2024-02-29 18:29:59.123456+00"`, `"tm": "12:30:00.5"`, `"u": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"`, `"bits": "101"`, `"t": ""`, `"ub": null`},
		SQLite: {`"big": 9223372036854775807`, `"f": 0.1`, `"b": "0x00ff27"`, `"d": "2024-02-29"`, `"dt": "2024-02-29T23:59:59.120Z"`, `"twice": 0.2`},
	}
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		s := c.Session()
		defer s.Close()
		switch c.engine {
		case MySQL:
			run(t, s, "SET time_zone = '+00:00'")
		case DuckDB:
			run(t, s, "SET TimeZone = 'UTC'")
		}
		for _, stmt := range Split(c.engine, awkward[c.engine]) {
			run(t, s, stmt.Text)
		}
		table := map[string]string{Postgres: `"Odd Schema"."Weird ""Name"`, MySQL: "`weird ``name`", SQLite: `"weird ""name"`, DuckDB: `"Odd Schema"."Weird ""Name"`, SQLServer: "[Odd Schema].[weird ]]name]"}[c.engine]
		got := rowsJSON(t, run(t, s, "SELECT * FROM "+table+" ORDER BY id"))
		for _, part := range want[c.engine] {
			if !strings.Contains(got, part) {
				t.Errorf("missing %s in\n%s", part, got)
			}
		}
	})
}

func TestImportFailures(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		path := filepath.Join(t.TempDir(), "x.sql")
		imp := func(content string, req TransferRequest) error {
			t.Helper()
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			return c.Import(t.Context(), path, req, func(int64) {})
		}
		s := c.Session()
		defer s.Close()

		err := imp(c.dialect.begin()+"; CREATE TABLE half (id INT); COMMIT; INSERT INTO half VALUES (1); INSERT INTO missing VALUES (1);", TransferRequest{Format: "sql"})
		if err == nil || !strings.Contains(err.Error(), "Statement 5 failed") {
			t.Errorf("got %v", err)
		}
		_, err = s.Run(t.Context(), "SELECT * FROM half", 1)
		if rolledBack := err != nil; rolledBack != (c.engine != MySQL) {
			t.Errorf("rolled back: %v", rolledBack)
		}

		if err := imp("INSERT INTO missing VALUES (1);", TransferRequest{Format: "sql"}); err == nil || !strings.HasSuffix(err.Error(), "\n\nNothing was imported.") {
			t.Errorf("the first statement failed: got %v", err)
		}

		run(t, s, "CREATE TABLE people (id INT PRIMARY KEY, name VARCHAR(20), born DATE, note VARCHAR(20))")
		req := TransferRequest{Format: "csv", Schema: schemaName(c), Tables: []string{"people"}, EmptyAsNull: true}
		if err := imp("\uFEFFID,name,born\n1,\"Ann, \"\"A\"\"\",2001-02-03\n2,,\n", req); err != nil {
			t.Fatal(err)
		}
		want := `{ "id": 1, "name": "Ann, \"A\"", "born": "2001-02-03" }` + "\n" + `{ "id": 2, "name": null, "born": null }` + "\n"
		if got := rowsJSON(t, run(t, s, "SELECT id, name, born FROM people ORDER BY id")); got != want {
			t.Errorf("csv import: %s", got)
		}
		if err := imp("id,name\n3,c\n1,duplicate\n", req); err == nil || !strings.HasPrefix(err.Error(), "Rows 1 to 2: ") || !strings.HasSuffix(err.Error(), "\nNothing was imported.") {
			t.Errorf("got %v", err)
		}
		if err := imp("id,nope\n3,c\n", req); err == nil || !strings.HasPrefix(err.Error(), `The table has no column named "nope". `) {
			t.Errorf("got %v", err)
		}
		if n := cellText(run(t, s, "SELECT count(*) FROM people").Rows[0][0]); n != "2" {
			t.Errorf("%s rows after failed imports", n)
		}
		csv, _ := export(t, c, filepath.Join(t.TempDir(), "x.csv"), req)
		if want := "id,name,born,note\n1,\"Ann, \"\"A\"\"\",2001-02-03,\n2,,,\n"; csv != want {
			t.Errorf("csv export: %q", csv)
		}
	})
}

func TestAppliedBefore(t *testing.T) {
	for n, want := range map[int64]string{
		0: "Nothing was imported.",
		1: "The statement before it was already applied, because this database cannot undo it.",
		2: "The 2 statements before it were already applied, because this database cannot undo them.",
	} {
		if got := appliedBefore(n); got != want {
			t.Errorf("%d: got %q", n, got)
		}
	}
}

func TestFailedExportKeepsTheOldFile(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	path := filepath.Join(t.TempDir(), "keep.csv")
	os.WriteFile(path, []byte("old"), 0o600)
	if _, err := c.Export(t.Context(), path, TransferRequest{Format: "csv", Schema: "main", Tables: []string{"missing"}}, func(int64) {}); err == nil {
		t.Fatal("expected an error")
	}
	left, _ := os.ReadDir(filepath.Dir(path))
	if data, _ := os.ReadFile(path); string(data) != "old" || len(left) != 1 {
		t.Errorf("%q, %d files", data, len(left))
	}
}

func TestResultJSONAndCSV(t *testing.T) {
	r := &Result{Columns: []Column{{Name: "id"}, {Name: "id"}, {Name: "id_2"}, {Name: "x"}},
		Rows: [][]any{{json.Number("9007199254740993"), "<a>", nil, []byte{1}}, {int64(2), true, 0.5, json.RawMessage(`{"b":1}`)}}}
	first, err := r.Pick([]int{0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	one, err := first.JSON(true)
	if want := "{\n  \"id\": 9007199254740993,\n  \"id_3\": \"<a>\",\n  \"id_2\": null,\n  \"x\": \"0x01\"\n}"; err != nil || one != want {
		t.Errorf("%v\n%s", err, one)
	}
	if all, _ := r.JSON(false); !strings.HasPrefix(all, "[") || !json.Valid([]byte(all)) {
		t.Error(all)
	}
	for _, bad := range [][2][]int{{{5}, nil}, {nil, {4}}, {{-1}, {0}}} {
		if _, err := r.Pick(bad[0], bad[1]); err == nil {
			t.Errorf("%v: expected an error", bad)
		}
	}
	var part strings.Builder
	if p, err := r.Pick([]int{1}, []int{3, 0}); err != nil || p.CSV(&part) != nil || part.String() != "x,id\n\"{\"\"b\"\":1}\",2\n" {
		t.Errorf("%v %q", err, part.String())
	}
	var b strings.Builder
	if err := r.CSV(&b); err != nil || b.String() != "id,id,id_2,x\n9007199254740993,<a>,,0x01\n2,true,0.5,\"{\"\"b\"\":1}\"\n" {
		t.Errorf("%v %q", err, b.String())
	}
}

func TestOpen(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.sqlite")
	for name, c := range map[string]Connection{
		"unknown engine": {Engine: "oracle"},
		"missing file":   {Engine: SQLite, File: missing},
		"folder":         {Engine: SQLite, File: t.TempDir()},
		"missing DuckDB": {Engine: DuckDB, File: missing},
	} {
		if _, err := Open(t.Context(), c, ""); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("opening a missing file created it")
	}
}

func TestSchema(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE pair (a INT, b INT, note VARCHAR(20), PRIMARY KEY (a, b)); CREATE VIEW seen AS SELECT note FROM pair")
		schemas, err := c.Schema(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(schemas) != 1 || schemas[0].Name != schemaName(c) || len(schemas[0].Tables) != 2 {
			t.Fatalf("got %+v", schemas)
		}
		pair, seen := schemas[0].Tables[0], schemas[0].Tables[1]
		if pair.Name != "pair" || pair.View || len(pair.Columns) != 3 || !pair.Columns[0].PK || !pair.Columns[1].PK || pair.Columns[2].PK {
			t.Errorf("table: %+v", pair)
		}
		if seen.Name != "seen" || !seen.View || len(seen.Columns) != 1 || seen.Columns[0].Name != "note" {
			t.Errorf("view: %+v", seen)
		}
	})
}

func TestCancelledTransfersChangeNothing(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	// Many rows, so that the export cannot finish before it notices.
	runAll(t, c, "CREATE TABLE t (id INT); INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100000) SELECT i FROM n")
	path := filepath.Join(t.TempDir(), "x.sql")
	const script = "INSERT INTO t VALUES (0); INSERT INTO t VALUES (0);"
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, transfer := range map[string]func(context.Context, func(int64)) error{
		"import": func(ctx context.Context, progress func(int64)) error {
			return c.Import(ctx, path, TransferRequest{Format: "sql"}, progress)
		},
		"export": func(ctx context.Context, progress func(int64)) error {
			_, err := c.Export(ctx, path, TransferRequest{Format: "csv", Schema: "main", Tables: []string{"t"}}, progress)
			return err
		},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		err := transfer(ctx, func(int64) { cancel() }) // after the first row or statement
		cancel()
		if err == nil || err.Error() != "Cancelled." {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != script {
		t.Errorf("the cancelled export replaced the file: %q", data)
	}
	s := c.Session()
	defer s.Close()
	if n := cellText(run(t, s, "SELECT count(*) FROM t").Rows[0][0]); n != "100000" {
		t.Errorf("%s rows after a cancelled import", n)
	}
}

func TestImportRejectsBadFiles(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	runAll(t, c, "CREATE TABLE p (id INTEGER PRIMARY KEY); CREATE TABLE kid (pid INTEGER REFERENCES p(id))")
	path := filepath.Join(t.TempDir(), "x")
	for _, tc := range []struct {
		name, content, want string
		req                 TransferRequest
	}{
		{"broken foreign key", "INSERT INTO kid VALUES (7);", "foreign key", TransferRequest{Format: "sql"}},
		{"empty csv", "", "The file is empty.", TransferRequest{Format: "csv", Schema: "main", Tables: []string{"p"}}},
		{"no table for csv", "id\n1\n", "Choose the table to import into.", TransferRequest{Format: "csv", Schema: "main"}},
		{"uneven csv rows", "id\n1\n2,3\n", "Nothing was imported", TransferRequest{Format: "csv", Schema: "main", Tables: []string{"p"}}},
	} {
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.Import(t.Context(), path, tc.req, func(int64) {}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
	s := c.Session()
	defer s.Close()
	for _, table := range []string{"p", "kid"} {
		if n := len(run(t, s, "SELECT * FROM "+table).Rows); n != 0 {
			t.Errorf("%s has %d rows after failed imports", table, n)
		}
	}
}

func TestCSVKeepsEmptyRowsOfOneColumn(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		runAll(t, c, "CREATE TABLE t (note VARCHAR(20)); INSERT INTO t VALUES ('a'), (NULL), (''), ('b'), (NULL)")
		s := c.Session()
		defer s.Close()
		req := TransferRequest{Format: "csv", Schema: schemaName(c), Tables: []string{"t"}, EmptyAsNull: true}
		dir := t.TempDir()
		table, _ := export(t, c, filepath.Join(dir, "table.csv"), req)
		var result strings.Builder
		if err := run(t, s, "SELECT * FROM t").CSV(&result); err != nil {
			t.Fatal(err)
		}
		if want := "note\na\n\"\"\n\"\"\nb\n\"\"\n"; table != want || result.String() != want {
			t.Errorf("table %q, result %q", table, result.String())
		}
		run(t, s, "DELETE FROM t")
		if err := c.Import(t.Context(), filepath.Join(dir, "table.csv"), req, func(int64) {}); err != nil {
			t.Fatal(err)
		}
		if n := cellText(run(t, s, "SELECT count(*) FROM t").Rows[0][0]); n != "5" {
			t.Errorf("%s of 5 rows came back", n)
		}
	})
}

func TestInTransaction(t *testing.T) {
	eachEngine(t, func(t *testing.T, name string) {
		c := fresh(t, name, 1)[0]
		s := c.Session().(*sqlSession)
		defer s.Close()
		open := func() bool { return s.InTransaction(t.Context()) }
		if open() {
			t.Error("a session that did nothing has one")
		}
		run(t, s, "CREATE TABLE t (id INT)")
		run(t, s, "SELECT * FROM t")
		if open() {
			t.Error("a finished statement left one")
		}
		begin := "BEGIN"
		if name == "sqlserver" {
			begin = "BEGIN TRANSACTION"
		}
		run(t, s, begin)
		run(t, s, "INSERT INTO t VALUES (1)")
		for range 2 { // asking must not end it
			if !open() {
				t.Error("it does not see the transaction")
			}
		}
		run(t, s, "ROLLBACK")
		if r := run(t, s, "SELECT * FROM t"); open() || len(r.Rows) != 0 {
			t.Errorf("after the rollback: %d rows", len(r.Rows))
		}
	})
}

func TestAskingForATransactionNeverLeavesOne(t *testing.T) {
	s := fresh(t, "sqlite", 1)[0].Session().(*sqlSession)
	defer s.Close()
	run(t, s, "CREATE TABLE t (id INT)")
	for i := range 5000 { // the time runs out at a different moment in each round
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i%400)*250*time.Nanosecond)
		s.InTransaction(ctx)
		cancel()
		if s.InTransaction(t.Context()) {
			t.Fatalf("round %d left a transaction open", i)
		}
	}
}
