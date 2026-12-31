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
}

// openWith makes a dialect for each connection, so that it can remember what it learns about the server.
func openWith(newDialect func() dialect, s syntax) engine {
	return engine{open: func(ctx context.Context, c Connection, password string) (Conn, error) {
		return openSQL(ctx, newDialect(), c, password)
	}, syntax: s, quote: newDialect().ident}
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
	return s.run(ctx, stmt, limit)
}

// run is Run for callers that hold s.mu.
func (s *sqlSession) run(ctx context.Context, stmt string, limit int) (*Result, error) {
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

func (s *sqlSession) InTransaction(ctx context.Context) bool {
	if !s.mu.TryLock() { // something runs, and waiting for it could take forever
		return true
	}
	defer s.mu.Unlock()
	if s.conn == nil {
		return false
	}
	open, err := s.c.dialect.inTransaction(ctx, s)
	return open || err != nil && s.conn != nil // run closes a session that the server has left
}

// atomically keeps other statements out of the session while work runs. work is
// a transaction of its own, unless the user has one open, which then stays open.
func (s *sqlSession) atomically(ctx context.Context, work func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.acquire(ctx); err != nil {
		return err
	}
	open, err := s.c.dialect.inTransaction(ctx, s)
	if err != nil {
		return err
	}
	if open {
		return work()
	}
	if _, err := s.run(ctx, s.c.dialect.begin(), 0); err != nil {
		return err
	}
	err = work()
	if err == nil {
		_, err = s.run(ctx, "COMMIT", 0)
	}
	if err != nil && s.conn != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = s.run(cleanup, "ROLLBACK", 0) // fails if the error already ended the transaction
	}
	return err
}

func (s *sqlSession) Browse(ctx context.Context, req BrowseRequest) (*Result, error) {
	query := "SELECT * FROM " + s.c.table(req.Schema, req.Table)
	var order []string
	if req.OrderBy != "" {
		order = append(order, req.OrderBy)
	}
	if req.OrderBy == "" || req.Limit > 0 { // pages need an order without ties, or they repeat and skip rows
		keys, err := s.primaryKey(ctx, req.Schema, req.Table)
		if err != nil {
			return nil, err
		}
		order = append(order, slices.DeleteFunc(keys, func(key string) bool { return key == req.OrderBy })...)
	}
	orderBy := ""
	if len(order) > 0 {
		direction := ""
		if req.Desc { // for the key too, so that an index can be read backwards
			direction = " DESC"
		}
		for i, name := range order {
			order[i] = s.c.ident(name) + direction
		}
		orderBy = " ORDER BY " + strings.Join(order, ", ")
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

var errRolledBack = errors.New("The transaction was rolled back, because a statement in it failed. Nothing in it was saved. Correct that statement, then run the whole transaction again.")

// commits recognises statements that save a transaction, for databases that answer
// them with a rollback if the transaction has failed.
func commits(engine, stmt string) bool {
	t := tokens(engine, stmt)
	return len(t) > 0 && t[0].is("COMMIT", "END", "PREPARE") // PREPARE TRANSACTION
}

// readsOnly recognises plain queries. A false negative is harmless.
func readsOnly(engine, stmt string) bool {
	t := tokens(engine, stmt)
	first := slices.IndexFunc(t, func(w token) bool { return w.kind == 'w' })
	return first >= 0 && t[first].is("SELECT", "WITH", "VALUES", "TABLE") &&
		!slices.ContainsFunc(t, func(w token) bool { return w.is("INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE", "INTO") })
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
	}
	return schemas, c.addFunctions(ctx, schemas)
}
