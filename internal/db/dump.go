package db

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// dump writes a database as SQL. It fails on the first error, which run returns.
type dump struct {
	ctx      context.Context
	s        *sqlSession
	c        *sqlConn
	w        io.Writer
	req      TransferRequest
	progress func(int64)
	rows     int64
	notes    []string // what the file does not contain
	err      error
}

func (d *dump) printf(format string, args ...any) {
	if d.err == nil {
		_, d.err = fmt.Fprintf(d.w, format, args...)
	}
}

func (d *dump) stmt(sql string) { d.printf("%s;\n", sql) }

func (d *dump) exec(sql string) {
	if d.err == nil {
		_, d.err = d.s.exec(d.ctx, sql)
	}
}

func (d *dump) query(query string, args ...any) [][]string {
	if d.err != nil {
		return nil
	}
	var rows [][]string
	rows, d.err = lookup(d.ctx, d.s.conn, query, args...)
	return rows
}

func (d *dump) wants(table string) bool {
	return len(d.req.Tables) == 0 || slices.Contains(d.req.Tables, table)
}

// skip notes objects that are left out, but only when the whole schema is exported.
func (d *dump) skip(kind string, rows [][]string) {
	if len(rows) == 0 || len(d.req.Tables) > 0 {
		return
	}
	names := make([]string, len(rows))
	for i, r := range rows {
		names[i] = strings.ReplaceAll(r[0], "\n", " ")
	}
	d.note(kind + ": " + strings.Join(names, ", "))
}

func (d *dump) note(s string) { d.notes = append(d.notes, s) }

func (d *dump) header() {
	d.printf("-- BullSQL export, %s\n", time.Now().Format("2006-01-02 15:04:05 -0700"))
	for _, note := range d.notes {
		d.printf("-- Not included: %s\n", note)
	}
	d.printf("\n")
}

func (d *dump) run() error {
	d.c.dialect.dump(d)
	return d.err
}

// data writes a table's rows. The database renders each value as an SQL
// literal, so nothing is lost on the way through Go.
func (d *dump) data(from, insert string, literals []string) {
	if d.err != nil || len(literals) == 0 {
		return
	}
	rows, err := d.s.conn.QueryContext(d.ctx, "SELECT "+strings.Join(literals, ", ")+" FROM "+from)
	if err != nil {
		d.err = err
		return
	}
	defer rows.Close()
	cells, into := make([]sql.RawBytes, len(literals)), make([]any, len(literals))
	for i := range cells {
		into[i] = &cells[i]
	}
	size, count := 0, 0 // of the current INSERT
	for rows.Next() && d.err == nil {
		if d.err = rows.Scan(into...); d.err != nil {
			return
		}
		sep := ",\n  ("
		if size == 0 {
			sep = insert + " VALUES\n  ("
		}
		for _, cell := range cells {
			if cell == nil { // a real NULL arrives as the word NULL
				d.err = fmt.Errorf("A value in %s is too large for the server to export.", from)
				return
			}
			d.printf("%s%s", sep, cell)
			size += len(cell)
			sep = ", "
		}
		d.printf(")")
		if count++; size > 500_000 || count == 1000 { // SQL Server takes no more rows than that
			d.printf(";\n")
			size, count = 0, 0
		}
		d.rows++
		d.progress(d.rows)
	}
	if size > 0 {
		d.printf(";\n")
	}
	if d.err == nil {
		d.err = rows.Err()
	}
}
