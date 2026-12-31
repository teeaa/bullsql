package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

var mssqlSyntax = syntax{
	reserved: mssqlReserved, words: mssqlWords,
	tokens:   tokenRE([]string{dashComment, blockComment}, []string{plainString}, []string{quotedName, bracketName}),
	brackets: true, nestedComments: true, batches: true,
	endsHere: func(s *Splitter) bool {
		s.batch = s.batch || s.lastWord == "BEGIN"
		return !s.batch
	},
}

// mssqlDialect needs SQL Server 2017 or later.
type mssqlDialect struct{ standard }

func (mssqlDialect) open(_ context.Context, c Connection, password string) (*sql.DB, error) {
	options := url.Values{"database": {c.Database}, "app name": {appName}}
	switch c.TLS {
	case "disable":
		options.Set("encrypt", "disable")
	case "verify-full":
		options.Set("encrypt", "true")
	default: // every server can encrypt, so "prefer" and "require" are the same
		options.Set("encrypt", "true")
		options.Set("trustservercertificate", "true")
	}
	dsn := url.URL{Scheme: "sqlserver", User: url.UserPassword(c.User, password), Host: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), RawQuery: options.Encode()}
	cfg, err := msdsn.Parse(dsn.String())
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(mssql.NewConnectorConfig(cfg)), nil
}

// mssqlActs lists reserved words that begin a statement with an effect. Such a
// statement can follow a query without a semicolon.
var mssqlActs = strings.Fields("ALTER BACKUP BEGIN BULK CHECKPOINT CLOSE COMMIT CREATE DBCC DEALLOCATE DECLARE DENY DROP EXEC EXECUTE GOTO GRANT IF KILL OPEN PRINT RAISERROR RECONFIGURE RESTORE RETURN REVERT REVOKE ROLLBACK SAVE SET SHUTDOWN THROW TRUNCATE UPDATETEXT USE WAITFOR WHILE WRITETEXT")

func (mssqlDialect) stream(ctx context.Context, s *sqlSession, stmt string, _ int, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error) {
	query := stmt
	if w := firstWord(stmt); w != "CREATE" && w != "ALTER" { // those would store it
		query += "\n;" // MERGE does not run without one
	}
	// The driver takes a passed deadline for a network error and drops the
	// session, so it only gets to see a plain cancel.
	inner, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	rows, err := s.conn.QueryContext(inner, query)
	if err != nil {
		return 0, mssqlError(err)
	}
	defer rows.Close()
	// Closing the rows early cancels whatever the batch has left to do, so that
	// is only safe if all of it just reads.
	canStop := readsOnly(SQLServer, stmt) && !slices.ContainsFunc(tokens(SQLServer, stmt), func(w token) bool { return w.is(mssqlActs...) })
	results, stopped := 0, false
	for more := true; more; more = rows.NextResultSet() {
		cols, err := columns(rows)
		if err != nil {
			return 0, mssqlError(err)
		}
		if len(cols) > 0 {
			results++
		}
		if results > 1 {
			for rows.Next() { // to the end, where errors are
			}
			continue
		}
		if err := readRows(rows, cols, mssqlValue, onColumns, func(row []any) error {
			if stopped {
				return nil
			}
			err := onRow(row)
			if stopped = errors.Is(err, errStop); stopped && !canStop {
				return nil
			}
			return err
		}); err != nil {
			return 0, mssqlError(err)
		}
		if stopped && canStop {
			return 0, nil
		}
	}
	if err := rows.Err(); err != nil {
		return 0, mssqlError(err)
	}
	if results > 1 {
		s.notice = fmt.Sprintf("This ran as one batch, which returned %d results. Only the first is shown.", results)
	}
	if results > 0 {
		return 0, nil
	}
	rows.Close()
	err = s.conn.QueryRowContext(ctx, "SELECT ROWCOUNT_BIG()").Scan(&affected)
	return affected, mssqlError(err)
}

func mssqlValue(v any, dbType string) any {
	switch v := v.(type) {
	case float64:
		if dbType == "REAL" { // widened by the driver
			return number(strconv.FormatFloat(v, 'g', -1, 32))
		}
	case time.Time:
		switch dbType {
		case "DATE":
			return v.Format("2006-01-02")
		case "TIME":
			return v.Format("15:04:05.9999999")
		case "DATETIME", "SMALLDATETIME":
			// Without the T, reading it back depends on the language of the login.
			return v.Format("2006-01-02T15:04:05.999")
		case "DATETIMEOFFSET":
			return v.Format("2006-01-02 15:04:05.9999999 -07:00")
		}
	case []byte:
		switch dbType {
		case "DECIMAL", "MONEY", "SMALLMONEY":
			return number(string(v))
		case "UNIQUEIDENTIFIER":
			var id mssql.UniqueIdentifier
			if id.Scan(v) == nil {
				return id.String()
			}
		}
		if n, ok := number(string(v)).(json.Number); ok && dbType == "SQL_VARIANT" { // a decimal, which the driver gives as text
			return n
		}
		return slices.Clone(v)
	}
	return normalise(v, dbType)
}

