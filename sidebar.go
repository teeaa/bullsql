package main

import (
	"cmp"
	"context"
	"fmt"
	"image/color"
	"slices"
	"strings"

	"github.com/teeaa/wails-shared/menus"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// sideRow is one line of the sidebar.
type sideRow struct {
	depth   int
	text    string
	detail  string // muted, after the text
	kind    string // muted, at the right edge
	icon    lucide.Icon
	branch  bool // opens to show more
	tall    bool // takes two rows of the list, as all of them have the same height
	lower   bool // the second of those
	open    bool
	strong  bool
	muted   bool
	failed  bool
	key     bool // a primary key
	current bool // shown in the active tab
	button  bool
	status  string // of a connection
	owner   db.Connection
	toggle  func()
	choose  func()
	menu    func() []menuItem
}

type sidebar struct {
	*app
	open     map[string]bool
	search   string
	byColumn bool
	rows     []sideRow
	list     *fluidui.VirtualList
}

func (b *sidebar) build() fluidui.Element {
	find := fluidui.NewInput(fluidui.InputProps{Placeholder: "Filter tables", OnChange: b.filterBy}).ID("filter").AccessibleName("Filter tables").
		Icon("search").Grow(1).MinWidth(fluidui.Px(0)).Height(fluidui.Px(28))
	find.Widget.OnKey = func(key fluidui.Key, _ fluidui.Modifiers) bool {
		if key != fluidui.KeyEscape {
			return false
		}
		if w, ok := b.ui.Lookup("filter"); ok {
			w.Text = ""
		}
		b.filterBy("")
		return true
	}
	list := fluidui.NewVirtualList(fluidui.VirtualListOptions{
		RowHeight: 24, Paint: b.paint,
		AccessibleLabel: func(i int) string { return b.rows[i].label() },
		OnPress:         b.press,
		OnKey:           b.key,
		OnSelect: func(i int) {
			if b.rows[i].lower {
				b.list.Select(i - 1)
			}
		},
	}).ID("connections").AccessibleName("Connections").Into(&b.list).Fluid().Grow(1).MinHeight(fluidui.Px(0))
	logo, _ := bitmap(logoFile) // part of the program, so it can be read
	version := "version dev"
	if v := b.b.Version(); v != "dev" {
		version = "v" + v
	}
	return fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewImage(fluidui.ImageProps{Image: logo}).Size(36, 36).NoShrink(),
			fluidui.FlexColumn(
				fluidui.Text("BullSQL").FontSize(15).Weight(600),
				fluidui.Text(version).FontSize(11).Muted().Truncate(),
			).Grow(1).MinWidth(fluidui.Px(0)),
			iconButton("hide-sidebar", "Hide sidebar", lucide.PanelLeftClose, func() { b.showSidebar(false) }),
		).Height(fluidui.Px(52)).Align(fluidui.AlignCenter).Gap(8).Padding(0, 4, 0, 8).NoShrink().Fluid(),
		fluidui.FlexRow(
			find,
			fluidui.FlexRow().ID("sidebar-tools").Width(fluidui.Px(92)).NoShrink(),
		).Height(fluidui.Px(36)).Align(fluidui.AlignCenter).Gap(4).Padding(0, 4, 0, 8).NoShrink().Fluid(),
		fluidui.NewSeparator(),
		b.contextMenu("connection-menu", b.menuAt, list).Fluid().Grow(1).MinHeight(fluidui.Px(0)).WithFlex(fluidui.FlexStyle{
			Direction: fluidui.Column, Grow: 1, Shrink: 1, Basis: fluidui.Px(0), Width: fluidui.Percent(100), MinHeight: fluidui.Px(0), Padding: fluidui.Edges{Top: 4, Left: 4}}),
		fluidui.FlexColumn().ID("sidebar-note").Fluid().NoShrink(),
	).Background(fluidui.Solid(fluidui.ColorSidebar))
}

func (r sideRow) label() string {
	return strings.TrimSpace(strings.Join([]string{r.text, r.detail, r.kind, r.status}, " "))
}

