package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/teeaa/wails-shared/uitest"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/syntax"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// windows has the window of each app that openApp made.
var windows = map[*app]*uitest.Window{}

// openApp lays out the main window without showing it.
func openApp(t *testing.T, b *Backend) *app {
	t.Helper()
	a := newApp(b)
	ui := fluidui.NewUI()
	windows[a] = uitest.New(t, ui, 1280, 800)
	t.Cleanup(func() { delete(windows, a) })
	if err := ui.AddTree(a.root(a.content()).WithBounds(fluidui.Rect{W: 1280, H: 800})); err != nil {
		t.Fatal(err)
	}
	a.start(ui, a.showDamaged)
	settle(t, a)
	return a
}

func settle(t *testing.T, a *app) {
	t.Helper()
	windows[a].Frame()
}

func wait(t *testing.T, a *app, what string, done func() bool) {
	t.Helper()
	windows[a].WaitFor(what, done)
}

func click(t *testing.T, a *app, id string) {
	t.Helper()
	windows[a].Click(id)
}

// shows tells whether something on screen has this text.
func shows(a *app, text string) bool {
	for _, w := range a.ui.Inspect() {
		if a.ui.Visible(w.ID) && strings.Contains(w.Text, text) {
			return true
		}
	}
	return false
}

func titles(a *app) string {
	var out []string
	for _, t := range a.tabs.Tabs {
		out = append(out, tabTitle(t))
	}
	return strings.Join(out, ",")
}

// openedQuery opens a query tab with this text.
func openedQuery(t *testing.T, a *app, c db.Connection, sql string) *queryTab {
	t.Helper()
	a.openQuery(c.ID, sql)
	settle(t, a)
	settle(t, a)
	return a.pages[a.tabs.Active].(*queryTab)
}

func rows(t *testing.T, b *Backend, c db.Connection, sql string) [][]*string {
	t.Helper()
	r := runSQL(t, b, "check", c.ID, sql)
	var out [][]*string
	for i := range r.Rows {
		out = append(out, r.Text(i))
	}
	return out
}