// mssqlError puts every message on a line of its own, in the order they came.
func mssqlError(err error) error {
	me, ok := errors.AsType[mssql.Error](err)
	if !ok {
		return err
	}
	var lines []string
	for _, e := range me.All {
		if e.Number == 3621 { // "The statement has been terminated." follows most errors
			continue
		}
		line := e.Message
		if e.LineNo > 1 {
			line += fmt.Sprintf(" (line %d)", e.LineNo)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = []string{me.Message}
	}
	return fmt.Errorf("%s\nError %d", strings.Join(lines, "\n"), me.Number)
}

func (mssqlDialect) ident(name string) string {
	return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
}

var lineContinuationRE = regexp.MustCompile(`\\(\r?\n)`)

func (mssqlDialect) literal(v any) string {
	switch v := v.(type) {
	case bool:
		if v {
			return "1"
		}
		return "0"
	case []byte:
		return "0x" + hex.EncodeToString(v)
	}
	out := standard{}.literal(v)
	if !strings.HasPrefix(out, "'") {
		return out
	}
	// The server drops a backslash together with the line break after it, so it gets both twice.
	return "N" + lineContinuationRE.ReplaceAllString(out, `\\$1$1`)
}

func (mssqlDialect) placeholder(n int) string { return fmt.Sprintf("@p%d", n) }

func (mssqlDialect) maxParameters() int { return 2000 } // the server allows 2100, and the driver needs a few

func (mssqlDialect) begin() string { return "BEGIN TRANSACTION" }

func (mssqlDialect) inTransaction(ctx context.Context, s *sqlSession) (bool, error) {
	open, err := s.run(ctx, "SELECT @@TRANCOUNT", 0)
	return err == nil && cellText(open.Rows[0][0]) != "0", err
}

func (mssqlDialect) lockRow(table, where string) string { return table + " WITH (UPDLOCK)" + where }

func (mssqlDialect) page(query, order string, limit, offset int) string {
	if order == "" {
		order = " ORDER BY (SELECT NULL)" // OFFSET needs one
	}
	return fmt.Sprintf("%s%s OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", query, order, offset, limit)
}

var mssqlBinaryRE = regexp.MustCompile(`(?i)^(var)?binary|^image|^timestamp|^rowversion|^geography|^geometry|^hierarchyid`)

func (mssqlDialect) isBinary(columnType string) bool { return mssqlBinaryRE.MatchString(columnType) }

// The type of column c. Types that people define are written as what they are based on.
const mssqlBaseType = `TYPE_NAME(IIF(c.system_type_id = 240, c.user_type_id, c.system_type_id)) + CASE
	WHEN TYPE_NAME(c.system_type_id) IN ('varchar', 'char', 'varbinary', 'binary') THEN '(' + IIF(c.max_length = -1, 'max', CONVERT(varchar(10), c.max_length)) + ')'
	WHEN TYPE_NAME(c.system_type_id) IN ('nvarchar', 'nchar') THEN '(' + IIF(c.max_length = -1, 'max', CONVERT(varchar(10), c.max_length / 2)) + ')'
	WHEN TYPE_NAME(c.system_type_id) IN ('decimal', 'numeric') THEN CONCAT('(', c.precision, ',', c.scale, ')')
	WHEN TYPE_NAME(c.system_type_id) IN ('datetime2', 'datetimeoffset', 'time') THEN CONCAT('(', c.scale, ')')
	ELSE '' END`

// The same, but with the names of those types. t is the type's row in sys.types.
const mssqlType = `CASE WHEN t.is_user_defined = 1 THEN QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name) ELSE ` + mssqlBaseType + ` END`

func (mssqlDialect) listColumns(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `
		SELECT s.name, o.name, IIF(o.type = 'V', 1, 0), c.name, `+mssqlType+`, IIF(k.column_id IS NULL, 0, 1)
		FROM sys.schemas s
		LEFT JOIN sys.objects o ON o.schema_id = s.schema_id AND o.type IN ('U', 'V') AND o.is_ms_shipped = 0
		LEFT JOIN sys.columns c ON c.object_id = o.object_id
		LEFT JOIN sys.types t ON t.user_type_id = c.user_type_id
		LEFT JOIN (SELECT ic.object_id, ic.column_id FROM sys.indexes i JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
			WHERE i.is_primary_key = 1 AND ic.key_ordinal > 0) k ON k.object_id = c.object_id AND k.column_id = c.column_id
		WHERE s.schema_id < 16384 AND s.name NOT IN ('sys', 'INFORMATION_SCHEMA', 'guest') -- the higher ones belong to fixed roles
		ORDER BY s.name, o.name, c.column_id`)
}

