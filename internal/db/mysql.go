package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

var mysqlSyntax = syntax{
	reserved: mysqlReserved, words: mysqlWords,
	tokens:    tokenRE([]string{dashComment, blockComment, hashComment}, []string{escapedString, doubleQuoteStr}, []string{backtickName}),
	backticks: true, backslashes: true, mysqlComments: true, delimiters: true,
}

// mysqlDialect covers MariaDB too.
type mysqlDialect struct {
	standard
	mariadb bool
}

func (m *mysqlDialect) open(ctx context.Context, c Connection, password string) (*sql.DB, error) {
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	cfg.User, cfg.Passwd, cfg.DBName = c.User, password, c.Database
	cfg.Timeout = connectTimeout
	cfg.ConnectionAttributes = "program_name:" + appName
	switch c.TLS {
	case "prefer":
		cfg.TLSConfig = "preferred"
	case "require":
		cfg.TLSConfig = "skip-verify"
	case "verify-full":
		cfg.TLS = &tls.Config{ServerName: c.Host}
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	pool := sql.OpenDB(connector)
	var version string
	if err := pool.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		pool.Close()
		return nil, err
	}
	m.mariadb = strings.Contains(version, "MariaDB")
	return pool, nil
}

// inTransaction uses a savepoint, because MySQL has no way to ask. It forgets one
// at once if no transaction is open.
func (*mysqlDialect) inTransaction(ctx context.Context, s *sqlSession) (bool, error) {
	if _, err := s.run(ctx, "SAVEPOINT bullsql_edit", 0); err != nil {
		return false, err
	}
	_, err := s.run(ctx, "RELEASE SAVEPOINT bullsql_edit", 0)
	var refused *mysql.MySQLError
	if errors.As(err, &refused) && refused.Number == 1305 { // SAVEPOINT does not exist
		return false, nil
	}
	return err == nil, err
}

func (*mysqlDialect) lockRow(table, where string) string { return table + where + " FOR UPDATE" }

func (*mysqlDialect) stream(ctx context.Context, s *sqlSession, stmt string, limit int, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error) {
	if s.id == 0 {
		if err := s.conn.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&s.id); err != nil {
			return 0, err
		}
	}
	if limit != s.selectLimit {
		value := "DEFAULT"
		if limit > 0 {
			value = strconv.Itoa(limit + 1)
		}
		if _, err := s.conn.ExecContext(ctx, "SET SQL_SELECT_LIMIT="+value); err != nil {
			return 0, err
		}
		s.selectLimit = limit
	}
	ctx, done := s.killOnCancel(ctx)
	defer done()
	rows, err := s.conn.QueryContext(ctx, stmt)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cols, err := columns(rows)
	if err != nil {
		return 0, err
	}
	if err := readRows(rows, cols, normalise, onColumns, onRow); err != nil || len(cols) > 0 {
		return 0, err
	}
	rows.Close()
	err = s.conn.QueryRowContext(ctx, "SELECT ROW_COUNT()").Scan(&affected)
	return max(affected, 0), err
}

// killOnCancel stops the query on the server when ctx ends. The driver alone
// would only drop the connection and leave the query running.
func (s *sqlSession) killOnCancel(ctx context.Context) (context.Context, func()) {
	inner, cancel := context.WithCancel(context.WithoutCancel(ctx))
	killed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(killed)
		killCtx, done := context.WithTimeout(inner, 5*time.Second)
		defer done()
		if _, err := s.c.db.ExecContext(killCtx, fmt.Sprintf("KILL QUERY %d", s.id)); err != nil {
			cancel()
			return
		}
		time.AfterFunc(5*time.Second, cancel)
	})
	return inner, func() {
		if !stop() {
			<-killed
		}
		cancel()
	}
}

var (
	mysqlNumericRE  = regexp.MustCompile(`(?i)^(tiny|small|medium|big)?int|^(decimal|float|double|year)`)
	mysqlTextRE     = regexp.MustCompile(`(?i)char|text|^enum|^set`)
	mysqlGeometryRE = regexp.MustCompile(`(?i)^(geom|point|linestring|polygon|multi)`)
	mysqlOnUpdateRE = regexp.MustCompile(`(?i)on update (\S+)`)
	mysqlExtraRE    = regexp.MustCompile(`(?i)on update \S+|auto_increment|default_generated`)
)