func TestStartingWithADamagedFile(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"connections.json": "{oops",
		"tabs.json":        `{"active":"a","tabs":[{"id":"a","kind":"query","connectionId":"gone","title":"Kept","sql":"select 1"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := newBackend(s)
	a := openApp(t, b)
	if !shows(a, "Some of your saved data is damaged") || !shows(a, "connections.json.damaged") {
		t.Error("it does not say which file is damaged")
	}
	click(t, a, "dialog1-close")
	wait(t, a, "the dialog to close", func() bool { _, ok := a.ui.Lookup("dialog1"); return !ok })
	// The connection comes back when its file is repaired, so its tabs have to stay and remember it.
	if got := b.Tabs(); titles(a) != "Kept" || got.Tabs[0].ConnectionID != "gone" {
		t.Errorf("tabs: %s, saved %+v", titles(a), got)
	}

	healthy, _ := newTestBackend(t)
	if a := openApp(t, healthy); a.dialogs != 0 {
		t.Error("it complains without a damaged file")
	}
}

func TestStartingWithAFileThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "settings.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := openApp(t, newBackend(s))
	if !shows(a, "Some of your saved data could not be read") || !shows(a, "settings.json: ") {
		t.Error("it does not say which file could not be read")
	}
	// The damaged file has a dialog of its own, behind this one.
	for _, id := range []string{"dialog2", "dialog1"} {
		click(t, a, id+"-close")
		wait(t, a, id+" to close", func() bool { _, ok := a.ui.Lookup(id); return !ok })
	}
}

func TestClosingATabSelectsItsNeighbourAndCanBeUndone(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	openedQuery(t, a, c, "SELECT 1")
	openedQuery(t, a, c, "SELECT 2")
	openedQuery(t, a, c, "SELECT 3")
	middle := a.tabs.Tabs[1].ID
	a.selectTab(middle)
	a.closeTab(middle)
	settle(t, a)
	if got := titles(a); got != "Query 1,Query 3" || tabTitle(*a.active()) != "Query 3" {
		t.Fatalf("got %s with %s open", got, tabTitle(*a.active()))
	}
	if _, ok := a.ui.Lookup("page-" + middle); ok {
		t.Error("the closed page is still there")
	}
	var undo string
	for _, w := range a.ui.Inspect() {
		if w.Text == "Undo" {
			undo = w.ID
		}
	}
	click(t, a, undo)
	if got := titles(a); got != "Query 1,Query 2,Query 3" || a.active().SQL != "SELECT 2" {
		t.Fatalf("undo gave %s with %q open", got, a.active().SQL)
	}
	if a.active().ID == middle {
		t.Error("the closed tab can still end the session of the restored one")
	}
	if saved := b.Tabs(); !reflect.DeepEqual(saved, a.tabs) {
		t.Errorf("saved %+v, want %+v", saved, a.tabs)
	}
}

// press focuses a widget and presses a key there.
func press(t *testing.T, a *app, id string, key fluidui.Key) {
	t.Helper()
	settle(t, a)
	if err := a.ui.Focus(id); err != nil {
		t.Fatal(err)
	}
	a.ui.KeyDown(key, false)
	settle(t, a)
}

func TestBothTabRowsRenameAndClose(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	openedQuery(t, a, c, "")
	openedQuery(t, a, c, "")
	q := openedQuery(t, a, c, "")
	click(t, a, q.strip.id+"-add")
	click(t, a, q.strip.id+"-add")
	results := func() string {
		var out []string
		for _, p := range q.panes {
			out = append(out, p.label)
		}
		return strings.Join(out, ",")
	}
	for _, row := range []struct {
		name     string
		id       func(i int) string
		labels   func() string
		selected func() string
	}{
		{"Result", func(i int) string { return "pane" + q.tab.ID + "-" + q.panes[i].key }, results, func() string { return q.shown().label }},
		{"Query", func(i int) string { return "tab-" + a.tabs.Tabs[i].ID }, func() string { return titles(a) }, func() string { return tabTitle(*a.active()) }},
	} {
		is := func(labels, selected string) {
			t.Helper()
			if row.labels() != labels || row.selected() != selected {
				t.Fatalf("got %s with %s selected, want %s with %s", row.labels(), row.selected(), labels, selected)
			}
		}
		one, two, three := row.name+" 1", row.name+" 2", row.name+" 3"
		is(one+","+two+","+three, three)

		for _, step := range []struct {
			key      fluidui.Key
			from, to int
		}{{fluidui.KeyRight, 0, 1}, {fluidui.KeyRight, 2, 0}, {fluidui.KeyLeft, 0, 2}, {fluidui.KeyLeft, 2, 1}, {fluidui.KeyHome, 1, 0}, {fluidui.KeyEnd, 1, 2}} {
			if press(t, a, row.id(step.from), step.key); a.ui.Focused() != row.id(step.to) {
				t.Errorf("%s: key %v on tab %d went to %s", row.name, step.key, step.from, a.ui.Focused())
			}
		}
		is(one+","+two+","+three, three) // the arrows open nothing

		press(t, a, row.id(1), fluidui.KeyF2)
		input := a.ui.Focused()
		a.ui.TextInput("Mine")
		a.refresh()
		settle(t, a)
		if w, ok := a.ui.Lookup(input); !ok || w.Text != "Mine" || a.ui.Focused() != input {
			t.Fatalf("%s: a refresh lost what was typed", row.name)
		}
		a.ui.KeyDown(fluidui.KeyEnter, false)
		settle(t, a)
		is(one+",Mine,"+three, three)
		press(t, a, row.id(0), fluidui.KeyF2)
		a.ui.TextInput("Not this")
		a.ui.KeyDown(fluidui.KeyEscape, false)
		settle(t, a)
		is(one+",Mine,"+three, three)

		press(t, a, row.id(0), fluidui.KeyDelete) // another one than the selected
		is("Mine,"+three, three)
		click(t, a, row.id(0))
		press(t, a, row.id(0), fluidui.KeyDelete)
		is(three, three)
	}
}

func TestTabsChangeWhileOneIsRenamed(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	for range 3 {
		openedQuery(t, a, c, "")
	}
	tab := func(i int) string { return "tab-" + a.tabs.Tabs[i].ID }
	is := func(want string) {
		t.Helper()
		settle(t, a)
		settle(t, a)
		var drawn []string
		for _, tab := range a.tabs.Tabs {
			if w, ok := a.ui.Lookup("tab-" + tab.ID); ok {
				drawn = append(drawn, w.Text)
			}
		}
		if _, typing := a.ui.Lookup("rename-tab"); typing || strings.Join(drawn, ",") != want || titles(a) != want {
			t.Fatalf("got %s, showing %v, want %s", titles(a), drawn, want)
		}
	}
	press(t, a, tab(2), fluidui.KeyF2)
	a.closeTab(a.tabs.Tabs[2].ID)
	is("Query 1,Query 2")

	press(t, a, tab(0), fluidui.KeyF2)
	a.ui.TextInput("Mine")
	a.closeTab(a.tabs.Tabs[1].ID)
	is("Mine")

	press(t, a, tab(0), fluidui.KeyF2)
	a.newQuery()
	is("Mine,Query 1")

	a.must(a.ui.Focus(tab(1)))
	a.ui.KeyDown(fluidui.KeyF2, false) // the input is not there yet
	a.closeTab(a.tabs.Tabs[1].ID)
	is("Mine")
	press(t, a, tab(0), fluidui.KeyF2)
	a.ui.KeyDown(fluidui.KeyEscape, false)
	is("Mine")
}

func TestARenamedQueryNamesItsResults(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT 1")
	press(t, a, "tab-"+q.tab.ID, fluidui.KeyF2)
	a.ui.TextInput("Mine")
	a.ui.KeyDown(fluidui.KeyEnter, false)
	settle(t, a)
	q.run(false)
	wait(t, a, "the result", func() bool { return q.shown().grid != nil })
	if got := q.shown().grid.title; got != "Mine Result 1" {
		t.Errorf("the result is named %q", got)
	}
}

func TestAnotherWindowFollowsConnectionsAndSettings(t *testing.T) {
	b, c := newTestBackend(t)
	a, other := openApp(t, b), openApp(t, b)
	c.Color, c.Emphasize = "red", true
	if _, err := b.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	a.changeSettings(func(s *store.Settings) { s.ConfirmRisky, s.Theme = false, "dark" })
	settle(t, other)
	if !emphasized(other.connection(c.ID)) || other.settings != a.settings {
		t.Errorf("got %+v with %+v", other.connection(c.ID), other.settings)
	}
	if err := b.DeleteConnection(c.ID); err != nil {
		t.Fatal(err)
	}
	settle(t, other)
	if other.connection(c.ID).ID != "" {
		t.Error("the deleted connection is still there")
	}
}

func TestDeleteKeepsTheOnlyResult(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT 1")
	q.run(false)
	wait(t, a, "the run", func() bool { return !q.running })
	press(t, a, "pane"+q.tab.ID+"-"+q.panes[0].key, fluidui.KeyDelete)
	if q.panes[0].grid == nil {
		t.Fatal("the result is gone although its tab stays")
	}
	if _, err := b.Result(q.panes[0].grid.result.ID); err != nil {
		t.Error(err)
	}
}

func TestOpeningATableTwiceShowsItsTabAgain(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	openedQuery(t, a, c, "")
	a.openTable(c.ID, "main", "t")
	if got := titles(a); got != "t,Query 1" || a.active().Table != "t" {
		t.Errorf("got %s with %+v open", got, a.active())
	}
}

func TestRiskyQueriesAskFirst(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	runSQL(t, b, "setup", c.ID, "INSERT INTO t VALUES (1), (2)")
	a := openApp(t, b)
	q := openedQuery(t, a, c, "DELETE FROM t")

	q.run(false)
	settle(t, a)
	if q.running || !shows(a, "there is no WHERE") {
		t.Fatal("it did not ask")
	}
	if got := a.ui.Focused(); got != "dialog1-cancel" {
		t.Errorf("%s has the focus, not Cancel", got)
	}
	click(t, a, "dialog1-cancel")
	if q.running || len(rows(t, b, c, "SELECT * FROM t")) != 2 {
		t.Fatal("it ran without a yes")
	}

	q.run(false)
	click(t, a, "dialog2-yes")
	wait(t, a, "the query", func() bool { return !q.running && len(q.shown().messages) == 1 })
	if left := rows(t, b, c, "SELECT * FROM t"); len(left) != 0 {
		t.Errorf("%d rows are left", len(left))
	}

	a.changeSettings(func(s *store.Settings) { s.ConfirmRisky = false })
	q.run(false)
	if !q.running {
		t.Error("it asked although the warning is off")
	}
	wait(t, a, "the query", func() bool { return !q.running })
}

func TestARunStopsAtTheFirstErrorAndGivesEveryResultATab(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT 1; SELECT 2; SELECT * FROM missing; SELECT 4")
	q.run(true)
	wait(t, a, "the run", func() bool { return !q.running })
	if len(q.panes) != 2 {
		t.Fatalf("got %d results, want 2", len(q.panes))
	}
	said := q.panes[0].messages[len(q.panes[0].messages)-1]
	if !said.failed || !strings.Contains(said.text, "missing") || !strings.Contains(said.text, "1 later statement did not run.") {
		t.Errorf("got %+v", said)
	}

	q.run(true)
	wait(t, a, "the second run", func() bool { return !q.running })
	if len(q.panes) != 2 {
		t.Errorf("the second run left %d results", len(q.panes))
	}
	a.closeTab(q.tab.ID)
	wait(t, a, "the results to be freed", func() bool { // closing happens in the background
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.results) == 0
	})
}

func TestEditingARowCommitsOnlyWhatChanged(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, n TEXT NOT NULL)")
	runSQL(t, b, "setup", c.ID, "INSERT INTO t VALUES (1, 'x', '', 'keep')")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := func() *tableTab { return a.pages[a.tabs.Active].(*tableTab) }
	wait(t, a, "the rows", func() bool { return page().grid != nil })

	page().grid.modify(0)
	wait(t, a, "the form", func() bool { _, ok := a.ui.Lookup("dialog1-1"); return ok })
	click(t, a, "dialog1-1-null") // a becomes NULL
	click(t, a, "dialog1-3")
	a.ui.TextInput("!")
	settle(t, a)
	click(t, a, "dialog1-commit")
	wait(t, a, "the commit", func() bool { _, ok := a.ui.Lookup("dialog1"); return !ok })

	// The tab can have a transaction open, so nothing may claim that this was committed.
	if !shows(a, "Saved the change") || shows(a, "Committed") {
		t.Error("it does not say that the change was saved")
	}
	row := rows(t, b, c, "SELECT a, b, n FROM t")[0]
	if row[0] != nil || row[1] == nil || *row[1] != "" || !strings.Contains(*row[2], "!") {
		t.Errorf("got %v", row)
	}
	if shown := page().grid.result.Text(0); shown[1] != nil || *shown[3] != *row[2] {
		t.Errorf("the grid still shows the old row: %v", shown)
	}
}

// The dropdown can be on another connection by then, and with it the banner and the frame.
func TestModifyingAnOldResultNamesTheConnectionItChanges(t *testing.T) {
	b, c := newTestBackend(t)
	c.Name = "Production"
	if _, err := b.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	other, err := b.SaveConnection(db.Connection{Name: "Testing", Engine: db.SQLite, File: newFile(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	connect(t, b, other)
	for _, c := range []db.Connection{c, other} {
		runSQL(t, b, "setup"+c.ID, c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT)")
		runSQL(t, b, "setup"+c.ID, c.ID, "INSERT INTO t VALUES (1, 'x')")
	}
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT * FROM t")
	q.run(false)
	wait(t, a, "the result", func() bool { return q.shown().grid != nil })
	q.moveTo(other.ID)
	wait(t, a, "the other connection", func() bool { return q.tab.ConnectionID == other.ID })

	q.shown().grid.modify(0)
	wait(t, a, "the form", func() bool { _, ok := a.ui.Lookup("dialog1-1"); return ok })
	if !shows(a, "Modify a row on “Production”") {
		t.Error("the form does not name the connection it changes")
	}
	click(t, a, "dialog1-1-null")
	click(t, a, "dialog1-commit")
	wait(t, a, "the commit", func() bool { _, ok := a.ui.Lookup("dialog1"); return !ok })
	if got := rows(t, b, c, "SELECT a FROM t")[0][0]; got != nil {
		t.Errorf("the named connection still has %q", *got)
	}
	if got := runSQL(t, b, "check other", other.ID, "SELECT a FROM t").Text(0)[0]; got == nil || *got != "x" {
		t.Error("it changed the other connection")
	}
}

func TestModifyingARowTwiceOrAfterItWent(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	runSQL(t, b, "setup", c.ID, "INSERT INTO t VALUES (1)")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	wait(t, a, "the rows", func() bool { return page.grid != nil })
	g := page.grid
	g.modify(0)
	g.modify(0)
	wait(t, a, "the row", func() bool { return !g.modifying })
	if a.dialogs != 1 {
		t.Errorf("it opened %d forms", a.dialogs)
	}
	g.modify(0)
	b.ReleaseResults([]string{g.result.ID}) // as when the table is loaded again, before the answer is handled
	wait(t, a, "the answer", func() bool { return !g.modifying })
	if a.dialogs != 1 || shows(a, "no longer") {
		t.Error("it opened a form for rows that were replaced, or complained about them")
	}
}

func TestSettingsOpenOnce(t *testing.T) {
	b, _ := newTestBackend(t)
	b.notifyErr = errors.New("not here")
	a := openApp(t, b)
	a.openSettings()
	settle(t, a)
	a.openSettings()
	if a.dialogs != 1 {
		t.Errorf("%d dialogs are open", a.dialogs)
	}
	// Turning it off again before the system answered.
	a.must(a.ui.Focus("dialog1-notify"))
	a.ui.KeyDown(fluidui.KeySpace, false)
	a.ui.KeyDown(fluidui.KeySpace, false)
	if a.notifyAsks != 2 {
		t.Fatalf("it was turned on and off %d times", a.notifyAsks)
	}
	time.Sleep(50 * time.Millisecond)
	settle(t, a)
	if a.settings.Notify || shows(a, "Notifications do not work here") {
		t.Error("an answer that came late still counted")
	}
}

func TestChoosingWhenToNotify(t *testing.T) {
	b, _ := newTestBackend(t)
	a := openApp(t, b)
	a.openSettings()
	settle(t, a)
	const input = "dialog1-after::input"
	a.must(a.ui.Focus(input))
	a.must(a.ui.SetSelection(input, 0, 9))
	a.ui.TextInput("45")
	a.ui.KeyDown(fluidui.KeyEnter, false)
	if got := b.Settings().NotifyAfter; got != 45 {
		t.Fatalf("typing 45 saved %d", got)
	}
	for took, want := range map[time.Duration]bool{44 * time.Second: false, 45 * time.Second: true, time.Minute: true} {
		if got := ranLong(took, b.Settings()); got != want {
			t.Errorf("after %v: %v", took, got)
		}
	}
	a.must(a.ui.SetSelection(input, 0, 9))
	a.ui.TextInput("0")
	a.ui.KeyDown(fluidui.KeyEnter, false)
	if got := b.Settings().NotifyAfter; got != 1 {
		t.Errorf("typing 0 saved %d", got)
	}
}

func TestShowingAWholeValue(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT)")
	long := strings.Repeat("word ", 2000)
	runSQL(t, b, "setup", c.ID, "INSERT INTO t VALUES (1, '"+long+"', NULL)")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	wait(t, a, "the rows", func() bool { return page.grid != nil })

	for i, want := range []string{"1", long, "NULL"} {
		page.grid.showValue(0, i)
		settle(t, a)
		if w, ok := a.ui.Lookup(fmt.Sprintf("dialog%d-value", i+1)); !ok || w.Text != want {
			t.Errorf("column %d does not show its whole value", i)
		}
	}
}

// PostgreSQL allows tables without columns, and they can have rows.
func TestTheKeyboardInARowWithoutColumns(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	wait(t, a, "the rows", func() bool { return page.grid != nil })
	g := page.grid
	g.result, g.widths, g.texts = (&db.Result{Rows: [][]any{{}}}).View("none"), nil, nil

	for _, key := range []fluidui.Key{fluidui.KeyDown, fluidui.KeyRight, fluidui.KeyContextMenu, fluidui.KeyLeft} {
		press(t, a, g.id, key)
	}
	if g.column != 0 || !g.rows.set[0] {
		t.Errorf("the keyboard is on column %d, and the chosen rows are %v", g.column, g.rows.set)
	}
}

func TestTheDesignerRunsTheSQLItShowed(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT)")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	page.view = "structure"
	a.refresh()
	wait(t, a, "the structure", func() bool { return page.designer != nil && page.designer.ready })
	d := page.designer
	d.def.Columns = d.def.Columns[:1]
	d.changed()
	d.review()
	wait(t, a, "the plan", func() bool { return a.dialogs == 1 })
	settle(t, a)
	sql, ok := a.ui.Lookup("dialog1-sql")
	if !ok || !strings.Contains(sql.Text, "DROP COLUMN") || !shows(a, "a") {
		t.Fatalf("got %+v", sql)
	}
	if got := len(rows(t, b, c, "SELECT * FROM pragma_table_info('t')")); got != 2 {
		t.Fatal("it ran before a yes")
	}
	click(t, a, "dialog1-apply")
	wait(t, a, "the change", func() bool { return len(rows(t, b, c, "SELECT * FROM pragma_table_info('t')")) == 1 })
}

// Picking has to run once for each choice: a second run would take the column out again.
func TestPickingTheColumnsOfAnIndex(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (alpha TEXT, beta TEXT)")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	page.view = "structure"
	a.refresh()
	wait(t, a, "the structure", func() bool { return page.designer != nil && page.designer.ready })
	d := page.designer
	click(t, a, d.id+"-Add-index")
	id := d.id + "-index0-columns"
	pick := func(name string, want ...string) {
		t.Helper()
		a.ui.CloseSelect() // it stays open after a choice
		click(t, a, id)
		a.ui.TextInput(name)
		a.ui.KeyDown(fluidui.KeyEnter, false)
		settle(t, a)
		if got := d.def.Indexes[0].Columns; !slices.Equal(got, want) {
			t.Fatalf("after picking %s: got %q, want %q", name, got, want)
		}
	}
	pick("beta", "beta")
	pick("alpha", "beta", "alpha")
	pick("beta", "alpha")
	if w, ok := a.ui.Lookup(id); !ok || w.Text != "alpha" {
		t.Errorf("the button shows %q", w.Text)
	}
}

// openDesigner shows the structure of a table.
func openDesigner(t *testing.T, a *app, c db.Connection, table string) *designer {
	t.Helper()
	a.openTable(c.ID, "main", table)
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	page.view = "structure"
	a.refresh()
	wait(t, a, "the structure", func() bool { return page.designer != nil && page.designer.ready })
	settle(t, a)
	return page.designer
}

// retype clears an input and types a text one key at a time.
func retype(t *testing.T, a *app, id, text string) {
	t.Helper()
	w, _ := a.ui.Lookup(id)
	n := len(w.Text)
	click(t, a, id)
	a.ui.KeyDown(fluidui.KeyEnd, false)
	for range n {
		a.ui.KeyDown(fluidui.KeyBackspace, false)
		settle(t, a)
	}
	for _, r := range text {
		a.ui.TextInput(string(r))
		settle(t, a)
	}
	if w, _ := a.ui.Lookup(id); w.Text != text {
		t.Fatalf("typing %q gave %q", text, w.Text)
	}
}

func TestKeysFollowAColumnWhileItsNameIsTyped(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER, a TEXT, PRIMARY KEY (id, a))")
	runSQL(t, b, "setup", c.ID, "CREATE INDEX x ON t (a)")
	a := openApp(t, b)
	d := openDesigner(t, a, c, "t")
	retype(t, a, d.id+"-column1-name", "id2") // on the way, both columns are named id
	if w, _ := a.ui.Lookup(d.id + "-index0-columns"); w.Text != "id2" {
		t.Errorf("the index shows %q", w.Text)
	}
	d.review()
	wait(t, a, "the plan", func() bool { return a.dialogs == 1 })
	settle(t, a)
	if sql, _ := a.ui.Lookup("dialog1-sql"); strings.Count(sql.Text, ";") != 1 || !strings.Contains(sql.Text, `RENAME COLUMN "a" TO "id2"`) {
		t.Errorf("got %s", sql.Text)
	}
}

func TestTypingTheTableOfAForeignKey(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE team (code TEXT PRIMARY KEY)")
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (a TEXT)")
	a := openApp(t, b)
	a.loadSchema(c.ID)
	wait(t, a, "the tables", func() bool { return a.known(c.ID) != nil })
	d := openDesigner(t, a, c, "t")
	click(t, a, d.id+"-Add-foreign-key")
	k := &d.def.ForeignKeys[0]
	k.RefSchema = "elsewhere"
	d.redraw()
	settle(t, a)
	input, _ := a.ui.Lookup(d.id + "-key0-table")
	retype(t, a, d.id+"-key0-table", "team")
	if now, _ := a.ui.Lookup(d.id + "-key0-table"); now != input {
		t.Error("typing replaced the input")
	}
	if w, _ := a.ui.Lookup(d.id + "-key0-targets"); w.Text != "code" || k.RefSchema != "" { // SQLite has no schemas
		t.Errorf("it refers to %q in %s", w.Text, k.RefSchema)
	}
	retype(t, a, d.id+"-key0-table", "teams")
	if w, _ := a.ui.Lookup(d.id + "-key0-targets"); w.Text != "Choose columns" || k.RefSchema != "elsewhere" {
		t.Errorf("it refers to %q in %s", w.Text, k.RefSchema)
	}
}

func TestAnAutoIncrementColumnIsNotNullable(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (a INTEGER)")
	a := openApp(t, b)
	d := openDesigner(t, a, c, "t")
	click(t, a, d.id+"-column0-auto")
	if got := d.def.Columns[0]; !got.AutoInc || got.Nullable {
		t.Errorf("got %+v", got)
	}
}

func TestRenamingAndRemovingColumns(t *testing.T) {
	def := db.TableDef{
		Columns:     []db.ColumnDef{{ID: "a", Name: "a", Orig: "a"}, {ID: "b", Name: "b", Orig: "b"}},
		PrimaryKey:  []string{"a"},
		Indexes:     []db.IndexDef{{Name: "one", Columns: []string{"b"}}, {Name: "both", Columns: []string{"a", "b"}}, {Name: "expression", Definition: "lower(b)"}},
		ForeignKeys: []db.ForeignKey{{Columns: []string{"b"}}},
	}
	swapped := copyDef(def)
	swapped.Columns[0].Name, swapped.Columns[1].Name = "b", "a"
	swapped = named(swapped)
	if swapped.PrimaryKey[0] != "b" || !slices.Equal(swapped.Indexes[1].Columns, []string{"b", "a"}) || def.PrimaryKey[0] != "a" {
		t.Errorf("got %+v from %+v", swapped, def)
	}
	removed := copyDef(def)
	removeColumn(&removed, "b")
	if len(removed.Indexes) != 2 || removed.Indexes[0].Name != "both" || len(removed.ForeignKeys) != 0 {
		t.Errorf("got %+v", removed)
	}
	if got := droppedColumns(def, removed); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("got %v", got)
	}
}

func TestPicks(t *testing.T) {
	var p picks
	p.pick(2, fluidui.Modifiers{})
	p.pick(4, fluidui.Modifiers{Shift: true})
	p.pick(3, fluidui.Modifiers{Meta: true})
	p.pick(9, fluidui.Modifiers{Control: true})
	if got := p.sorted(); !reflect.DeepEqual(got, []int{2, 4, 9}) {
		t.Errorf("got %v", got)
	}
}

func TestAClonedConnectionGetsThePasswordToo(t *testing.T) {
	b, _ := newTestBackend(t)
	password := "secret"
	c, err := b.SaveConnection(db.Connection{Engine: db.Postgres, Name: "Main", Host: "localhost", Port: 1}, &password)
	if err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	a.sidebar.clone(c)
	wait(t, a, "the clone", func() bool { return len(a.connections) == 3 })
	for _, clone := range a.connections {
		if clone.ID != c.ID && clone.Engine == db.Postgres {
			if got, err := b.Password(clone.ID); err != nil || got != password {
				t.Errorf("got %q, %v", got, err)
			}
			return
		}
	}
	t.Error("there is no clone")
}

func TestClearingAPasswordOnlyRemovesOneThatShows(t *testing.T) {
	b, _ := newTestBackend(t)
	password := "secret"
	c, err := b.SaveConnection(db.Connection{Engine: db.Postgres, Name: "Main", Host: "localhost", Port: 1}, &password)
	if err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	saved := func(edit func(id string)) string {
		t.Helper()
		a.editConnection(c)
		id := fmt.Sprintf("dialog%d", a.dialogs)
		edit(id)
		click(t, a, id+"-save")
		wait(t, a, "the connection to be saved", func() bool { _, ok := a.ui.Lookup(id); return !ok })
		got, err := b.Password(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	typed := func(id string) {
		click(t, a, id+"-password")
		a.ui.TextInput("x")
		settle(t, a)
		press(t, a, id+"-password", fluidui.KeyBackspace)
	}

	if got := saved(typed); got != password {
		t.Errorf("typing and deleting a character left the password %q", got)
	}
	if got := saved(func(id string) {
		click(t, a, id+"-password")
		a.ui.TextInput("x")
		settle(t, a)
		click(t, a, id+"-color-red") // draws the form again
		press(t, a, id+"-password", fluidui.KeyBackspace)
	}); got != password {
		t.Errorf("drawing the form in between left the password %q", got)
	}
	if got := saved(func(id string) {
		click(t, a, id+"-reveal")
		wait(t, a, "the password", func() bool { w, _ := a.ui.Lookup(id + "-password"); return w.Text == password })
		if err := a.ui.ReplaceText(id+"-password", 0, len(password), ""); err != nil {
			t.Fatal(err)
		}
	}); got != "" {
		t.Errorf("clearing the password that shows left %q", got)
	}
}

func TestTheResultOfATestIsAboutWhatItTested(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	a.editConnection(c)
	tested := func() {
		t.Helper()
		wait(t, a, "the test", func() bool { w, ok := a.ui.Lookup("dialog1-test"); return ok && !w.Disabled })
	}
	works := func() bool { return shows(a, "The connection works.") }
	click(t, a, "dialog1-test")
	wait(t, a, "the connection to work", works)
	click(t, a, "dialog1-file")
	a.ui.TextInput("x")
	click(t, a, "dialog1-color-red") // draws the form again
	if settle(t, a); works() {
		t.Error("it still says that the connection works after a change")
	}
	press(t, a, "dialog1-file", fluidui.KeyBackspace)

	if err := a.ui.Focus("dialog1-test"); err != nil {
		t.Fatal(err)
	}
	a.ui.KeyDown(fluidui.KeyEnter, false)
	if err := a.ui.Focus("dialog1-file"); err != nil {
		t.Fatal(err)
	}
	a.ui.TextInput("x") // while the test runs
	settle(t, a)
	tested()
	if works() {
		t.Error("it says that a connection works which it did not test")
	}
}

func TestSavingAConnectionInUse(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, a.connections[0], "BEGIN")
	q.run(false)
	wait(t, a, "the transaction", func() bool { return !q.running })

	file := c.File
	c.File = ""
	a.editConnection(c)
	click(t, a, "dialog1-save")
	wait(t, a, "what is missing", func() bool { return shows(a, "Choose a file first.") })
	if a.dialogs != 1 {
		t.Fatal("it asks about the transaction before the form is complete")
	}

	click(t, a, "dialog1-file")
	a.ui.TextInput(file + "x")
	settle(t, a)
	click(t, a, "dialog1-save")
	wait(t, a, "the question", func() bool { _, ok := a.ui.Lookup("dialog2"); return ok })
	click(t, a, "dialog2-cancel")
	wait(t, a, "the question to close", func() bool { _, ok := a.ui.Lookup("dialog2"); return !ok })
	if w, _ := a.ui.Lookup("dialog1-save"); w.Disabled {
		t.Fatal("it cannot be saved after a no")
	}

	b.mu.Lock()
	slot := b.conns[c.ID]
	b.mu.Unlock()
	slot.opening.Lock() // saving waits for this
	click(t, a, "dialog1-save")
	wait(t, a, "the question again", func() bool { _, ok := a.ui.Lookup("dialog3"); return ok })
	click(t, a, "dialog3-yes")
	wait(t, a, "saving", func() bool { w, _ := a.ui.Lookup("dialog1-save"); return w.Disabled })
	a.ui.KeyDown(fluidui.KeyEscape, false)
	settle(t, a)
	settle(t, a)
	_, open := a.ui.Lookup("dialog1")
	slot.opening.Unlock()
	if !open {
		t.Error("Escape closes the dialog while it saves, so an error would be lost")
	}
	wait(t, a, "the dialog to close", func() bool { _, ok := a.ui.Lookup("dialog1"); return !ok })
}

func TestMissing(t *testing.T) {
	for _, c := range []db.Connection{{Engine: db.Postgres, Port: 5432}, {Engine: db.Postgres, Host: "a", Port: 70000}, {Engine: db.SQLite}, {Engine: db.Dynamo}} {
		if missing(c) == "" {
			t.Errorf("%+v passed", c)
		}
	}
	if got := missing(db.Connection{Engine: db.Dynamo, Profile: "work"}); got != "" {
		t.Errorf("got %q for a profile, which has a region", got)
	}
}

func TestHidingTheSidebarKeepsItsWidth(t *testing.T) {
	b, _ := newTestBackend(t)
	a := openApp(t, b)
	a.must(a.ui.SetResizableLayout("split", map[string]float64{"sidebar": 30, "main": 70}))
	settle(t, a)
	before, _ := a.ui.Bounds("sidebar")
	for range 2 {
		click(t, a, "hide-sidebar")
		if main, _ := a.ui.Bounds("main"); a.ui.Visible("filter") || main.W != 1280 {
			t.Fatalf("the sidebar still takes space: the rest is %v wide", main.W)
		}
		click(t, a, "show-sidebar")
		if after, _ := a.ui.Bounds("sidebar"); after != before || a.ui.Visible("show-sidebar") {
			t.Fatalf("got %+v, want %+v", after, before)
		}
	}
}

func TestComfortableConnectionsTakeTwoRows(t *testing.T) {
	b, c := newTestBackend(t)
	if _, err := b.SaveConnection(db.Connection{Engine: db.SQLite, Name: "Second", File: c.File}, nil); err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	a.changeSettings(func(s *store.Settings) { s.Density = "comfortable" })
	settle(t, a)
	list := a.sidebar.list
	if list.Count() != 4 {
		t.Fatalf("got %d rows", list.Count())
	}
	a.must(a.ui.Focus("connections"))
	for _, step := range []struct {
		key  fluidui.Key
		want int
	}{{fluidui.KeyDown, 0}, {fluidui.KeyDown, 2}, {fluidui.KeyDown, 2}, {fluidui.KeyUp, 0}, {fluidui.KeyEnd, 2}} {
		if a.ui.KeyDown(step.key, false); list.Focused() != step.want {
			t.Fatalf("%v went to row %d, want %d", step.key, list.Focused(), step.want)
		}
	}
	lower := list.RowBounds(1)
	a.ui.PointerDown(lower.X+40, lower.Y+5)
	if !a.sidebar.open[a.connections[0].ID] {
		t.Error("a click on the second line does not open the connection")
	}
}

func TestClosingADialogGivesTheFocusBack(t *testing.T) {
	b, _ := newTestBackend(t)
	a := openApp(t, b)
	click(t, a, "settings")
	settle(t, a)
	if a.ui.Focused() == "settings" {
		t.Fatal("the dialog did not open")
	}
	a.ui.KeyDown(fluidui.KeyEscape, false)
	settle(t, a)
	settle(t, a)
	if got := a.ui.Focused(); got != "settings" {
		t.Errorf("the focus went to %q", got)
	}
}

func TestTheAboutDialog(t *testing.T) {
	b, _ := newTestBackend(t)
	a := openApp(t, b)
	gone := func() bool { _, ok := a.ui.Lookup("about"); return !ok }
	for range 2 { // it can be opened again
		a.openAbout()
		a.openAbout() // choosing it twice shows one
		settle(t, a)
		if !shows(a, "Version dev") || a.ui.Focused() != "" {
			t.Fatalf("it does not show the version, or %q looks chosen", a.ui.Focused())
		}
		a.ui.KeyDown(fluidui.KeyEscape, false)
		wait(t, a, "it to close", gone)
	}
	a.openSettings()
	settle(t, a)
	a.openAbout()
	settle(t, a)
	if !shows(a, "Version dev") {
		t.Error("it does not open over the settings")
	}
}

func TestTheSidebarShowsTheVersion(t *testing.T) {
	defer func(before string) { version = before }(version)
	for given, want := range map[string]string{"dev": "version dev", "v0.1.2": "v0.1.2"} {
		version = given
		b, _ := newTestBackend(t)
		if !shows(openApp(t, b), want) {
			t.Errorf("%s does not show as %s", given, want)
		}
	}
}

func TestTheSidebarOpensDefinitionsAndCalls(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE VIEW v AS SELECT 1 AS x")
	a := openApp(t, b)
	a.sidebar.toggleConnection(a.connections[0])
	wait(t, a, "the tables", func() bool { return len(a.known(c.ID)) == 1 })
	view := a.known(c.ID)[0].Tables[0]
	for _, item := range a.sidebar.tableMenu(a.connections[0], "main", view) {
		if item.Label == "Show definition" {
			item.Do()
		}
	}
	wait(t, a, "the definition", func() bool { return a.active().SQL == "CREATE VIEW v AS SELECT 1 AS x;" })

	// SQLite has no functions of its own.
	a.schemas[c.ID].schemas = []db.Schema{{Name: "main", Functions: []db.Function{{Name: "order_total", Kind: db.ScalarFunction, Args: "id int", Call: "SELECT order_total(/* id int */);"}}}}
	find := func(text string) sideRow {
		t.Helper()
		for _, r := range a.sidebar.rows {
			if r.text == text {
				return r
			}
		}
		t.Fatalf("%s is not in the sidebar", text)
		return sideRow{}
	}
	a.refresh()
	settle(t, a)
	find("Functions").choose()
	find("order_total").choose()
	settle(t, a)
	if got := a.active().SQL; got != "SELECT order_total(/* id int */);" {
		t.Errorf("got %q", got)
	}
	find("Functions").toggle()
	a.sidebar.filterBy("total")
	find("order_total")
}

func TestACommentedCreateRefreshesTheSidebar(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	a.loadSchema(c.ID)
	wait(t, a, "the tables", func() bool { return a.schemas[c.ID].ready })
	q := openedQuery(t, a, c, "-- note\nCREATE TABLE later (id INT)")
	q.run(false)
	wait(t, a, "the new table", func() bool {
		known := a.known(c.ID)
		return len(known) == 1 && len(known[0].Tables) == 1 && known[0].Tables[0].Name == "later"
	})
}

func TestImportingSQLAsksFirst(t *testing.T) {
	b, c := newTestBackend(t)
	c.Name = "Production"
	if _, err := b.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	runSQL(t, b, "setup", c.ID, "INSERT INTO t VALUES (1), (2)")
	path := filepath.Join(t.TempDir(), "x.sql")
	if err := os.WriteFile(path, []byte("DELETE FROM t WHERE id = (SELECT max(id) FROM t);"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	left := func() int { return len(rows(t, b, c, "SELECT * FROM t")) }
	a.transferDialog(transferTarget{c: a.connection(c.ID)}, false)
	wait(t, a, "the tables", func() bool { return a.schemas[c.ID].ready })
	a.must(a.ui.Focus("dialog1-path"))
	a.ui.TextInput(path)

	click(t, a, "dialog1-start")
	if !shows(a, "Import into “Production”?") {
		t.Fatal("it did not ask, or did not name the connection")
	}
	click(t, a, "dialog2-cancel")
	wait(t, a, "the question to close", func() bool { _, ok := a.ui.Lookup("dialog2"); return !ok })
	if left() != 2 || shows(a, "The import is complete.") {
		t.Fatal("it ran without a yes")
	}

	click(t, a, "dialog1-start")
	click(t, a, "dialog3-yes")
	wait(t, a, "the import", func() bool { return shows(a, "The import is complete.") })
	if left() != 1 {
		t.Errorf("%d rows are left", left())
	}

	a.changeSettings(func(s *store.Settings) { s.ConfirmRisky = false })
	click(t, a, "dialog1-start")
	wait(t, a, "the second import", func() bool { return left() == 0 })
	if a.dialogs != 3 {
		t.Error("it asked although the warning is off")
	}
}

func TestAReadOnlyBoxFitsItsText(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	path := filepath.Join(t.TempDir(), "x.csv")
	if err := os.WriteFile(path, []byte("id,n\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	height := func(id string) float64 {
		t.Helper()
		settle(t, a)
		box, ok := a.ui.Bounds(id)
		if !ok {
			t.Fatalf("%s is not there", id)
		}
		return box.H
	}

	// The message is shorter than 90 letters, and still takes two lines in this dialog.
	a.transferDialog(transferTarget{c: a.connection(c.ID), table: "t"}, false)
	wait(t, a, "the tables", func() bool { return a.schemas[c.ID].ready })
	a.must(a.ui.Focus("dialog1-path"))
	a.ui.TextInput(path)
	click(t, a, "dialog1-start")
	wait(t, a, "the message", func() bool { return shows(a, "The table has no column named") })
	if got := height("dialog1-problem"); got != 2*20+18 {
		t.Errorf("the box of the message is %v high", got)
	}
	click(t, a, "dialog1-close")

	q := openedQuery(t, a, c, "DELETE FROM t -- "+strings.Repeat("word ", 14))
	q.run(false)
	box, list := height("risky-"+q.tab.ID+"-0"), height("risky-"+q.tab.ID)
	if box != 2*20+18 || list < box+24 {
		t.Errorf("the box of the statement is %v high, in a list of %v", box, list)
	}

	for _, scale := range []float64{1, 1.5} {
		a.must(a.ui.SetTextScale(scale))
		a.dialog(dialogOptions{title: "Long", width: 512}, func(id string, _ func()) []fluidui.Element {
			return []fluidui.Element{a.readOnly(id+"-short", "one\ntwo"), a.readOnly(id+"-long", strings.Repeat("line\n", 100))}
		})
		id := fmt.Sprintf("dialog%d", a.dialogs)
		if short, long := height(id+"-short"), height(id+"-long"); short != 2*20*scale+18 || long != 18*20*scale+18 {
			t.Errorf("at %v times the size, 2 lines are %v high and 100 lines %v", scale, short, long)
		}
	}
}

// stuckConn never finishes listing its tables by itself.
type stuckConn struct {
	db.Conn
	stopped chan struct{}
}

func (c stuckConn) Schema(ctx context.Context) ([]db.Schema, error) {
	<-ctx.Done()
	c.stopped <- struct{}{}
	return nil, ctx.Err()
}

func (stuckConn) Close() error { return nil }

func TestLoadingTheSidebarCanBeCancelled(t *testing.T) {
	b, c := newTestBackend(t)
	stuck := stuckConn{stopped: make(chan struct{}, 1)}
	b.conns[c.ID] = &connSlot{conn: stuck}
	a := openApp(t, b)
	stopped := func(what string) {
		t.Helper()
		select {
		case <-stuck.stopped:
		case <-time.After(5 * time.Second):
			t.Fatal(what + " left the server reading the tables")
		}
		settle(t, a)
	}
	choose := func(text string) {
		t.Helper()
		settle(t, a)
		for _, r := range a.sidebar.rows {
			if r.text == text {
				r.choose()
				settle(t, a)
				return
			}
		}
		t.Fatalf("%s is not in the sidebar", text)
	}
	a.sidebar.toggleConnection(a.connections[0])
	choose("Cancel")
	stopped("Cancel")
	if got := a.schemas[c.ID]; got.loading || got.err != "Cancelled." {
		t.Errorf("after a cancel: %+v", got)
	}

	choose("Try again")
	a.loadSchema(c.ID)
	stopped("loading again")
	a.sidebar.disconnect(a.connections[0])
	stopped("disconnecting")
	wait(t, a, "the connection to close", func() bool { return a.schemas[c.ID] == nil })
	choose("Connect") // to the real database
	wait(t, a, "the tables", func() bool { return a.schemas[c.ID].ready })
	b.mu.Lock()
	b.conns[c.ID].conn = stuck
	b.mu.Unlock()

	// Cancelling a refresh keeps the tables that are there.
	a.schemas[c.ID] = &schemaState{ready: true, schemas: []db.Schema{{Name: "main"}}}
	a.loadSchema(c.ID)
	for _, item := range a.sidebar.connectionMenu(a.connections[0], a.connections) {
		if item.Label == "Cancel loading" {
			item.Do()
		}
	}
	stopped("the menu")
	if got := a.schemas[c.ID]; got.loading || got.err != "" || len(got.schemas) != 1 {
		t.Errorf("after cancelling a refresh: %+v", got)
	}
}

func TestLoadingTheSidebarHasATimeLimit(t *testing.T) {
	defer func(before time.Duration) { schemaTimeout = before }(schemaTimeout)
	schemaTimeout = 10 * time.Millisecond
	b, c := newTestBackend(t)
	b.conns[c.ID] = &connSlot{conn: stuckConn{stopped: make(chan struct{}, 1)}}
	a := openApp(t, b)
	a.loadSchema(c.ID)
	wait(t, a, "the time limit", func() bool { return !a.schemas[c.ID].loading })
	if got := a.schemas[c.ID].err; !strings.Contains(got, "took too long") {
		t.Errorf("got %q", got)
	}
}

func TestTabsThatDoNotFitScrollSideways(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	family, err := theme("")
	if err != nil {
		t.Fatal(err)
	}
	a.ui.SetSkin(family.Skin)
	a.ui.UseSkinMotion() // as in a window, where size changes are animated
	q := openedQuery(t, a, c, "SELECT 1")
	// add presses the button that is there, and checks that it is the only one.
	add := func(s *tabStrip) {
		t.Helper()
		fixed := a.ui.Visible(s.id + "-arrows")
		if a.ui.Visible(s.id+"-add") == fixed || a.ui.Visible(s.id+"-add-fixed") != fixed {
			t.Fatalf("%s, arrows %v: the wrong button to add a tab shows", s.id, fixed)
		}
		if fixed {
			click(t, a, s.id+"-add-fixed")
		} else {
			click(t, a, s.id+"-add")
		}
	}
	check := func(s *tabStrip, first string) {
		t.Helper()
		strip := s.id
		arrows, area := strip+"-arrows", strip+"-scroll"
		if a.ui.Visible(arrows) {
			t.Errorf("%s has arrows while everything fits", strip)
		}
		for range 20 {
			add(s)
			for range 5 { // the arrows appear after a layout, and the strip scrolls after another one
				settle(t, a)
			}
		}
		wait(t, a, strip+" to show arrows", func() bool { return a.ui.Visible(arrows) })
		last := s.selected
		visible := func(id string) bool {
			t.Helper()
			settle(t, a)
			view, _ := a.ui.Bounds(strip + "-wheel")
			tab, ok := a.ui.Bounds(id)
			if !ok || tab.Y < view.Y || tab.Y+tab.H > view.Y+view.H {
				t.Fatalf("%s is not level with its strip: %+v in %+v", id, tab, view)
			}
			return tab.X >= view.X-1 && tab.X+tab.W <= view.X+view.W+1
		}
		wait(t, a, "the newest tab to scroll into view", func() bool { return visible(last) && visible(s.edge) })
		view, _ := a.ui.Bounds(strip + "-wheel")
		x, y := view.X+view.W/2, view.Y+view.H/2
		for _, precise := range []bool{false, true} { // a mouse and a trackpad
			w, _ := a.ui.Lookup(area)
			before := w.ScrollX
			a.ui.HandleScroll(fluidui.ScrollInput{X: x, Y: y, DeltaY: -80, Precise: precise})
			if visible(last); before-w.ScrollX < 79.9 || before-w.ScrollX > 80.1 {
				t.Errorf("%s, precise %v: the wheel moved the tabs by %v, want 80", strip, precise, before-w.ScrollX)
			}
			a.ui.StepScroll(1)
		}
		a.ui.HandleScroll(fluidui.ScrollInput{X: x, Y: y, DeltaX: -1e5, Precise: true})
		if !visible(first) {
			t.Errorf("%s: scrolling left does not reach the first tab", strip)
		}
		for range 10 {
			click(t, a, strip+"-right")
			a.ui.StepScroll(1)
		}
		if !visible(last) {
			t.Errorf("%s: the arrow does not reach the last tab", strip)
		}
		for range 10 {
			click(t, a, strip+"-left")
			a.ui.StepScroll(1)
		}
		if !visible(first) {
			t.Errorf("%s: the arrow does not reach the first tab", strip)
		}
	}
	id := q.tab.ID
	check(q.strip, "pane"+id+"-"+q.panes[0].key)
	check(a.strip, "tab-"+id)
	for range 20 {
		a.closeTab(a.tabs.Active)
	}
	wait(t, a, "the arrows to go once everything fits", func() bool { return !a.ui.Visible("tabs-arrows") && a.ui.Visible("tabs-add") })

	// Where only the button does not fit, hiding it must not bring it back.
	for len(a.tabs.Tabs) < 6 {
		a.newQuery()
	}
	seen := map[bool]bool{}
	for size := 16.0; size <= 50; size += 0.25 {
		a.must(a.ui.SetResizableLayout("split", map[string]float64{"sidebar": size, "main": 100 - size}))
		for range 4 {
			settle(t, a)
		}
		arrows := a.ui.Visible("tabs-arrows")
		seen[arrows] = true
		for range 2 {
			if settle(t, a); a.ui.Visible("tabs-arrows") != arrows {
				t.Fatalf("the arrows come and go with a sidebar of %v%%", size)
			}
		}
	}
	if len(seen) != 2 {
		t.Error("the tabs never stopped fitting, so this tested nothing")
	}
}

// sidebarRow finds a row by its text.
func sidebarRow(a *app, text string) *sideRow {
	for i := range a.sidebar.rows {
		if a.sidebar.rows[i].text == text {
			return &a.sidebar.rows[i]
		}
	}
	return nil
}

func TestNothingRunsBeforeConnecting(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	b.Disconnect(c.ID)
	a := openApp(t, b)
	c = a.connections[0]
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	table := a.pages[a.tabs.Active].(*tableTab)
	q := openedQuery(t, a, c, "SELECT 1")
	status := func() string { return a.sidebar.rows[0].status }
	press := func(text string) {
		t.Helper()
		settle(t, a)
		row := sidebarRow(a, text)
		if row == nil || !row.button {
			t.Fatalf("there is no button %s in the sidebar", text)
		}
		row.choose()
	}

	a.sidebar.toggleConnection(c) // shows the button, and connects nothing
	a.sidebar.filterBy("t")
	settle(t, a)
	if len(a.sidebar.rows) != 0 || !shows(a, "in the connected databases") {
		t.Error("the filter does not say that it searches open connections only")
	}
	a.sidebar.filterBy("")
	q.editor.onChange("SELECT 1")
	q.run(false)
	settle(t, a)
	if b.Connected(c.ID) || q.running || table.grid != nil {
		t.Fatal("something connected without being asked")
	}
	if status() != "Not connected" || !shows(a, "Not connected") || !shows(a, "first.") {
		t.Error("it does not say that there is no connection")
	}
	if _, ok := a.ui.Lookup("run-" + q.tab.ID); ok {
		t.Error("Run is there without a connection")
	}

	press("Connect")
	wait(t, a, "the tables", func() bool { return sidebarRow(a, "t") != nil })
	if status() != "Connected" || !shows(a, "Connected") {
		t.Error("it does not say that it is connected")
	}
	wait(t, a, "the open table to load", func() bool { return table.grid != nil })
	click(t, a, "run-"+q.tab.ID)
	wait(t, a, "the query", func() bool { return !q.running && q.shown().grid != nil })

	press("Disconnect")
	wait(t, a, "the connection to close", func() bool { return status() == "Not connected" && sidebarRow(a, "t") == nil })
	if table.grid == nil || q.shown().grid == nil {
		t.Error("disconnecting took away rows that were loaded")
	}
	click(t, a, "connect-"+q.tab.ID)
	wait(t, a, "the query tab to connect", func() bool { _, ok := a.ui.Lookup("run-" + q.tab.ID); return ok })
}

func TestAFailedConnectionSaysSo(t *testing.T) {
	b, c := newTestBackend(t)
	c.File = filepath.Join(t.TempDir(), "missing.sqlite")
	if _, err := b.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	a.sidebar.toggleConnection(a.connections[0])
	a.connect(c.ID)
	wait(t, a, "the error", func() bool { return a.sidebar.rows[0].status == "Connection failed" })
	if sidebarRow(a, "Connect") == nil {
		t.Error("there is no way to try again")
	}
}

func TestLosingWorkAsksFirst(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT)")
	b.CloseTab("setup")
	a := openApp(t, b)
	c = a.connections[0]
	quits := make(chan bool, 1)
	mayQuit := func() bool { return a.mayQuit(func() { quits <- true }) }
	if !mayQuit() {
		t.Error("it asks although nothing is lost")
	}
	asked := func(what string) {
		t.Helper()
		wait(t, a, what, func() bool { _, ok := a.ui.Lookup(a.question); return ok })
	}
	answer := func(button string) {
		t.Helper()
		id := a.question
		click(t, a, id+button)
		wait(t, a, "the question to close", func() bool { _, ok := a.ui.Lookup(id); return !ok })
	}

	q := openedQuery(t, a, c, "BEGIN")
	q.run(false)
	wait(t, a, "the transaction", func() bool { return !q.running })
	a.closeTab(q.tab.ID)
	a.closeTab(q.tab.ID)
	asked("closing the tab to ask")
	if !shows(a, "“Query 1” has an open transaction.") || a.dialogs != 1 {
		t.Errorf("it does not say what is lost, or asks %d times", a.dialogs)
	}
	answer("-cancel")
	a.sidebar.disconnect(c)
	asked("disconnecting to ask")
	answer("-cancel")
	q.moveTo("")
	asked("another connection to ask")
	answer("-cancel")
	if titles(a) != "Query 1" || !b.Connected(c.ID) || q.tab.ConnectionID != c.ID {
		t.Fatal("it went ahead without a yes")
	}
	runSQL(t, b, q.tab.ID, c.ID, "ROLLBACK") // fails if the transaction is gone

	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	page.view = "structure"
	a.refresh()
	wait(t, a, "the structure", func() bool { return page.designer != nil && page.designer.ready })
	page.designer.def.Columns = page.designer.def.Columns[:1]
	page.designer.changed()
	a.closeTab(page.tab.ID)
	asked("closing the table to ask")
	answer("-cancel")
	if mayQuit() {
		t.Fatal("it quits without asking")
	}
	asked("quitting to ask")
	if !shows(a, "“t” has changes to its structure") {
		t.Error("it does not mention the table")
	}
	answer("-yes")
	if <-quits; !mayQuit() {
		t.Error("it asks again after a yes")
	}
	a.closeTab(page.tab.ID)
	asked("closing the table to ask again")
	answer("-yes")
	if titles(a) != "Query 1" || a.drafts.Load() {
		t.Errorf("after a yes: %s, drafts %v", titles(a), a.drafts.Load())
	}
}

func TestCancellingATableKeepsTheRowsBefore(t *testing.T) {
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	runSQL(t, b, "setup", c.ID, "INSERT INTO t VALUES (1), (2), (3)")
	a := openApp(t, b)
	a.changeSettings(func(s *store.Settings) { s.PageSize = 1 })
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	wait(t, a, "the rows", func() bool { return page.grid != nil })
	shown := page.grid
	page.page++
	page.load()
	page.cancel()
	time.Sleep(20 * time.Millisecond) // the answer that nobody waits for any more
	settle(t, a)
	if page.busy || page.grid != shown || page.page != 0 || page.err != "" {
		t.Errorf("busy %v, page %d, error %q", page.busy, page.page, page.err)
	}
	page.turn(1)()
	wait(t, a, "the next page", func() bool { return page.grid != shown })
	if got := *page.grid.text(0)[0]; got != "2" {
		t.Errorf("the next page starts with %s", got)
	}
}

func TestTheRowLimitOfAQuery(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, c, "")
	if got := q.rowLimit(); got != 1000 {
		t.Errorf("new users start with %d", got)
	}
	a.changeSettings(func(s *store.Settings) { s.RowLimit = 0 })
	settle(t, a)
	if _, ok := a.ui.Lookup("limit-" + q.tab.ID); !ok || q.rowLimit() != 0 {
		t.Error("without a limit it does not say so")
	}
	q.limit = 100
	if q.rowLimit() != 100 {
		t.Error("the limit chosen for the query is ignored")
	}
}

func TestTheEditorFollowsTheLanguage(t *testing.T) {
	b, c := newTestBackend(t)
	mongo, err := b.SaveConnection(db.Connection{Engine: db.MongoDB, Host: "localhost", Port: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT 1")
	language := func() syntax.Language {
		w, _ := a.ui.Lookup(q.editor.id)
		return w.Syntax
	}
	before := language()
	q.moveTo(mongo.ID)
	settle(t, a)
	if after := language(); before != syntax.SQL || after != syntax.JavaScript {
		t.Errorf("got %v, then %v", before, after)
	}
}

// marked returns the text that the editor of a query marks, with " + " between several.
func marked(a *app, q *queryTab) string {
	w, _ := a.ui.Lookup(q.editor.id)
	q.editor.mark(w)
	var out []string
	for _, m := range w.TextHighlights {
		out = append(out, string([]rune(w.Text)[m.Start:m.End]))
	}
	return strings.Join(out, " + ")
}

func TestTheQueryThatWillRunIsMarked(t *testing.T) {
	b, c := newTestBackend(t)
	redis, err := b.SaveConnection(db.Connection{Engine: db.Redis, Host: "localhost", Port: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dynamo, err := b.SaveConnection(db.Connection{Engine: db.Dynamo, Region: "eu-west-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	// "|" marks the cursor, and two of them a selection.
	for _, tc := range []struct {
		c          db.Connection
		text, want string
	}{
		{c, "SELECT 1; SELE|CT 2", "SELECT 2"},
		{c, "SELECT 1;| SELECT 2", "SELECT 1"},
		{c, "SELECT 1;\n\n|\n\nSELECT 2;", "SELECT 1"},
		{c, "-- about| it\nSELECT 1\n  FROM t;\n", "SELECT 1\n  FROM t"},
		{c, "SELECT '😀'; SELECT| 2  \n\n", "SELECT 2"},
		{c, "SELECT |1; SELECT| 2", ""},
		{c, "|", ""},
		{redis, "GET a\nGET| b\nGET c", "GET b"},
		{redis, "SET a 😀\n-- note\nGET a|\n\nGET b", "GET a"},
		{dynamo, "SELECT * FROM a;\nSELECT * FROM| b", "SELECT * FROM b"},
	} {
		parts := strings.Split(tc.text, "|")
		q := openedQuery(t, a, tc.c, strings.Join(parts, ""))
		from := len([]rune(parts[0]))
		to := from
		if len(parts) == 3 {
			to += len([]rune(parts[1]))
		}
		a.must(a.ui.SetSelection(q.editor.id, from, to))
		if got := marked(a, q); got != tc.want {
			t.Errorf("%q: marked %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestTheMarkFollowsTheCursorTextAndConnection(t *testing.T) {
	b, c := newTestBackend(t)
	redis, err := b.SaveConnection(db.Connection{Engine: db.Redis, Host: "localhost", Port: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT 1;\nSELECT 2")
	expect := func(what, want string) {
		t.Helper()
		if got := marked(a, q); got != want {
			t.Errorf("%s: marked %q, want %q", what, got, want)
		}
	}
	a.must(a.ui.SetSelection(q.editor.id, 0, 0))
	expect("at the start", "SELECT 1")
	a.must(a.ui.SetSelection(q.editor.id, 18, 18))
	expect("after moving", "SELECT 2")
	q.run(false)
	wait(t, a, "the result", func() bool { return q.shown().grid != nil })
	expect("after running", q.shown().grid.result.Statement)
	a.must(a.ui.Focus(q.editor.id))
	a.ui.TextInput("3")
	expect("after typing", "SELECT 23")
	a.must(a.ui.SetSelection(q.editor.id, 0, 19))
	expect("with everything selected", "")
	a.must(a.ui.SetSelection(q.editor.id, 0, 0))
	q.moveTo(redis.ID)
	wait(t, a, "the other connection", func() bool { return q.tab.ConnectionID == redis.ID })
	expect("on Redis, where the line ends it", "SELECT 1;")
}

func TestARunningQueryShowsItsTime(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, c, "SELECT 1; WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT max(i) FROM n")
	q.run(true)
	wait(t, a, "the time", func() bool { return shows(a, "Running 2 of 2 · 1s") })
	click(t, a, "cancel-"+q.tab.ID)
	wait(t, a, "the query to stop", func() bool { return !q.running })
}

func TestAQueryThatOutlivesItsTabLeavesNothing(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	q := openedQuery(t, a, c, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT max(i) FROM n")
	mine := func(tabID, _ string) bool { return tabID == q.tab.ID }
	q.run(false)
	wait(t, a, "the query to start", func() bool { return b.HasSessions(mine) })
	q.gone.Store(true) // as if CloseTab had come just before the query started
	a.ui.Close()
	b.Cancel(q.tab.ID)
	wait(t, a, "the session to end", func() bool { return !b.HasSessions(mine) })
}

func TestClickingASuggestion(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	for _, tc := range []struct{ down, clicks int }{{0, 1}, {0, 2}, {popupRows + 1, 1}} {
		q := openedQuery(t, a, c, "")
		e := q.editor
		if err := a.ui.Focus(e.id); err != nil {
			t.Fatal(err)
		}
		a.ui.TextInput("s")
		wait(t, a, "the suggestions", func() bool { return len(e.found) > popupRows+1 })
		for range tc.down { // far enough to scroll
			e.key(fluidui.KeyDown, fluidui.Modifiers{})
		}
		want := e.found[e.first()].apply
		popup, _ := a.ui.Bounds(e.id + "-found")
		for range tc.clicks { // the second one comes before anything is drawn again
			a.ui.PointerDown(popup.X+20, popup.Y+4+popupRow/2)
			a.ui.PointerUp(popup.X+20, popup.Y+4+popupRow/2)
		}
		settle(t, a)
		if e.text != want || a.ui.Focused() != e.id || e.found != nil {
			t.Errorf("%+v: got %q, want %q", tc, e.text, want)
		}
	}
}

func TestMovingTheCursorClosesTheSuggestions(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	e := openedQuery(t, a, c, "x\n").editor
	if err := a.ui.Focus(e.id); err != nil {
		t.Fatal(err)
	}
	suggest := func() {
		t.Helper()
		e.put(2, len([]rune(e.text)), "", 2, 2)
		a.ui.TextInput("sel")
		wait(t, a, "the suggestions", func() bool { return len(e.found) > 0 })
	}
	for name, move := range map[string]func(){
		"a click": func() {
			at, _ := a.ui.Bounds(e.id)
			a.ui.PointerDown(at.X+60, at.Y+12)
			a.ui.PointerUp(at.X+60, at.Y+12)
		},
		"page up":   func() { a.ui.KeyDown(fluidui.KeyPageUp, false) },
		"a command": func() { a.ui.KeyDownWithModifiers(fluidui.KeyLeft, fluidui.Modifiers{Meta: true}) },
	} {
		suggest()
		move()
		settle(t, a)
		if _, open := a.ui.Lookup(e.id + "-found"); open || e.found != nil {
			t.Errorf("%s leaves the suggestions open", name)
		}
	}
	// Select All in the menu of the system says nothing to the editor.
	suggest()
	a.must(a.ui.SetSelection(e.id, 0, len([]rune(e.text))))
	a.ui.KeyDown(fluidui.KeyEnter, false)
	settle(t, a)
	if e.text != "x\nsel" || e.found != nil {
		t.Errorf("a suggestion for another place changed the text to %q", e.text)
	}
}

func TestTryingAgainShowsThatTheTableLoads(t *testing.T) {
	b, c := newTestBackend(t)
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	id := page.tab.ID
	has := func(id string) bool { _, ok := a.ui.Lookup(id); return ok }
	failed := func() bool { return !page.busy && has("table-"+id+"-retry") }
	wait(t, a, "the error", failed) // there is no such table yet

	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	page.load() // draws at once, and the answer has to wait for the next settle
	if !has("cancel-"+id) || has("table-"+id+"-retry") {
		t.Error("the first load still shows the old error, or cannot be cancelled")
	}
	wait(t, a, "the rows", func() bool { return has("grid-" + id) })

	runSQL(t, b, "setup", c.ID, "ALTER TABLE t RENAME TO u")
	page.load()
	wait(t, a, "another error", failed)
	page.load()
	if !has("cancel-"+id) || !has("grid-"+id) || has("table-"+id+"-retry") {
		t.Error("a later load does not go back to the rows, or cannot be cancelled")
	}
	page.cancel()
	settle(t, a)
	if !has("grid-"+id) || has("table-"+id+"-retry") {
		t.Error("cancelling does not go back to the rows")
	}
}

// openedDesigner opens a table with columns id and a, and shows its structure.
func openedDesigner(t *testing.T) (*Backend, *app, *tableTab) {
	t.Helper()
	b, c := newTestBackend(t)
	runSQL(t, b, "setup", c.ID, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT)")
	b.CloseTab("setup")
	a := openApp(t, b)
	a.openTable(c.ID, "main", "t")
	settle(t, a)
	page := a.pages[a.tabs.Active].(*tableTab)
	page.view = "structure"
	a.refresh()
	wait(t, a, "the structure and the rows", func() bool { return page.designer != nil && page.designer.ready && page.grid != nil })
	return b, a, page
}

// answered gives an answer that nobody waits for any more the time to arrive.
func answered(t *testing.T, a *app) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	settle(t, a)
	settle(t, a)
}

func TestDeletingAConnectionAsksAboutChangesToATable(t *testing.T) {
	_, a, page := openedDesigner(t)
	page.designer.def.Columns = page.designer.def.Columns[:1]
	page.designer.changed()
	a.sidebar.deleteConnection(a.connections[0])
	wait(t, a, "the question", func() bool { return a.dialogs == 1 })
	settle(t, a)
	if !shows(a, "“t” has changes to its structure") {
		t.Error("it does not say that the changes are lost")
	}
	click(t, a, "dialog1-yes")
	wait(t, a, "the tab to notice", func() bool { return shows(a, "The connection of this tab was deleted.") })
	if len(a.unsaved(anyTab)) > 0 || a.drafts.Load() {
		t.Error("the changes that are gone still count")
	}
	page.drawData() // what the answer of a cancelled load does
	settle(t, a)
	if !shows(a, "The connection of this tab was deleted.") {
		t.Error("it offers to connect to a deleted connection")
	}
}

func TestChangingToADatabaseWithoutADesigner(t *testing.T) {
	_, a, page := openedDesigner(t)
	page.designer.load()
	a.connections[0].Engine = db.Redis
	answered(t, a)
	a.refresh()
	settle(t, a)
	if w, ok := a.ui.Lookup("data-" + page.tab.ID); !ok || w.Hidden {
		t.Error("the tab is blank")
	}
	a.connections[0].Engine = db.SQLite
	page.view = "structure"
	a.refresh()
	wait(t, a, "the structure again", func() bool { return page.designer != nil && page.designer.ready })
}

func TestClosingATableWhileItsChangesArePlanned(t *testing.T) {
	_, a, page := openedDesigner(t)
	page.designer.def.Columns = page.designer.def.Columns[:1]
	page.designer.review()
	a.dropTab(page.tab.ID)
	answered(t, a)
	if a.dialogs != 0 {
		t.Error("the changes of a closed tab ask to be applied")
	}
}

func TestClosingATableBeforeItsChangesAreApplied(t *testing.T) {
	b, a, page := openedDesigner(t)
	page.designer.def.Columns = page.designer.def.Columns[:1]
	page.designer.review()
	wait(t, a, "the plan", func() bool { return a.dialogs == 1 })
	settle(t, a)
	a.dropTab(page.tab.ID)
	settle(t, a)
	request := page.request
	click(t, a, "dialog1-apply")
	wait(t, a, "the change", func() bool { return shows(a, "Changed t") })
	if page.request != request {
		t.Error("the closed tab loads its rows")
	}
	if got := len(rows(t, b, a.connections[0], "SELECT * FROM pragma_table_info('t')")); got != 1 {
		t.Errorf("there are %d columns", got)
	}
}

func TestDroppingTheColumnThatSorts(t *testing.T) {
	b, a, page := openedDesigner(t)
	page.sortBy("a")
	wait(t, a, "the sorted rows", func() bool { return page.shown.OrderBy == "a" })
	runSQL(t, b, "setup", page.tab.ConnectionID, "ALTER TABLE t DROP COLUMN a")
	page.applied("t")
	wait(t, a, "the rows", func() bool { return !page.busy })
	if page.err != "" || page.orderBy != "" {
		t.Errorf("sorted by %q: %s", page.orderBy, page.err)
	}
}