func (mssqlDialect) listFunctions(ctx context.Context, c *sqlConn) ([][]string, error) {
	return lookup(ctx, c.db, `
		SELECT SCHEMA_NAME(o.schema_id), o.name, CASE WHEN o.type IN ('P', 'PC') THEN '`+Procedure+`' WHEN o.type IN ('FN', 'FS') THEN '`+ScalarFunction+`' ELSE '`+TableFunction+`' END, '',
			c.name, `+mssqlType+` + IIF(c.is_output = 1, ' OUTPUT', '')
		FROM sys.objects o
		LEFT JOIN sys.parameters c ON c.object_id = o.object_id AND c.parameter_id > 0
		LEFT JOIN sys.types t ON t.user_type_id = c.user_type_id
		WHERE o.type IN ('P', 'PC', 'FN', 'FS', 'IF', 'TF', 'FT') AND o.is_ms_shipped = 0
		ORDER BY SCHEMA_NAME(o.schema_id), o.name, c.parameter_id`)
}

func (mssqlDialect) call(kind, name string, args [][2]string) string {
	if kind != Procedure {
		return standard{}.call(kind, name, args)
	}
	blanks := make([]string, len(args))
	for i, arg := range args {
		blanks[i] = " " + arg[0] + " = " + blank(arg[1])
	}
	return "EXEC " + name + strings.Join(blanks, ",") + ";"
}

func (mssqlDialect) definition(ctx context.Context, c *sqlConn, _, schema, name, _ string) (string, error) {
	return lookupText(ctx, c, "SELECT OBJECT_DEFINITION(OBJECT_ID(@p1))", c.table(schema, name))
}

func (mssqlDialect) keyQuery(c *sqlConn, schema, table string) string {
	return `SELECT c.name FROM sys.indexes i JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE i.is_primary_key = 1 AND ic.key_ordinal > 0 AND i.object_id = OBJECT_ID(` + c.dialect.literal(c.table(schema, table)) + ") ORDER BY ic.key_ordinal"
}