// refresh works out the rows again.
func (b *sidebar) refresh() {
	b.drawTools()
	b.rows = nil
	filter := strings.ToLower(strings.TrimSpace(b.search))
	listed := b.listed(filter)
	hiddenOnes := slices.ContainsFunc(b.connections, func(c db.Connection) bool { return c.Hidden })
	shown := 0
	group := func(hidden bool, depth int) {
		var siblings []db.Connection
		for _, l := range listed {
			if l.c.Hidden == hidden {
				siblings = append(siblings, l.c)
			}
		}
		for _, l := range listed {
			if l.c.Hidden == hidden {
				shown++
				b.connectionRows(l.c, l.found, filter, depth, siblings)
			}
		}
	}
	group(false, 0)
	if hiddenOnes {
		toggle := func() { b.toggle("hidden") }
		b.rows = append(b.rows, sideRow{text: "Hidden connections", icon: lucide.EyeOff, branch: true, open: b.open["hidden"], muted: true, toggle: toggle, choose: toggle})
		if b.open["hidden"] {
			group(true, 1)
		}
	}
	b.list.SetCount(len(b.rows))

	switch {
	case len(b.connections) == 0:
		b.fill("sidebar-note", fluidui.FlexColumn(
			fluidui.Text("Your databases appear here.").Muted(),
			fluidui.Button("Add connection").ID("first-connection").Icon("plus").Variant(fluidui.Outline).OnClick(func() { b.editConnection(db.Connection{}) }),
		).Gap(12).Padding(12).Align(fluidui.AlignCenter))
	case filter != "" && shown == 0:
		text := "No matching tables"
		if b.byColumn {
			text += " or columns"
		}
		if slices.ContainsFunc(b.connections, func(c db.Connection) bool { return !b.b.Connected(c.ID) }) {
			text += " in the connected databases"
		}
		b.fill("sidebar-note", fluidui.FlexColumn(fluidui.Text(text).Muted()).Padding(12).Align(fluidui.AlignCenter))
	default:
		b.remove("sidebar-note-body")
	}
}

func (b *sidebar) drawTools() {
	var items []menuItem
	for _, sort := range [][2]string{{"user", "Manual order"}, {"created", "Date added"}, {"used", "Last used"}} {
		items = append(items, menuItem{Label: sort[1], Kind: fluidui.MenuRadio, Checked: b.settings.ConnectionSort == sort[0], Do: func() {
			b.changeSettings(func(s *store.Settings) { s.ConnectionSort = sort[0] })
		}})
	}
	columns := iconButton("by-column", "Also match columns", lucide.Columns3, func() {
		b.byColumn = !b.byColumn
		b.refresh()
	})
	if b.byColumn {
		columns = columns.Variant(fluidui.Secondary)
	}
	b.fill("sidebar-tools", fluidui.FlexRow(
		columns,
		menus.Dropdown("", fluidui.DropdownMenuProps{Variant: fluidui.Ghost}, items).ID("sort-connections").Icon("arrow-up-down").Size(28, 28).AccessibleName("Sort connections").WithTooltip("Sort connections"),
		iconButton("add-connection", "Add connection", lucide.Plus, func() { b.editConnection(db.Connection{}) }),
	))
}

func (b *sidebar) toggle(key string) {
	b.open[key] = !b.open[key]
	b.refresh()
}

func (b *sidebar) filterBy(text string) {
	b.search = text
	if strings.TrimSpace(text) != "" {
		// This takes the tables of every open connection in view.
		for _, c := range b.connections {
			if (!c.Hidden || b.open["hidden"]) && b.schemas[c.ID] == nil {
				b.loadSchema(c.ID)
			}
		}
	}
	b.refresh()
}

type listedConnection struct {
	c     db.Connection
	found []db.Schema // nil until they are known
}

func contains(name, filter string) bool { return strings.Contains(strings.ToLower(name), filter) }

func (b *sidebar) matchingColumns(t db.Table, filter string) []db.ColumnInfo {
	var out []db.ColumnInfo
	if b.byColumn && filter != "" {
		for _, c := range t.Columns {
			if contains(c.Name, filter) {
				out = append(out, c)
			}
		}
	}
	return out
}

