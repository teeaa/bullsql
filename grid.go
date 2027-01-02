package main

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dustin/go-humanize"
	"github.com/teeaa/wails-shared/draw"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
)

var numeric = regexp.MustCompile(`(?i)^-?\d+(\.\d+)?(e[+-]?\d+)?$`)

const (
	barWidth  = 10 // of a scrollbar
	sortWidth = 24
	edge      = 4 // how near the line between two columns a press moves it
)

// picks are chosen rows or columns. A click picks one, Shift extends from the last one clicked, and Cmd or Ctrl adds or removes one.
type picks struct {
	set          map[int]bool
	anchor, head int
}

func (p *picks) pick(at int, mods fluidui.Modifiers) {
	switch {
	case mods.Meta || mods.Control:
		if p.set[at] {
			delete(p.set, at)
		} else {
			p.add(at)
		}
		p.anchor = at
	case mods.Shift:
		p.set = nil
		for i := min(p.anchor, at); i <= max(p.anchor, at); i++ {
			p.add(i)
		}
	default:
		p.set = nil
		p.add(at)
		p.anchor = at
	}
	p.head = at
}

func (p *picks) add(at int) {
	if p.set == nil {
		p.set = map[int]bool{}
	}
	p.set[at] = true
}

func (p *picks) sorted() []int { return slices.Sorted(maps.Keys(p.set)) }

// grid shows a result with its toolbar. Only the rows on screen are drawn.
type grid struct {
	*screen
	id       string
	title    string // names the CSV file and the new window
	result   *db.ResultView
	texts    map[int][]*string // the rows drawn last
	firstRow int
	sort     string
	desc     bool
	onSort   func(column string)
	controls func() []fluidui.Element // shown at the left of the toolbar

	rows, columns picks
	column        int // where the keyboard is
	widths        []float64
	resized       map[int]float64 // widths that were dragged
	numbers       []bool
	down, right   draw.Scrollbar
	size          fluidui.ElementSize
	narrow        bool // the toolbar only has room for icons
	hoverRow      int
	hoverColumn   int
	drag          *columnDrag // while a column is made wider or narrower
	clicks        doubleClick
	modifying     bool // while it reads the row to modify
}

type columnDrag struct {
	column int
	from   float64 // of the pointer
	start  float64 // the width
}

func newGrid(s *screen, id, title string, result *db.ResultView) *grid {
	g := &grid{screen: s, id: id, title: title, result: result, firstRow: 1, resized: map[int]float64{}, hoverRow: -1, hoverColumn: -1}
	g.widths, g.numbers = make([]float64, len(result.Columns)), make([]bool, len(result.Columns))
	return g
}

// text returns a row as text. It keeps the rows on screen, as they are drawn many times.
func (g *grid) text(row int) []*string {
	cells, ok := g.texts[row]
	if !ok {
		if g.texts == nil || len(g.texts) >= 500 {
			g.texts = map[int][]*string{}
		}
		cells = g.result.Text(row)
		g.texts[row] = cells
	}
	return cells
}

// measure guesses the widths of the columns from the first rows, and finds the columns that only hold numbers.
func (g *grid) measure() {
	sample := min(len(g.result.Rows), 100)
	for i, c := range g.result.Columns {
		extra := 2
		if g.onSort != nil {
			extra = 5
		}
		longest, values, numbers := max(len([]rune(c.Name))+extra, 4), 0, true
		for row := range sample {
			if v := g.text(row)[i]; v != nil {
				values++
				longest = max(longest, len([]rune(*v)))
				numbers = numbers && numeric.MatchString(*v)
			}
		}
		g.widths[i] = min(max(float64(longest)*8+g.padding(), 60), 420)
		if w, ok := g.resized[i]; ok {
			g.widths[i] = w
		}
		g.numbers[i] = numbers && values > 0
	}
}