func (m *mysqlDialect) loadTable(ctx context.Context, c *sqlConn, t *TableDef) error {
	cols, err := lookup(ctx, c.db, `
		SELECT column_name, column_type, is_nullable = 'YES', column_default, column_default IS NOT NULL, extra, collation_name, column_comment, COALESCE(generation_expression, '') <> ''
		FROM information_schema.columns WHERE table_schema = ? AND table_name = ? ORDER BY ordinal_position`, t.Schema, t.Orig)
	if err != nil {
		return err
	}
	checked := map[string]bool{}
	if m.mariadb { // only MariaDB keeps CHECK as part of the column
		checks, err := lookup(ctx, c.db, "SELECT constraint_name FROM information_schema.check_constraints WHERE constraint_schema = ? AND table_name = ? AND level = 'Column'", t.Schema, t.Orig)
		if err != nil {
			return err
		}
		for _, r := range checks {
			checked[r[0]] = true
		}
	}
	for _, r := range cols {
		extra := strings.ToLower(r[5])
		col := ColumnDef{Orig: r[0], Name: r[0], Type: r[1], Nullable: truthy(r[2]), AutoInc: strings.Contains(extra, "auto_increment"), collation: r[6], comment: r[7]}
		if truthy(r[4]) {
			col.Default = m.defaultSQL(r[3], r[1], extra)
		}
		if on := mysqlOnUpdateRE.FindStringSubmatch(r[5]); on != nil {
			col.onUpdate = on[1]
		}
		switch {
		case truthy(r[8]):
			col.Locked = generatedColumn
		case checked[r[0]]:
			col.Locked = "This column has a CHECK, which the editor would drop. Change it with SQL."
		case mysqlGeometryRE.MatchString(r[1]):
			col.Locked = "Spatial columns can only be changed with SQL."
		case strings.TrimSpace(mysqlExtraRE.ReplaceAllString(extra, "")) != "":
			col.Locked = "This column is " + extra + ". Change it with SQL."
		}
		t.Columns = append(t.Columns, col)
	}
	expression := "expression"
	if m.mariadb {
		expression = "NULL"
	}
	parts, err := lookup(ctx, c.db, `
		SELECT index_name, non_unique = 0, column_name, sub_part IS NULL AND COALESCE(collation, 'A') = 'A' AND index_type = 'BTREE' AND column_name IS NOT NULL, index_type, COALESCE(column_name, `+expression+`), sub_part
		FROM information_schema.statistics WHERE table_schema = ? AND table_name = ? ORDER BY index_name, seq_in_index`, t.Schema, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range parts {
		if r[0] == "PRIMARY" {
			t.PrimaryKey = append(t.PrimaryKey, r[2])
			continue
		}
		if n := len(t.Indexes); n == 0 || t.Indexes[n-1].Name != r[0] {
			t.Indexes = append(t.Indexes, IndexDef{Orig: r[0], Name: r[0], Unique: truthy(r[1]), Columns: []string{}})
		}
		ix := &t.Indexes[len(t.Indexes)-1]
		ix.Columns = append(ix.Columns, r[2])
		if !truthy(r[3]) && ix.Definition == "" {
			ix.Definition = r[4] + " index with options"
		}
	}
	for i := range t.Indexes {
		if t.Indexes[i].Definition != "" {
			t.Indexes[i].Columns = []string{}
		}
	}
	refs, err := lookup(ctx, c.db, `
		SELECT k.constraint_name, k.column_name, k.referenced_table_schema, k.referenced_table_name, k.referenced_column_name, r.update_rule, r.delete_rule
		FROM information_schema.key_column_usage k
		JOIN information_schema.referential_constraints r ON r.constraint_schema = k.constraint_schema AND r.constraint_name = k.constraint_name AND r.table_name = k.table_name
		WHERE k.table_schema = ? AND k.table_name = ? AND k.referenced_table_name IS NOT NULL ORDER BY k.constraint_name, k.ordinal_position`, t.Schema, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range refs {
		if n := len(t.ForeignKeys); n == 0 || t.ForeignKeys[n-1].Name != r[0] {
			t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Orig: r[0], Name: r[0], RefSchema: r[2], RefTable: r[3], OnUpdate: r[5], OnDelete: r[6]})
		}
		fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
		fk.Columns, fk.RefColumns = append(fk.Columns, r[1]), append(fk.RefColumns, r[4])
	}
	return nil
}

// defaultSQL turns information_schema's notation back into SQL.
func (m *mysqlDialect) defaultSQL(value, colType, extra string) string {
	switch {
	case m.mariadb: // already SQL
		if value == "NULL" {
			return ""
		}
		return value
	case strings.Contains(extra, "default_generated"):
		if strings.HasPrefix(strings.ToUpper(value), "CURRENT_TIMESTAMP") {
			return value
		}
		return "(" + strings.ReplaceAll(value, `\'`, `'`) + ")"
	case mysqlNumericRE.MatchString(colType), isBinaryType(colType) && (strings.HasPrefix(value, "b'") || strings.HasPrefix(value, "0x")):
		return value
	}
	return mysqlString(value)
}

func mysqlString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(s) + "'"
}