// listed sorts and filters the connections. While filtering, one stays only if something in it matches, or if that is
// not known yet. Closed ones go, as they cannot be searched.
func (b *sidebar) listed(filter string) []listedConnection {
	ordered := slices.Clone(b.connections)
	switch b.settings.ConnectionSort {
	case "created":
		slices.SortStableFunc(ordered, func(x, y db.Connection) int { return cmp.Compare(x.Created, y.Created) })
	case "used":
		slices.SortStableFunc(ordered, func(x, y db.Connection) int { return cmp.Compare(y.LastUsed, x.LastUsed) })
	}
	var out []listedConnection
	for _, c := range ordered {
		schemas := b.known(c.ID)
		if filter != "" && schemas == nil && slices.Contains([]string{"Not connected", "Connection failed"}, b.status(c.ID)) {
			continue
		}
		if filter == "" || schemas == nil {
			out = append(out, listedConnection{c, schemas})
			continue
		}
		found := []db.Schema{}
		for _, s := range schemas {
			tables := slices.DeleteFunc(slices.Clone(s.Tables), func(t db.Table) bool {
				return !contains(t.Name, filter) && len(b.matchingColumns(t, filter)) == 0
			})
			functions := slices.DeleteFunc(slices.Clone(s.Functions), func(f db.Function) bool { return !contains(f.Name, filter) })
			if len(tables)+len(functions) > 0 {
				found = append(found, db.Schema{Name: s.Name, Tables: tables, Functions: functions})
			}
		}
		if len(found) > 0 {
			out = append(out, listedConnection{c, found})
		}
	}
	return out
}

func (b *sidebar) connectionRows(c db.Connection, found []db.Schema, filter string, depth int, siblings []db.Connection) {
	open := b.open[c.ID] || filter != "" && b.schemas[c.ID] != nil
	row := sideRow{depth: depth, text: c.Name, icon: engineOf(c.Engine).icon, branch: true, open: open, strong: true, owner: c, status: b.status(c.ID),
		toggle: func() { b.toggleConnection(c) }}
	row.choose = row.toggle
	row.menu = func() []menuItem { return b.connectionMenu(c, siblings) }
	if b.settings.Density == "comfortable" {
		row.detail, row.kind, row.tall = address(c, c.Port), engineOf(c.Engine).short, true
	}
	b.rows = append(b.rows, row)
	if row.tall {
		row.lower = true
		b.rows = append(b.rows, row)
	}
	if !open {
		return
	}
	note := func(depth int, text string) { b.rows = append(b.rows, sideRow{depth: depth, text: text, muted: true}) }
	depth++
	button := func(text string, icon lucide.Icon, do func()) {
		b.rows = append(b.rows, sideRow{depth: depth, text: text, icon: icon, button: true, choose: do})
	}
	connected := b.b.Connected(c.ID)
	if connected && b.schemas[c.ID] == nil { // another window connected
		b.loadSchema(c.ID)
	}
	state := b.schemas[c.ID]
	if connected && b.open[c.ID] {
		button("Disconnect", lucide.Unplug, func() { b.disconnect(c) })
	} else if !connected && (state == nil || !state.loading) {
		button("Connect", lucide.Plug, func() { b.connect(c.ID) })
	}
	if state != nil && state.err != "" {
		retry := func() { b.connect(c.ID) }
		for _, line := range wrapWords(state.err, b.lineLength()) {
			b.rows = append(b.rows, sideRow{depth: depth, text: line, failed: true, choose: retry})
		}
		if connected {
			b.rows = append(b.rows, sideRow{depth: depth, text: "Try again", icon: lucide.RefreshCw, choose: retry})
		}
		return
	}
	if !connected && (state == nil || !state.loading) {
		return
	}
	if found == nil {
		if connected {
			note(depth, "Loading the tables…")
		} else {
			note(depth, "Connecting…")
		}
		b.rows = append(b.rows, sideRow{depth: depth, text: "Cancel", icon: lucide.X, choose: func() { b.cancelSchema(c.ID) }})
		return
	}
	if engineOf(c.Engine).schemas == "none" {
		empty := true
		for _, s := range found {
			for _, t := range s.Tables {
				empty = false
				b.tableRows(c, s.Name, t, filter, depth)
			}
		}
		if empty && filter == "" {
			note(depth, "No tables yet")
		}
		for _, s := range found {
			b.functionRows(c, s, filter, depth)
		}
		return
	}
	for _, s := range found {
		key := c.ID + "/" + s.Name
		// A single schema is open from the start, so its key means "closed".
		open := filter != "" || b.open[key] != (len(found) == 1)
		toggle := func() { b.toggle(key) }
		b.rows = append(b.rows, sideRow{depth: depth, text: s.Name, icon: lucide.Folder, branch: true, open: open, toggle: toggle, choose: toggle})
		if !open {
			continue
		}
		for _, t := range s.Tables {
			b.tableRows(c, s.Name, t, filter, depth+1)
		}
		if len(s.Tables) == 0 && filter == "" {
			note(depth+1, "No tables yet")
		}
		b.functionRows(c, s, filter, depth+1)
	}
}

