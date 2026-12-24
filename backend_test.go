package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

func newFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "a.sqlite")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// newTestBackend returns a backend with one saved connection, to an empty SQLite database.
func newTestBackend(t *testing.T) (*Backend, db.Connection) {
	t.Helper()
	keyring.MockInit()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := newBackend(s)
	c, err := b.SaveConnection(db.Connection{Engine: db.SQLite, File: newFile(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Disconnect(c.ID) })
	return b, c
}

func runSQL(t *testing.T, b *Backend, tab, connection, sql string) *db.ResultView {
	t.Helper()
	r, err := b.Run(t.Context(), tab, connection, sql, 10)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestResultsBelongToTheirTab(t *testing.T) {
	b, c := newTestBackend(t)
	run := func(tab, sql string) *db.ResultView {
		t.Helper()
		return runSQL(t, b, tab, c.ID, sql)
	}
	run("tab", "CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)")
	run("tab", "INSERT INTO t VALUES (1, 'old')")
	r := run("tab", "SELECT * FROM t")

	held, err := b.result(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	window, windowTab, _, err := b.shareResult(r.ID)
	if err != nil {
		t.Fatal(err)
	}

	b.CloseTab("tab")
	if _, err := b.Result(r.ID); err == nil {
		t.Error("closing a tab kept its result")
	}
	// The session that ran the query is gone, so this needs another one.
	name := "new"
	if cells, err := b.UpdateRow(t.Context(), window, 0, []db.Change{{Column: 1, Value: &name}}); err != nil || *cells[1] != name {
		t.Fatalf("%v %v", cells, err)
	}
	if v, err := b.Result(window); err != nil || *v.Rows[0][1] != name {
		t.Errorf("the held result still has the old row: %v", err)
	}
	if got := *held.View("").Rows[0][1]; got != "old" {
		t.Errorf("a result that may be in use was changed: %s", got)
	}

	run(windowTab, "BEGIN")
	c.Color, c.Emphasize, c.Hidden = "red", true, true
	if _, err := b.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	run(windowTab, "ROLLBACK") // fails if the new look ended the session
	b.CloseTab(windowTab)
	if len(b.results) != 0 || len(b.sessions) != 0 {
		t.Errorf("left over: %d results, %d sessions", len(b.results), len(b.sessions))
	}
}

func TestConnectionLifecycle(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "tab", c.ID, "CREATE TABLE first (id INT)")

	if err := b.TestConnection(t.Context(), c, nil); err != nil {
		t.Error(err)
	}
	broken := c
	broken.File = filepath.Join(t.TempDir(), "missing.sqlite")
	if err := b.TestConnection(t.Context(), broken, nil); err == nil {
		t.Error("a missing file passed the test")
	}

	// A new address must not leave tabs on the old database.
	c.File = newFile(t)
	if _, err := b.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	if schemas, err := b.Schema(t.Context(), c.ID); err != nil || len(schemas) != 1 || len(schemas[0].Tables) != 0 {
		t.Errorf("still on the old file: %v %+v", err, schemas)
	}
	if _, err := b.Run(t.Context(), "tab", c.ID, "SELECT * FROM first", 10); err == nil {
		t.Error("the tab still uses the old file")
	}

	if err := b.DeleteConnection(c.ID); err != nil {
		t.Fatal(err)
	}
	if len(b.Connections()) != 0 || len(b.sessions) != 0 {
		t.Errorf("left over: %+v, %d sessions", b.Connections(), len(b.sessions))
	}
	if _, err := b.Run(t.Context(), "tab", c.ID, "SELECT 1", 10); err == nil {
		t.Error("a deleted connection still works")
	}
}

func TestTabMovesToAnotherConnection(t *testing.T) {
	b, first := newTestBackend(t)
	second, err := b.SaveConnection(db.Connection{Engine: db.SQLite, File: newFile(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Disconnect(second.ID)
	runSQL(t, b, "tab", first.ID, "CREATE TABLE only_here (id INT)")
	if _, err := b.Run(t.Context(), "tab", second.ID, "SELECT * FROM only_here", 10); err == nil {
		t.Error("the query ran on the previous connection")
	}
	runSQL(t, b, "tab", first.ID, "SELECT * FROM only_here")
}

func TestCancel(t *testing.T) {
	const endless = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT max(i) FROM n"
	b, c := newTestBackend(t)
	runSQL(t, b, "tab", c.ID, "SELECT 1") // connects

	for name, stop := range map[string]func(){
		"cancel":    func() { b.Cancel("tab") },
		"close tab": func() { b.CloseTab("tab") },
		"quit": func() {
			if err := b.shutdown(); err != nil {
				t.Error(err)
			}
		},
	} {
		done := make(chan error, 1)
		b.Cancel("tab")
		b.mu.Lock()
		delete(b.tasks, "tab")
		b.mu.Unlock()
		go func() {
			_, err := b.Run(t.Context(), "tab", c.ID, endless, 10)
			done <- err
		}()
		for running := false; !running; time.Sleep(time.Millisecond) {
			b.mu.Lock()
			running = b.tasks["tab"] != nil
			b.mu.Unlock()
		}
		stop()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: the query finished", name)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the query still runs", name)
		}
	}

	older, finish := b.task(t.Context(), "transfer")
	defer finish()
	_, finishNewer := b.task(t.Context(), "transfer")
	defer finishNewer()
	if !errors.Is(older.Err(), context.Canceled) {
		t.Error("a new task left the older one with its ID running")
	}
}

func TestResultsAreReleasedAndEdited(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "tab", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)")
	runSQL(t, b, "tab", c.ID, "INSERT INTO t VALUES (1, 'a'), (2, NULL)")
	r, err := b.Browse(t.Context(), "tab", c.ID, db.BrowseRequest{Schema: "main", Table: "t", OrderBy: "id", Desc: true, Limit: 1})
	if err != nil || len(r.Rows) != 1 || !r.Truncated {
		t.Fatalf("%v %+v", err, r)
	}
	fields, err := b.EditRow(t.Context(), r.ID, 0)
	if err != nil || !fields[0].Key || *fields[0].Value != "2" || fields[1].Value != nil {
		t.Errorf("%v %+v", err, fields)
	}
	b.ReleaseResults([]string{r.ID, "unknown"})
	if _, err := b.Result(r.ID); err == nil {
		t.Error("the result was not released")
	}
	if _, err := b.EditRow(t.Context(), r.ID, 0); err == nil {
		t.Error("a released result can still be edited")
	}
}

func TestDesignTable(t *testing.T) {
	b, c := newTestBackend(t)
	def := db.TableDef{Schema: "main", Name: "t", Columns: []db.ColumnDef{{Name: "id", Type: "INTEGER"}}, PrimaryKey: []string{"id"}}
	plan, err := b.PlanTable(t.Context(), c.ID, def)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.TableDef(t.Context(), c.ID, "main", "t"); err == nil {
		t.Error("planning already created the table")
	}
	if err := b.ApplyTable(t.Context(), c.ID, plan); err != nil {
		t.Fatal(err)
	}
	if got, err := b.TableDef(t.Context(), c.ID, "main", "t"); err != nil || len(got.Columns) != 1 {
		t.Errorf("%v %+v", err, got)
	}
}

func TestShutdownSavesTabs(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := newBackend(s)
	b.SaveTabs(store.Tabs{Active: "a", Tabs: []store.Tab{{ID: "a", SQL: "select 1"}}})
	if err := b.shutdown(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "tabs.json")); err != nil || !strings.Contains(string(data), "select 1") {
		t.Errorf("%v %s", err, data)
	}
}

func TestIgnoreCancel(t *testing.T) {
	if err := ignoreCancel(errors.New("dialog Cancelled by user")); err != nil {
		t.Errorf("a dismissed dialog is not an error: %v", err)
	}
	if ignoreCancel(errors.New("disk full")) == nil {
		t.Error("a real error was hidden")
	}
}

func TestVersion(t *testing.T) {
	b, before := &Backend{}, version
	defer func() { version = before }()
	if got := b.Version(); got != "dev" {
		t.Errorf("without a tag: %q", got)
	}
	version = "v0.0.1"
	if got := b.Version(); got != "0.0.1" {
		t.Errorf("with a tag: %q", got)
	}
}