func (g *grid) build() fluidui.Element {
	if len(g.widths) > 0 && g.widths[0] == 0 {
		g.measure()
	}
	cells := fluidui.NewCustomElement(g, fluidui.CustomElementOptions{Focusable: true, KeepWheelAxis: true, Accessibility: &fluidui.AccessibilityOptions{
		Role: fluidui.AccessibilityGrid, Label: &g.title, Description: count(int64(len(g.result.Rows)), "row") + ", " + count(int64(len(g.result.Columns)), "column"),
	}}).ID(g.id).Fluid().Grow(1).MinHeight(fluidui.Px(0))
	cells.Widget.EditCommands = func() fluidui.EditCommand { return fluidui.EditCopy | fluidui.EditSelectAll }
	return fluidui.FlexColumn(
		fluidui.FlexRow().ID(g.id+"-tools").Height(fluidui.Px(36)).Fluid().NoShrink(),
		fluidui.NewSeparator(),
		g.contextMenu(g.id+"-menu", g.menu, cells).Fluid().Grow(1).MinHeight(fluidui.Px(0)),
	).Fluid().Grow(1).MinHeight(fluidui.Px(0))
}

// drawTools fills the toolbar, once the grid is there and when the selection changes.
func (g *grid) drawTools() {
	if _, ok := g.ui.Lookup(g.id + "-tools"); !ok {
		return
	}
	var parts []string
	if n := len(g.rows.set); n > 0 {
		parts = append(parts, count(int64(n), "row"))
	}
	if n := len(g.columns.set); n > 0 {
		parts = append(parts, count(int64(n), "column"))
	}
	chosen := strings.Join(parts, ", ")
	copied := oneLine("Copy " + chosen + " as JSON")
	exported := "Export " + cmp.Or(chosen, count(int64(len(g.result.Rows)), "row")) + " as CSV"
	button := func(id, label string, icon lucide.Icon, do func()) fluidui.Element {
		return fluidui.NewButton(label, fluidui.ButtonProps{Variant: fluidui.Ghost, IconOnly: g.narrow, Icons: fluidui.IconSlots{Leading: icon}, OnClick: do}).
			ID(g.id + id).AccessibleName(label).WithTooltip(label).NoShrink()
	}
	var tools []fluidui.Element
	if g.controls != nil {
		tools = g.controls()
	}
	tools = append(tools, spacer(),
		button("-copy", copied, lucide.Braces, g.copy).Disabled(len(g.result.Rows) == 0),
		button("-save", exported, lucide.FileDown, g.save),
		button("-window", "Open in new window", lucide.ExternalLink, func() { g.openResultWindow(g.result.ID, g.title) }))
	g.fill(g.id+"-tools", fluidui.FlexRow(tools...).Gap(4).Padding(0, 8).Align(fluidui.AlignCenter).Fluid().Grow(1))
}

func (g *grid) comfortable() bool { return g.settings.Density == "comfortable" }

func (g *grid) rowHeight() float64 {
	if g.comfortable() {
		return 34
	}
	return 26
}

func (g *grid) padding() float64 {
	if g.comfortable() {
		return 24
	}
	return 20
}

func (g *grid) gutter() float64 {
	return float64(len(strconv.Itoa(g.firstRow+len(g.result.Rows))))*8 + g.padding()
}

// left is where a column starts, before scrolling.
func (g *grid) left(column int) float64 {
	x := g.gutter()
	for _, w := range g.widths[:column] {
		x += w
	}
	return x
}

// Geometry. The header and the row numbers stay in place while the cells scroll.

// fit tells the scrollbars how large the cells and the view of them are.
func (g *grid) fit() {
	g.down.Resize(float64(len(g.result.Rows))*g.rowHeight(), g.size.Height-g.rowHeight()-barWidth)
	g.right.Resize(g.left(len(g.widths))-g.gutter(), g.size.Width-g.gutter()-barWidth)
}

func (g *grid) scrollTo(x, y float64) {
	g.fit()
	g.right.ScrollTo(x)
	g.down.ScrollTo(y)
}