func (b *sidebar) tableRows(c db.Connection, schema string, t db.Table, filter string, depth int) {
	key := c.ID + "/" + schema + "/" + t.Name
	at := b.active()
	icon := lucide.Table
	if t.View {
		icon = lucide.Eye
	}
	b.rows = append(b.rows, sideRow{depth: depth, text: t.Name, icon: icon, branch: true, open: b.open[key],
		current: at.Kind == "table" && at.ConnectionID == c.ID && at.Schema == schema && at.Table == t.Name,
		toggle:  func() { b.toggle(key) },
		choose:  func() { b.openTable(c.ID, schema, t.Name) },
		menu:    func() []menuItem { return b.tableMenu(c, schema, t) }})
	columns := t.Columns
	if !b.open[key] {
		columns = b.matchingColumns(t, filter)
	}
	for _, col := range columns {
		b.rows = append(b.rows, sideRow{depth: depth + 1, text: col.Name, detail: col.Type, key: col.PK})
	}
}

// functionRows puts the functions of a schema in a folder of their own, because there can be hundreds.
func (b *sidebar) functionRows(c db.Connection, s db.Schema, filter string, depth int) {
	if len(s.Functions) == 0 {
		return
	}
	key := c.ID + "/" + s.Name + "//functions" // no table has an empty name
	open := filter != "" || b.open[key]
	toggle := func() { b.toggle(key) }
	b.rows = append(b.rows, sideRow{depth: depth, text: "Functions", icon: lucide.Folder, branch: true, open: open, toggle: toggle, choose: toggle})
	if !open {
		return
	}
	for _, f := range s.Functions {
		define := func() { b.openDefinition(c, f.Kind, s.Name, f.Name, f.ID) }
		items := []menuItem{{Label: "Show definition", Do: define}}
		choose := define
		if f.Call != "" {
			choose = func() { b.openQuery(c.ID, f.Call) }
			items = append([]menuItem{{Label: "Call this " + f.Kind, Do: choose}}, items...)
		}
		b.rows = append(b.rows, sideRow{depth: depth + 1, text: f.Name, detail: f.Args, icon: lucide.SquareFunction,
			choose: choose, menu: func() []menuItem { return items }})
	}
}

// openDefinition opens the statement that creates a view or function in a query tab.
func (b *sidebar) openDefinition(c db.Connection, kind, schema, name, id string) {
	var text string
	b.work(func() (err error) {
		text, err = b.b.Definition(context.Background(), c.ID, kind, schema, name, id)
		return err
	}, func() { b.openQuery(c.ID, text) })
}

// lineLength is about how many characters of an error fit in a row.
func (b *sidebar) lineLength() int {
	w := 270.0
	if bounds, ok := b.ui.Bounds("connections"); ok && bounds.W > 0 {
		w = bounds.W
	}
	return max(12, int((w-40)/6.5))
}

func wrapWords(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		for len([]rune(word)) > width { // a long path or address
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			lines = append(lines, string([]rune(word)[:width]))
			word = string([]rune(word)[width:])
		}
		if line != "" && len([]rune(line))+1+len([]rune(word)) > width {
			lines = append(lines, line)
			line = ""
		}
		line = strings.TrimSpace(line + " " + word)
	}
	return append(lines, line)
}

func (b *sidebar) toggleConnection(c db.Connection) {
	if state := b.schemas[c.ID]; !b.open[c.ID] && (state == nil || state.err != "") {
		b.loadSchema(c.ID)
	}
	b.toggle(c.ID)
}

// Drawing and input

