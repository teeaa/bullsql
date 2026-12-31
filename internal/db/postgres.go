package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
)

var postgresSyntax = syntax{
	reserved: postgresReserved, words: postgresWords,
	tokens:      tokenRE([]string{dashComment, blockComment}, []string{`[eE]` + escapedString, plainString, dollarString}, []string{quotedName}),
	lowersNames: true, escapeStrings: true, dollarQuotes: true, nestedComments: true, doBlocks: true, psqlCommands: true,
	endsHere: func(s *Splitter) bool { return s.paren <= 0 && s.depth == 0 },
}

type postgresDialect struct{ standard }

func (postgresDialect) open(_ context.Context, c Connection, password string) (*sql.DB, error) {
	quote := func(s string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
	}
	info := fmt.Sprintf("host=%s port=%d sslmode=%s", quote(c.Host), c.Port, quote(c.TLS))
	for key, value := range map[string]string{"user": c.User, "password": password, "dbname": c.Database, "application_name": appName} {
		if value != "" {
			info += " " + key + "=" + quote(value)
		}
	}
	cfg, err := pgx.ParseConfig(info)
	if err != nil {
		return nil, err
	}
	// Ask the server to cancel instead of dropping the connection, so the session survives.
	cfg.BuildContextWatcherHandler = func(pg *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: pg, DeadlineDelay: 5 * time.Second}
	}
	return stdlib.OpenDB(*cfg), nil
}

// readsStdin recognises COPY … FROM stdin, which would wait for data forever.
func readsStdin(stmt string) bool {
	if firstWord(stmt) != "COPY" {
		return false
	}
	words := bareWords(stmt)
	at := slices.Index(words, "STDIN")
	return at > 0 && words[at-1] == "FROM"
}

const cursorPrefix = "DECLARE bullsql_cursor NO SCROLL CURSOR FOR "

func (postgresDialect) inTransaction(_ context.Context, s *sqlSession) (open bool, err error) {
	err = s.conn.Raw(func(dc any) error {
		open = dc.(*stdlib.Conn).Conn().PgConn().TxStatus() != 'I'
		return nil
	})
	return open, err
}

func (postgresDialect) lockRow(table, where string) string { return table + where + " FOR UPDATE" }

func (postgresDialect) stream(ctx context.Context, s *sqlSession, stmt string, limit int, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error) {
	if readsStdin(stmt) {
		return 0, errors.New("COPY … FROM stdin needs data that only psql can send. Import a CSV file instead, or an .sql file made with pg_dump --inserts.")
	}
	rawErr := s.conn.Raw(func(dc any) error {
		conn := dc.(*stdlib.Conn).Conn()
		pg := conn.PgConn()
		run := func(query string, prefix int) error {
			affected, err = pgExec(ctx, conn, query, onColumns, onRow)
			return pgError(err, stmt, prefix)
		}
		// Reading part of a result still makes the server send all of it, so
		// limited queries go through a cursor.
		if limit <= 0 || pg.TxStatus() == 'E' || !readsOnly(Postgres, stmt) {
			err = run(stmt, 0)
			return nil
		}
		ownTx := pg.TxStatus() == 'I'
		if ownTx {
			if err = run("BEGIN", 0); err != nil {
				return nil
			}
		}
		if err = run(cursorPrefix+stmt, len(cursorPrefix)); err == nil {
			err = run(fmt.Sprintf("FETCH FORWARD %d FROM bullsql_cursor", limit+1), 0)
		}
		if err == nil {
			err = run("CLOSE bullsql_cursor", 0)
		}
		if ownTx && err == nil {
			err = run("COMMIT", 0)
		} else if ownTx {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			pg.Exec(cleanup, "ROLLBACK").Close()
		}
		affected = 0
		return nil
	})
	return affected, errors.Join(err, rawErr)
}

