package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/duckdb/duckdb-go/v2"
)

var duckdbSyntax = syntax{
	reserved: duckdbReserved, words: duckdbWords,
	tokens:         tokenRE([]string{dashComment, blockComment}, []string{`\b[eE]` + escapedString, dollarString, plainString}, []string{quotedName}),
	nestedComments: true, escapeStrings: true, dollarQuotes: true,
}

type duckdbDialect struct{ standard }

func (duckdbDialect) open(_ context.Context, c Connection, _ string) (*sql.DB, error) {
	info, err := databaseFile(c.File)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(c.File, "?%") { // the driver reads the path as a URL
		return nil, errors.New("DuckDB cannot open a file whose path contains ? or %. Rename the file or its folder.")
	}
	if info.Size() == 0 { // DuckDB refuses it, but makes a file that is missing
		if err := os.Remove(c.File); err != nil {
			return nil, err
		}
	}
	pool, err := sql.Open("duckdb", c.File)
	if err != nil {
		return nil, errors.New(strings.TrimPrefix(err.Error(), "database/sql/driver: could not connect to database: "))
	}
	return pool, nil
}

// inTransaction compares two transaction IDs, which only differ if each statement
// has its own transaction. Trying a second BEGIN would abort the open one.
func (duckdbDialect) inTransaction(ctx context.Context, s *sqlSession) (bool, error) {
	var ids [2]string
	for i := range ids {
		r, err := s.run(ctx, "SELECT txid_current()", 0)
		if err != nil {
			return false, err
		}
		ids[i] = cellText(r.Rows[0][0])
	}
	return ids[0] == ids[1], nil
}

// stream has DuckDB write out most values, because the driver changes some of
// them. The driver also loads whole results, so the limit has to be in the SQL.
func (duckdbDialect) stream(ctx context.Context, s *sqlSession, stmt string, limit int, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error) {
	first := firstWord(stmt)
	reads := slices.Contains([]string{"SELECT", "FROM", "VALUES", "TABLE"}, first)
	var mistake error
	if reads || first == "WITH" && readsOnly(DuckDB, stmt) {
		// This fails for what cannot be a subquery, and for mistakes, which then get their own message below.
		var described [][]string
		if described, mistake = lookup(ctx, s.conn, "DESCRIBE (\n"+stmt+"\n)"); mistake == nil && len(described) > 0 {
			cols, names, exprs := make([]Column, len(described)), make([]string, len(described)), make([]string, len(described))
			for i, r := range described {
				cols[i], names[i] = Column{Name: r[0], Type: r[1]}, fmt.Sprintf("c%d", i)
				exprs[i] = names[i]
				if !duckdbPlain.MatchString(r[1]) {
					exprs[i] += "::VARCHAR"
				}
			}
			query := fmt.Sprintf("SELECT %s FROM (\n%s\n) AS q(%s)", strings.Join(exprs, ", "), stmt, strings.Join(names, ", "))
			if limit > 0 {
				query += fmt.Sprintf(" LIMIT %d", limit+1)
			}
			rows, err := s.conn.QueryContext(ctx, query)
			if err != nil {
				return 0, err
			}
			defer rows.Close()
			return 0, readRows(rows, cols, duckdbValue, onColumns, onRow)
		}
	}
	aborted := false
	if commits(DuckDB, stmt) { // which reports a success either way
		_, err := s.conn.ExecContext(ctx, "SELECT 1")
		aborted = err != nil && strings.Contains(err.Error(), "transaction is aborted")
	}
	rows, err := s.conn.QueryContext(ctx, stmt)
	if err != nil {
		if mistake != nil && strings.Contains(err.Error(), "transaction is aborted") {
			err = mistake // which is what aborted it
		}
		return 0, err
	}
	defer rows.Close()
	if aborted {
		return 0, errRolledBack
	}
	cols, err := columns(rows)
	if err != nil {
		return 0, err
	}
	// Statements without a result return how many rows they changed, or just that they worked.
	if len(cols) == 1 && (cols[0] == Column{"Count", "BIGINT"} || cols[0] == Column{"Success", "BOOLEAN"}) &&
		!reads && !slices.Contains(bareWords(stmt), "RETURNING") {
		err = readRows(rows, cols, duckdbValue, func([]Column) error { return nil }, func(row []any) error {
			affected, _ = row[0].(int64)
			return nil
		})
		return affected, err
	}
	return 0, readRows(rows, cols, duckdbValue, onColumns, onRow)
}