// at finds what is under a point. The row is -1 for the header, and either is -2 for none. A column of -1 is the row numbers.
func (g *grid) at(x, y float64) (row, column int) {
	row, column = -2, -2
	if y < g.rowHeight() {
		row = -1
	} else if i := int((y - g.rowHeight() + g.down.Offset) / g.rowHeight()); i < len(g.result.Rows) {
		row = i
	}
	if x < g.gutter() {
		return row, -1
	}
	for i := range g.widths {
		if left := g.left(i) - g.right.Offset; x >= left && x < left+g.widths[i] {
			column = i
		}
	}
	return row, column
}

// border finds the column whose right edge is under the pointer.
func (g *grid) border(x, y float64) int {
	if y < g.rowHeight() && x > g.gutter()+edge {
		for i := range g.widths {
			if right := g.left(i+1) - g.right.Offset; x > right-edge && x < right+edge {
				return i
			}
		}
	}
	return -1
}

// bars returns the handles of the scrollbars, empty where everything fits.
func (g *grid) bars() (down, right fluidui.Rect) {
	g.fit()
	if start, length := g.down.Handle(); length > 0 {
		down = fluidui.Rect{X: g.size.Width - barWidth, Y: g.rowHeight() + start, W: barWidth, H: length}
	}
	if start, length := g.right.Handle(); length > 0 {
		right = fluidui.Rect{X: g.gutter() + start, Y: g.size.Height - barWidth, W: length, H: barWidth}
	}
	return down, right
}

func (g *grid) reveal(row, column int) {
	g.fit()
	top := float64(row) * g.rowHeight()
	g.down.Reveal(top, top+g.rowHeight())
	if column >= 0 && column < len(g.widths) {
		g.right.Reveal(g.left(column)-g.gutter(), g.left(column+1)-g.gutter())
	}
}

// The toolkit calls these.

func (g *grid) Measure(c fluidui.ElementConstraints) fluidui.ElementSize {
	return fluidui.ElementSize{Width: 200, Height: 100}
}

func (g *grid) Layout(size fluidui.ElementSize) {
	g.size = size
	g.scrollTo(g.right.Offset, g.down.Offset)
	if narrow := size.Width < 720; narrow != g.narrow {
		g.narrow = narrow
		g.post(g.drawTools)
	}
}