// pgExec uses the simple protocol: it runs every kind of statement and returns
// values as the exact text Postgres prints.
func pgExec(ctx context.Context, conn *pgx.Conn, query string, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error) {
	results := conn.PgConn().Exec(ctx, query)
	stopped := false
	for results.NextResult() {
		rr := results.ResultReader()
		fields := rr.FieldDescriptions()
		oids := make([]uint32, len(fields))
		cols := make([]Column, len(fields))
		for i, f := range fields {
			oids[i], cols[i].Name = f.DataTypeOID, f.Name
			if t, ok := conn.TypeMap().TypeForOID(f.DataTypeOID); ok {
				cols[i].Type = t.Name
			}
		}
		if len(cols) > 0 && err == nil {
			err = onColumns(cols)
		}
		for rr.NextRow() {
			if stopped || err != nil {
				continue
			}
			row := make([]any, len(fields))
			for i, value := range rr.Values() {
				if value != nil {
					row[i] = pgValue(oids[i], string(value))
				}
			}
			if err = onRow(row); errors.Is(err, errStop) {
				stopped, err = true, nil
			}
		}
		tag, closeErr := rr.Close()
		affected, err = tag.RowsAffected(), errors.Join(err, closeErr)
		if tag.String() == "ROLLBACK" && commits(Postgres, query) {
			err = errors.Join(err, errRolledBack)
		}
	}
	if closeErr := results.Close(); err == nil {
		err = closeErr
	}
	return affected, err
}

var byteaEscape = regexp.MustCompile(`\\(?:[0-7]{3}|\\)`)

func pgValue(oid uint32, s string) any {
	switch oid {
	case pgtype.BoolOID:
		return s == "t"
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID, pgtype.OIDOID, pgtype.Float8OID, pgtype.NumericOID:
		return number(s)
	case pgtype.Float4OID:
		if v, err := strconv.ParseFloat(s, 32); err == nil && strings.Contains(s, "e+") { // the server writes one from 1e+06
			return number(floatText(v, 32))
		}
		return number(s)
	case pgtype.JSONOID, pgtype.JSONBOID:
		return rawJSON(s)
	case pgtype.ByteaOID:
		digits, isHex := strings.CutPrefix(s, `\x`)
		if !isHex { // bytea_output is escape
			return []byte(byteaEscape.ReplaceAllStringFunc(s, func(e string) string {
				if b, err := strconv.ParseUint(e[1:], 8, 8); err == nil {
					return string([]byte{byte(b)})
				}
				return e[1:]
			}))
		}
		if b, err := hex.DecodeString(digits); err == nil {
			return b
		}
	}
	return s
}

// pgError adds the detail, hint and line that the plain message leaves out.
func pgError(err error, stmt string, prefix int) error {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return err
	}
	msg := pe.Message
	if at := int(pe.Position) - prefix; at > 0 {
		runes := []rune(stmt)
		if line := 1 + strings.Count(string(runes[:min(at, len(runes))]), "\n"); line > 1 {
			msg += fmt.Sprintf(" (line %d)", line)
		}
	}
	for _, extra := range []string{pe.Detail, pe.Hint} {
		if extra != "" {
			msg += "\n" + extra
		}
	}
	return errors.New(msg + "\nSQLSTATE " + pe.Code)
}

