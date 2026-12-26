package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	_ "modernc.org/sqlite"
)

var sqliteSyntax = syntax{
	reserved: sqliteReserved, words: sqliteWords,
	tokens:    tokenRE([]string{dashComment, blockComment}, []string{plainString}, []string{quotedName, backtickName, bracketName}),
	backticks: true, brackets: true,
	endsHere: func(s *Splitter) bool { // a trigger holds statements of its own
		w := s.words
		if len(w) > 2 && (w[1] == "TEMP" || w[1] == "TEMPORARY") {
			w = w[1:]
		}
		if len(w) > 1 && s.words[0] == "CREATE" && w[1] == "TRIGGER" {
			return s.afterSemicolon && s.lastWord == "END"
		}
		return true
	},
}

type sqliteDialect struct{ standard }

// databaseFile keeps drivers from creating a file that is missing.
func databaseFile(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		err = fmt.Errorf("%s is a folder", path)
	}
	return info, err
}

func (sqliteDialect) open(_ context.Context, c Connection, _ string) (*sql.DB, error) {
	if _, err := databaseFile(c.File); err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: c.File, RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"}
	return sql.Open("sqlite", dsn.String())
}

func (sqliteDialect) loadTable(ctx context.Context, c *sqlConn, t *TableDef) error {
	master, err := lookup(ctx, c.db, "SELECT type, sql FROM sqlite_schema WHERE tbl_name = ? COLLATE NOCASE AND type IN ('table','trigger')", t.Orig)
	if err != nil {
		return err
	}
	autoInc := false
	for _, r := range master {
		if r[0] == "trigger" {
			t.triggers = append(t.triggers, r[1])
			continue
		}
		words := bareWords(r[1])
		autoInc = slices.Contains(words, "AUTOINCREMENT")
		for _, w := range []string{"CHECK", "COLLATE", "GENERATED", "AS", "WITHOUT", "STRICT", "VIRTUAL", "CONFLICT", "DEFERRABLE", "MATCH"} {
			if slices.Contains(words, w) {
				t.noRebuild = w
				break
			}
		}
	}
	cols, err := lookup(ctx, c.db, "SELECT name, type, \"notnull\" = 0, dflt_value, pk, hidden FROM pragma_table_xinfo(?) ORDER BY cid", t.Orig)
	if err != nil {
		return err
	}
	pk := map[string]string{}
	for _, r := range cols {
		col := ColumnDef{Orig: r[0], Name: r[0], Type: r[1], Nullable: truthy(r[2]), Default: r[3], AutoInc: autoInc && r[4] != "0"}
		if r[5] != "0" {
			col.Locked = generatedColumn
		}
		if r[4] != "0" {
			pk[r[4]] = r[0]
		}
		t.Columns = append(t.Columns, col)
	}
	for i := 1; i <= len(pk); i++ {
		t.PrimaryKey = append(t.PrimaryKey, pk[fmt.Sprint(i)])
	}
	indexes, err := lookup(ctx, c.db, `SELECT l.name, l."unique", l.origin, l.partial, m.sql FROM pragma_index_list(?) l LEFT JOIN sqlite_schema m ON m.type = 'index' AND m.name = l.name WHERE l.origin <> 'pk' ORDER BY l.name`, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range indexes {
		ix := IndexDef{Orig: r[0], Name: r[0], Unique: truthy(r[1]), Columns: []string{}, Constraint: r[2] == "u"}
		parts, err := lookup(ctx, c.db, `SELECT name, cid >= 0 AND "desc" = 0 AND coll = 'BINARY' FROM pragma_index_xinfo(?) WHERE key ORDER BY seqno`, r[0])
		if err != nil {
			return err
		}
		simple := !truthy(r[3])
		for _, p := range parts {
			ix.Columns = append(ix.Columns, p[0])
			simple = simple && truthy(p[1])
		}
		if !simple && !ix.Constraint {
			ix.Columns, ix.Definition = []string{}, r[4]
		}
		t.Indexes = append(t.Indexes, ix)
	}
	refs, err := lookup(ctx, c.db, `SELECT id, "table", "from", "to", on_update, on_delete FROM pragma_foreign_key_list(?) ORDER BY id, seq`, t.Orig)
	if err != nil {
		return err
	}
	for _, r := range refs {
		if n := len(t.ForeignKeys); n == 0 || t.ForeignKeys[n-1].Orig != r[0] {
			t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Orig: r[0], RefTable: r[1], RefColumns: []string{}, OnUpdate: r[4], OnDelete: r[5]})
		}
		fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
		fk.Columns = append(fk.Columns, r[2])
		if r[3] != "" { // absent when the key refers to the parent's primary key
			fk.RefColumns = append(fk.RefColumns, r[3])
		}
	}
	return nil
}