func (g *grid) Paint(r *fluidui.Renderer, c fluidui.CustomPaintContext) {
	b, height, gutter := c.Bounds, g.rowHeight(), g.gutter()
	t := r.Theme
	faint, chosen := t.Border, t.Ring
	faint.A, chosen.A = uint8(int(faint.A)*6/10), 51
	end := b.X + min(g.left(len(g.widths))-g.right.Offset, b.W)
	cells := fluidui.Rect{X: b.X + gutter, Y: b.Y + height, W: max(0, end-b.X-gutter), H: b.H - height}
	first := int(g.down.Offset / height)
	last := min(len(g.result.Rows), int((g.down.Offset+b.H)/height)+1)
	top := func(row int) float64 { return b.Y + height + float64(row)*height - g.down.Offset }
	eachColumn := func(do func(i int, x, w float64)) {
		for i, w := range g.widths {
			if x := b.X + g.left(i) - g.right.Offset; x < b.X+b.W && x+w > cells.X {
				do(i, x, w)
			}
		}
	}

	r.WithFontFamily(fluidui.MonospaceFont, func() {
		r.Clip(fluidui.Rect{X: b.X, Y: cells.Y, W: b.W, H: cells.H}, 0, func() {
			for i := first; i < last; i++ {
				line := fluidui.Rect{X: b.X, Y: top(i), W: end - b.X, H: height}
				if g.rows.set[i] {
					r.Fill(line, 0, chosen)
				} else if i == g.hoverRow {
					hover := t.Muted
					hover.A /= 2
					r.Fill(line, 0, hover)
				}
				number := strconv.Itoa(g.firstRow + i)
				w, _ := r.Measure(number, 13, 400)
				drawText(r, fluidui.Rect{X: b.X + gutter - 8 - w, Y: line.Y, W: w + 1, H: height}, number, 13, 400, t.MutedForeground)
				r.Fill(fluidui.Rect{X: b.X, Y: line.Y + height - 1, W: line.W, H: 1}, 0, faint)
			}
			r.Clip(cells, 0, func() {
				eachColumn(func(i int, x, w float64) {
					if g.columns.set[i] {
						r.Fill(fluidui.Rect{X: x, Y: cells.Y, W: w, H: top(last) - cells.Y}, 0, chosen)
					}
					r.Fill(fluidui.Rect{X: x, Y: cells.Y, W: 1, H: top(last) - cells.Y}, 0, faint)
					for row := first; row < last; row++ {
						text, ink, value := "NULL", t.MutedForeground, g.text(row)[i]
						if value != nil {
							text, ink = *value, t.Foreground
						}
						room := fluidui.Rect{X: x + 8, Y: top(row), W: w - 16, H: height}
						if g.numbers[i] {
							if width, _ := r.Measure(text, 13, 400); width < room.W {
								room.X, room.W = room.X+room.W-width, width+1
							}
						}
						if value == nil {
							r.WithItalic(true, func() { drawText(r, room, text, 13, 400, ink) })
						} else {
							drawText(r, room, text, 13, 400, ink)
						}
						if c.State.Focused && row == g.rows.head && i == g.column && len(g.rows.set) > 0 {
							r.Border(fluidui.Rect{X: x + 1, Y: top(row), W: w - 1, H: height - 1}, 2, 1, t.Ring)
						}
					}
				})
			})
		})
	})

	r.Fill(fluidui.Rect{X: b.X, Y: b.Y, W: b.W, H: height}, 0, t.Muted)
	r.Fill(fluidui.Rect{X: b.X, Y: b.Y + height - 1, W: b.W, H: 1}, 0, t.Border)
	r.Clip(fluidui.Rect{X: cells.X, Y: b.Y, W: b.W - gutter, H: height}, 0, func() {
		eachColumn(func(i int, x, w float64) {
			if g.columns.set[i] {
				r.Fill(fluidui.Rect{X: x, Y: b.Y, W: w, H: height}, 0, chosen)
			}
			r.Fill(fluidui.Rect{X: x, Y: b.Y, W: 1, H: height}, 0, t.Border)
			name := g.result.Columns[i].Name
			room := fluidui.Rect{X: x + 8, Y: b.Y, W: w - 16, H: height}
			sorted := g.sort == name && g.onSort != nil
			if g.onSort != nil {
				room.W -= sortWidth - 8
				icon := lucide.ArrowUpDown
				if sorted && g.desc {
					icon = lucide.ArrowDown
				} else if sorted {
					icon = lucide.ArrowUp
				}
				if sorted || g.hoverRow == -1 && g.hoverColumn == i {
					_ = r.DrawIcon(fluidui.Rect{X: x + w - sortWidth + 4, Y: b.Y + (height-14)/2, W: 14, H: 14}, icon, fluidui.IconOptions{Color: t.Foreground})
				}
			}
			if width, _ := r.Measure(name, 13, 500); g.numbers[i] && width < room.W {
				room.X, room.W = room.X+room.W-width, width+1
			}
			drawText(r, room, name, 13, 500, t.Foreground)
		})
	})

	down, right := g.bars()
	for _, bar := range []fluidui.Rect{down, right} {
		if bar.W > 0 {
			ink := t.MutedForeground
			ink.A = 128
			r.Fill(fluidui.Rect{X: b.X + bar.X + 2, Y: b.Y + bar.Y + 2, W: bar.W - 4, H: bar.H - 4}, 3, ink)
		}
	}
	if c.State.Focused {
		r.Border(b.Inset(1), 0, 2, t.Ring)
	}
}