// duckdbPlain matches the types whose values the driver returns exactly.
var duckdbPlain = regexp.MustCompile(`^(BOOLEAN|U?(TINY|SMALL)INT|U?INTEGER|BIGINT|FLOAT|DOUBLE|BLOB)$`)

func duckdbValue(v any, dbType string) any {
	number := func(s string) any {
		if json.Valid([]byte(s)) {
			return json.Number(s)
		}
		return s
	}
	switch v := v.(type) {
	case nil, bool, int64:
		return v
	case int8, int16, int32, uint8, uint16, uint32, uint64, *big.Int:
		return json.Number(fmt.Sprint(v))
	case duckdb.Decimal:
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(v.Scale)), nil)
		return json.Number(new(big.Rat).SetFrac(v.Value, scale).FloatString(int(v.Scale)))
	case string:
		switch {
		case dbType == "JSON":
			return rawJSON(v)
		case strings.HasPrefix(dbType, "DECIMAL(") && !strings.HasSuffix(dbType, "]"), dbType == "UBIGINT", dbType == "HUGEINT", dbType == "UHUGEINT", dbType == "BIGNUM":
			return number(v)
		}
		return v
	case []byte:
		if dbType == "UUID" && len(v) == 16 {
			return fmt.Sprintf("%x-%x-%x-%x-%x", v[:4], v[4:6], v[6:8], v[8:10], v[10:])
		}
		return bytes.Clone(v)
	case time.Time:
		layout := "2006-01-02 15:04:05.999999999"
		switch {
		case dbType == "DATE":
			layout = "2006-01-02"
		case dbType == "TIMETZ":
			layout = "15:04:05.999999-07:00"
		case strings.HasPrefix(dbType, "TIME") && !strings.HasPrefix(dbType, "TIMESTAMP"):
			layout = "15:04:05.999999999"
		case dbType == "TIMESTAMPTZ":
			layout += "-07"
		}
		return v.Format(layout)
	case float32, float64:
		return normalise(v, dbType)
	}
	if data, err := marshal(v); err == nil { // a list, struct or map
		return json.RawMessage(data)
	}
	return fmt.Sprint(v)
}

func (duckdbDialect) literal(v any) string {
	switch v := v.(type) {
	case []byte:
		return fmt.Sprintf("from_hex('%x')", v)
	case string:
		if strings.Contains(v, "\x00") { // which ends the statement
			return "(" + strings.ReplaceAll(standard{}.literal(v), "\x00", "' || chr(0) || '") + ")"
		}
	}
	return standard{}.literal(v)
}

func (duckdbDialect) isBinary(columnType string) bool { return columnType == "BLOB" }

// duckdbScope limits a catalog function to the opened file and one schema, or all if that is empty.
const duckdbScope = "database_name = current_database() AND schema_name NOT IN ('information_schema', 'pg_catalog') AND ($1 = '' OR schema_name = $1)"

func (duckdbDialect) listColumns(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `SELECT s.schema_name, t.name, t.is_view, c.column_name, c.data_type, k.schema_name IS NOT NULL
		FROM (SELECT schema_name FROM duckdb_schemas() WHERE `+duckdbScope+`) s
		LEFT JOIN (SELECT schema_name, table_name AS name, false AS is_view FROM duckdb_tables() WHERE `+duckdbScope+` AND NOT internal
			UNION ALL SELECT schema_name, view_name, true FROM duckdb_views() WHERE `+duckdbScope+` AND NOT internal) t ON t.schema_name = s.schema_name
		LEFT JOIN (SELECT * FROM duckdb_columns() WHERE `+duckdbScope+`) c ON c.schema_name = t.schema_name AND c.table_name = t.name
		LEFT JOIN (SELECT schema_name, table_name, unnest(constraint_column_names) AS column_name FROM duckdb_constraints() WHERE `+duckdbScope+` AND constraint_type = 'PRIMARY KEY') k
			ON k.schema_name = c.schema_name AND k.table_name = c.table_name AND k.column_name = c.column_name
		ORDER BY s.schema_name, t.name, c.column_index`, "")
}