const (
	sideIndent = 14
	menuWidth  = 26 // of the button for the menu, at the right edge
)

func (b *sidebar) paint(r *fluidui.Renderer, i int, bounds fluidui.Rect, state fluidui.VirtualRowState) {
	row := b.rows[i]
	if row.tall {
		b.paintTall(r, i, bounds, state.Focused)
		return
	}
	if row.button {
		b.paintButton(r, row, bounds, state.Hovered)
		return
	}
	if row.current || state.Hovered && row.choose != nil {
		r.Fill(bounds, 4, r.Theme.SidebarAccent)
	}
	ink := r.Theme.SidebarForeground
	x := bounds.X + 4 + float64(row.depth*sideIndent)
	middle := func(size float64) float64 { return bounds.Y + (bounds.H-size)/2 }
	if row.branch {
		icon := lucide.ChevronRight
		if row.open {
			icon = lucide.ChevronDown
		}
		_ = r.DrawIcon(fluidui.Rect{X: x, Y: middle(14), W: 14, H: 14}, icon, fluidui.IconOptions{Color: r.Theme.MutedForeground})
	}
	x += 18
	if row.icon != lucide.Invalid {
		box := fluidui.Rect{X: x, Y: middle(16), W: 16, H: 16}
		iconInk := r.Theme.MutedForeground
		if row.strong {
			iconInk = ink
		}
		drawMark(r, box, row.icon, row.owner, iconInk)
		x += 22
	}
	if row.strong {
		drawStatus(r, x, bounds.Y+bounds.H/2, row.status)
		x += 14
	}
	right := bounds.X + bounds.W - 6
	if state.Hovered && row.menu != nil {
		right -= menuWidth - 6
		_ = r.DrawIcon(fluidui.Rect{X: right + 2, Y: middle(16), W: 16, H: 16}, lucide.Ellipsis, fluidui.IconOptions{Color: ink})
	} else if row.kind != "" {
		w, _ := r.Measure(row.kind, 12, 400)
		right -= w + 4
		drawText(r, fluidui.Rect{X: right + 4, Y: bounds.Y, W: w + 1, H: bounds.H}, row.kind, 12, 400, r.Theme.MutedForeground)
	}
	size, weight := 13.0, 400
	switch {
	case row.failed:
		size, ink = 12, r.Theme.Destructive
	case row.muted:
		ink = r.Theme.MutedForeground
	case row.strong || row.current:
		weight = 500
	case row.icon == lucide.Invalid:
		size = 12
	}
	space := fluidui.Rect{X: x, Y: bounds.Y, W: max(0, right-x), H: bounds.H}
	if row.strong && emphasized(row.owner) {
		w, _ := r.Measure(row.text, size, weight)
		r.Fill(fluidui.Rect{X: x, Y: middle(18), W: min(w+12, space.W), H: 18}, 4, colors[row.owner.Color])
		space.X, space.W, ink = x+6, max(0, space.W-12), inkOn(row.owner.Color)
	}
	used := drawText(r, space, row.text, size, weight, ink) + 8
	if row.key {
		_ = r.DrawIcon(fluidui.Rect{X: x + used, Y: middle(12), W: 12, H: 12}, lucide.KeyRound, fluidui.IconOptions{Color: r.Theme.MutedForeground})
		used += 18
	}
	if row.detail != "" && space.W-used > 20 {
		drawText(r, fluidui.Rect{X: space.X + used, Y: bounds.Y, W: space.W - used, H: bounds.H}, row.detail, 12, 400, r.Theme.MutedForeground)
	}
}

// paintButton draws a button as wide as its row, because a press anywhere in the row counts.
func (b *sidebar) paintButton(r *fluidui.Renderer, row sideRow, bounds fluidui.Rect, hovered bool) {
	left := float64(row.depth * sideIndent)
	box := fluidui.Rect{X: bounds.X + left, Y: bounds.Y + 1, W: bounds.W - left - 6, H: bounds.H - 2}
	fill, ink := r.Theme.Background, r.Theme.Foreground
	if hovered {
		fill = r.Theme.SidebarAccent
	}
	r.Fill(box, 4, fill)
	r.Border(box, 4, 1, r.Theme.Border)
	w, _ := r.Measure(row.text, 12, 500)
	x := box.X + max(4, (box.W-w-20)/2)
	_ = r.DrawIcon(fluidui.Rect{X: x, Y: box.Y + (box.H-14)/2, W: 14, H: 14}, row.icon, fluidui.IconOptions{Color: ink})
	drawText(r, fluidui.Rect{X: x + 20, Y: box.Y, W: max(0, box.X+box.W-x-20), H: box.H}, row.text, 12, 500, ink)
}