// plan puts everything it can into one ALTER TABLE, which MySQL applies
// completely or not at all.
func (*mysqlDialect) plan(c *sqlConn, have, want TableDef, d diff) ([]string, error) {
	var stmts, parts []string
	table := "ALTER TABLE " + c.table(have.Schema, have.Orig) + "\n  "
	for _, fk := range d.dropForeign {
		parts = append(parts, "DROP FOREIGN KEY "+c.ident(fk.Orig))
	}
	if len(parts) > 0 { // a key of the same name cannot be added back in the same statement
		stmts = append(stmts, table+strings.Join(parts, ",\n  "))
		parts = nil
	}
	for _, ix := range d.dropIndexes {
		parts = append(parts, "DROP INDEX "+c.ident(ix.Orig))
	}
	if d.key && len(have.PrimaryKey) > 0 {
		parts = append(parts, "DROP PRIMARY KEY")
	}
	for _, col := range d.dropped {
		parts = append(parts, "DROP COLUMN "+c.ident(col.Orig))
	}
	changed := map[string]bool{}
	for _, change := range d.changed {
		changed[change[1].Orig] = true
		parts = append(parts, "CHANGE COLUMN "+c.ident(change[1].Orig)+" "+c.dialect.columnSQL(c, change[1]))
	}
	for _, r := range d.renames {
		if !changed[r[0]] {
			parts = append(parts, "RENAME COLUMN "+c.ident(r[0])+" TO "+c.ident(r[1]))
		}
	}
	for _, col := range d.added {
		parts = append(parts, "ADD COLUMN "+c.dialect.columnSQL(c, col))
	}
	if d.key && len(want.PrimaryKey) > 0 {
		parts = append(parts, "ADD PRIMARY KEY ("+c.idents(want.PrimaryKey)+")")
	}
	for _, ix := range d.addIndexes {
		kind := "ADD INDEX "
		if ix.Unique {
			kind = "ADD UNIQUE INDEX "
		}
		parts = append(parts, kind+c.ident(ix.Name)+" ("+c.idents(ix.Columns)+")")
	}
	for _, fk := range d.addForeign {
		parts = append(parts, "ADD "+c.dialect.foreignKeySQL(c, fk))
	}
	if want.Name != have.Orig {
		parts = append(parts, "RENAME TO "+c.table(want.Schema, want.Name))
	}
	if len(parts) > 0 {
		stmts = append(stmts, table+strings.Join(parts, ",\n  "))
	}
	return stmts, nil
}

func (*mysqlDialect) dump(d *dump) {
	c := d.c
	schema := d.req.Schema
	if schema == "" {
		schema = c.database
	}
	if schema == "" {
		d.err = errors.New("Choose a database to export.")
		return
	}
	d.exec("USE " + c.ident(schema))
	d.exec("SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ")
	d.exec("SET SESSION time_zone = '+00:00'")
	d.exec("SET SESSION sql_mode = ''")
	d.exec("SET SESSION sql_quote_show_create = 1")
	d.exec("START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY")

	var tables []string
	for _, r := range d.query("SELECT table_name FROM information_schema.tables WHERE table_schema = ? AND table_type = 'BASE TABLE' ORDER BY table_name", schema) {
		if d.wants(r[0]) {
			tables = append(tables, r[0])
		}
	}
	d.skip("views", d.query("SELECT table_name FROM information_schema.views WHERE table_schema = ? ORDER BY 1", schema))
	d.skip("functions and procedures", d.query("SELECT routine_name FROM information_schema.routines WHERE routine_schema = ? ORDER BY 1", schema))
	d.skip("triggers", d.query("SELECT trigger_name FROM information_schema.triggers WHERE trigger_schema = ? ORDER BY 1", schema))
	d.skip("events", d.query("SELECT event_name FROM information_schema.events WHERE event_schema = ? ORDER BY 1", schema))
	d.header()
	for _, set := range []string{"NAMES utf8mb4", "FOREIGN_KEY_CHECKS = 0", "UNIQUE_CHECKS = 0", "SQL_MODE = 'NO_AUTO_VALUE_ON_ZERO'", "TIME_ZONE = '+00:00'"} {
		d.stmt("SET " + set)
	}
	for _, t := range tables {
		for _, r := range d.query("SHOW CREATE TABLE " + c.ident(t)) {
			d.stmt("\n" + r[1])
		}
		var cols, literals []string
		for _, r := range d.query("SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = ? AND table_name = ? AND COALESCE(generation_expression, '') = '' ORDER BY ordinal_position", schema, t) {
			name := c.ident(r[0])
			cols = append(cols, r[0])
			switch {
			case isBinaryType(r[1]) || mysqlGeometryRE.MatchString(r[1]):
				literals = append(literals, "CASE WHEN "+name+" IS NULL THEN 'NULL' WHEN LENGTH("+name+") = 0 THEN '''''' ELSE CONCAT('0x', HEX("+name+")) END")
			case r[1] == "float": // printed with six digits unless widened
				literals = append(literals, "QUOTE("+name+" + 0E0)")
			default:
				literals = append(literals, "QUOTE("+name+")")
			}
		}
		d.data(c.ident(t), "INSERT INTO "+c.ident(t)+" ("+c.idents(cols)+")", literals)
	}
	d.printf("\n")
	d.stmt("SET FOREIGN_KEY_CHECKS = 1")
	d.stmt("SET UNIQUE_CHECKS = 1")
}