func (sqliteDialect) plan(c *sqlConn, have, want TableDef, d diff) ([]string, error) {
	inUse := map[string]bool{} // columns DROP COLUMN refuses
	use := func(cols []string) {
		for _, col := range cols {
			inUse[col] = true
		}
	}
	use(have.PrimaryKey)
	for _, fk := range have.ForeignKeys {
		use(fk.Columns)
	}
	complexIndex := false
	for _, ix := range have.Indexes {
		complexIndex = complexIndex || ix.Definition != ""
		if ix.Constraint {
			use(ix.Columns)
		}
	}
	rebuild := d.key || len(d.changed) > 0 || d.uniqueConstraintsChanged || len(d.addForeign)+len(d.dropForeign) > 0 ||
		slices.ContainsFunc(d.dropped, func(col ColumnDef) bool { return inUse[col.Orig] }) ||
		slices.ContainsFunc(d.added, func(col ColumnDef) bool { return col.AutoInc || !col.Nullable || col.Default != "" })
	if rebuild && have.noRebuild != "" {
		return nil, fmt.Errorf("SQLite has to rebuild the table for this change, and the editor cannot carry over its %s clause. Make this change with SQL.", have.noRebuild)
	}
	if rebuild && (len(d.renames) > 0 || want.Name != have.Orig) && (len(have.triggers) > 0 || complexIndex) {
		return nil, errors.New("this table has triggers or special indexes. Apply the renames first, then the other changes.")
	}

	var stmts []string
	table := c.table(have.Schema, have.Orig)
	if want.Name != have.Orig {
		stmts = append(stmts, "ALTER TABLE "+table+" RENAME TO "+c.ident(want.Name))
		table = c.table(want.Schema, want.Name)
	}
	for _, ix := range d.dropIndexes {
		if !ix.Constraint {
			stmts = append(stmts, "DROP INDEX "+c.table(have.Schema, ix.Orig))
		}
	}
	if !rebuild {
		for _, col := range d.dropped {
			stmts = append(stmts, "ALTER TABLE "+table+" DROP COLUMN "+c.ident(col.Orig))
		}
		stmts = append(stmts, c.renameColumns(table, have, d)...)
		for _, col := range d.added {
			stmts = append(stmts, "ALTER TABLE "+table+" ADD COLUMN "+c.dialect.columnSQL(c, col))
		}
		for _, ix := range d.addIndexes {
			stmts = append(stmts, c.dialect.createIndex(c, want, ix))
		}
		return c.inTransaction(stmts), nil
	}

	// https://www.sqlite.org/lang_altertable.html#otheralter
	from, to := []string{}, []string{}
	for _, col := range want.Columns {
		if col.Orig != "" && col.Locked == "" {
			from, to = append(from, col.Orig), append(to, col.Name)
		}
	}
	temp := "bullsql_new_" + want.Name
	tempLit, nameLit := "'"+strings.ReplaceAll(temp, "'", "''")+"'", "'"+strings.ReplaceAll(want.Name, "'", "''")+"'"
	stmts = append(stmts, "PRAGMA legacy_alter_table = ON", c.dialect.createTable(c, want, temp))
	autoInc := func(t TableDef) bool {
		return slices.ContainsFunc(t.Columns, func(col ColumnDef) bool { return col.AutoInc })
	}
	stmts = append(stmts, fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s", c.table(want.Schema, temp), c.idents(to), c.idents(from), table))
	if autoInc(have) && autoInc(want) { // keep the counter, so deleted ids are not handed out again
		stmts = append(stmts, "DELETE FROM sqlite_sequence WHERE name = "+tempLit,
			"INSERT INTO sqlite_sequence (name, seq) SELECT "+tempLit+", seq FROM sqlite_sequence WHERE name = "+nameLit)
	}
	stmts = append(stmts, "DROP TABLE "+table,
		"ALTER TABLE "+c.table(want.Schema, temp)+" RENAME TO "+c.ident(want.Name),
		"PRAGMA legacy_alter_table = OFF")
	for _, ix := range want.Indexes {
		if ix.Definition != "" {
			stmts = append(stmts, ix.Definition)
		} else if !ix.Constraint {
			stmts = append(stmts, c.dialect.createIndex(c, want, ix))
		}
	}
	stmts = append(stmts, have.triggers...)
	return slices.Concat([]string{"PRAGMA foreign_keys = OFF", "BEGIN"}, stmts,
		[]string{"PRAGMA foreign_key_check", "COMMIT", "PRAGMA foreign_keys = ON"}), nil
}

func (sqliteDialect) dump(d *dump) {
	c := d.c
	d.exec("BEGIN")
	var virtual [][]string
	special := map[string]bool{}
	for _, r := range d.query("SELECT name, type FROM pragma_table_list WHERE schema = 'main' AND type IN ('virtual','shadow') ORDER BY name") {
		special[r[0]] = true
		if r[1] == "virtual" {
			virtual = append(virtual, r[:1])
		}
	}
	d.skip("virtual tables", virtual)
	d.header()
	d.stmt("PRAGMA foreign_keys = OFF")
	d.stmt("BEGIN TRANSACTION")
	objects := d.query("SELECT type, name, tbl_name, sql FROM sqlite_schema WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' ORDER BY rowid")
	wanted := func(r []string) bool {
		return d.wants(r[2]) && !special[r[2]] && (r[0] != "view" || len(d.req.Tables) == 0 || slices.Contains(d.req.Tables, r[1]))
	}
	for _, r := range objects {
		if r[0] == "table" && wanted(r) {
			d.stmt(r[3])
		}
	}
	for _, r := range objects {
		if r[0] != "table" || !wanted(r) {
			continue
		}
		var cols, literals []string
		for _, col := range d.query("SELECT name FROM pragma_table_xinfo(?) WHERE hidden = 0 ORDER BY cid", r[1]) {
			name := c.ident(col[0])
			cols = append(cols, col[0])
			// quote() stops at a NUL character.
			literals = append(literals, "CASE WHEN typeof("+name+") = 'text' AND instr(CAST("+name+" AS BLOB), x'00') > 0 THEN 'CAST(X''' || hex("+name+") || ''' AS TEXT)' ELSE quote("+name+") END")
		}
		table := c.ident(r[1])
		d.data(table, "INSERT INTO "+table+" ("+c.idents(cols)+")", literals)
	}
	if len(d.query("SELECT 1 FROM sqlite_schema WHERE name = 'sqlite_sequence'")) > 0 {
		for _, r := range d.query("SELECT quote(name), seq, name FROM sqlite_sequence ORDER BY name") {
			if d.wants(r[2]) {
				d.stmt("DELETE FROM sqlite_sequence WHERE name = " + r[0])
				d.stmt("INSERT INTO sqlite_sequence (name, seq) VALUES (" + r[0] + ", " + r[1] + ")")
			}
		}
	}
	for _, r := range objects {
		if r[0] != "table" && wanted(r) {
			d.stmt(r[3])
		}
	}
	d.stmt("COMMIT")
}

// begin takes the write lock first. A plain BEGIN fails later, without waiting, if
// someone else is writing.
func (sqliteDialect) begin() string { return "BEGIN IMMEDIATE" }

// inTransaction tries a plain BEGIN, which takes no lock and is refused inside a transaction.
func (sqliteDialect) inTransaction(ctx context.Context, s *sqlSession) (bool, error) {
	ctx = context.WithoutCancel(ctx) // or a cancel between the two, or late in the first, leaves the transaction open
	if _, err := s.run(ctx, "BEGIN", 0); err != nil {
		if strings.Contains(err.Error(), "within a transaction") {
			return true, nil
		}
		return false, err
	}
	_, err := s.run(ctx, "ROLLBACK", 0)
	return false, err
}

func (sqliteDialect) stream(ctx context.Context, s *sqlSession, stmt string, _ int, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error) {
	rows, err := s.conn.QueryContext(ctx, stmt)
	if err != nil {
		return 0, err
	}
	defer func() { rows.Close() }()
	cols, err := columns(rows)
	if err != nil {
		return 0, err
	}
	if readsOnly(stmt) && slices.ContainsFunc(cols, func(c Column) bool {
		return c.Type == "DATE" || c.Type == "DATETIME" || c.Type == "TIMESTAMP"
	}) {
		// The driver rewrites text in date columns. An expression has no declared
		// type, so reading through one returns the text exactly as stored.
		names, exprs := make([]string, len(cols)), make([]string, len(cols))
		for i := range cols {
			names[i] = fmt.Sprintf("c%d", i)
			exprs[i] = "+" + names[i]
		}
		rows.Close()
		rows, err = s.conn.QueryContext(ctx, fmt.Sprintf("WITH q(%s) AS (\n%s\n) SELECT %s FROM q",
			strings.Join(names, ","), stmt, strings.Join(exprs, ",")))
		if err != nil {
			rows, err = s.conn.QueryContext(ctx, stmt)
		}
		if err != nil {
			return 0, err
		}
	}
	value := func(v any, _ string) any { return normalise(v, "BLOB") } // the only value that arrives as bytes
	if err := readRows(rows, cols, value, onColumns, onRow); err != nil || len(cols) > 0 {
		return 0, err
	}
	rows.Close()
	if slices.Contains([]string{"INSERT", "UPDATE", "DELETE", "REPLACE", "WITH"}, firstWord(stmt)) {
		err = s.conn.QueryRowContext(ctx, "SELECT changes()").Scan(&affected)
	}
	return max(affected, 0), err
}

func (sqliteDialect) listColumns(ctx context.Context, c *sqlConn) ([][]string, error) {
	tables, err := lookup(ctx, c.db, `SELECT name, type = 'view' FROM sqlite_schema WHERE type IN ('table','view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	rows := [][]string{{"main", "", "", "", "", ""}}
	for _, t := range tables {
		// A view over a missing table fails here; list it without columns.
		cols, _ := lookup(ctx, c.db, "SELECT name, type, pk > 0 FROM pragma_table_xinfo(?) WHERE hidden <> 1 ORDER BY cid", t[0])
		for _, col := range cols {
			rows = append(rows, []string{"main", t[0], t[1], col[0], col[1], col[2]})
		}
		if len(cols) == 0 {
			rows = append(rows, []string{"main", t[0], t[1], "", "", ""})
		}
	}
	return rows, nil
}

// definition only knows views, because functions in SQLite belong to the program that opens the file.
func (sqliteDialect) definition(ctx context.Context, c *sqlConn, _, _, name, _ string) (string, error) {
	return lookupText(ctx, c, "SELECT sql FROM sqlite_schema WHERE type = 'view' AND name = ?", name)
}

func (sqliteDialect) keyQuery(c *sqlConn, schema, table string) string {
	in := ""
	if schema != "" {
		in = ", " + c.dialect.literal(schema)
	}
	return "SELECT name FROM pragma_table_info(" + c.dialect.literal(table) + in + ") WHERE pk > 0 ORDER BY pk"
}

func (sqliteDialect) checkTable(t TableDef) error {
	if slices.ContainsFunc(t.Columns, func(col ColumnDef) bool {
		return col.AutoInc && !slices.Equal(t.PrimaryKey, []string{col.Name})
	}) {
		return errors.New("SQLite only allows auto-increment on a column that is the whole primary key")
	}
	return nil
}

func (sqliteDialect) createTable(c *sqlConn, t TableDef, name string) string {
	if slices.ContainsFunc(t.Columns, func(col ColumnDef) bool { return col.AutoInc }) {
		t.PrimaryKey = nil // columnSQL has it
	}
	return standard{}.createTable(c, t, name)
}

func (sqliteDialect) columnSQL(c *sqlConn, col ColumnDef) string {
	if col.AutoInc { // SQLite only accepts it as part of the key
		return c.ident(col.Name) + " INTEGER PRIMARY KEY AUTOINCREMENT"
	}
	out := strings.TrimSpace(c.ident(col.Name) + " " + col.Type)
	if !col.Nullable {
		out += " NOT NULL"
	}
	if col.Default != "" {
		out += " DEFAULT (" + col.Default + ")"
	}
	return out
}

func (sqliteDialect) foreignKeySQL(c *sqlConn, fk ForeignKey) string {
	fk.Name, fk.RefSchema = "", "" // SQLite does not report names, and refers only to the same database
	return standard{}.foreignKeySQL(c, fk)
}

// createIndex puts the schema on the index, not the table.
func (sqliteDialect) createIndex(c *sqlConn, t TableDef, ix IndexDef) string {
	return "CREATE " + ix.kind() + c.table(t.Schema, ix.Name) + " ON " + c.ident(t.Name) + " (" + c.idents(ix.Columns) + ")"
}

// beforeImport turns foreign keys off, which has no effect inside a
// transaction and so cannot come from the file, and checks them at the end.
func (sqliteDialect) beforeImport(ctx context.Context, s *sqlSession, _ TransferRequest) (finish func() error, err error) {
	if _, err := s.exec(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return nil, err
	}
	broken, err := s.exec(ctx, "PRAGMA foreign_key_check")
	return func() error {
		now, err := s.exec(ctx, "PRAGMA foreign_key_check")
		if err == nil && now > broken {
			err = errors.New("the file leaves rows whose foreign key points to nothing. Nothing was imported.")
		}
		return err
	}, err
}
