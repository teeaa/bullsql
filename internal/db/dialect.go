package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// dialect is what a database that Go reaches through database/sql has to supply.
// sqlConn and sqlSession do the rest. Embed standard for the methods most
// databases share. See docs/adding-a-database.md.
type dialect interface {
	// open returns the pool. openSQL pings it afterwards, and closes it if that fails.
	open(ctx context.Context, c Connection, password string) (*sql.DB, error)
	// stream runs one statement on s.conn. onRow may return errStop to end early,
	// and keeps the rows it gets. limit is a hint that lets the server do less.
	stream(ctx context.Context, s *sqlSession, stmt string, limit int, onColumns func([]Column) error, onRow func([]any) error) (affected int64, err error)
	// inTransaction reports whether the user has a transaction open, which has to
	// survive this. s.mu is held, so use s.run.
	inTransaction(ctx context.Context, s *sqlSession) (bool, error)

	// listColumns returns schema, table, is view, column, type and is key for
	// every column, in order. Empty schemas and tables have a row too, with "" for the rest.
	listColumns(ctx context.Context, c *sqlConn) ([][]string, error)
	// keyQuery selects the names of a table's primary key columns, in the order of the key where
	// the database can sort by its index, or it would sort the whole table for each page. An empty
	// schema means the table the session itself would find.
	keyQuery(c *sqlConn, schema, table string) string
	// definition returns the statement that creates a view or function, or "" if it cannot be read.
	definition(ctx context.Context, c *sqlConn, kind, schema, name, id string) (string, error)
	// loadTable fills in the columns, keys and indexes of t.Schema and t.Orig.
	loadTable(ctx context.Context, c *sqlConn, t *TableDef) error

	// columnSQL defines a column, as in CREATE TABLE.
	columnSQL(c *sqlConn, col ColumnDef) string
	// plan returns the statements that turn have into want; d lists the differences.
	plan(c *sqlConn, have, want TableDef, d diff) ([]string, error)
	// dump writes the tables d.req asks for as SQL. Errors go into d.err.
	dump(d *dump)

	// standard has all of these.

	ident(name string) string
	literal(v any) string
	placeholder(n int) string // counts from 1
	maxParameters() int       // in one statement
	begin() string            // starts a transaction that is about to write
	// lockRow is what follows FROM in a query for one row that nobody else may
	// change until the transaction ends. where starts with " WHERE ".
	lockRow(table, where string) string
	// page limits a query to some rows. order is empty or starts with " ORDER BY ".
	page(query, order string, limit, offset int) string
	// isBinary reports whether text for a column of this type has to be hexadecimal.
	isBinary(columnType string) bool
	// undoesTableChanges is false if CREATE and ALTER end the open transaction.
	undoesTableChanges() bool
	// checkTable refuses what the database does not allow, before anything is planned.
	checkTable(t TableDef) error
	// beforeTable returns statements that a new table needs first.
	beforeTable(c *sqlConn, t TableDef) []string
	// createTable leaves out indexes, except for unique constraints.
	createTable(c *sqlConn, t TableDef, name string) string
	createIndex(c *sqlConn, t TableDef, ix IndexDef) string
	foreignKeySQL(c *sqlConn, fk ForeignKey) string
	renameColumn(c *sqlConn, table, from, to string) string // table is quoted
	// listFunctions returns schema, name, kind, ID, and the name and type of an argument, for every argument in order.
	// A function without any has one row, with "" for both.
	listFunctions(ctx context.Context, c *sqlConn) ([][]string, error)
	// call returns the statement that runs a function. name is quoted, and args are names and types.
	call(kind, name string, args [][2]string) string
	// beforeRows returns a statement that has to run before rows with values for these columns are imported, or "".
	beforeRows(table string, cols []ColumnDef) string
	// beforeImport prepares a session to run a file. finish runs before the commit.
	beforeImport(ctx context.Context, s *sqlSession, req TransferRequest) (finish func() error, err error)
}

// standard is embedded by every dialect, which then replaces what differs.
type standard struct{}

func (standard) ident(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func (standard) literal(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return "x'" + hex.EncodeToString(v) + "'"
	case float64: // not as shown: SQLite would compare large ones as whole numbers, digit by digit
		return strconv.FormatFloat(v, 'g', -1, 64)
	case int64, json.Number, bool:
		return cellText(v)
	}
	return "'" + strings.ReplaceAll(cellText(v), "'", "''") + "'"
}

func (standard) placeholder(int) string { return "?" }

func (standard) maxParameters() int { return 30000 }

func (standard) begin() string { return "BEGIN" }

func (standard) lockRow(table, where string) string { return table + where }

func (standard) page(query, order string, limit, offset int) string {
	return fmt.Sprintf("%s%s LIMIT %d OFFSET %d", query, order, limit, offset)
}

func (standard) isBinary(columnType string) bool { return isBinaryType(columnType) }

func (standard) undoesTableChanges() bool { return true }

func (standard) checkTable(TableDef) error { return nil }

func (standard) beforeTable(*sqlConn, TableDef) []string { return nil }

func (standard) createTable(c *sqlConn, t TableDef, name string) string {
	var lines []string
	for _, col := range t.Columns {
		lines = append(lines, c.dialect.columnSQL(c, col))
	}
	if len(t.PrimaryKey) > 0 {
		lines = append(lines, "PRIMARY KEY ("+c.idents(t.PrimaryKey)+")")
	}
	for _, ix := range t.Indexes {
		if ix.Constraint {
			lines = append(lines, "UNIQUE ("+c.idents(ix.Columns)+")")
		}
	}
	for _, fk := range t.ForeignKeys {
		lines = append(lines, c.dialect.foreignKeySQL(c, fk))
	}
	return "CREATE TABLE " + c.table(t.Schema, name) + " (\n  " + strings.Join(lines, ",\n  ") + "\n)"
}

func (standard) createIndex(c *sqlConn, t TableDef, ix IndexDef) string {
	return "CREATE " + ix.kind() + c.ident(ix.Name) + " ON " + c.table(t.Schema, t.Name) + " (" + c.idents(ix.Columns) + ")"
}

func (standard) foreignKeySQL(c *sqlConn, fk ForeignKey) string {
	out := ""
	if fk.Name != "" {
		out = "CONSTRAINT " + c.ident(fk.Name) + " "
	}
	out += "FOREIGN KEY (" + c.idents(fk.Columns) + ") REFERENCES " + c.table(fk.RefSchema, fk.RefTable)
	if len(fk.RefColumns) > 0 {
		out += " (" + c.idents(fk.RefColumns) + ")"
	}
	if fk.OnUpdate != "" && fk.OnUpdate != "NO ACTION" {
		out += " ON UPDATE " + fk.OnUpdate
	}
	if fk.OnDelete != "" && fk.OnDelete != "NO ACTION" {
		out += " ON DELETE " + fk.OnDelete
	}
	return out
}

func (standard) renameColumn(c *sqlConn, table, from, to string) string {
	return "ALTER TABLE " + table + " RENAME COLUMN " + c.ident(from) + " TO " + c.ident(to)
}

func (standard) beforeRows(string, []ColumnDef) string { return "" }

func (standard) beforeImport(context.Context, *sqlSession, TransferRequest) (func() error, error) {
	return func() error { return nil }, nil
}