func (g *grid) HandleEvent(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	defer ctx.Invalidate()
	switch e.Kind {
	case fluidui.CustomWheel:
		x, y := g.right.Offset, g.down.Offset
		g.scrollTo(g.right.Offset+e.DeltaX, g.down.Offset+e.DeltaY)
		return x != g.right.Offset || y != g.down.Offset
	case fluidui.CustomPointerLeave:
		g.hoverRow, g.hoverColumn = -2, -2
	case fluidui.CustomPointer:
		g.pointer(ctx, e.Pointer)
		return true
	case fluidui.CustomKeyDown:
		return g.key(e.Key, e.Modifiers)
	}
	return false
}

func (g *grid) pointer(ctx fluidui.CustomElementContext, p fluidui.PointerEvent) {
	switch p.Phase {
	case fluidui.PointerPress:
		ctx.Focus()
		g.press(p)
	case fluidui.PointerMove:
		switch {
		case g.drag != nil:
			g.widths[g.drag.column] = max(40, g.drag.start+p.X-g.drag.from)
			g.resized[g.drag.column] = g.widths[g.drag.column]
			g.scrollTo(g.right.Offset, g.down.Offset)
		case g.down.Dragging:
			g.down.Drag(p.Y - g.rowHeight())
		case g.right.Dragging:
			g.right.Drag(p.X - g.gutter())
		default:
			g.hoverRow, g.hoverColumn = g.at(p.X, p.Y)
			g.cursor(g.border(p.X, p.Y) >= 0)
		}
	default:
		g.drag, g.down.Dragging, g.right.Dragging = nil, false, false
	}
}

func (g *grid) cursor(resize bool) {
	if w, ok := g.ui.Lookup(g.id); ok {
		w.CursorOverride = nil
		if resize {
			w.CursorOverride = new(fluidui.CursorEWResize)
		}
	}
}

func (g *grid) press(p fluidui.PointerEvent) {
	down, right := g.bars()
	switch {
	case down.Contains(p.X, p.Y):
		g.down.Press(p.Y - g.rowHeight())
		return
	case right.Contains(p.X, p.Y):
		g.right.Press(p.X - g.gutter())
		return
	case g.border(p.X, p.Y) >= 0:
		i := g.border(p.X, p.Y)
		g.drag = &columnDrag{column: i, from: p.X, start: g.widths[i]}
		return
	}
	row, column := g.at(p.X, p.Y)
	switch {
	case row == -1 && column >= 0 && g.onSort != nil && p.X > g.left(column+1)-g.right.Offset-sortWidth:
		g.onSort(g.result.Columns[column].Name)
	case row == -1 && column >= 0:
		g.pickColumn(column, p.Modifiers)
	case row >= 0:
		g.rows.pick(row, p.Modifiers)
		if column >= 0 {
			g.column = column
			if g.clicks.is(strconv.Itoa(row) + "/" + strconv.Itoa(column)) {
				g.showValue(row, column)
			}
		}
		g.post(g.drawTools)
	}
}

func (g *grid) pickColumn(i int, mods fluidui.Modifiers) {
	if mods == (fluidui.Modifiers{}) && len(g.columns.set) == 1 && g.columns.set[i] {
		g.columns.set = nil
	} else {
		g.columns.pick(i, mods)
	}
	g.post(g.drawTools)
}