// paintTall draws a connection on two lines. Both of its rows draw all of it, and the list cuts off the other half.
func (b *sidebar) paintTall(r *fluidui.Renderer, i int, bounds fluidui.Rect, focused bool) {
	row, first := b.rows[i], i
	if row.lower {
		first--
		bounds.Y -= bounds.H
	}
	line := bounds.H
	bounds.H *= 2
	hovered := b.list.Hovered() == first || b.list.Hovered() == first+1
	quiet := r.Theme.MutedForeground
	if emphasized(row.owner) {
		tint := colors[row.owner.Color]
		tint.A = 77 // dark on the dark theme and light on the light one
		if hovered {
			tint.A = 102
		}
		r.Fill(fluidui.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: bounds.H - 2}, 4, tint)
		quiet = r.Theme.SidebarForeground // grey is hard to read on a colour
	} else if hovered {
		r.Fill(bounds, 4, r.Theme.SidebarAccent)
	}
	if focused { // the list would draw a ring around one line; this lasts until all rows are drawn
		r.Theme.Ring = color.NRGBA{}
	}
	if b.list.Focused() == first && r.Theme.Ring == (color.NRGBA{}) {
		r.Border(bounds.Inset(1), 4, 1, r.Theme.SidebarRing)
	}
	bar, ok := colors[row.owner.Color]
	if !ok {
		bar = r.Theme.Border
	}
	x := bounds.X + 6 + float64(row.depth*sideIndent)
	r.Fill(fluidui.Rect{X: x, Y: bounds.Y + 7, W: 4, H: bounds.H - 14}, 2, bar)
	x += 14
	_ = r.DrawIcon(fluidui.Rect{X: x, Y: bounds.Y + (bounds.H-18)/2, W: 18, H: 18}, row.icon, fluidui.IconOptions{Color: quiet, StrokeWidth: 1.75})
	x += 28
	right := bounds.X + bounds.W - 6
	if hovered {
		right -= menuWidth - 6
		_ = r.DrawIcon(fluidui.Rect{X: right + 2, Y: bounds.Y + (bounds.H-16)/2, W: 16, H: 16}, lucide.Ellipsis, fluidui.IconOptions{Color: r.Theme.SidebarForeground})
	} else {
		w, _ := r.Measure(row.kind, 12, 400)
		badge := fluidui.Rect{X: right - w - 14, Y: bounds.Y + (bounds.H-20)/2, W: w + 14, H: 20}
		r.Fill(badge, 10, r.Theme.Accent)
		drawText(r, fluidui.Rect{X: badge.X + 7, Y: badge.Y, W: w + 1, H: badge.H}, row.kind, 12, 400, r.Theme.AccentForeground)
		right = badge.X - 6
	}
	drawText(r, fluidui.Rect{X: x, Y: bounds.Y + 5, W: max(0, right-x), H: line - 4}, row.text, 14, 500, r.Theme.SidebarForeground)
	drawStatus(r, x, bounds.Y+line+(line-6)/2, row.status)
	drawText(r, fluidui.Rect{X: x + 14, Y: bounds.Y + line, W: max(0, right-x-14), H: line - 6}, row.detail, 12, 400, quiet)
}

func (b *sidebar) press(i int, x, y float64) bool {
	row, bounds := b.rows[i], b.list.RowBounds(i)
	switch {
	case row.menu != nil && x > bounds.X+bounds.W-menuWidth:
		b.must(b.ui.OpenContextMenu("connection-menu", x, y))
	case row.branch && x < bounds.X+22+float64(row.depth*sideIndent):
		row.toggle()
	case row.choose != nil:
		row.choose()
	default:
		return false
	}
	return true
}

