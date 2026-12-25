package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const connectTimeout = 15 * time.Second

type sqlConn struct {
	engine   string
	dialect  dialect
	database string
	db       *sql.DB

	mu          sync.Mutex
	primaryKeys map[[2]string][]string // schema and table to key columns, from the last Schema call
}

// openWith makes a dialect for each connection, so that it can remember what it learns about the server.
func openWith(newDialect func() dialect) func(context.Context, Connection, string) (Conn, error) {
	return func(ctx context.Context, c Connection, password string) (Conn, error) {
		return openSQL(ctx, newDialect(), c, password)
	}
}

func openSQL(ctx context.Context, d dialect, c Connection, password string) (*sqlConn, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	pool, err := d.open(ctx, c, password)
	if err != nil {
		return nil, err
	}
	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &sqlConn{engine: c.Engine, dialect: d, database: c.Database, db: pool}, nil
}

func (c *sqlConn) Close() error { return c.db.Close() }

func (c *sqlConn) Session() Session { return &sqlSession{c: c} }

func (c *sqlConn) ident(name string) string { return c.dialect.ident(name) }

func (c *sqlConn) idents(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = c.ident(name)
	}
	return strings.Join(out, ", ")
}

func (c *sqlConn) table(schema, name string) string {
	if schema == "" {
		return c.ident(name)
	}
	return c.ident(schema) + "." + c.ident(name)
}

// sqlSession owns one physical connection for as long as it lives.
type sqlSession struct {
	c  *sqlConn
	mu sync.Mutex

	conn        *sql.Conn
	id          int64  // MySQL connection id, for KILL QUERY; 0 until it is known
	selectLimit int    // what MySQL's SQL_SELECT_LIMIT is set to
	notice      string // what stream wants to say about the last statement
	used        time.Time
}

func (s *sqlSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discard()
}

// discard closes the physical connection, so that open transactions and
// settings never leak into another session through the pool.
func (s *sqlSession) discard() {
	if s.conn == nil {
		return
	}
	_ = s.conn.Raw(func(any) error { return driver.ErrBadConn }) // always returns that error
	s.conn.Close()
	s.conn = nil
}

func (s *sqlSession) alive() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return s.conn.PingContext(ctx) == nil
}

func (s *sqlSession) acquire(ctx context.Context) (notice string, err error) {
	if s.conn != nil && time.Since(s.used) > 30*time.Second && !s.alive() {
		s.discard()
		notice = "The server had closed this session, so a new one was opened. Earlier settings, temporary tables and any open transaction are gone."
	}
	if s.conn != nil {
		return "", nil
	}
	conn, err := s.c.db.Conn(ctx)
	if err != nil {
		return "", err
	}
	s.conn, s.id, s.selectLimit = conn, 0, 0
	return notice, nil
}

func (s *sqlSession) Run(ctx context.Context, stmt string, limit int) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	started := time.Now()
	notice, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	s.notice = ""
	r := &Result{Statement: stmt, Columns: []Column{}}
	r.Affected, err = s.stream(ctx, stmt, limit,
		func(cols []Column) error { r.Columns = cols; return nil },
		func(row []any) error {
			if limit > 0 && len(r.Rows) == limit {
				r.Truncated = true
				return errStop
			}
			r.Rows = append(r.Rows, row)
			return nil
		})
	s.used = time.Now()
	r.DurationMS = time.Since(started).Milliseconds()
	r.Notice = strings.TrimSpace(notice + "\n" + s.notice)
	if err == nil {
		if ctx.Err() != nil {
			r.Notice = "This finished before the cancel reached the server."
		}
		return r, nil
	}
	if ctx.Err() != nil {
		err = errors.New("Cancelled.")
	}
	if !s.alive() {
		s.discard()
		err = fmt.Errorf("%w\nThe session was closed, so any open transaction was rolled back.", err)
	}
	return nil, err
}

func (s *sqlSession) Browse(ctx context.Context, req BrowseRequest) (*Result, error) {
	query := "SELECT * FROM " + s.c.table(req.Schema, req.Table)
	order := []string{req.OrderBy}
	if req.OrderBy == "" { // pages need a stable order
		s.c.mu.Lock()
		order = s.c.primaryKeys[[2]string{req.Schema, req.Table}]
		s.c.mu.Unlock()
	}
	orderBy := ""
	if len(order) > 0 {
		orderBy = " ORDER BY " + s.c.idents(order)
		if req.Desc {
			orderBy += " DESC"
		}
	}
	if req.Limit <= 0 {
		return s.Run(ctx, query+orderBy, 0)
	}
	// One extra row tells whether there is a next page.
	return s.Run(ctx, s.c.dialect.page(query, orderBy, req.Limit+1, req.Offset), req.Limit)
}