func (g *grid) key(key fluidui.Key, mods fluidui.Modifiers) bool {
	command := mods.Meta || mods.Control
	last := len(g.result.Rows) - 1
	page := max(1, int(g.size.Height/g.rowHeight())-2)
	move := func(to int) {
		if last < 0 {
			return
		}
		if len(g.rows.set) == 0 {
			to = 0
			mods = fluidui.Modifiers{}
		}
		g.rows.pick(min(max(to, 0), last), fluidui.Modifiers{Shift: mods.Shift})
		g.reveal(g.rows.head, g.column)
		g.announce()
	}
	switch {
	case command && key == fluidui.KeyA:
		for i := range g.result.Rows {
			g.rows.add(i)
		}
	case command && key == fluidui.KeyC:
		if len(g.rows.set) == 0 && len(g.columns.set) == 0 {
			return false
		}
		g.copy()
	case command:
		return false
	case key == fluidui.KeyEscape:
		if len(g.rows.set) == 0 && len(g.columns.set) == 0 {
			return false
		}
		g.rows.set, g.columns.set = nil, nil
	case key == fluidui.KeyEnter:
		if len(g.rows.set) == 1 {
			g.modify(g.rows.sorted()[0])
		}
	case key == fluidui.KeyDown:
		move(g.rows.head + 1)
	case key == fluidui.KeyUp:
		move(g.rows.head - 1)
	case key == fluidui.KeyPageDown:
		move(g.rows.head + page)
	case key == fluidui.KeyPageUp:
		move(g.rows.head - page)
	case key == fluidui.KeyHome:
		move(0)
	case key == fluidui.KeyEnd:
		move(last)
	case key == fluidui.KeyLeft, key == fluidui.KeyRight:
		if key == fluidui.KeyLeft {
			g.column = max(0, g.column-1)
		} else {
			g.column = max(0, min(len(g.widths)-1, g.column+1)) // a table can have no columns
		}
		g.reveal(g.rows.head, g.column)
		g.announce()
	case (key == fluidui.KeyContextMenu || key == fluidui.KeyF10 && mods.Shift) && last >= 0:
		b, _ := g.ui.Bounds(g.id)
		g.reveal(g.rows.head, g.column)
		g.must(g.ui.OpenContextMenu(g.id+"-menu", b.X+g.left(g.column)-g.right.Offset+10, b.Y+float64(g.rows.head+1)*g.rowHeight()-g.down.Offset+10))
	default:
		return false
	}
	g.post(g.drawTools)
	return true
}

// announce tells a screen reader which cell the keyboard is on.
func (g *grid) announce() {
	if g.rows.head < len(g.result.Rows) && g.column < len(g.result.Columns) {
		text := orNull(g.text(g.rows.head)[g.column])
		g.ui.Announce("Row " + humanize.Comma(int64(g.firstRow+g.rows.head)) + ", " + g.result.Columns[g.column].Name + ": " + draw.Shorten(text, func(string) bool { return true }))
	}
}

func orNull(v *string) string {
	if v != nil {
		return *v
	}
	return "NULL"
}

func (g *grid) menu(x, y float64) []menuItem {
	b, _ := g.ui.Bounds(g.id)
	row, column := g.at(x-b.X, y-b.Y)
	var items []menuItem
	if row >= 0 {
		if !g.rows.set[row] || len(g.rows.set) > 1 {
			g.rows.pick(row, fluidui.Modifiers{})
			g.post(g.drawTools)
		}
		if column >= 0 {
			g.column = column
			items = append(items,
				menuItem{Label: "Copy value", Disabled: g.result.Rows[row][column] == nil, Do: func() { g.copyText(orNull(g.result.Whole(row, column)), "Copied the value") }},
				menuItem{Label: "Show whole value", Do: func() { g.showValue(row, column) }})
		}
		items = append(items, menuItem{Label: "Modify…", Do: func() { g.modify(row) }})
	}
	if row >= -1 && column >= 0 {
		if row >= 0 {
			items = append(items, menuItem{})
		}
		name := g.result.Columns[column].Name
		items = append(items, menuItem{Label: "Select column", Do: func() { g.pickColumn(column, fluidui.Modifiers{}) }})
		if g.onSort != nil {
			items = append(items, menuItem{Label: "Sort by " + name, Do: func() { g.onSort(name) }})
		}
	}
	return items
}

// What the toolbar and menus do. Exports take the chosen rows and columns, or all of them where none are chosen.

func (g *grid) chosenRows() string {
	return count(int64(cmp.Or(len(g.rows.set), len(g.result.Rows))), "row")
}