func (b *sidebar) key(i int, key fluidui.Key, mods fluidui.Modifiers) bool {
	if i < 0 || i >= len(b.rows) || mods.Control || mods.Meta || mods.Alt {
		return false
	}
	row := b.rows[i]
	switch {
	case key == fluidui.KeyDown && row.tall && b.list.Selected() == i: // over its second row
		if i+2 < len(b.rows) {
			b.list.Select(i + 2)
		}
	case (key == fluidui.KeyEnter || key == fluidui.KeySpace) && row.choose != nil:
		row.choose()
	case key == fluidui.KeyRight && row.branch && !row.open, key == fluidui.KeyLeft && row.branch && row.open:
		row.toggle()
	case (key == fluidui.KeyContextMenu || key == fluidui.KeyF10 && mods.Shift) && row.menu != nil:
		at := b.list.RowBounds(i)
		b.must(b.ui.OpenContextMenu("connection-menu", at.X+30, at.Y+at.H/2))
	default:
		return false
	}
	return true
}

func (b *sidebar) menuAt(x, y float64) []menuItem {
	if i := b.list.RowAt(x, y); i >= 0 && b.rows[i].menu != nil {
		return b.rows[i].menu()
	}
	return nil
}

// Menus

func (b *sidebar) tableMenu(c db.Connection, schema string, t db.Table) []menuItem {
	e := engineOf(c.Engine)
	query := "Query this table"
	if t.View {
		query = "Query this view"
	}
	items := []menuItem{
		{Label: "Open", Do: func() { b.openTable(c.ID, schema, t.Name) }},
		{Label: query, Do: func() { b.openQuery(c.ID, tableQuery(c, schema, t.Name)) }},
	}
	if t.View {
		items = append(items, menuItem{Label: "Show definition", Do: func() { b.openDefinition(c, db.View, schema, t.Name, "") }})
	}
	if !t.View && !e.noTransfer {
		items = append(items, menuItem{},
			menuItem{Label: "Export…", Do: func() { b.transferDialog(transferTarget{c, schema, t.Name}, true) }},
			menuItem{Label: "Import into this table…", Do: func() { b.transferDialog(transferTarget{c, schema, t.Name}, false) }})
	}
	return items
}

func tableQuery(c db.Connection, schema, table string) string {
	e := engineOf(c.Engine)
	if e.query != nil {
		return e.query(schema, table)
	}
	name := db.QuoteName(c.Engine, table)
	if e.schemas != "none" {
		name = db.QuoteName(c.Engine, schema) + "." + name
	}
	return "SELECT * FROM " + name + ";"
}

func (b *sidebar) connectionMenu(c db.Connection, siblings []db.Connection) []menuItem {
	e, closed := engineOf(c.Engine), !b.b.Connected(c.ID)
	look := []menuItem{{Label: "None", Kind: fluidui.MenuRadio, Checked: c.Color == "", Do: func() { b.change(c, func(c *db.Connection) { c.Color = "" }) }}}
	for _, name := range colorNames {
		look = append(look, menuItem{Label: strings.ToUpper(name[:1]) + name[1:], Kind: fluidui.MenuRadio, Checked: c.Color == name, Icon: lucide.Circle, IconOptions: swatch(name),
			Do: func() { b.change(c, func(c *db.Connection) { c.Color = name }) }})
	}
	look = append(look, menuItem{}, menuItem{Label: "Emphasise with a frame and banner", Kind: fluidui.MenuCheckbox, Checked: c.Emphasize, Disabled: c.Color == "",
		Do: func() { b.change(c, func(c *db.Connection) { c.Emphasize = !c.Emphasize }) }})
	items := []menuItem{{Label: "Colour", Children: look}, {}, {Label: "New query", Do: func() { b.openQuery(c.ID, "") }}}
	if e.designer != nil {
		items = append(items, menuItem{Label: "New table", Disabled: closed, Do: func() { b.openTable(c.ID, b.schemaForNew(c), "") }})
	}
	if !e.noTransfer {
		items = append(items, menuItem{},
			menuItem{Label: "Export…", Disabled: closed, Do: func() { b.transferDialog(transferTarget{c: c}, true) }},
			menuItem{Label: "Import…", Disabled: closed, Do: func() { b.transferDialog(transferTarget{c: c}, false) }})
	}
	if b.settings.ConnectionSort == "user" {
		i := slices.IndexFunc(siblings, func(o db.Connection) bool { return o.ID == c.ID })
		items = append(items, menuItem{},
			menuItem{Label: "Move up", Disabled: i == 0, Do: func() { b.move(c.ID, siblings[i-1].ID, false) }},
			menuItem{Label: "Move down", Disabled: i == len(siblings)-1, Do: func() { b.move(c.ID, siblings[i+1].ID, true) }})
	}
	hide := "Hide connection"
	if c.Hidden {
		hide = "Unhide connection"
	}
	power := menuItem{Label: "Disconnect", Do: func() { b.disconnect(c) }}
	if closed {
		power = menuItem{Label: "Connect", Do: func() { b.connect(c.ID) }}
	}
	reload := menuItem{Label: "Refresh", Disabled: closed, Do: func() { b.loadSchema(c.ID) }}
	if state := b.schemas[c.ID]; state != nil && state.loading {
		power.Disabled = closed
		reload = menuItem{Label: "Cancel loading", Do: func() { b.cancelSchema(c.ID) }}
	}
	return append(items, menuItem{}, power, reload,
		menuItem{Label: "Edit connection…", Do: func() { b.editConnection(c) }},
		menuItem{Label: "Clone connection", Do: func() { b.clone(c) }},
		menuItem{Label: hide, Do: func() { b.change(c, func(c *db.Connection) { c.Hidden = !c.Hidden }) }},
		menuItem{Label: "Delete connection…", Danger: true, Do: func() { b.deleteConnection(c) }})
}