func (postgresDialect) loadTable(ctx context.Context, c *sqlConn, t *TableDef) error {
	name := c.table(t.Schema, t.Orig)
	cols, err := lookup(ctx, c.db, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull, pg_get_expr(d.adbin, d.adrelid), a.attidentity::text, a.attgenerated::text
		FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = $1::text::regclass AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, name)
	if err != nil {
		return err
	}
	for _, r := range cols {
		col := ColumnDef{Orig: r[0], Name: r[0], Type: r[1], Nullable: truthy(r[2]), Default: r[3], AutoInc: r[4] != ""}
		if r[5] != "" {
			col.Locked = generatedColumn
		}
		t.Columns = append(t.Columns, col)
	}
	const names = `(SELECT json_agg(a.attname ORDER BY k.i) FROM unnest(%s) WITH ORDINALITY k(n, i) JOIN pg_attribute a ON a.attrelid = %s AND a.attnum = k.n)::text`
	constraints, err := lookup(ctx, c.db, `
		SELECT c.conname, c.contype::text, `+fmt.Sprintf(names, "c.conkey", "c.conrelid")+`, n.nspname, r.relname, `+fmt.Sprintf(names, "c.confkey", "c.confrelid")+`, c.confupdtype::text, c.confdeltype::text
		FROM pg_constraint c LEFT JOIN pg_class r ON r.oid = c.confrelid LEFT JOIN pg_namespace n ON n.oid = r.relnamespace
		WHERE c.conrelid = $1::text::regclass AND c.contype IN ('p','u','f') ORDER BY c.conname`, name)
	if err != nil {
		return err
	}
	actions := map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}
	for _, r := range constraints {
		columns, err := stringList(r[2])
		if err != nil {
			return err
		}
		switch r[1] {
		case "p":
			t.PrimaryKey, t.pkName = columns, r[0]
		case "u":
			t.Indexes = append(t.Indexes, IndexDef{Orig: r[0], Name: r[0], Unique: true, Columns: columns, Constraint: true})
		case "f":
			ref, err := stringList(r[5])
			if err != nil {
				return err
			}
			t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Orig: r[0], Name: r[0], Columns: columns,
				RefSchema: r[3], RefTable: r[4], RefColumns: ref, OnUpdate: actions[r[6]], OnDelete: actions[r[7]]})
		}
	}
	indexes, err := lookup(ctx, c.db, `
		SELECT x.relname, i.indisunique, `+fmt.Sprintf(names, "i.indkey::int2[]", "i.indrelid")+`, pg_get_indexdef(i.indexrelid),
			i.indpred IS NULL AND i.indexprs IS NULL AND am.amname = 'btree' AND i.indnatts = i.indnkeyatts AND x.reloptions IS NULL
			AND NOT EXISTS (SELECT FROM unnest(i.indoption::int2[]) o WHERE o <> 0)
			AND NOT EXISTS (SELECT FROM unnest(i.indclass::oid[]) o JOIN pg_opclass oc ON oc.oid = o WHERE NOT oc.opcdefault)
			AND pg_get_indexdef(i.indexrelid) !~ ' (COLLATE|NULLS NOT DISTINCT)'
		FROM pg_index i JOIN pg_class x ON x.oid = i.indexrelid JOIN pg_am am ON am.oid = x.relam
		WHERE i.indrelid = $1::text::regclass AND NOT EXISTS (SELECT FROM pg_constraint c WHERE c.conindid = i.indexrelid AND c.contype IN ('p','u','x'))
		ORDER BY x.relname`, name)
	if err != nil {
		return err
	}
	for _, r := range indexes {
		ix := IndexDef{Orig: r[0], Name: r[0], Unique: truthy(r[1]), Columns: []string{}}
		if truthy(r[4]) {
			if ix.Columns, err = stringList(r[2]); err != nil {
				return err
			}
		} else {
			ix.Definition = r[3]
		}
		t.Indexes = append(t.Indexes, ix)
	}
	return nil
}

func stringList(data string) ([]string, error) {
	out := []string{}
	if data == "" {
		return out, nil
	}
	return out, json.Unmarshal([]byte(data), &out)
}