// listFunctions lists macros. Those with several versions have a row for each, told apart by their parameters.
func (duckdbDialect) listFunctions(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `SELECT schema_name, function_name, CASE function_type WHEN 'macro' THEN '`+ScalarFunction+`' ELSE '`+TableFunction+`' END, list_zip(parameters, parameter_types)::VARCHAR,
			unnest(CASE WHEN len(parameters) = 0 THEN [''] ELSE parameters END), unnest(CASE WHEN len(parameters) = 0 THEN [''] ELSE parameter_types END)
		FROM duckdb_functions() WHERE `+duckdbScope+` AND NOT internal AND function_type IN ('macro', 'table_macro')
		ORDER BY schema_name, function_name, function_type, len(parameters), 4, generate_subscripts(CASE WHEN len(parameters) = 0 THEN [''] ELSE parameters END, 1)`, "")
}

func (duckdbDialect) definition(ctx context.Context, c *sqlConn, kind, schema, name, _ string) (string, error) {
	if kind == View {
		return lookupText(ctx, c, "SELECT sql FROM duckdb_views() WHERE "+duckdbScope+" AND view_name = $2", schema, name)
	}
	rows, err := lookup(ctx, c.db, `SELECT array_to_string(list_transform(list_zip(parameters, parameter_types), lambda p: '"' || replace(p[1], '"', '""') || '"' || coalesce(' ' || p[2], '')), ', '), macro_definition
		FROM duckdb_functions() WHERE `+duckdbScope+` AND function_name = $2 AND function_type = $3 ORDER BY len(parameters)`, schema, name, map[string]string{ScalarFunction: "macro", TableFunction: "table_macro"}[kind])
	if err != nil || len(rows) == 0 {
		return "", err
	}
	table := ""
	if kind == TableFunction {
		table = "TABLE "
	}
	versions := make([]string, len(rows))
	for i, r := range rows {
		versions[i] = "(" + r[0] + ") AS " + table + r[1]
	}
	return "-- DuckDB does not say which default values the parameters have. Add them before you replace this macro.\nCREATE MACRO " + c.table(schema, name) + strings.Join(versions, ",\n  "), nil
}

func (duckdbDialect) keyQuery(c *sqlConn, schema, table string) string {
	return "SELECT name FROM pragma_table_info(" + c.dialect.literal(c.table(schema, table)) + ") WHERE pk"
}

var nextvalRE = regexp.MustCompile(`(?s)^nextval\('.*'\)$`)