func (*mysqlDialect) listColumns(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `
		SELECT s.schema_name, t.table_name, t.table_type LIKE '%VIEW%', c.column_name, c.column_type, c.column_key = 'PRI'
		FROM information_schema.schemata s
		LEFT JOIN information_schema.tables t ON t.table_schema = s.schema_name
		LEFT JOIN information_schema.columns c ON c.table_schema = t.table_schema AND c.table_name = t.table_name
		WHERE s.schema_name = ? OR ? = '' AND s.schema_name NOT IN ('information_schema','mysql','performance_schema','sys')
		ORDER BY s.schema_name, t.table_name, c.ordinal_position`, c.database, c.database)
}

func (*mysqlDialect) listFunctions(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `
		SELECT r.routine_schema, r.routine_name, LOWER(r.routine_type), '', CONCAT(IF(p.parameter_mode IN ('OUT','INOUT'), CONCAT(p.parameter_mode, ' '), ''), p.parameter_name), p.dtd_identifier
		FROM information_schema.routines r
		LEFT JOIN information_schema.parameters p ON p.specific_schema = r.routine_schema AND p.specific_name = r.specific_name AND p.routine_type = r.routine_type AND p.ordinal_position > 0
		WHERE r.routine_type IN ('FUNCTION','PROCEDURE') AND (r.routine_schema = ? OR ? = '' AND r.routine_schema NOT IN ('information_schema','mysql','performance_schema','sys'))
		ORDER BY r.routine_schema, r.routine_name, r.routine_type, p.ordinal_position`, c.database, c.database)
}

func (*mysqlDialect) definition(ctx context.Context, c *sqlConn, kind, schema, name, _ string) (string, error) {
	rows, err := lookup(ctx, c.db, "SHOW CREATE "+strings.ToUpper(kind)+" "+c.table(schema, name))
	if err != nil || len(rows) == 0 {
		return "", err
	}
	if kind == View {
		return rows[0][1], nil
	}
	if rows[0][2] == "" {
		return "", nil
	}
	use := ""
	if c.database == "" { // the statement does not name it
		use = "USE " + c.ident(schema) + ";\n"
	}
	// The semicolons in its body must not end the statement.
	return use + "DELIMITER $$\n" + rows[0][2] + "$$\nDELIMITER ;", nil
}

func (*mysqlDialect) keyQuery(c *sqlConn, schema, table string) string {
	in := "DATABASE()"
	if schema != "" {
		in = c.dialect.literal(schema)
	}
	where := " WHERE table_schema = " + in + " AND table_name = " + c.dialect.literal(table)
	return "SELECT column_name FROM information_schema.columns c" + where + " AND column_key = 'PRI' ORDER BY (SELECT seq_in_index FROM information_schema.statistics s" +
		where + " AND index_name = 'PRIMARY' AND s.column_name = c.column_name)"
}

func (*mysqlDialect) ident(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func (*mysqlDialect) literal(v any) string {
	out := standard{}.literal(v)
	if strings.Contains(out, `\`) { // this form does not depend on session settings
		return "_utf8mb4 x'" + hex.EncodeToString([]byte(cellText(v))) + "'"
	}
	return out
}

func (*mysqlDialect) undoesTableChanges() bool { return false }

func (*mysqlDialect) columnSQL(c *sqlConn, col ColumnDef) string {
	out := strings.TrimSpace(c.ident(col.Name) + " " + col.Type)
	if col.collation != "" && mysqlTextRE.MatchString(col.Type) {
		charset, _, _ := strings.Cut(col.collation, "_")
		out += " CHARACTER SET " + charset + " COLLATE " + col.collation
	}
	if col.Nullable {
		out += " NULL"
	} else {
		out += " NOT NULL"
	}
	if col.Default != "" {
		out += " DEFAULT " + col.Default
	}
	if col.AutoInc {
		out += " AUTO_INCREMENT"
	}
	if col.onUpdate != "" {
		out += " ON UPDATE " + col.onUpdate
	}
	if col.comment != "" {
		out += " COMMENT " + mysqlString(col.comment)
	}
	return out
}

func (*mysqlDialect) beforeImport(ctx context.Context, s *sqlSession, req TransferRequest) (finish func() error, err error) {
	if req.Schema != "" {
		_, err = s.exec(ctx, "USE "+s.c.ident(req.Schema))
	}
	return func() error { return nil }, err
}
