package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// openApp lays out the main window without showing it. There is no renderer to measure text, so its size is a guess.
func openApp(t *testing.T, b *Backend) *app {
	t.Helper()
	a := newApp(b)
	ui := fluidui.NewUI()
	ui.MeasureWidget = func(w *fluidui.Widget) (float64, float64) { return float64(len(w.Text))*8 + 20, 24 }
	if err := ui.AddTree(a.root(a.content()).WithBounds(fluidui.Rect{W: 1280, H: 800})); err != nil {
		t.Fatal(err)
	}
	a.start(ui, func() {})
	settle(t, a)
	return a
}

func settle(t *testing.T, a *app) {
	t.Helper()
	a.ui.Flush()
	if err := a.ui.Layout(fluidui.Rect{W: 1280, H: 800}); err != nil {
		t.Fatal(err)
	}
}

func wait(t *testing.T, a *app, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if settle(t, a); done() {
			return
		}
	}
	t.Fatal("still waiting for " + what)
}

func click(t *testing.T, a *app, id string) {
	t.Helper()
	settle(t, a)
	b, ok := a.ui.Bounds(id)
	if !ok || b.W == 0 || b.H == 0 {
		t.Fatalf("%s is not on screen: %+v", id, b)
	}
	a.ui.PointerDown(b.X+b.W/2, b.Y+b.H/2)
	a.ui.PointerUp(b.X+b.W/2, b.Y+b.H/2)
	settle(t, a)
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
	return runSQL(t, b, "check", c.ID, sql).Rows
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
	if saved := b.Tabs(); !reflect.DeepEqual(saved, a.tabs) {
		t.Errorf("saved %+v, want %+v", saved, a.tabs)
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

	row := rows(t, b, c, "SELECT a, b, n FROM t")[0]
	if row[0] != nil || row[1] == nil || *row[1] != "" || !strings.Contains(*row[2], "!") {
		t.Errorf("got %v", row)
	}
	if shown := page().grid.result.Rows[0]; shown[1] != nil || *shown[3] != *row[2] {
		t.Errorf("the grid still shows the old row: %v", shown)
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

func TestRenamingAndRemovingColumns(t *testing.T) {
	def := db.TableDef{
		Columns:     []db.ColumnDef{{Name: "a", Orig: "a"}, {Name: "b", Orig: "b"}},
		PrimaryKey:  []string{"a"},
		Indexes:     []db.IndexDef{{Name: "one", Columns: []string{"b"}}, {Name: "both", Columns: []string{"a", "b"}}, {Name: "expression", Definition: "lower(b)"}},
		ForeignKeys: []db.ForeignKey{{Columns: []string{"b"}}},
	}
	renamed := copyDef(def)
	renameColumn(&renamed, "a", "z")
	if renamed.PrimaryKey[0] != "z" || renamed.Indexes[1].Columns[0] != "z" || def.PrimaryKey[0] != "a" {
		t.Errorf("got %+v from %+v", renamed, def)
	}
	removed := copyDef(def)
	removed.Columns = removed.Columns[:1]
	renameColumn(&removed, "b", "")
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
		if item.label == "Show definition" {
			item.do()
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