func (g *grid) copy() {
	rows, columns, said := g.rows.sorted(), g.columns.sorted(), "Copied "+g.chosenRows()+" as JSON"
	g.work(func() error { return g.b.CopyJSON(g.result.ID, rows, columns) }, func() { g.say(said) })
}

func (g *grid) save() {
	rows, columns, saved, path := g.rows.sorted(), g.columns.sorted(), g.chosenRows(), ""
	g.work(func() (err error) {
		path, err = g.b.SaveCSV(g.result.ID, g.title, rows, columns)
		return err
	}, func() {
		if path != "" {
			g.say("Saved " + saved + " to " + path)
		}
	})
}

func (g *grid) showValue(row, column int) {
	text := orNull(g.result.Whole(row, column))
	g.dialog(dialogOptions{title: g.result.Columns[column].Name, width: 672, onClose: g.focus}, func(id string, _ func()) []fluidui.Element {
		return []fluidui.Element{
			g.readOnly(id+"-value", text),
			buttons(fluidui.Button("Copy value").ID(id + "-copy").Icon("copy").Variant(fluidui.Outline).OnClick(func() { g.copyText(text, "Copied the value") })),
		}
	})
}

func (g *grid) focus() {
	g.post(func() { g.ui.RestoreFocus(g.id) })
}

func (g *grid) modify(row int) {
	if g.modifying {
		return
	}
	g.modifying = true
	id := g.result.ID
	go func() {
		fields, err := g.b.EditRow(context.Background(), id, row)
		g.post(func() {
			g.modifying = false
			_, shown := g.ui.Lookup(g.id)
			held, gone := g.b.result(id)
			if gone != nil || !shown { // closed or replaced in the meantime
				return
			}
			if err != nil {
				g.fail(err)
				return
			}
			g.editRow(id, g.connection(held.connectionID), row, fields, func(result *db.ResultView) {
				g.result, g.texts = result, nil
				g.say("Saved the change")
			}, g.focus)
		})
	}()
}

// editRow edits one row. Nothing reaches the database before the commit button is pressed. It names the connection of
// the result, because that of the query above can be another one by now.
func (s *screen) editRow(resultID string, c db.Connection, row int, fields []db.Field, onSaved func(*db.ResultView), onClose func()) {
	edits := map[int]*string{} // only what differs from the database
	busy, problem := false, ""
	focus := ""
	changed := func(id string, i int) {
		value, edited := edits[i]
		if !edited {
			value = fields[i].Value
		}
		was := "NULL"
		if v := fields[i].Value; v != nil {
			was = cmp.Or(draw.Shorten(*v, func(t string) bool { return len(t) < 80 }), "empty text")
		}
		input := id + "-" + strconv.Itoa(i)
		s.setText(input+"-was", "Was: "+was)
		s.show(input+"-was", edited)
		if w, ok := s.ui.Lookup(input); ok {
			w.Placeholder = "Empty text"
			if value == nil {
				w.Placeholder = "NULL"
			}
		}
		if w, ok := s.ui.Lookup(input + "-null"); ok {
			w.Checked = value == nil
		}
		label := "Commit"
		if len(edits) > 0 {
			label += " " + count(int64(len(edits)), "change")
		}
		s.setText(id+"-commit", label)
		s.enable(id+"-commit", len(edits) > 0)
	}
	edit := func(id string, i int, value *string) {
		edits[i] = value
		if old := fields[i].Value; (value == nil) == (old == nil) && (value == nil || *value == *old) {
			delete(edits, i)
		}
		changed(id, i)
	}
	var redraw func()
	for i, f := range fields {
		if focus == "" && !f.Key && f.Locked == "" {
			focus = strconv.Itoa(i)
		}
	}
	if focus != "" {
		focus = "dialog" + strconv.Itoa(s.dialogs+1) + "-" + focus
	}
	redraw = s.dialog(dialogOptions{title: "Modify a row on “" + c.Name + "”", description: "Nothing changes in the database until you press Commit.", width: 672, focus: focus, stay: true,
		busy: func() bool { return busy }, onClose: onClose}, func(id string, closeDialog func()) []fluidui.Element {
		commit := func() {
			if busy || len(edits) == 0 {
				return
			}
			var changes []db.Change
			for _, i := range slices.Sorted(maps.Keys(edits)) {
				changes = append(changes, db.Change{Column: i, Value: edits[i]})
			}
			busy, problem = true, ""
			redraw()
			go func() {
				result, err := s.b.UpdateRow(context.Background(), resultID, row, changes)
				s.post(func() {
					busy = false
					if err != nil {
						problem = err.Error()
						redraw()
						return
					}
					closeDialog()
					onSaved(result)
				})
			}()
		}
		var rows []fluidui.Element
		for i, f := range fields {
			rows = append(rows, s.fieldRow(id+"-"+strconv.Itoa(i), f, edits, i, busy, func(value *string) { edit(id, i, value) }, commit))
		}
		out := []fluidui.Element{fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexColumn(rows...).Gap(8).Padding(4, 16, 4, 4).Fluid().NoShrink()).
			ID(id + "-fields").Fluid().Height(fluidui.Px(min(float64(len(fields))*56+16, 420)))}
		if problem != "" {
			out = append(out, s.problem(id+"-problem", problem))
		}
		s.post(func() {
			for i := range fields {
				changed(id, i)
			}
			s.enable(id+"-commit", len(edits) > 0 && !busy)
		})
		return append(out, buttons(
			fluidui.Button("Cancel").ID(id+"-cancel").Variant(fluidui.Outline).OnClick(closeDialog).Disabled(busy),
			fluidui.Button("Commit").ID(id+"-commit").OnClick(commit),
		))
	})
}