func (mssqlDialect) loadTable(ctx context.Context, c *sqlConn, t *TableDef) error {
	name := c.table(t.Schema, t.Orig)
	cols, err := lookup(ctx, c.db, `
		SELECT c.name, `+mssqlType+`, c.is_nullable, d.definition, d.name, c.is_identity, c.is_computed,
			IIF(c.collation_name = CONVERT(sysname, DATABASEPROPERTYEX(DB_NAME(), 'Collation')), NULL, c.collation_name),
			IIF(c.is_sparse = 1 OR c.is_column_set = 1 OR c.is_masked = 1 OR c.encryption_type IS NOT NULL OR c.generated_always_type <> 0 OR c.system_type_id = 189, 1, 0)
		FROM sys.columns c JOIN sys.types t ON t.user_type_id = c.user_type_id
		LEFT JOIN sys.default_constraints d ON d.object_id = c.default_object_id
		WHERE c.object_id = OBJECT_ID(@p1) ORDER BY c.column_id`, name)
	if err != nil {
		return mssqlError(err)
	}
	for _, r := range cols {
		col := ColumnDef{Orig: r[0], Name: r[0], Type: r[1], Nullable: truthy(r[2]), Default: withoutParens(r[3]), defaultName: r[4], AutoInc: truthy(r[5]), collation: r[7]}
		if truthy(r[6]) {
			col.Locked = generatedColumn
		} else if truthy(r[8]) {
			col.Locked = "This column has options that the editor would drop. Change it with SQL."
		}
		t.Columns = append(t.Columns, col)
	}
	parts, err := lookup(ctx, c.db, `
		SELECT i.name, i.is_unique, i.is_primary_key, i.is_unique_constraint, i.type_desc, c.name,
			IIF(i.has_filter = 1 OR i.ignore_dup_key = 1 OR i.is_disabled = 1 OR i.is_padded = 1 OR i.fill_factor <> 0 OR i.allow_row_locks = 0 OR i.allow_page_locks = 0
				OR NOT EXISTS (SELECT 1 FROM sys.data_spaces f WHERE f.data_space_id = i.data_space_id AND f.is_default = 1)
				OR EXISTS (SELECT 1 FROM sys.partitions p WHERE p.object_id = i.object_id AND p.index_id = i.index_id AND p.data_compression <> 0)
				OR EXISTS (SELECT 1 FROM sys.index_columns x WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND (x.is_included_column = 1 OR x.is_descending_key = 1)), 1, 0)
		FROM sys.indexes i JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE i.object_id = OBJECT_ID(@p1) AND i.is_hypothetical = 0 ORDER BY i.name, ic.key_ordinal`, name)
	if err != nil {
		return mssqlError(err)
	}
	for _, r := range parts {
		if truthy(r[2]) {
			t.PrimaryKey, t.pkName = append(t.PrimaryKey, r[5]), r[0]
			if !truthy(r[6]) {
				t.pkKind = r[4]
			}
			continue
		}
		if n := len(t.Indexes); n == 0 || t.Indexes[n-1].Name != r[0] {
			t.Indexes = append(t.Indexes, IndexDef{Orig: r[0], Name: r[0], Unique: truthy(r[1]), Constraint: truthy(r[3]), Columns: []string{}})
		}
		ix := &t.Indexes[len(t.Indexes)-1]
		if r[4] != "NONCLUSTERED" || truthy(r[6]) {
			ix.Definition = r[4] + " index with options"
		} else {
			ix.Columns = append(ix.Columns, r[5])
		}
	}
	refs, err := lookup(ctx, c.db, `
		SELECT f.name, c.name, SCHEMA_NAME(r.schema_id), r.name, rc.name, REPLACE(f.update_referential_action_desc, '_', ' '), REPLACE(f.delete_referential_action_desc, '_', ' ')
		FROM sys.foreign_keys f JOIN sys.foreign_key_columns k ON k.constraint_object_id = f.object_id JOIN sys.objects r ON r.object_id = f.referenced_object_id
		JOIN sys.columns c ON c.object_id = k.parent_object_id AND c.column_id = k.parent_column_id
		JOIN sys.columns rc ON rc.object_id = k.referenced_object_id AND rc.column_id = k.referenced_column_id
		WHERE f.parent_object_id = OBJECT_ID(@p1) ORDER BY f.name, k.constraint_column_id`, name)
	if err != nil {
		return mssqlError(err)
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

// withoutParens turns ((42)), which is how the server stores a default, back into 42.
func withoutParens(def string) string {
	for {
		t := tokens(SQLServer, def)
		last := len(t) - 1
		if last < 2 || !t[0].is("(") || !t[last].is(")") || slices.ContainsFunc(t[1:last], func(w token) bool { return w.group == t[0].group }) {
			return def
		}
		def = strings.TrimSpace(def[1 : len(def)-1])
	}
}

func (mssqlDialect) checkTable(t TableDef) error {
	if slices.ContainsFunc(t.ForeignKeys, func(fk ForeignKey) bool { return fk.OnDelete == "RESTRICT" || fk.OnUpdate == "RESTRICT" }) {
		return errors.New("SQL Server has no RESTRICT for foreign keys. Choose NO ACTION, which does the same.")
	}
	return nil
}

func (mssqlDialect) columnSQL(c *sqlConn, col ColumnDef) string {
	out := strings.TrimSpace(c.ident(col.Name) + " " + col.Type)
	if col.collation != "" && strings.Contains(strings.ToLower(col.Type), "char") {
		out += " COLLATE " + col.collation
	}
	if col.AutoInc {
		out += " IDENTITY"
	}
	if col.Nullable && !col.AutoInc {
		out += " NULL"
	} else {
		out += " NOT NULL"
	}
	if col.Default != "" {
		out += " DEFAULT " + col.Default
	}
	return out
}

func (m mssqlDialect) renameColumn(_ *sqlConn, table, from, to string) string {
	return "EXEC sp_rename " + m.literal(table+"."+m.ident(from)) + ", " + m.literal(to) + ", N'COLUMN'"
}

func (m mssqlDialect) plan(c *sqlConn, have, want TableDef, d diff) ([]string, error) {
	altered := map[string]bool{} // new names of the columns that need ALTER COLUMN
	for _, change := range d.changed {
		old, col := change[0], change[1]
		if old.AutoInc != col.AutoInc {
			return nil, fmt.Errorf("SQL Server cannot turn auto-increment on or off for a column that already exists. Add a new column instead of changing %s.", col.Orig)
		}
		altered[col.Name] = old.Type != col.Type || old.Nullable != col.Nullable
	}
	touched := func(cols []string) bool {
		return slices.ContainsFunc(cols, func(name string) bool { return altered[name] })
	}
	// ALTER COLUMN refuses columns that an index or key uses, so those are made again.
	for _, ix := range want.Indexes {
		added := slices.ContainsFunc(d.addIndexes, func(o IndexDef) bool { return o.Orig == ix.Orig })
		if ix.Definition == "" && !added && touched(ix.Columns) {
			d.dropIndexes, d.addIndexes = append(d.dropIndexes, ix), append(d.addIndexes, ix)
		}
	}
	addKey := "PRIMARY KEY (" + c.idents(want.PrimaryKey) + ")"
	if !d.key && have.pkKind != "" && touched(want.PrimaryKey) {
		d.key = true
		addKey = "CONSTRAINT " + c.ident(have.pkName) + " PRIMARY KEY " + have.pkKind + " (" + c.idents(want.PrimaryKey) + ")"
	}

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
			stmts = append(stmts, "DROP INDEX "+c.ident(ix.Orig)+" ON "+table)
		}
	}
	if d.key && len(have.PrimaryKey) > 0 {
		alter("DROP CONSTRAINT %s", c.ident(have.pkName))
	}
	for _, col := range d.dropped {
		if col.defaultName != "" {
			alter("DROP CONSTRAINT %s", c.ident(col.defaultName))
		}
		alter("DROP COLUMN %s", c.ident(col.Orig))
	}
	if want.Name != have.Orig {
		stmts = append(stmts, "EXEC sp_rename "+m.literal(table)+", "+m.literal(want.Name)+", N'OBJECT'")
		table = c.table(want.Schema, want.Name)
	}
	stmts = append(stmts, c.renameColumns(table, have, d)...)
	for _, col := range d.added {
		alter("ADD %s", m.columnSQL(c, col))
	}
	for _, change := range d.changed {
		old, col := change[0], change[1]
		def, constraint := old.Default, ""
		if def != "" && (def != col.Default || old.Type != col.Type) {
			alter("DROP CONSTRAINT %s", c.ident(old.defaultName))
			def, constraint = "", "CONSTRAINT "+c.ident(old.defaultName)+" "
		}
		if altered[col.Name] {
			bare := col
			bare.Default, bare.AutoInc, bare.Nullable = "", false, col.Nullable && !col.AutoInc
			alter("ALTER COLUMN %s", m.columnSQL(c, bare))
		}
		if col.Default != def {
			alter("ADD %sDEFAULT %s FOR %s", constraint, col.Default, c.ident(col.Name))
		}
	}
	if d.key && len(want.PrimaryKey) > 0 {
		alter("ADD %s", addKey)
	}
	for _, ix := range d.addIndexes {
		if ix.Constraint {
			alter("ADD CONSTRAINT %s UNIQUE (%s)", c.ident(ix.Name), c.idents(ix.Columns))
		} else {
			stmts = append(stmts, m.createIndex(c, want, ix))
		}
	}
	for _, fk := range d.addForeign {
		alter("ADD %s", m.foreignKeySQL(c, fk))
	}
	return c.inTransaction(stmts), nil
}