// stream runs one statement. See dialect.stream.
func (s *sqlSession) stream(ctx context.Context, stmt string, limit int, onColumns func([]Column) error, onRow func([]any) error) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return s.c.dialect.stream(ctx, s, stmt, limit, onColumns, onRow)
}

// readRows passes on what a query returned. value turns what the driver gives
// for a column type into what Result holds, as normalise does.
func readRows(rows *sql.Rows, cols []Column, value func(v any, dbType string) any, onColumns func([]Column) error, onRow func([]any) error) error {
	if len(cols) > 0 {
		if err := onColumns(cols); err != nil {
			return err
		}
	}
	for rows.Next() {
		row, into := make([]any, len(cols)), make([]any, len(cols))
		for i := range row {
			into[i] = &row[i]
		}
		if err := rows.Scan(into...); err != nil {
			return err
		}
		for i := range row {
			row[i] = value(row[i], cols[i].Type)
		}
		if err := onRow(row); errors.Is(err, errStop) {
			return nil
		} else if err != nil {
			return err
		}
	}
	return rows.Err()
}

func columns(rows *sql.Rows) ([]Column, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	cols := make([]Column, len(types))
	for i, t := range types {
		cols[i] = Column{Name: t.Name(), Type: t.DatabaseTypeName()}
	}
	return cols, nil
}

func firstWord(stmt string) string {
	if words := bareWords(stmt[:min(len(stmt), 4096)]); len(words) > 0 {
		return words[0]
	}
	return ""
}

// readsOnly recognises plain queries. A false negative is harmless.
func readsOnly(stmt string) bool {
	return slices.Contains([]string{"SELECT", "WITH", "VALUES", "TABLE"}, firstWord(stmt)) &&
		!slices.ContainsFunc(bareWords(stmt), func(w string) bool {
			return slices.Contains([]string{"INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE", "INTO"}, w)
		})
}

func isBinaryType(t string) bool {
	t = strings.ToUpper(t)
	return strings.Contains(t, "BLOB") || strings.Contains(t, "BINARY") || t == "BYTEA" || t == "GEOMETRY" || strings.HasPrefix(t, "BIT")
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// lookup reads a small catalog query as text, with NULL as "".
func lookup(ctx context.Context, q querier, query string, args ...any) ([][]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for rows.Next() {
		cells, into := make([]sql.NullString, len(names)), make([]any, len(names))
		for i := range cells {
			into[i] = &cells[i]
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		row := make([]string, len(cells))
		for i, cell := range cells {
			row[i] = cell.String
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func truthy(s string) bool { return s == "true" || s == "1" }

func (c *sqlConn) Schema(ctx context.Context) ([]Schema, error) {
	rows, err := c.dialect.listColumns(ctx, c)
	if err != nil {
		return nil, err
	}
	schemas := []Schema{}
	keys := map[[2]string][]string{}
	for _, r := range rows {
		if len(schemas) == 0 || schemas[len(schemas)-1].Name != r[0] {
			schemas = append(schemas, Schema{Name: r[0], Tables: []Table{}})
		}
		s := &schemas[len(schemas)-1]
		if r[1] == "" {
			continue
		}
		if len(s.Tables) == 0 || s.Tables[len(s.Tables)-1].Name != r[1] {
			s.Tables = append(s.Tables, Table{Name: r[1], View: truthy(r[2]), Columns: []ColumnInfo{}})
		}
		if r[3] == "" {
			continue
		}
		t := &s.Tables[len(s.Tables)-1]
		t.Columns = append(t.Columns, ColumnInfo{Name: r[3], Type: r[4], PK: truthy(r[5])})
		if truthy(r[5]) {
			key := [2]string{s.Name, t.Name}
			keys[key] = append(keys[key], r[3])
		}
	}
	c.mu.Lock()
	c.primaryKeys = keys
	c.mu.Unlock()
	return schemas, c.addFunctions(ctx, schemas)
}