func swatch(color string) fluidui.IconOptions {
	return fluidui.IconOptions{Color: colors[color], StrokeWidth: 6}
}

// schemaForNew is where a new table goes.
func (b *sidebar) schemaForNew(c db.Connection) string {
	home := homeSchema(c)
	schemas := b.known(c.ID)
	if len(schemas) == 0 || slices.ContainsFunc(schemas, func(s db.Schema) bool { return s.Name == home }) {
		return home
	}
	return schemas[0].Name
}

func (b *sidebar) change(c db.Connection, change func(*db.Connection)) {
	change(&c)
	b.work(func() error { _, err := b.b.SaveConnection(c, nil); return err }, b.reloadConnections)
}

func (b *sidebar) clone(c db.Connection) {
	b.work(func() error {
		password, err := b.b.Password(c.ID)
		if err != nil {
			return err
		}
		c.ID, c.Name, c.LastUsed = "", c.Name+" copy", 0
		_, err = b.b.SaveConnection(c, &password)
		return err
	}, b.reloadConnections)
}

func (b *sidebar) move(id, target string, after bool) {
	if id == target {
		return
	}
	var ids []string
	for _, c := range b.connections {
		if c.ID == id {
			continue
		}
		if c.ID == target && !after {
			ids = append(ids, id)
		}
		ids = append(ids, c.ID)
		if c.ID == target && after {
			ids = append(ids, id)
		}
	}
	b.work(func() error { return b.b.OrderConnections(ids) }, b.reloadConnections)
}

func (b *sidebar) disconnect(c db.Connection) {
	b.ending(fmt.Sprintf("Disconnect from “%s”?", c.Name), "Disconnect", nil, usesConnection(c.ID), func() {
		b.stopSchema(c.ID)
		b.work(func() error { b.b.Disconnect(c.ID); return nil }, func() { b.forgetSchema(c.ID) })
	})
}

func usesConnection(id string) func(tabID, connectionID string) bool {
	return func(_, connectionID string) bool { return connectionID == id }
}

func (b *sidebar) deleteConnection(c db.Connection) {
	b.losing(usesConnection(c.ID), func(lost []string) {
		lost = append(b.unsaved(usesConnection(c.ID)), lost...)
		b.confirm(fmt.Sprintf("Delete the connection “%s”?", c.Name),
			"This removes the saved connection and its password. The database itself is not touched, and open queries stay in their tabs.",
			"Delete connection", func() {
				b.stopSchema(c.ID)
				b.work(func() error { return b.b.DeleteConnection(c.ID) }, func() {
					delete(b.open, c.ID)
					b.forgetSchema(c.ID)
					b.reloadConnections()
				})
			}, lossList(lost)...)
	})
}