func (mssqlDialect) beforeRows(table string, cols []ColumnDef) string {
	if slices.ContainsFunc(cols, func(col ColumnDef) bool { return col.AutoInc }) {
		return "SET IDENTITY_INSERT " + table + " ON"
	}
	return ""
}

func (mssqlDialect) beforeImport(ctx context.Context, s *sqlSession, _ TransferRequest) (finish func() error, err error) {
	return func() error {
		open, err := lookup(ctx, s.conn, "SELECT @@TRANCOUNT")
		switch {
		case err != nil:
			return mssqlError(err)
		case open[0][0] == "0":
			return errors.New("The file ended the transaction that it was imported in, so some of it may have been imported. Remove its ROLLBACK and COMMIT statements.")
		case open[0][0] != "1":
			return errors.New("The file starts a transaction that it does not end. Nothing was imported.")
		}
		return nil
	}, nil
}

// mssqlValueSQL returns an expression that writes a column as a literal, or as the word NULL.
func mssqlValueSQL(name, dbType string) string {
	// Other collations take some characters for a quote that are not. For the
	// line breaks, see literal.
	text := func(expr string) string {
		return `REPLACE(REPLACE(REPLACE(` + expr + ` COLLATE Latin1_General_100_BIN2, N'''', N''''''), N'\' + NCHAR(10), N'\\' + NCHAR(10) + NCHAR(10)),
			N'\' + NCHAR(13) + NCHAR(10), N'\\' + NCHAR(13) + NCHAR(10) + NCHAR(13) + NCHAR(10))`
	}
	var out string
	switch dbType {
	case "bigint", "int", "smallint", "tinyint", "bit", "decimal", "numeric":
		out = "CONVERT(nvarchar(max), " + name + ")"
	case "money", "smallmoney":
		out = "CONVERT(nvarchar(max), " + name + ", 2)" // all four decimals
	case "float", "real": // 3 keeps every digit, and big numbers do not convert to max directly
		out = "CONVERT(nvarchar(max), CONVERT(nvarchar(50), " + name + ", 3))"
	case "binary", "varbinary", "image", "geography", "geometry", "hierarchyid":
		out = "N'0x' + CONVERT(nvarchar(max), CONVERT(varbinary(max), " + name + "), 2)" // 1 adds the 0x, but not to an empty value
	case "date", "time", "datetime", "smalldatetime", "datetime2", "datetimeoffset":
		out = "N'''' + CONVERT(nvarchar(max), " + name + ", 126) + N''''" // read the same in every language
	case "xml":
		out = "N'CONVERT(xml, N''' + " + text("CONVERT(nvarchar(max), "+name+", 1)") + " + N''', 1)'" // 1 keeps white space
	default:
		out = "N'N''' + " + text("CONVERT(nvarchar(max), "+name+")") + " + N''''"
	}
	return "CASE WHEN " + name + " IS NULL THEN N'NULL' ELSE " + out + " END"
}

