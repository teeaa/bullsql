package db

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// writeFile replaces path only once write has succeeded, so a failed or
// cancelled export never leaves half a file or destroys an older one.
func writeFile(path string, write func(io.Writer) error) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".bullsql-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	w := bufio.NewWriterSize(f, 1<<20)
	if err = write(w); err != nil {
		return err
	}
	if err = w.Flush(); err != nil {
		return err
	}
	if err = f.Chmod(0o644); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// WriteCSV saves a result that is already loaded.
func WriteCSV(path string, r *Result) error { return writeFile(path, r.CSV) }

func (c *sqlConn) Export(ctx context.Context, path string, req TransferRequest, progress func(int64)) (notes []string, err error) {
	s := &sqlSession{c: c}
	defer s.Close()
	if _, err := s.acquire(ctx); err != nil {
		return nil, err
	}
	err = writeFile(path, func(w io.Writer) error {
		if req.Format == "csv" {
			return s.exportCSV(ctx, w, req, progress)
		}
		d := &dump{ctx: ctx, s: s, c: c, w: w, req: req, progress: progress}
		err := d.run()
		notes = d.notes
		return err
	})
	if ctx.Err() != nil {
		err = errors.New("Cancelled.")
	}
	return notes, err
}

func (s *sqlSession) exportCSV(ctx context.Context, w io.Writer, req TransferRequest, progress func(int64)) error {
	if len(req.Tables) != 1 {
		return errors.New("choose one table to export as CSV")
	}
	out := csv.NewWriter(w)
	var n int64
	_, err := s.stream(ctx, "SELECT * FROM "+s.c.table(req.Schema, req.Tables[0]), 0,
		func(cols []Column) error { return out.Write(columnNames(cols)) },
		func(row []any) error {
			n++
			progress(n)
			return writeCSVRow(w, out, row)
		})
	out.Flush()
	return errors.Join(err, out.Error())
}

func (c *sqlConn) Import(ctx context.Context, path string, req TransferRequest, progress func(int64)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	s := &sqlSession{c: c}
	defer s.Close() // also rolls back whatever is still open
	if _, err := s.acquire(ctx); err != nil {
		return err
	}
	if req.Format == "csv" {
		err = s.importCSV(ctx, f, req, progress)
	} else {
		err = s.importSQL(ctx, f, req, progress)
	}
	if ctx.Err() != nil {
		return errors.New("Cancelled.")
	}
	return err
}

func (s *sqlSession) exec(ctx context.Context, stmt string) (rows int, err error) {
	_, err = s.stream(ctx, stmt, 0, func([]Column) error { return nil }, func([]any) error { rows++; return nil })
	return rows, err
}

var (
	copyRE = regexp.MustCompile(`(?is)^copy\s.*\sfrom\s+stdin`)
	txRE   = regexp.MustCompile(`(?i)^(begin|start|commit|end)(\s+(tran|transaction|work|immediate|exclusive|deferred))?$`)
)

// importSQL runs a file in one transaction where the engine allows it.
func (s *sqlSession) importSQL(ctx context.Context, r io.Reader, req TransferRequest, progress func(int64)) error {
	atomic := s.c.dialect.undoesTableChanges()
	finish, err := s.c.dialect.beforeImport(ctx, s, req)
	if err != nil {
		return err
	}
	if atomic {
		if _, err := s.exec(ctx, s.c.dialect.begin()); err != nil {
			return err
		}
	}
	in := NewSplitter(r, s.c.engine)
	var n int64
	for {
		stmt, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		n++
		if len(stmt.Text) < 200 && atomic && txRE.MatchString(strings.Join(strings.Fields(stmt.body()), " ")) {
			continue // the whole file already is one transaction
		}
		if firstWord(stmt.Text) == "COPY" && copyRE.MatchString(stmt.body()) {
			err = errors.New("the file contains COPY … FROM stdin data, which only psql can read. Create it with pg_dump --inserts instead.")
		} else {
			_, err = s.exec(ctx, stmt.Text)
		}
		if err != nil {
			outcome := "Nothing was imported."
			if !atomic {
				outcome = fmt.Sprintf("The %d statements before it were already applied, because this database cannot undo them.", n-1)
			}
			return fmt.Errorf("Statement %d failed: %w\n\n%s\n\n%s", n, err, shorten(stmt.Text), outcome)
		}
		progress(n)
	}
	if err := finish(); err != nil {
		return err
	}
	if atomic {
		_, err = s.exec(ctx, "COMMIT")
	}
	return err
}

