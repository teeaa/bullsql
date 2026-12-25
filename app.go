package main

import (
	"crypto/rand"
	"slices"
	"strings"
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
	tabs     store.Tabs
	pages    map[string]page
	sidebar  *sidebar
	renaming string             // the tab whose name is an input
	revealed string             // the active tab that was scrolled into view
	split    map[string]float64 // how wide the panels were before the sidebar was hidden
}

func newApp(b *Backend) *app {
	a := &app{screen: newScreen(b), tabs: b.Tabs(), pages: map[string]page{}}
	a.tabs.Tabs = slices.Clone(a.tabs.Tabs)
	for i := range a.tabs.Tabs { // tabs saved by older versions have no names
		a.name(i)
	}
	a.sidebar = &sidebar{app: a, open: map[string]bool{}}
	a.render = a.draw
	return a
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
					fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexRow().ID("tabs").Height(fluidui.Percent(100)).NoShrink()).
						ID("tabscroll").WithFlex(fluidui.FlexStyle{Direction: fluidui.Row, Height: fluidui.Percent(100), Grow: 1, Shrink: 1, MinWidth: fluidui.Px(0), Basis: fluidui.Px(0)}),
					iconButton("new-query", "New query", lucide.Plus, a.newQuery),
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

func (a *app) closeTab(id string) {
	i := a.at(id)
	if i < 0 {
		return
	}
	t := a.tabs.Tabs[i]
	a.tabs.Tabs = slices.Delete(a.tabs.Tabs, i, i+1)
	if a.tabs.Active == id {
		a.tabs.Active = ""
		if len(a.tabs.Tabs) > 0 {
			a.tabs.Active = a.tabs.Tabs[min(i, len(a.tabs.Tabs)-1)].ID
		}
	}
	if p := a.pages[id]; p != nil {
		p.closed()
		delete(a.pages, id)
		a.post(func() { a.remove("page-" + id) })
	}
	a.changedTabs()
	if t.Kind == "query" && strings.TrimSpace(t.SQL) != "" {
		a.toast(fluidui.ToastOptions{Title: "Closed “" + t.Title + "”", Duration: 8 * time.Second, ActionLabel: "Undo", OnAction: func() {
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
	if _, typing := a.ui.Lookup("rename-tab"); typing && a.renaming != "" {
		return // drawing again would lose what was typed
	}
	var tabs []fluidui.Element
	for _, t := range a.tabs.Tabs {
		tabs = append(tabs, a.tab(t))
	}
	a.fill("tabs", fluidui.FlexRow(tabs...).ID("tablist").Height(fluidui.Percent(100)))
	if w, ok := a.ui.Lookup("tablist"); ok {
		label := "Open tabs"
		w.Accessibility = &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityTabList, Label: &label}
	}
	if a.renaming != "" && a.ui.Focused() != "rename-tab" {
		a.focusRename("rename-tab")
	}
	if a.revealed != a.tabs.Active { // a new tab can open past the edge
		a.revealed = a.tabs.Active
		a.post(func() { a.ui.Reveal("tab-" + a.tabs.Active) })
	}
}

func (a *app) tab(t store.Tab) fluidui.Element {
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
	var name fluidui.Element
	if a.renaming == t.ID {
		name = a.renameInput("rename-tab", t.Title, func(title string) {
			a.renaming = ""
			a.updateTab(t.ID, func(t *store.Tab) { t.Title = title })
			a.refresh()
		})
	} else {
		tip := []string{title}
		if owner.Name != "" {
			tip = append(tip, owner.Name)
		}
		rename := func() {}
		if t.Kind == "query" {
			tip = append(tip, "Double-click to rename")
			rename = func() {
				a.renaming = t.ID
				a.refresh()
			}
		}
		name = a.tabButton("tab-"+t.ID, title, strings.Join(tip, "\n"), selected, func(r *fluidui.Renderer, b fluidui.Rect) {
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
		}, func() { a.selectTab(t.ID) }, rename, func() { a.closeTab(t.ID) }).Grow(1).MinWidth(fluidui.Px(0))
	}
	row := fluidui.FlexRow(name, iconButton("close-"+t.ID, "Close "+title, lucide.X, func() { a.closeTab(t.ID) })).
		Align(fluidui.AlignCenter).Height(fluidui.Percent(100)).Width(fluidui.Px(tabWidth(title))).Padding(0, 4, 0, 0).NoShrink()
	row.Widget.Paint = paint
	if emphasized(owner) && selected {
		row.Widget.Recolor = &fluidui.Recolor{Ink: inkOn(owner.Color)}
	}
	return row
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

// tabButton is a tab of its own drawing. F2 or a double click renames it, Delete closes it, and arrows move to its
// neighbours without opening them, because showing a tab can open a connection.
func (s *screen) tabButton(id, label, tip string, selected bool, paint func(*fluidui.Renderer, fluidui.Rect), choose, rename, closeTab func()) fluidui.Element {
	e := fluidui.Button(label).ID(id).Variant(fluidui.Ghost).Height(fluidui.Percent(100)).WithTooltip(tip).OnClick(func() {
		if s.clicks.is(id) {
			rename()
		} else if !selected {
			choose()
		}
	})
	e.Widget.Accessibility = &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityTab, Label: &label}
	e.Widget.Checked = selected
	e.Widget.PaintControl = func(r *fluidui.Renderer, w *fluidui.Widget, state fluidui.ControlState) bool {
		if state.Hovered && !selected {
			r.Fill(w.Bounds, 0, r.Theme.SidebarAccent)
		}
		paint(r, w.Bounds)
		if state.Focused {
			r.Border(w.Bounds.Inset(1), 4, 2, r.Theme.Ring)
		}
		return true
	}
	e.Widget.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool {
		switch key {
		case fluidui.KeyF2:
			rename()
		case fluidui.KeyDelete:
			closeTab()
		case fluidui.KeyLeft, fluidui.KeyRight, fluidui.KeyHome, fluidui.KeyEnd:
			s.moveFocus(id, key)
		default:
			return false
		}
		return true
	}
	return e
}

// moveFocus goes to another tab in the same list. Its tabs are the only ones with the same prefix in their IDs.
func (s *screen) moveFocus(id string, key fluidui.Key) {
	prefix, _, _ := strings.Cut(id, "-")
	var tabs []string
	for _, w := range s.ui.Inspect() {
		if strings.HasPrefix(w.ID, prefix+"-") && s.ui.Visible(w.ID) {
			tabs = append(tabs, w.ID)
		}
	}
	at, last := slices.Index(tabs, id), len(tabs)-1
	switch {
	case key == fluidui.KeyHome, key == fluidui.KeyRight && at == last:
		at = 0
	case key == fluidui.KeyEnd, key == fluidui.KeyLeft && at == 0:
		at = last
	case key == fluidui.KeyLeft:
		at--
	default:
		at++
	}
	s.must(s.ui.Focus(tabs[at]))
}

// renameInput replaces a label while it is renamed. Enter or leaving it saves, Escape does not.
func (s *screen) renameInput(id, name string, done func(string)) fluidui.Element {
	next, finished := name, false
	finish := func(name string) {
		if !finished {
			finished = true
			done(name)
		}
	}
	e := fluidui.NewInput(fluidui.InputProps{Value: name, OnChange: func(text string) { next = text }}).ID(id).
		AccessibleName("New name for "+name).Height(fluidui.Px(26)).Grow(1).MinWidth(fluidui.Px(80)).Margin(0, 4)
	save := func() {
		if next = strings.TrimSpace(next); next == "" {
			next = name
		}
		finish(next)
	}
	e.Widget.OnKey = func(key fluidui.Key, _ fluidui.Modifiers) bool {
		switch key {
		case fluidui.KeyEnter:
			save()
		case fluidui.KeyEscape:
			finish(name)
		default:
			return false
		}
		return true
	}
	changed := e.Widget.OnEvent
	e.Widget.OnEvent = func(event fluidui.Event) {
		if event.Type == fluidui.Blur {
			save()
		} else if changed != nil {
			changed(event)
		}
	}
	return e
}

func (s *screen) focusRename(id string) {
	s.must(s.ui.Focus(id))
	if w, ok := s.ui.Lookup(id); ok {
		s.must(s.ui.SetSelection(id, 0, len([]rune(w.Text))))
	}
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
	status := ""
	if state := a.schemas[c.ID]; state != nil {
		switch {
		case state.loading:
			status = "Connecting…"
		case state.err != "":
			status = "Connection failed"
		default:
			status = "Connected"
		}
	}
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
		content = append(content, spacer(), text(status, 400).ID("status").NoShrink())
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