func (m mssqlDialect) dump(d *dump) {
	c, schema := d.c, d.req.Schema
	// Without this, rows that change during the export can end up half old and half new.
	if len(d.query("SELECT 1 FROM sys.databases WHERE database_id = DB_ID() AND snapshot_isolation_state = 1")) > 0 {
		d.exec("SET TRANSACTION ISOLATION LEVEL SNAPSHOT")
		d.exec("BEGIN TRANSACTION")
	}
	const inScope = "o.is_ms_shipped = 0 AND (@p1 = N'' OR SCHEMA_NAME(o.schema_id) = @p1)"

	var tables [][]string // id, schema, name
	var ids []string
	for _, t := range d.query("SELECT CONVERT(varchar(20), o.object_id), SCHEMA_NAME(o.schema_id), o.name FROM sys.tables o WHERE o.is_external = 0 AND "+inScope+" ORDER BY 2, 3", schema) {
		if d.wants(t[2]) {
			tables, ids = append(tables, t), append(ids, t[0])
		}
	}
	list := strings.Join(ids, ",")
	const inList = " IN (SELECT CONVERT(int, value) FROM STRING_SPLIT(@p1, ','))"

	d.skip("views", d.query("SELECT o.name FROM sys.views o WHERE "+inScope+" ORDER BY 1", schema))
	d.skip("functions and procedures", d.query("SELECT o.name FROM sys.objects o WHERE o.type IN ('P', 'PC', 'FN', 'IF', 'TF', 'FS', 'FT', 'AF') AND "+inScope+" ORDER BY 1", schema))
	d.skip("triggers", d.query("SELECT o.name FROM sys.objects o WHERE o.type IN ('TR', 'TA') AND "+inScope+" ORDER BY 1", schema))
	d.skip("synonyms", d.query("SELECT o.name FROM sys.synonyms o WHERE "+inScope+" ORDER BY 1", schema))
	d.skip("external tables", d.query("SELECT o.name FROM sys.tables o WHERE o.is_external = 1 AND "+inScope+" ORDER BY 1", schema))
	d.skip("user-defined types. Columns have the type it is based on instead", d.query("SELECT o.name FROM sys.types o WHERE o.is_user_defined = 1 AND (@p1 = N'' OR SCHEMA_NAME(o.schema_id) = @p1) ORDER BY 1", schema))
	for _, r := range d.query("SELECT o.name FROM sys.tables o WHERE o.temporal_type = 2 AND o.object_id"+inList+" ORDER BY 1", list) {
		d.note("system versioning of " + r[0] + ", which becomes a plain table")
	}
	for _, r := range d.query("SELECT o.name, c.name FROM sys.columns c JOIN sys.tables o ON o.object_id = c.object_id WHERE c.system_type_id = 98 AND c.object_id"+inList+" ORDER BY 1, 2", list) {
		d.note("values of the sql_variant column " + r[0] + "." + r[1])
	}
	for _, r := range d.query("SELECT o.name, i.name, LOWER(i.type_desc) FROM sys.indexes i JOIN sys.tables o ON o.object_id = i.object_id WHERE i.type > 2 AND i.object_id"+inList+" ORDER BY 1, 2", list) {
		d.note(r[2] + " index " + r[1] + " on " + r[0])
	}
	foreign := d.query(`
		SELECT CONVERT(varchar(20), f.parent_object_id), f.name, f.is_system_named, f.is_disabled, f.is_not_trusted, CONVERT(varchar(20), f.referenced_object_id),
			(SELECT STRING_AGG(CONVERT(nvarchar(max), QUOTENAME(COL_NAME(k.parent_object_id, k.parent_column_id))), ', ') WITHIN GROUP (ORDER BY k.constraint_column_id) FROM sys.foreign_key_columns k WHERE k.constraint_object_id = f.object_id),
			(SELECT STRING_AGG(CONVERT(nvarchar(max), QUOTENAME(COL_NAME(k.referenced_object_id, k.referenced_column_id))), ', ') WITHIN GROUP (ORDER BY k.constraint_column_id) FROM sys.foreign_key_columns k WHERE k.constraint_object_id = f.object_id),
			REPLACE(f.delete_referential_action_desc, '_', ' '), REPLACE(f.update_referential_action_desc, '_', ' ')
		FROM sys.foreign_keys f WHERE f.parent_object_id`+inList+` ORDER BY OBJECT_SCHEMA_NAME(f.parent_object_id), OBJECT_NAME(f.parent_object_id), f.object_id`, list)
	for _, fk := range foreign {
		if !slices.Contains(ids, fk[5]) {
			d.note("foreign key " + fk[1] + ", because the table it refers to is not in this export")
		}
	}
	d.header()

	sequences := d.query(`
		SELECT SCHEMA_NAME(o.schema_id), o.name, TYPE_NAME(o.system_type_id) + IIF(TYPE_NAME(o.system_type_id) IN ('decimal', 'numeric'), CONCAT('(', o.precision, ',0)'), ''),
			CONVERT(varchar(50), IIF(o.last_used_value IS NULL, CONVERT(decimal(38), o.current_value), CONVERT(decimal(38), o.last_used_value) + CONVERT(decimal(38), o.increment))),
			CONVERT(varchar(50), o.increment), CONVERT(varchar(50), o.minimum_value), CONVERT(varchar(50), o.maximum_value),
			IIF(o.is_cycling = 1, 'CYCLE', 'NO CYCLE'), IIF(o.is_cached = 0, 'NO CACHE', CONCAT('CACHE ', o.cache_size))
		FROM sys.sequences o WHERE @p2 = 1 AND `+inScope+` OR EXISTS (SELECT 1 FROM sys.sql_expression_dependencies e JOIN sys.default_constraints f ON f.object_id = e.referencing_id
			WHERE e.referenced_id = o.object_id AND f.parent_object_id IN (SELECT CONVERT(int, value) FROM STRING_SPLIT(@p3, ','))) ORDER BY 1, 2`, schema, len(d.req.Tables) == 0, list)
	created := map[string]bool{"dbo": true}
	for _, r := range slices.Concat(tables, sequences) {
		name := r[0] // of a sequence
		if len(r) == 3 {
			name = r[1]
		}
		if !created[name] {
			created[name] = true
			d.printf("IF SCHEMA_ID(%s) IS NULL EXEC(%s);\nGO\n", m.literal(name), m.literal("CREATE SCHEMA "+c.ident(name)))
		}
	}
	for _, r := range sequences {
		d.stmt(fmt.Sprintf("CREATE SEQUENCE %s AS %s START WITH %s INCREMENT BY %s MINVALUE %s MAXVALUE %s %s %s", c.table(r[0], r[1]), r[2], r[3], r[4], r[5], r[6], r[7], r[8]))
	}

	named := func(name string, bySystem bool) string { // the server gives the others a new name
		if bySystem {
			return ""
		}
		return "CONSTRAINT " + c.ident(name) + " "
	}
	names := map[string]string{} // by id
	for _, t := range tables {
		table := c.table(t[1], t[2])
		names[t[0]] = table
		var lines, cols, literals []string
		identity := false
		for _, r := range d.query(`
			SELECT c.name, `+mssqlBaseType+`, TYPE_NAME(IIF(c.system_type_id = 240, c.user_type_id, c.system_type_id)), c.collation_name, c.is_nullable,
				IIF(i.column_id IS NULL, '', CONCAT('IDENTITY(', CONVERT(varchar(50), i.seed_value), ',', CONVERT(varchar(50), i.increment_value), ')')),
				p.definition, p.is_persisted, f.definition, f.name, f.is_system_named
			FROM sys.columns c LEFT JOIN sys.identity_columns i ON i.object_id = c.object_id AND i.column_id = c.column_id
			LEFT JOIN sys.computed_columns p ON p.object_id = c.object_id AND p.column_id = c.column_id
			LEFT JOIN sys.default_constraints f ON f.object_id = c.default_object_id
			WHERE c.object_id = @p1 ORDER BY c.column_id`, t[0]) {
			line, null := c.ident(r[0])+" ", " NOT NULL"
			if truthy(r[4]) {
				null = " NULL"
			}
			if r[6] != "" {
				line += "AS " + r[6]
				if truthy(r[7]) {
					line += " PERSISTED"
					if !truthy(r[4]) {
						line += null
					}
				}
				lines = append(lines, line)
				continue
			}
			line += r[1]
			if r[3] != "" { // always, because text that is not Unicode depends on it
				line += " COLLATE " + r[3]
			}
			if r[5] != "" {
				identity = true
				line += " " + r[5]
			}
			line += null
			if r[8] != "" {
				line += " " + named(r[9], truthy(r[10])) + "DEFAULT " + r[8]
			}
			lines = append(lines, line)
			if r[2] != "timestamp" && r[2] != "sql_variant" {
				cols, literals = append(cols, r[0]), append(literals, mssqlValueSQL(c.ident(r[0]), r[2]))
			}
		}
		d.stmt("CREATE TABLE " + table + " (\n  " + strings.Join(lines, ",\n  ") + "\n)")
		before := d.rows
		if identity {
			d.stmt("SET IDENTITY_INSERT " + table + " ON")
		}
		d.data(table, "INSERT INTO "+table+" ("+c.idents(cols)+")", literals)
		if identity {
			d.stmt("SET IDENTITY_INSERT " + table + " OFF")
			// Without a last value, IDENT_CURRENT is the number that comes next.
			for _, r := range d.query(`SELECT CONVERT(varchar(50), last_value), CONVERT(varchar(50), ISNULL(CONVERT(decimal(38), last_value) + CONVERT(decimal(38), increment_value), IDENT_CURRENT(@p2)))
				FROM sys.identity_columns WHERE object_id = @p1 AND (last_value IS NOT NULL OR IDENT_CURRENT(@p2) <> CONVERT(decimal(38), seed_value))`, t[0], table) {
				number := r[0]
				if d.rows == before { // an empty table starts at this number, and others after it
					number = r[1]
				}
				if number != "" {
					d.stmt("DBCC CHECKIDENT (" + m.literal(table) + ", RESEED, " + number + ")")
				}
			}
		}
		d.printf("GO\n")
	}

	for _, r := range d.query(`
		SELECT CONVERT(varchar(20), i.object_id), i.name, ISNULL(k.is_system_named, 0), i.is_primary_key, i.is_unique_constraint, i.is_unique, i.type_desc, i.filter_definition, i.ignore_dup_key,
			(SELECT STRING_AGG(CONVERT(nvarchar(max), QUOTENAME(COL_NAME(x.object_id, x.column_id)) + IIF(x.is_descending_key = 1, ' DESC', '')), ', ') WITHIN GROUP (ORDER BY x.key_ordinal)
				FROM sys.index_columns x WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.key_ordinal > 0),
			(SELECT STRING_AGG(CONVERT(nvarchar(max), QUOTENAME(COL_NAME(x.object_id, x.column_id))), ', ') WITHIN GROUP (ORDER BY x.index_column_id)
				FROM sys.index_columns x WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.is_included_column = 1)
		FROM sys.indexes i LEFT JOIN sys.key_constraints k ON k.parent_object_id = i.object_id AND k.unique_index_id = i.index_id
		WHERE i.type IN (1, 2) AND i.is_hypothetical = 0 AND i.object_id`+inList+` ORDER BY OBJECT_SCHEMA_NAME(i.object_id), OBJECT_NAME(i.object_id), i.index_id`, list) {
		unique, out := "", ""
		if truthy(r[5]) {
			unique = "UNIQUE "
		}
		switch {
		case truthy(r[3]):
			out = "ALTER TABLE " + names[r[0]] + " ADD " + named(r[1], truthy(r[2])) + "PRIMARY KEY " + r[6] + " (" + r[9] + ")"
		case truthy(r[4]):
			out = "ALTER TABLE " + names[r[0]] + " ADD " + named(r[1], truthy(r[2])) + "UNIQUE " + r[6] + " (" + r[9] + ")"
		default:
			out = "CREATE " + unique + r[6] + " INDEX " + c.ident(r[1]) + " ON " + names[r[0]] + " (" + r[9] + ")"
		}
		if r[10] != "" {
			out += " INCLUDE (" + r[10] + ")"
		}
		if r[7] != "" {
			out += " WHERE " + r[7]
		}
		if truthy(r[8]) {
			out += " WITH (IGNORE_DUP_KEY = ON)"
		}
		d.stmt(out)
	}
	// Constraints that were off, or were added without a check, may not hold for the rows.
	constrain := func(table, name string, bySystem, disabled, untrusted bool, sql string) {
		with := " ADD "
		if untrusted {
			with = " WITH NOCHECK ADD "
		}
		d.stmt("ALTER TABLE " + table + with + named(name, bySystem && !disabled) + sql)
		if disabled {
			d.stmt("ALTER TABLE " + table + " NOCHECK CONSTRAINT " + c.ident(name))
		}
	}
	for _, r := range d.query(`SELECT CONVERT(varchar(20), k.parent_object_id), k.name, k.is_system_named, k.is_disabled, k.is_not_trusted, k.definition
		FROM sys.check_constraints k WHERE k.parent_object_id`+inList+` ORDER BY OBJECT_SCHEMA_NAME(k.parent_object_id), OBJECT_NAME(k.parent_object_id), k.object_id`, list) {
		constrain(names[r[0]], r[1], truthy(r[2]), truthy(r[3]), truthy(r[4]), "CHECK "+r[5])
	}
	for _, fk := range foreign {
		if slices.Contains(ids, fk[5]) {
			constrain(names[fk[0]], fk[1], truthy(fk[2]), truthy(fk[3]), truthy(fk[4]),
				"FOREIGN KEY ("+fk[6]+") REFERENCES "+names[fk[5]]+" ("+fk[7]+") ON DELETE "+fk[8]+" ON UPDATE "+fk[9])
		}
	}
}