func shorten(s string) string {
	if r := []rune(s[:min(len(s), 2000)]); len(r) > 300 || len(s) > 2000 {
		return string(r[:min(len(r), 300)]) + "…"
	}
	return s
}

// importCSV adds rows to an existing table, matching the header to its columns.
func (s *sqlSession) importCSV(ctx context.Context, f io.Reader, req TransferRequest, progress func(int64)) error {
	if len(req.Tables) != 1 {
		return errors.New("choose the table to import into")
	}
	c, table := s.c, req.Tables[0]
	def, err := c.TableDef(ctx, req.Schema, table)
	if err != nil {
		return err
	}
	br := bufio.NewReader(f)
	if bom, _ := br.Peek(3); string(bom) == "\uFEFF" {
		_, _ = br.Discard(3) // cannot fail after Peek
	}
	in := csv.NewReader(br)
	header, err := in.Read()
	if errors.Is(err, io.EOF) {
		return errors.New("the file is empty")
	}
	if err != nil {
		return err
	}
	binary, cols := make([]bool, len(header)), make([]ColumnDef, len(header))
	for i, name := range header {
		find := func(same func(string) bool) int {
			return slices.IndexFunc(def.Columns, func(col ColumnDef) bool { return same(col.Name) })
		}
		at := find(func(s string) bool { return s == name })
		if at < 0 {
			at = find(func(s string) bool { return strings.EqualFold(s, strings.TrimSpace(name)) })
		}
		if at < 0 {
			return fmt.Errorf("the table has no column named %q. The first line of the file must hold column names.", name)
		}
		header[i], cols[i] = def.Columns[at].Name, def.Columns[at]
		binary[i] = c.dialect.isBinary(def.Columns[at].Type) || def.Columns[at].Type == "" // SQLite allows columns without a type
	}

	if _, err := s.exec(ctx, c.dialect.begin()); err != nil {
		return err
	}
	if before := c.dialect.beforeRows(c.table(req.Schema, table), cols); before != "" {
		if _, err := s.exec(ctx, before); err != nil {
			return err
		}
	}
	insert := "INSERT INTO " + c.table(req.Schema, table) + " (" + c.idents(header) + ") VALUES "
	batch := max(1, min(500, c.dialect.maxParameters()/len(header)))
	var args []any
	var n int64
	flush := func() error {
		rows := len(args) / len(header)
		if rows == 0 {
			return nil
		}
		var q strings.Builder
		q.WriteString(insert)
		for i := range args {
			switch {
			case i%len(header) != 0:
				q.WriteString(", ")
			case i > 0:
				q.WriteString("), (")
			default:
				q.WriteString("(")
			}
			q.WriteString(c.dialect.placeholder(i + 1))
		}
		q.WriteString(")")
		if _, err := s.conn.ExecContext(ctx, q.String(), args...); err != nil {
			return fmt.Errorf("rows %d to %d: %w\nNothing was imported.", n-int64(rows)+1, n, mssqlError(pgError(err, "", 0)))
		}
		args = args[:0]
		progress(n)
		return nil
	}
	for {
		record, err := in.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w\nNothing was imported.", err)
		}
		for i, cell := range record {
			var arg any = cell
			if cell == "" && req.EmptyAsNull {
				arg = nil
				if binary[i] {
					arg = []byte(nil) // SQL Server does not take a NULL that is text here
				}
			} else if digits, ok := strings.CutPrefix(cell, "0x"); ok && binary[i] {
				if b, err := hex.DecodeString(digits); err == nil {
					arg = b
				}
			}
			args = append(args, arg)
		}
		if n++; len(args) >= batch*len(header) {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	_, err = s.exec(ctx, "COMMIT")
	return err
}