func (s *screen) fieldRow(id string, f db.Field, edits map[int]*string, i int, busy bool, edit func(*string), commit func()) fluidui.Element {
	value, edited := edits[i]
	if !edited {
		value = f.Value
	}
	text := ""
	if value != nil {
		text = *value
	}
	locked := f.Locked != "" || busy
	area := fluidui.NewTextarea(fluidui.TextareaProps{Value: text, Resizable: true, OnChange: func(text string) { edit(&text) }}).ID(id).AccessibleName(f.Name).
		WithFontFamily(fluidui.MonospaceFont).FontSize(13).Disabled(locked).Fluid().
		Height(fluidui.Px(float64(min(max(strings.Count(text, "\n")+1, 1+len(text)/50), 8))*20 + 16))
	area.Widget.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool {
		if key == fluidui.KeyEnter && (mods.Meta || mods.Control) {
			commit()
			return true
		}
		return false
	}
	tip := f.Name
	if f.Type != "" {
		tip += " (" + strings.ToLower(f.Type) + ")"
	}
	name := []fluidui.Element{fluidui.NewLabel(f.Name).For(id).Truncate().WithTooltip(tip).MinWidth(fluidui.Px(0))}
	if f.Key {
		name = append(name, fluidui.NewIcon(lucide.KeyRound, fluidui.IconOptions{}).Size(12, 12).AccessibleName("Primary key"))
	}
	below := []fluidui.Element{area, muted("").ID(id + "-was").Truncate()}
	if f.Locked != "" {
		below = append(below, muted(f.Locked))
	}
	null := checkbox(id+"-null", "NULL", value == nil, func(on bool) {
		if on {
			s.setText(id, "")
			edit(nil)
			return
		}
		text := ""
		if f.Value != nil {
			text = *f.Value
		}
		s.setText(id, text)
		edit(&text)
	}, locked).Padding(8, 0, 0, 0).NoShrink()
	return fluidui.FlexRow(
		fluidui.FlexRow(name...).Gap(4).Align(fluidui.AlignCenter).Width(fluidui.Px(150)).Padding(8, 0, 0, 0).NoShrink(),
		fluidui.FlexColumn(below...).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
		null,
	).Gap(12).Align(fluidui.AlignStart).Fluid()
}