func (duckdbDialect) loadTable(ctx context.Context, c *sqlConn, t *TableDef) error {
	in := " WHERE " + duckdbScope + " AND table_name = $2"
	tables, err := lookup(ctx, c.db, "SELECT sql, comment IS NOT NULL OR EXISTS (SELECT 1 FROM duckdb_columns()"+in+" AND comment IS NOT NULL) FROM duckdb_tables()"+in, t.Schema, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range tables {
		words := bareWords(r[0])
		if truthy(r[1]) {
			words = append(words, "COMMENT")
		}
		for _, w := range []string{"CHECK", "COLLATE", "GENERATED", "COMPRESSION", "COMMENT"} {
			if slices.Contains(words, w) {
				t.noRebuild = w
				break
			}
		}
	}
	cols, err := lookup(ctx, c.db, `SELECT c.column_name, c.data_type, c.is_nullable, c.column_default, i.is_generated = 'ALWAYS' FROM (SELECT * FROM duckdb_columns()`+in+`) c
		JOIN information_schema.columns i ON i.table_catalog = c.database_name AND i.table_schema = c.schema_name AND i.table_name = c.table_name AND i.column_name = c.column_name ORDER BY c.column_index`, t.Schema, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range cols {
		col := ColumnDef{Orig: r[0], Name: r[0], Type: r[1], Nullable: truthy(r[2]), Default: r[3]}
		if nextvalRE.MatchString(col.Default) {
			col.AutoInc, col.Default, col.defaultName = true, "", col.Default
		}
		if truthy(r[4]) {
			col.Locked = generatedColumn
		}
		t.Columns = append(t.Columns, col)
	}
	keys, err := lookup(ctx, c.db, `SELECT constraint_index, constraint_type, referenced_table, constraint_name, unnest(constraint_column_names), unnest(referenced_column_names), generate_subscripts(constraint_column_names, 1) AS n
		FROM duckdb_constraints()`+in+` AND constraint_type IN ('PRIMARY KEY', 'UNIQUE', 'FOREIGN KEY') ORDER BY constraint_index, n`, t.Schema, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range keys {
		switch r[1] {
		case "PRIMARY KEY":
			t.PrimaryKey = append(t.PrimaryKey, r[4])
		case "UNIQUE":
			if r[6] == "1" {
				t.Indexes = append(t.Indexes, IndexDef{Orig: r[3], Name: r[3], Unique: true, Constraint: true})
			}
			ix := &t.Indexes[len(t.Indexes)-1]
			ix.Columns = append(ix.Columns, r[4])
		case "FOREIGN KEY":
			if r[6] == "1" {
				// DuckDB does not allow one that leaves the schema.
				t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Orig: r[0], RefSchema: t.Schema, RefTable: r[2], OnUpdate: "NO ACTION", OnDelete: "NO ACTION"})
			}
			fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
			fk.Columns, fk.RefColumns = append(fk.Columns, r[4]), append(fk.RefColumns, r[5])
		}
	}
	indexes, err := lookup(ctx, c.db, "SELECT index_name, is_unique, sql FROM duckdb_indexes()"+in+" ORDER BY index_name", t.Schema, t.Orig)
	for _, r := range indexes {
		ix := IndexDef{Orig: r[0], Name: r[0], Unique: truthy(r[1]), Columns: duckdbIndexColumns(r[2])}
		if ix.Columns == nil {
			ix.Columns, ix.Definition = []string{}, strings.TrimSuffix(r[2], ";")
		}
		t.Indexes = append(t.Indexes, ix)
	}
	return err
}

// duckdbIndexColumns returns nil if the index is more than a list of columns.
func duckdbIndexColumns(create string) []string {
	t := tokens(DuckDB, create)
	open := slices.IndexFunc(t, func(w token) bool { return w.is("(") })
	var out []string
	for i := open + 1; open > 0 && i+1 < len(t); i += 2 {
		name := t[i].name(DuckDB)
		if name == "" || !t[i+1].is(",", ")") {
			return nil
		}
		out = append(out, name)
		if t[i+1].is(")") {
			if i+2 < len(t) && !t[i+2].is(";") {
				return nil
			}
			return out
		}
	}
	return nil
}

func (duckdbDialect) checkTable(t TableDef) error {
	for _, fk := range t.ForeignKeys {
		for _, action := range []string{fk.OnUpdate, fk.OnDelete} {
			if action != "" && action != "NO ACTION" && action != "RESTRICT" {
				return fmt.Errorf("DuckDB has no %s for foreign keys. Choose NO ACTION.", action)
			}
		}
	}
	return nil
}

func (duckdbDialect) columnSQL(c *sqlConn, col ColumnDef) string {
	out := c.ident(col.Name) + " " + col.Type
	if !col.Nullable {
		out += " NOT NULL"
	}
	if col.Default != "" {
		out += " DEFAULT (" + col.Default + ")"
	}
	return out
}

func (duckdbDialect) foreignKeySQL(c *sqlConn, fk ForeignKey) string {
	fk.Name = "" // DuckDB makes up its own
	return standard{}.foreignKeySQL(c, fk)
}

// counters gives new auto-increment columns a sequence, which is how DuckDB does it.
func (duckdbDialect) counters(c *sqlConn, t TableDef) (cols []ColumnDef, create []string) {
	cols = slices.Clone(t.Columns)
	for i := range cols {
		if col := &cols[i]; col.AutoInc && col.Default == "" {
			sequence := c.table(t.Schema, t.Name+"_"+col.Name+"_seq")
			col.Default = "nextval(" + c.dialect.literal(sequence) + ")"
			create = append(create, "CREATE SEQUENCE IF NOT EXISTS "+sequence)
		}
	}
	return cols, create
}

func (d duckdbDialect) beforeTable(c *sqlConn, t TableDef) []string {
	_, create := d.counters(c, t)
	return create
}

func (d duckdbDialect) createTable(c *sqlConn, t TableDef, name string) string {
	t.Columns, _ = d.counters(c, t)
	return standard{}.createTable(c, t, name)
}

func (dialect duckdbDialect) plan(c *sqlConn, have, want TableDef, d diff) ([]string, error) {
	keyed, indexed := map[string]bool{}, map[string]bool{} // columns that ALTER TABLE refuses to touch, or to give another type
	for _, col := range have.PrimaryKey {
		keyed[col] = true
	}
	special := false
	for _, ix := range have.Indexes {
		special = special || ix.Definition != "" && slices.ContainsFunc(want.Indexes, func(w IndexDef) bool { return w.Orig == ix.Orig })
		for _, col := range ix.Columns {
			keyed[col] = keyed[col] || ix.Constraint
			indexed[col] = true // even once the index is gone, until the transaction ends
		}
	}
	for _, fk := range have.ForeignKeys {
		for _, col := range fk.Columns {
			keyed[col] = true
		}
	}
	before := map[string]ColumnDef{}
	for _, col := range have.Columns {
		if col.AutoInc {
			col.Default = col.defaultName
		}
		before[col.Orig] = col
	}
	want.Columns = slices.Clone(want.Columns)
	for i := range want.Columns {
		if col := &want.Columns[i]; col.AutoInc && col.Orig != "" {
			if !before[col.Orig].AutoInc {
				return nil, fmt.Errorf("DuckDB cannot turn on auto-increment for %s. Create a sequence with SQL, then write nextval('its_name') as the default.", col.Orig)
			}
			col.Default = before[col.Orig].Default
		}
	}
	renamed := want.Name != have.Orig
	// Renaming a table with foreign keys damages the tables they refer to.
	rebuild := d.key || d.uniqueConstraintsChanged || len(d.addForeign)+len(d.dropForeign) > 0 || renamed && len(have.ForeignKeys) > 0 ||
		len(d.dropped) > 0 && len(keyed)+len(have.Indexes) > 0 ||
		slices.ContainsFunc(d.changed, func(change [2]ColumnDef) bool {
			return keyed[change[0].Orig] || indexed[change[0].Orig] && change[0].Type != change[1].Type
		}) ||
		slices.ContainsFunc(d.renames, func(r [2]string) bool { return keyed[r[0]] })
	if rebuild && have.noRebuild != "" {
		return nil, fmt.Errorf("DuckDB has to rebuild the table for this change, and the editor cannot carry over its %s. Make this change with SQL.", have.noRebuild)
	}
	if special && (renamed || len(d.renames)+len(d.dropped) > 0) {
		return nil, errors.New("This table has an index on an expression, which the editor cannot adjust. Drop the index, make this change, then create the index again with SQL.")
	}

	table, wanted := c.table(have.Schema, have.Orig), c.table(want.Schema, want.Name)
	dropIndexes, addIndexes := d.dropIndexes, d.addIndexes
	if rebuild || renamed || len(d.renames)+len(d.dropped)+len(d.added)+len(d.changed) > 0 { // DuckDB does not alter a table that has indexes
		dropIndexes, addIndexes = have.Indexes, want.Indexes
	}
	var stmts []string
	for _, ix := range dropIndexes {
		if !ix.Constraint {
			stmts = append(stmts, "DROP INDEX "+c.table(have.Schema, ix.Orig))
		}
	}
	cols, create := dialect.counters(c, want)
	want.Columns = cols
	stmts = append(stmts, create...)
	if rebuild {
		stmts = append(stmts, "CREATE TEMP TABLE bullsql_old AS SELECT * FROM "+table, "DROP TABLE "+table,
			dialect.createTable(c, want, want.Name),
			c.copyRows(cols, "temp.bullsql_old", wanted),
			"DROP TABLE temp.bullsql_old")
	} else {
		alter := func(format string, args ...any) {
			stmts = append(stmts, "ALTER TABLE "+table+" "+fmt.Sprintf(format, args...))
		}
		if renamed {
			alter("RENAME TO %s", c.ident(want.Name))
			table = wanted
		}
		for _, col := range d.dropped {
			alter("DROP COLUMN %s", c.ident(col.Orig))
		}
		stmts = append(stmts, c.renameColumns(table, have, d)...)
		for _, col := range cols {
			old, name := before[col.Orig], c.ident(col.Name)
			if col.Orig == "" {
				alter("ADD COLUMN %s", dialect.columnSQL(c, col))
				continue
			}
			if col.Type != old.Type {
				if old.Default != "" { // it may not convert
					alter("ALTER COLUMN %s DROP DEFAULT", name)
					old.Default = ""
				}
				alter("ALTER COLUMN %s TYPE %s", name, col.Type)
			}
			if col.Default == "" && old.Default != "" {
				alter("ALTER COLUMN %s DROP DEFAULT", name)
			} else if col.Default != old.Default {
				alter("ALTER COLUMN %s SET DEFAULT %s", name, col.Default)
			}
			if col.Nullable && !old.Nullable {
				alter("ALTER COLUMN %s DROP NOT NULL", name)
			} else if !col.Nullable && old.Nullable {
				alter("ALTER COLUMN %s SET NOT NULL", name)
			}
		}
	}
	for _, ix := range addIndexes {
		if ix.Definition != "" {
			stmts = append(stmts, ix.Definition)
		} else if !ix.Constraint {
			stmts = append(stmts, dialect.createIndex(c, want, ix))
		}
	}
	return c.inTransaction(stmts), nil
}

func (dialect duckdbDialect) dump(d *dump) {
	c := d.c
	d.exec("BEGIN")
	from := func(function string) string {
		return " FROM " + function + " WHERE " + duckdbScope + " AND NOT internal "
	}
	d.skip("macros", d.query("SELECT DISTINCT function_name"+from("duckdb_functions()")+"AND function_type LIKE '%macro%' ORDER BY 1", d.req.Schema))
	d.skip("types that are not an ENUM", d.query("SELECT type_name"+from("duckdb_types()")+"AND labels IS NULL ORDER BY 1", d.req.Schema))
	d.skip("comments on tables", d.query("SELECT table_name"+from("duckdb_tables()")+"AND comment IS NOT NULL ORDER BY 1", d.req.Schema))
	d.skip("comments on columns", d.query("SELECT table_name || '.' || column_name"+from("duckdb_columns()")+"AND comment IS NOT NULL ORDER BY 1", d.req.Schema))
	d.skip("which member the values of a UNION have", d.query("SELECT table_name || '.' || column_name"+from("duckdb_columns()")+"AND data_type LIKE '%UNION(%' ORDER BY 1", d.req.Schema))

	type name = [2]string // schema and name
	refers := map[name][]name{}
	for _, r := range d.query("SELECT schema_name, table_name, referenced_table FROM duckdb_constraints() WHERE "+duckdbScope+" AND constraint_type = 'FOREIGN KEY'", d.req.Schema) {
		refers[name{r[0], r[1]}] = append(refers[name{r[0], r[1]}], name{r[0], r[2]})
	}
	var tables [][]string // schema, name, SQL
	for _, r := range d.query("SELECT schema_name, table_name, sql"+from("duckdb_tables()")+"ORDER BY 1, 2", d.req.Schema) {
		if d.wants(r[1]) {
			tables = append(tables, r)
		}
	}
	// A foreign key is part of its table, so the table it refers to has to come first.
	var sorted [][]string
	has := func(list [][]string, n name) bool {
		return slices.ContainsFunc(list, func(r []string) bool { return r[0] == n[0] && r[1] == n[1] })
	}
	for rest := tables; len(rest) > 0; {
		at := slices.IndexFunc(rest, func(r []string) bool {
			self := name{r[0], r[1]}
			return !slices.ContainsFunc(refers[self], func(to name) bool { return to != self && has(rest, to) })
		})
		at = max(at, 0)
		sorted = append(sorted, rest[at])
		rest = slices.Delete(slices.Clone(rest), at, at+1)
	}
	for _, r := range sorted {
		for _, to := range refers[name{r[0], r[1]}] {
			if !has(tables, to) {
				d.note("table " + to[1] + ", which has to exist before this file is imported, because " + r[1] + " refers to it")
			}
		}
	}
	d.header()
	d.stmt("BEGIN")
	for _, r := range d.query("SELECT schema_name FROM duckdb_schemas() WHERE "+duckdbScope+" AND schema_name <> 'main' ORDER BY 1", d.req.Schema) {
		if len(d.req.Tables) == 0 || slices.ContainsFunc(tables, func(t []string) bool { return t[0] == r[0] }) {
			d.stmt("CREATE SCHEMA IF NOT EXISTS " + c.ident(r[0]))
		}
	}
	if len(d.req.Tables) == 0 { // the SQL of a table spells its ENUMs out
		for _, r := range d.query("SELECT schema_name, type_name, array_to_string(list_transform(labels, lambda x: '''' || replace(x, '''', '''''') || ''''), ', ')"+from("duckdb_types()")+"AND labels IS NOT NULL ORDER BY 1, 2", d.req.Schema) {
			d.stmt("CREATE TYPE " + c.table(r[0], r[1]) + " AS ENUM (" + r[2] + ")")
		}
	}
	for _, r := range d.query("SELECT sequence_name, schema_name, sql FROM duckdb_sequences() WHERE "+duckdbScope+" ORDER BY 2, 1", d.req.Schema) {
		if len(d.req.Tables) == 0 || slices.ContainsFunc(tables, func(t []string) bool { return strings.Contains(t[2], r[0]) }) {
			// DuckDB leaves out the schema and the quotes. It does start at the next value.
			d.stmt("CREATE SEQUENCE " + c.table(r[1], r[0]) + strings.TrimPrefix(strings.TrimSuffix(r[2], ";"), "CREATE SEQUENCE "+r[0]))
		}
	}
	for _, r := range sorted {
		d.stmt(strings.TrimSuffix(r[2], ";"))
	}
	for _, r := range sorted {
		var cols, literals []string
		for _, col := range d.query("SELECT column_name, data_type FROM information_schema.columns WHERE table_catalog = current_database() AND table_schema = $1 AND table_name = $2 AND is_generated = 'NEVER' ORDER BY ordinal_position", r[0], r[1]) {
			cols = append(cols, col[0])
			text := c.ident(col[0]) + "::VARCHAR"
			switch {
			case col[1] == "BLOB":
				text = "'from_hex(''' || hex(" + c.ident(col[0]) + ") || ''')'"
			case !duckdbPlain.MatchString(col[1]) || col[1] == "FLOAT" || col[1] == "DOUBLE": // which can be infinite
				text = "CASE WHEN contains(" + text + ", chr(0)) THEN '(''' || replace(replace(" + text + ", '''', ''''''), chr(0), ''' || chr(0) || ''') || ''')' ELSE '''' || replace(" + text + ", '''', '''''') || '''' END"
			}
			literals = append(literals, "coalesce("+text+", 'NULL')")
		}
		table := c.table(r[0], r[1])
		d.data(table, "INSERT INTO "+table+" ("+c.idents(cols)+")", literals)
	}
	for _, r := range d.query("SELECT table_name, sql FROM duckdb_indexes() WHERE "+duckdbScope+" ORDER BY schema_name, 1, index_name", d.req.Schema) {
		if d.wants(r[0]) {
			d.stmt(strings.TrimSuffix(r[1], ";"))
		}
	}
	// shortcut: in the order they were made, so one that was replaced can come too late. Sort by what they read if that comes up.
	for _, r := range d.query("SELECT view_name, sql"+from("duckdb_views()")+"ORDER BY view_oid", d.req.Schema) {
		if len(d.req.Tables) == 0 || slices.Contains(d.req.Tables, r[0]) {
			d.stmt(strings.TrimSuffix(r[1], ";"))
		}
	}
	d.stmt("COMMIT")
}