func (postgresDialect) plan(c *sqlConn, have, want TableDef, d diff) ([]string, error) {
	var stmts []string
	table := c.table(have.Schema, have.Orig)
	alter := func(format string, args ...any) {
		stmts = append(stmts, "ALTER TABLE "+table+" "+fmt.Sprintf(format, args...))
	}
	for _, fk := range d.dropForeign {
		alter("DROP CONSTRAINT %s", c.ident(fk.Orig))
	}
	for _, ix := range d.dropIndexes {
		if ix.Constraint {
			alter("DROP CONSTRAINT %s", c.ident(ix.Orig))
		} else {
			stmts = append(stmts, "DROP INDEX "+c.table(have.Schema, ix.Orig))
		}
	}
	if d.key && len(have.PrimaryKey) > 0 {
		alter("DROP CONSTRAINT %s", c.ident(have.pkName))
	}
	for _, col := range d.dropped {
		alter("DROP COLUMN %s", c.ident(col.Orig))
	}
	if want.Name != have.Orig {
		alter("RENAME TO %s", c.ident(want.Name))
		table = c.table(want.Schema, want.Name)
	}
	stmts = append(stmts, c.renameColumns(table, have, d)...)
	for _, col := range d.added {
		alter("ADD COLUMN %s", c.dialect.columnSQL(c, col))
	}
	for _, change := range d.changed {
		old, col := change[0], change[1]
		name := c.ident(col.Name)
		if old.AutoInc && !col.AutoInc {
			alter("ALTER COLUMN %s DROP IDENTITY", name)
		}
		def := old.Default
		if col.Type != old.Type {
			if def != "" { // the old default may not convert
				alter("ALTER COLUMN %s DROP DEFAULT", name)
				def = ""
			}
			alter("ALTER COLUMN %s TYPE %s USING %s::%s", name, col.Type, name, col.Type)
		}
		if col.Default == "" && def != "" {
			alter("ALTER COLUMN %s DROP DEFAULT", name)
		} else if col.Default != def {
			alter("ALTER COLUMN %s SET DEFAULT %s", name, col.Default)
		}
		if col.Nullable != old.Nullable {
			action := "SET"
			if col.Nullable {
				action = "DROP"
			}
			alter("ALTER COLUMN %s %s NOT NULL", name, action)
		}
		if col.AutoInc && !old.AutoInc {
			alter("ALTER COLUMN %s ADD GENERATED BY DEFAULT AS IDENTITY", name)
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
			stmts = append(stmts, fmt.Sprintf("SELECT setval(pg_get_serial_sequence(%s, %s), GREATEST(MAX(%s), 0) + 1, false) FROM %s", quote(table), quote(col.Name), name, table))
		}
	}
	if d.key && len(want.PrimaryKey) > 0 {
		alter("ADD PRIMARY KEY (%s)", c.idents(want.PrimaryKey))
	}
	for _, ix := range d.addIndexes {
		if ix.Constraint {
			alter("ADD CONSTRAINT %s UNIQUE (%s)", c.ident(ix.Name), c.idents(ix.Columns))
		} else {
			stmts = append(stmts, c.dialect.createIndex(c, want, ix))
		}
	}
	for _, fk := range d.addForeign {
		alter("ADD %s", c.dialect.foreignKeySQL(c, fk))
	}
	return c.inTransaction(stmts), nil
}

