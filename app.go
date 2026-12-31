package main

import (
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// page is the content of an open tab. It is built when the tab is first shown, so
// restoring many tabs does not open many connections.
type page interface {
	build() fluidui.Element
	started()
	refresh() // the connections, settings or schemas changed
	closed()
}

// app is the main window.
type app struct {
	*screen
	tabs    store.Tabs
	pages   map[string]page
	sidebar *sidebar
	strip   *tabStrip
	split   map[string]float64 // how wide the panels were before the sidebar was hidden

	settingsID string // the dialog with the settings
	notifyAsks int    // how often notifications were turned on or off

	drafts atomic.Bool // some table has changes that were not applied
	sure   atomic.Bool // the user agreed to quit
}

func newApp(b *Backend) *app {
	a := &app{screen: newScreen(b), tabs: b.Tabs(), pages: map[string]page{}}
	a.tabs.Tabs = slices.Clone(a.tabs.Tabs)
	for i := range a.tabs.Tabs { // tabs saved by older versions have no names
		a.name(i)
	}
	a.strip = &tabStrip{screen: a.screen, id: "tabs", tab: "tab", label: "Open tabs", addLabel: "New query", add: a.newQuery}
	a.sidebar = &sidebar{app: a, open: map[string]bool{}}
	a.render = a.draw
	return a
}

// showDamaged tells about files that were damaged or could not be read.
func (a *app) showDamaged() {
	a.warn(a.b.Damaged(), "Some of your saved data is damaged",
		"BullSQL started without these files and moved them aside. To restore one, quit BullSQL, repair the file and give it its old name back.")
	a.warn(a.b.Unreadable(), "Some of your saved data could not be read",
		"BullSQL started without these files. It does not save to them, so that they stay as they are, and what you change in them is lost when you quit. Fix the problem below and start BullSQL again.")
}

// warn shows problem, if there is one. It is posted, because the window has no size yet when it starts.
func (a *app) warn(problem error, title, description string) {
	if problem == nil {
		return
	}
	a.post(func() {
		a.dialog(dialogOptions{title: title, width: 672, stay: true, focus: fmt.Sprintf("dialog%d-close", a.dialogs+1), description: description},
			func(id string, closeDialog func()) []fluidui.Element {
				return []fluidui.Element{
					a.problem(id+"-files", problem.Error()),
					buttons(fluidui.Button("Close").ID(id + "-close").OnClick(closeDialog)),
				}
			})
	})
}

func (a *app) content() fluidui.Element {
	show := iconButton("show-sidebar", "Show sidebar", lucide.PanelLeftOpen, func() { a.showSidebar(true) })
	show.Widget.Hidden = true
	return fluidui.FlexColumn(
		fluidui.NewResizable(fluidui.ResizableProps{Options: fluidui.ResizableOptions{Panels: map[string]fluidui.ResizablePanelOptions{
			"sidebar": {Size: 22, MinSize: 16, MaxSize: 50},
			"main":    {Size: 78},
		}}},
			a.sidebar.build().ID("sidebar"),
			fluidui.FlexColumn(
				fluidui.FlexRow(
					show,
					a.strip.build().Grow(1).MinWidth(fluidui.Px(0)).Basis(fluidui.Px(0)),
					iconButton("settings", "Settings", lucide.Settings, a.openSettings),
				).Height(fluidui.Px(36)).Align(fluidui.AlignCenter).Gap(4).Padding(0, 4, 0, 0).NoShrink().Fluid().Background(fluidui.Solid(fluidui.ColorSidebar)),
				fluidui.NewSeparator(),
				fluidui.FlexColumn().ID("banner").Fluid().NoShrink(),
				fluidui.FlexColumn().ID("pages").Fluid().Grow(1).MinHeight(fluidui.Px(0)),
			).ID("main").Align(fluidui.AlignStretch),
		).ID("split").Fluid().Grow(1).MinHeight(fluidui.Px(0)),
		fluidui.FlexRow().ID("footer").Height(fluidui.Px(24)).Fluid().NoShrink(),
	)
}

// showSidebar also moves the focus between the two buttons, as the pressed one disappears.
func (a *app) showSidebar(on bool) {
	next := "hide-sidebar"
	if !on {
		next = "show-sidebar"
		panels, err := a.ui.ResizableLayout("split")
		a.must(err)
		a.split = map[string]float64{}
		for _, p := range panels {
			a.split[p.ID] = p.Size
		}
	}
	a.show("sidebar", on)
	a.show("show-sidebar", !on)
	if on {
		a.must(a.ui.SetResizableLayout("split", a.split))
	}
	a.ui.RestoreFocus(next)
}

func (a *app) draw() {
	a.drawTabs()
	a.drawPages()
	a.sidebar.refresh()
	for _, p := range a.pages {
		p.refresh()
	}
	a.drawFooter()
}

// Tabs

func (a *app) at(id string) int {
	return slices.IndexFunc(a.tabs.Tabs, func(t store.Tab) bool { return t.ID == id })
}

func (a *app) active() *store.Tab {
	if i := a.at(a.tabs.Active); i >= 0 {
		return &a.tabs.Tabs[i]
	}
	return &store.Tab{}
}

// name gives a query without a name the next free one.
func (a *app) name(i int) {
	if t := &a.tabs.Tabs[i]; t.Kind == "query" && t.Title == "" {
		var taken []string
		for _, other := range a.tabs.Tabs {
			taken = append(taken, other.Title)
		}
		t.Title = nextName("Query", taken)
	}
}

func (a *app) saveTabs() {
	a.b.SaveTabs(store.Tabs{Active: a.tabs.Active, Tabs: slices.Clone(a.tabs.Tabs)}) // this one keeps changing
}

func (a *app) changedTabs() {
	a.saveTabs()
	a.refresh()
}

func (a *app) openTab(t store.Tab, at int) {
	if t.ID == "" {
		t.ID = rand.Text()
	}
	a.tabs.Tabs = slices.Insert(a.tabs.Tabs, at, t)
	a.name(at)
	a.tabs.Active = t.ID
	a.changedTabs()
}

func (a *app) openQuery(connectionID, sql string) {
	a.openTab(store.Tab{Kind: "query", ConnectionID: connectionID, SQL: sql}, len(a.tabs.Tabs))
}

func (a *app) newQuery() {
	id := a.active().ConnectionID
	if id == "" {
		if i := slices.IndexFunc(a.connections, func(c db.Connection) bool { return !c.Hidden }); i >= 0 {
			id = a.connections[i].ID
		}
	}
	a.openQuery(id, "")
}

// openTable shows a table, in the tab it already has if there is one. An empty name starts a new table.
func (a *app) openTable(connectionID, schema, table string) {
	want := store.Tab{Kind: "table", ConnectionID: connectionID, Schema: schema, Table: table}
	for _, t := range a.tabs.Tabs {
		if want.ID = t.ID; table != "" && t == want {
			a.selectTab(t.ID)
			return
		}
	}
	want.ID = ""
	a.openTab(want, len(a.tabs.Tabs))
}

func (a *app) selectTab(id string) {
	a.tabs.Active = id
	a.changedTabs()
}

// updateTab changes what is saved about a tab. The caller refreshes if that shows anywhere.
func (a *app) updateTab(id string, change func(*store.Tab)) {
	if i := a.at(id); i >= 0 {
		change(&a.tabs.Tabs[i])
		a.saveTabs()
	}
}

// closeTab asks first if that loses a transaction, a running query or changes to a table.
func (a *app) closeTab(id string) {
	this := func(tabID, _ string) bool { return tabID == id }
	a.ending("Close this tab?", "Close tab", a.unsaved(this), this, func() { a.dropTab(id) })
}

func anyTab(_, _ string) bool { return true }

// unsaved names the tables with changes that were not applied, in these tabs.
func (a *app) unsaved(concerns func(tabID, connectionID string) bool) []string {
	var out []string
	for _, tab := range a.tabs.Tabs {
		if t, ok := a.pages[tab.ID].(*tableTab); ok && concerns(tab.ID, tab.ConnectionID) && t.designer != nil && t.designer.unsaved() {
			out = append(out, "“"+tabTitle(tab)+"” has changes to its structure that were not applied. They will be lost.")
		}
	}
	return out
}

// noteDrafts is for mayQuit.
func (a *app) noteDrafts() { a.drafts.Store(len(a.unsaved(anyTab)) > 0) }

// mayQuit says whether nothing is lost by quitting, or asks. The system calls it on its own thread, which the interface
// can be waiting for, so it must not wait for the interface.
func (a *app) mayQuit(quit func()) bool {
	if a.sure.Load() || a.opened.Load() == nil {
		return true
	}
	lost := a.b.Unfinished(anyTab)
	if len(lost) == 0 && !a.drafts.Load() {
		return true
	}
	a.post(func() {
		a.askToLose("Quit BullSQL?", "Quit", append(a.unsaved(anyTab), lost...), func() {
			a.sure.Store(true)
			go quit()
		})
	})
	return false
}

func (a *app) dropTab(id string) {
	i := a.at(id)
	if i < 0 {
		return
	}
	t := a.tabs.Tabs[i]
	a.tabs.Tabs, a.tabs.Active = closeAt(a.tabs.Tabs, i, a.tabs.Active, func(t store.Tab) string { return t.ID })
	if p := a.pages[id]; p != nil {
		p.closed()
		delete(a.pages, id)
		a.post(func() { a.remove("page-" + id) })
		a.noteDrafts()
	}
	a.changedTabs()
	if t.Kind == "query" && strings.TrimSpace(t.SQL) != "" {
		a.toast(fluidui.ToastOptions{Title: "Closed “" + t.Title + "”", Duration: 8 * time.Second, ActionLabel: "Undo", OnAction: func() {
			t.ID = "" // the old one may still be closing
			a.openTab(t, min(i, len(a.tabs.Tabs)))
		}})
	}
}

func tabTitle(t store.Tab) string {
	if t.Kind != "table" {
		return t.Title
	}
	if t.Table == "" {
		return "New table"
	}
	return t.Table
}

func (a *app) drawTabs() {
	var tabs []stripTab
	for _, t := range a.tabs.Tabs {
		tabs = append(tabs, a.tab(t))
	}
	a.strip.set(a.tabs.Active, tabs)
}

func (a *app) tab(t store.Tab) stripTab {
	owner, selected, title := a.connection(t.ConnectionID), t.ID == a.tabs.Active, tabTitle(t)
	icon := lucide.SquareChevronRight
	if t.Kind == "table" {
		icon = lucide.Table
	}
	// The tabs of an emphasised connection stand out even when another one is open.
	paint := func(r *fluidui.Renderer, b fluidui.Rect) {
		fill := colors[owner.Color]
		switch {
		case emphasized(owner) && selected:
			r.Fill(b, 0, fill)
		case emphasized(owner):
			fill.A = 64
			r.Fill(b, 0, fill)
		case selected:
			r.Fill(b, 0, r.Theme.Background)
		}
		r.Fill(fluidui.Rect{X: b.X + b.W - 1, Y: b.Y, W: 1, H: b.H}, 0, r.Theme.Border)
	}
	tip := []string{title}
	if owner.Name != "" {
		tip = append(tip, owner.Name)
	}
	var rename func(string)
	if t.Kind == "query" {
		tip = append(tip, "Double-click to rename")
		rename = func(title string) {
			a.updateTab(t.ID, func(t *store.Tab) { t.Title = title })
			if q, ok := a.pages[t.ID].(*queryTab); ok { // it has a copy
				q.tab.Title = title
			}
			a.refresh()
		}
	}
	return stripTab{key: t.ID, label: title, tip: strings.Join(tip, "\n"), rename: rename,
		choose: func() { a.selectTab(t.ID) },
		close:  func() { a.closeTab(t.ID) },
		paint: func(r *fluidui.Renderer, b fluidui.Rect) {
			ink := r.Theme.MutedForeground
			weight := 400
			if selected {
				ink, weight = r.Theme.Foreground, 500
			}
			if emphasized(owner) {
				ink = r.Theme.Foreground
				if selected {
					ink = inkOn(owner.Color)
				}
			}
			drawMark(r, fluidui.Rect{X: b.X + 10, Y: b.Y + (b.H-16)/2, W: 16, H: 16}, icon, owner, ink)
			drawText(r, fluidui.Rect{X: b.X + 32, Y: b.Y, W: b.W - 34, H: b.H}, title, 13, weight, ink)
		},
		row: func(name, closeButton fluidui.Element, renaming bool) []fluidui.Element {
			if !renaming {
				name = name.Grow(1).MinWidth(fluidui.Px(0))
			}
			row := fluidui.FlexRow(name, closeButton).
				Align(fluidui.AlignCenter).Height(fluidui.Percent(100)).Width(fluidui.Px(tabWidth(title))).Padding(0, 4, 0, 0).NoShrink()
			row.Widget.Paint = paint
			if emphasized(owner) && selected {
				row.Widget.Recolor = &fluidui.Recolor{Ink: inkOn(owner.Color)}
			}
			return []fluidui.Element{row}
		}}
}

// tabWidth is a guess, because the renderer that could measure the title is not there yet.
func tabWidth(title string) float64 {
	return min(max(float64(len([]rune(title)))*7.5+72, 120), 224)
}

// doubleClick recognises double clicks, which buttons do not report.
type doubleClick struct {
	id string
	at time.Time
}

func (d *doubleClick) is(id string) bool {
	twice := d.id == id && time.Since(d.at) < 400*time.Millisecond
	d.id, d.at = id, time.Now()
	return twice
}

// Below the tabs

func (a *app) drawPages() {
	t := *a.active()
	if t.ID != "" && a.pages[t.ID] == nil {
		var p page
		if t.Kind == "table" {
			p = newTableTab(a, t)
		} else {
			p = newQueryTab(a.screen, t, a.updateTab)
		}
		a.pages[t.ID] = p
		a.must(a.ui.AddChildTree("pages", p.build().ID("page-"+t.ID).Fluid().Grow(1).MinHeight(fluidui.Px(0))))
		p.started()
	}
	for id := range a.pages {
		a.show("page-"+id, id == t.ID)
	}
	a.remove("nothing")
	if t.ID == "" {
		a.must(a.ui.AddChildTree("pages", a.nothingOpen().ID("nothing").Fluid().Grow(1)))
	}
	a.emphasize("banner", "main", a.connection(t.ConnectionID))
}

func (a *app) nothingOpen() fluidui.Element {
	if len(a.connections) == 0 {
		return fluidui.FlexColumn(fluidui.Text("Add a connection in the sidebar to start.").Muted()).Center()
	}
	return fluidui.FlexColumn(
		fluidui.Text("Open a table from the sidebar, or write a query.").Muted(),
		fluidui.Button("New query").ID("first-query").Icon("plus").Variant(fluidui.Outline).OnClick(a.newQuery),
	).Center().Gap(12)
}

// emphasize puts a banner and a frame around work on an emphasised connection.
func (s *screen) emphasize(banner, around string, c db.Connection) {
	on := emphasized(c)
	s.show(banner, on)
	if on {
		s.fill(banner, fluidui.Text(c.Name).Weight(600).Color(inkOn(c.Color)).TextAlign(fluidui.TextAlignCenter).Truncate().Fluid().Padding(3, 12))
	}
	if w, ok := s.ui.Lookup(banner); ok {
		w.Paint = func(r *fluidui.Renderer, b fluidui.Rect) { r.Fill(b, 0, colors[c.Color]) }
	}
	if w, ok := s.ui.Lookup(around); ok {
		frame := 0.0
		w.Surface = nil
		if on {
			frame = 4
			w.Surface = &fluidui.SurfaceStyle{BorderWidth: frame, Border: fluidui.Solid(colors[c.Color])}
		}
		w.Flex.Padding = fluidui.AllEdges(frame)
	}
}

func (a *app) drawFooter() {
	c := a.connection(a.active().ConnectionID)
	text := func(text string, weight int) fluidui.Element {
		e := fluidui.Text(text).FontSize(12).Weight(weight)
		if _, ok := colors[c.Color]; ok {
			return e.Color(inkOn(c.Color))
		}
		return e
	}
	var content []fluidui.Element
	if c.ID == "" {
		content = append(content, muted("No connection"))
	} else {
		content = append(content, text(c.Name, 600).NoShrink())
		if name := defaultName(c); name != c.Name {
			content = append(content, text(name, 400).Truncate().MinWidth(fluidui.Px(0)))
		}
		content = append(content, spacer(), text(a.status(c.ID), 400).ID("status").NoShrink())
	}
	a.fill("footer", fluidui.FlexRow(content...).Gap(12).Padding(0, 12).Align(fluidui.AlignCenter).Fluid().Grow(1))
	if w, ok := a.ui.Lookup("footer"); ok {
		w.Paint = func(r *fluidui.Renderer, b fluidui.Rect) {
			if fill, ok := colors[c.Color]; ok {
				r.Fill(b, 0, fill)
				return
			}
			r.Fill(b, 0, r.Theme.Sidebar)
			r.Fill(fluidui.Rect{X: b.X, Y: b.Y, W: b.W, H: 1}, 0, r.Theme.Border)
		}
	}
}