func (postgresDialect) dump(d *dump) {
	c := d.c
	d.exec("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY")
	// With an empty search path Postgres prints every name with its schema.
	for _, set := range []string{"search_path = ''", "datestyle = 'ISO'", "intervalstyle = 'postgres'", "bytea_output = 'hex'", "extra_float_digits = 3"} {
		d.exec("SET LOCAL " + set)
	}
	inScope := "n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND ($1 = '' OR n.nspname = $1)"
	notExt := func(oid, class string) string {
		return " AND NOT EXISTS (SELECT FROM pg_catalog.pg_depend e WHERE e.objid = " + oid + " AND e.classid = '" + class + "'::regclass AND e.deptype = 'e')"
	}

	var tables [][]string // oid, schema, name, kind
	var oids []string
	children := [][]string{}
	for _, t := range d.query(`SELECT t.oid::text, n.nspname, t.relname, t.relkind::text, t.relispartition FROM pg_catalog.pg_class t JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
		WHERE t.relkind IN ('r','p') AND `+inScope+notExt("t.oid", "pg_catalog.pg_class")+` ORDER BY n.nspname, t.relname`, d.req.Schema) {
		if !d.wants(t[2]) {
			continue
		}
		if truthy(t[4]) && len(d.req.Tables) == 0 {
			children = append(children, t[2:3])
			continue
		}
		tables = append(tables, t)
		oids = append(oids, t[0])
	}
	list := "{" + strings.Join(oids, ",") + "}"

	d.skip("views", d.query(`SELECT t.relname FROM pg_catalog.pg_class t JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace WHERE t.relkind IN ('v','m','f') AND `+inScope+notExt("t.oid", "pg_catalog.pg_class")+` ORDER BY 1`, d.req.Schema))
	d.skip("functions", d.query(`SELECT p.proname FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE `+inScope+notExt("p.oid", "pg_catalog.pg_proc")+` ORDER BY 1`, d.req.Schema))
	d.skip("triggers", d.query(`SELECT g.tgname FROM pg_catalog.pg_trigger g JOIN pg_catalog.pg_class t ON t.oid = g.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace WHERE NOT g.tgisinternal AND `+inScope+` ORDER BY 1`, d.req.Schema))
	d.skip("domains and composite types", d.query(`SELECT y.typname FROM pg_catalog.pg_type y JOIN pg_catalog.pg_namespace n ON n.oid = y.typnamespace LEFT JOIN pg_catalog.pg_class r ON r.oid = y.typrelid
		WHERE (y.typtype IN ('d','r') OR y.typtype = 'c' AND r.relkind = 'c') AND `+inScope+notExt("y.oid", "pg_catalog.pg_type")+` ORDER BY 1`, d.req.Schema))
	d.skip("row security policies", d.query(`SELECT p.polname FROM pg_catalog.pg_policy p JOIN pg_catalog.pg_class t ON t.oid = p.polrelid JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace WHERE `+inScope+` ORDER BY 1`, d.req.Schema))
	d.skip("partitions, whose rows are stored in their parent table instead", children)

	foreign := d.query(`SELECT con.conrelid::text, con.conname, pg_catalog.pg_get_constraintdef(con.oid), con.confrelid::text FROM pg_catalog.pg_constraint con
		WHERE con.contype = 'f' AND con.conparentid = 0 AND con.conrelid = ANY ($1::text::oid[]) ORDER BY con.conname`, list)
	for _, fk := range foreign {
		if !slices.Contains(oids, fk[3]) {
			d.note("foreign key " + fk[1] + ", because the table it refers to is not in this export")
		}
	}
	d.header()
	d.stmt("BEGIN")

	enums := d.query(`SELECT pg_catalog.format_type(y.oid, NULL), pg_catalog.string_agg(pg_catalog.quote_literal(v.enumlabel), ', ' ORDER BY v.enumsortorder), n.nspname
		FROM pg_catalog.pg_type y JOIN pg_catalog.pg_enum v ON v.enumtypid = y.oid JOIN pg_catalog.pg_namespace n ON n.oid = y.typnamespace
		WHERE (`+inScope+` AND $2 OR EXISTS (SELECT FROM pg_catalog.pg_attribute a WHERE a.attrelid = ANY ($3::text::oid[]) AND a.atttypid IN (y.oid, y.typarray)))`+notExt("y.oid", "pg_catalog.pg_type")+`
		GROUP BY y.oid, n.nspname ORDER BY 1`, d.req.Schema, len(d.req.Tables) == 0, list)
	// Identity columns bring their own sequence; every other one a table uses is written here.
	sequences := d.query(`SELECT pg_catalog.format('%I.%I', n.nspname, s.relname), pg_catalog.format_type(q.seqtypid, NULL), q.seqincrement, q.seqmin, q.seqmax, q.seqstart, q.seqcache, q.seqcycle,
			(SELECT pg_catalog.format('%I.%I.%I', tn.nspname, t.relname, a.attname) FROM pg_catalog.pg_depend o JOIN pg_catalog.pg_class t ON t.oid = o.refobjid JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND a.attnum = o.refobjsubid
				WHERE o.objid = s.oid AND o.classid = 'pg_catalog.pg_class'::regclass AND o.deptype = 'a' AND t.oid = ANY ($3::text::oid[])), n.nspname
		FROM pg_catalog.pg_sequence q JOIN pg_catalog.pg_class s ON s.oid = q.seqrelid JOIN pg_catalog.pg_namespace n ON n.oid = s.relnamespace
		WHERE (`+inScope+` AND $2 OR EXISTS (SELECT FROM pg_catalog.pg_depend u JOIN pg_catalog.pg_attrdef f ON f.oid = u.objid WHERE u.classid = 'pg_catalog.pg_attrdef'::regclass AND u.refobjid = s.oid AND f.adrelid = ANY ($3::text::oid[])))
			AND NOT EXISTS (SELECT FROM pg_catalog.pg_depend i WHERE i.objid = s.oid AND i.classid = 'pg_catalog.pg_class'::regclass AND i.deptype IN ('i','e')) ORDER BY 1`, d.req.Schema, len(d.req.Tables) == 0, list)
	var schemas []string
	for _, t := range tables {
		schemas = append(schemas, t[1])
	}
	for _, r := range enums {
		schemas = append(schemas, r[2])
	}
	for _, r := range sequences {
		schemas = append(schemas, r[9])
	}
	slices.Sort(schemas)
	for _, name := range slices.Compact(schemas) {
		if name != "public" {
			d.stmt("CREATE SCHEMA IF NOT EXISTS " + c.ident(name))
		}
	}
	for _, r := range d.query(`SELECT e.extname, n.nspname FROM pg_catalog.pg_extension e JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace WHERE e.extname <> 'plpgsql' ORDER BY e.oid`) {
		if r[1] != "public" && r[1] != "pg_catalog" {
			d.stmt("CREATE SCHEMA IF NOT EXISTS " + c.ident(r[1]))
		}
		d.stmt("CREATE EXTENSION IF NOT EXISTS " + c.ident(r[0]) + " WITH SCHEMA " + c.ident(r[1]))
	}
	for _, r := range enums {
		d.stmt("CREATE TYPE " + r[0] + " AS ENUM (" + r[1] + ")")
	}
	for _, r := range sequences {
		cycle := ""
		if truthy(r[7]) {
			cycle = " CYCLE"
		}
		d.stmt(fmt.Sprintf("CREATE SEQUENCE %s AS %s INCREMENT BY %s MINVALUE %s MAXVALUE %s START WITH %s CACHE %s%s", r[0], r[1], r[2], r[3], r[4], r[5], r[6], cycle))
	}

	type column struct{ name, identity string }
	identities := map[string][]column{}
	inserts := map[string][]string{} // table oid to column names
	always := map[string]bool{}
	for _, t := range tables {
		var lines []string
		for _, r := range d.query(`SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod), a.attnotnull, pg_catalog.pg_get_expr(f.adbin, f.adrelid), a.attidentity::text, a.attgenerated::text,
				CASE WHEN a.attcollation <> y.typcollation THEN (SELECT pg_catalog.format('%I.%I', cn.nspname, co.collname) FROM pg_catalog.pg_collation co JOIN pg_catalog.pg_namespace cn ON cn.oid = co.collnamespace WHERE co.oid = a.attcollation) END
			FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type y ON y.oid = a.atttypid LEFT JOIN pg_catalog.pg_attrdef f ON f.adrelid = a.attrelid AND f.adnum = a.attnum
			WHERE a.attrelid = $1::text::oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, t[0]) {
			line := c.ident(r[0]) + " " + r[1]
			if r[6] != "" {
				line += " COLLATE " + r[6]
			}
			switch {
			case r[5] == "s":
				line += " GENERATED ALWAYS AS (" + r[3] + ") STORED"
			case r[5] == "v":
				line += " GENERATED ALWAYS AS (" + r[3] + ") VIRTUAL"
			case r[4] != "":
				kind := "BY DEFAULT"
				if r[4] == "a" {
					kind = "ALWAYS"
					always[t[0]] = true
				}
				line += " GENERATED " + kind + " AS IDENTITY"
				identities[t[0]] = append(identities[t[0]], column{r[0], r[4]})
			case r[3] != "":
				line += " DEFAULT " + r[3]
			}
			if truthy(r[2]) {
				line += " NOT NULL"
			}
			lines = append(lines, line)
			if r[5] == "" {
				inserts[t[0]] = append(inserts[t[0]], r[0])
			}
		}
		d.stmt("\nCREATE TABLE " + c.table(t[1], t[2]) + " (\n  " + strings.Join(lines, ",\n  ") + "\n)")
	}
	d.printf("\n")
	for _, t := range tables {
		name, only := c.table(t[1], t[2]), "ONLY "
		if t[3] == "p" {
			only = ""
		}
		var literals []string
		for _, col := range inserts[t[0]] {
			literals = append(literals, "pg_catalog.quote_nullable("+c.ident(col)+"::text)")
		}
		insert := "INSERT INTO " + name + " (" + c.idents(inserts[t[0]]) + ")"
		if always[t[0]] {
			insert += " OVERRIDING SYSTEM VALUE"
		}
		d.data(only+name, insert, literals)
	}
	d.printf("\n")
	for _, r := range d.query(`SELECT pg_catalog.format('%I.%I', n.nspname, t.relname), con.conname, pg_catalog.pg_get_constraintdef(con.oid)
		FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class t ON t.oid = con.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
		WHERE con.contype IN ('p','u','c','x') AND con.conrelid = ANY ($1::text::oid[]) ORDER BY con.contype <> 'p', 1, 2`, list) {
		d.stmt("ALTER TABLE " + r[0] + " ADD CONSTRAINT " + c.ident(r[1]) + " " + r[2])
	}
	for _, r := range d.query(`SELECT pg_catalog.pg_get_indexdef(i.indexrelid) FROM pg_catalog.pg_index i WHERE i.indrelid = ANY ($1::text::oid[])
		AND NOT EXISTS (SELECT FROM pg_catalog.pg_constraint con WHERE con.conindid = i.indexrelid AND con.contype IN ('p','u','x')) ORDER BY 1`, list) {
		d.stmt(strings.Replace(r[0], " ON ONLY ", " ON ", 1))
	}
	names := map[string]string{}
	for _, t := range tables {
		names[t[0]] = c.table(t[1], t[2])
	}
	for _, fk := range foreign {
		if slices.Contains(oids, fk[3]) {
			d.stmt("ALTER TABLE " + names[fk[0]] + " ADD CONSTRAINT " + c.ident(fk[1]) + " " + fk[2])
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	for _, r := range sequences {
		if r[8] != "" {
			d.stmt("ALTER SEQUENCE " + r[0] + " OWNED BY " + r[8])
		}
		for _, v := range d.query("SELECT last_value, is_called FROM " + r[0]) {
			d.stmt(fmt.Sprintf("SELECT pg_catalog.setval(%s, %s, %s)", quote(r[0]), v[0], v[1]))
		}
	}
	for _, t := range tables {
		for _, col := range identities[t[0]] {
			name := c.table(t[1], t[2])
			for _, seq := range d.query("SELECT pg_catalog.pg_get_serial_sequence($1, $2)", name, col.name) {
				for _, v := range d.query("SELECT last_value, is_called FROM " + seq[0]) {
					d.stmt(fmt.Sprintf("SELECT pg_catalog.setval(pg_catalog.pg_get_serial_sequence(%s, %s), %s, %s)", quote(name), quote(col.name), v[0], v[1]))
				}
			}
		}
	}
	d.stmt("COMMIT")
}

func (postgresDialect) listColumns(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `
		SELECT n.nspname, t.relname, t.relkind IN ('v','m'), a.attname, format_type(a.atttypid, a.atttypmod), a.attnum = ANY (k.conkey)
		FROM pg_namespace n
		LEFT JOIN pg_class t ON t.relnamespace = n.oid AND t.relkind IN ('r','p','v','m','f')
		LEFT JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum > 0 AND NOT a.attisdropped
		LEFT JOIN pg_constraint k ON k.conrelid = t.oid AND k.contype = 'p'
		WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
		ORDER BY n.nspname, t.relname, a.attnum`)
}

// listFunctions leaves out what extensions brought, which can be hundreds, and aggregates, which have no definition to show.
func (postgresDialect) listFunctions(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `
		SELECT n.nspname, p.proname,
			CASE WHEN pg_get_function_result(p.oid) IS NULL THEN '`+Procedure+`'
				WHEN p.prorettype IN ('trigger'::regtype, 'event_trigger'::regtype) THEN '`+TriggerFunction+`'
				WHEN p.proretset OR p.prorettype = 'record'::regtype OR y.typtype = 'c' THEN '`+TableFunction+`' ELSE '`+ScalarFunction+`' END,
			p.oid::text, concat_ws(' ', CASE a.mode WHEN 'o' THEN 'OUT' WHEN 'b' THEN 'INOUT' WHEN 'v' THEN 'VARIADIC' END, a.name), format_type(a.type, NULL)
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		JOIN pg_type y ON y.oid = p.prorettype
		LEFT JOIN LATERAL unnest(coalesce(p.proallargtypes, p.proargtypes::oid[]), p.proargmodes::text[], p.proargnames) WITH ORDINALITY a(type, mode, name, n)
			ON a.mode IS NULL OR a.mode IN ('i','b','v') OR a.mode = 'o' AND pg_get_function_result(p.oid) IS NULL
		WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
			AND NOT EXISTS (SELECT FROM pg_aggregate g WHERE g.aggfnoid = p.oid)
			AND NOT EXISTS (SELECT FROM pg_depend e WHERE e.objid = p.oid AND e.classid = 'pg_proc'::regclass AND e.deptype = 'e')
		ORDER BY n.nspname, p.proname, p.oid, a.n`)
}

func (postgresDialect) definition(ctx context.Context, c *sqlConn, kind, schema, name, id string) (string, error) {
	if kind != View {
		return lookupText(ctx, c, "SELECT pg_get_functiondef(oid) FROM pg_proc WHERE oid = $1::text::oid", id)
	}
	// Replacing a view without its options would turn them off, such as security_invoker.
	return lookupText(ctx, c, `
		SELECT CASE t.relkind WHEN 'm' THEN 'CREATE MATERIALIZED VIEW ' ELSE 'CREATE OR REPLACE VIEW ' END || format('%I.%I', n.nspname, t.relname)
			|| coalesce(' WITH (' || array_to_string(t.reloptions, ', ') || ')', '') || E' AS\n' || pg_get_viewdef(t.oid, true)
		FROM pg_class t JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE t.relkind IN ('v','m') AND n.nspname = $1 AND t.relname = $2`, schema, name)
}

func (postgresDialect) keyQuery(c *sqlConn, schema, table string) string {
	return `SELECT a.attname FROM pg_catalog.pg_constraint k JOIN pg_catalog.pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = ANY (k.conkey)
		WHERE k.contype = 'p' AND k.conrelid = ` + c.dialect.literal(c.table(schema, table)) + "::regclass ORDER BY array_position(k.conkey, a.attnum)"
}

func (postgresDialect) literal(v any) string {
	if data, ok := v.([]byte); ok {
		return `E'\\x` + hex.EncodeToString(data) + `'::bytea`
	}
	out := standard{}.literal(v)
	if strings.Contains(out, `\`) { // this form does not depend on session settings
		return "E" + strings.ReplaceAll(out, `\`, `\\`)
	}
	return out
}

func (postgresDialect) placeholder(n int) string { return fmt.Sprintf("$%d", n) }

func (postgresDialect) isBinary(columnType string) bool { return columnType == "bytea" }

func (postgresDialect) columnSQL(c *sqlConn, col ColumnDef) string {
	out := strings.TrimSpace(c.ident(col.Name) + " " + col.Type)
	if col.AutoInc {
		out += " GENERATED BY DEFAULT AS IDENTITY"
	}
	if !col.Nullable {
		out += " NOT NULL"
	}
	if col.Default != "" {
		out += " DEFAULT " + col.Default
	}
	return out
}
