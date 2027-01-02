package main

import (
	"image/color"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
)

// scheme holds the colours of the editor: background, text and line numbers. The toolkit picks those of the syntax.
type scheme struct {
	light, dark [3]uint32
	alwaysDark  bool
}

var schemes = map[string]scheme{ // the one named default has the colours of the app
	"github":    {light: [3]uint32{0xffffff, 0x1f2328, 0x6e7781}, dark: [3]uint32{0x0d1117, 0xe6edf3, 0x8b949e}},
	"one":       {light: [3]uint32{0xfafafa, 0x383a42, 0xa0a1a7}, dark: [3]uint32{0x282c34, 0xabb2bf, 0x5c6370}},
	"solarized": {light: [3]uint32{0xfdf6e3, 0x657b83, 0x93a1a1}, dark: [3]uint32{0x002b36, 0x839496, 0x586e75}},
	"dracula":   {dark: [3]uint32{0x282a36, 0xf8f8f2, 0x6272a4}, alwaysDark: true},
	"monokai":   {dark: [3]uint32{0x272822, 0xf8f8f2, 0x88846f}, alwaysDark: true},
	"nord":      {dark: [3]uint32{0x2e3440, 0xd8dee9, 0x616e88}, alwaysDark: true},
}

const (
	popupRows  = 10
	popupWidth = 380.0
	popupRow   = 24.0
)

// editor is a text area with what SQL needs on top: suggestions, indentation, comments and the keys that run it.
type editor struct {
	*screen
	id       string
	engine   func() string
	schemas  func() []db.Schema
	home     func() string
	onChange func(text string)
	onRun    func(all bool)

	text      string // as of the last change, to tell typing from other changes
	found     []suggestion
	at        int // where the cursor was when these were found
	replace   int // characters before it that a suggestion replaces
	chosen    int
	putting   bool
	tabLeaves bool     // Escape was pressed, so that the keyboard can get out
	split     struct { // the queries in a text, as splitting a long one again each time the cursor moves is slow
		engine, text string
		found        []db.Statement
	}
}

func (e *editor) build(text string) fluidui.Element {
	e.text = text
	area := fluidui.NewTextarea(fluidui.TextareaProps{Value: text, LineNumbers: true, OnChange: e.changed}).ID(e.id).AccessibleName("SQL").
		WithFontFamily(fluidui.MonospaceFont).FontSize(float64(e.settings.FontSize)).Fluid().Grow(1).MinHeight(fluidui.Px(0))
	area.Widget.OnKey = e.key
	area.Widget.PaintFrame = func(r *fluidui.Renderer, w *fluidui.Widget, state fluidui.ControlState) bool {
		r.Fill(w.Bounds, 0, r.Theme.Background)
		if e.mark(w) { // the toolkit marks text in this colour, and would make it look selected
			r.Theme.Primary = color.NRGBA{R: 0x02, G: 0x67, B: 0xc7, A: 90}
			if r.Theme.Dark { // the editor can be dark while the app is light
				r.Theme.Primary = color.NRGBA{R: 0x53, G: 0xa3, B: 0xf2, A: 130}
			}
		}
		return true
	}
	changed := area.Widget.OnEvent
	area.Widget.OnEvent = func(event fluidui.Event) {
		if event.Type == fluidui.Blur || event.Type == fluidui.Scroll {
			e.hide()
		}
		if changed != nil {
			changed(event)
		}
	}
	area.Widget.OnPointer = func(p fluidui.PointerEvent) bool {
		if p.Phase == fluidui.PointerPress { // it moves the cursor
			e.hide()
		}
		return false
	}
	return e.contextMenu(e.id+"-menu", e.menu, area).Fluid().Grow(1).MinHeight(fluidui.Px(0))
}

// look follows the settings and the language of the database.
func (e *editor) look() {
	w, ok := e.ui.Lookup(e.id)
	if !ok {
		return
	}
	w.Syntax = engineOf(e.engine()).language
	if e.view == nil {
		return
	}
	w.Size = float64(e.settings.FontSize)
	w.Theme = nil
	if s, ok := schemes[e.settings.SyntaxTheme]; ok {
		theme := e.view.Theme
		c := s.light
		if theme.Dark || s.alwaysDark {
			c, theme.Dark = s.dark, true
		}
		theme.Background, theme.Foreground, theme.MutedForeground = fluidui.RGB(c[0]), fluidui.RGB(c[1]), fluidui.RGB(c[2])
		w.Theme = &theme
	}
}

func (e *editor) selection() (from, to int) {
	a, b, _ := e.ui.Selection(e.id)
	return min(a, b), max(a, b)
}

// mark marks the query under the cursor, which is the one that runs, and says whether there is one. A selection shows
// by itself what runs. It is called whenever the editor is drawn, because the toolkit does not tell when the cursor moves.
func (e *editor) mark(w *fluidui.Widget) bool {
	w.TextHighlights = nil
	from, to := e.selection()
	if from != to {
		return false
	}
	if engine := e.engine(); e.split.engine != engine || e.split.text != w.Text {
		e.split.engine, e.split.text, e.split.found = engine, w.Text, db.Split(engine, w.Text)
	}
	for _, s := range db.UnderCursor(e.split.found, w.Text, from) {
		w.TextHighlights = append(w.TextHighlights, fluidui.TextHighlight{Start: s.Start, End: s.From + len([]rune(s.Text))})
	}
	return len(w.TextHighlights) > 0
}

// put replaces part of the text and selects from and to in the result. It can be undone.
func (e *editor) put(start, end int, text string, from, to int) {
	e.putting = true // nobody typed this, so it needs no suggestions
	e.must(e.ui.ReplaceText(e.id, start, end, text))
	e.putting = false
	e.must(e.ui.SetSelection(e.id, from, to))
	if w, ok := e.ui.Lookup(e.id); ok && w.Text != e.text {
		e.text = w.Text
		e.onChange(w.Text)
	}
}

func (e *editor) changed(text string) {
	typed := len(text) > len(e.text) && !e.putting
	e.text = text
	e.onChange(text)
	e.post(func() { // the cursor has moved by then
		if typed || e.found != nil {
			e.suggest(false)
		}
	})
}

func (e *editor) key(key fluidui.Key, mods fluidui.Modifiers) bool {
	command := mods.Meta || mods.Control
	if len(e.found) > 0 && (command || mods.Alt) { // these can move the cursor, and ⌃Space looks again
		e.hide()
	} else if len(e.found) > 0 {
		switch key {
		case fluidui.KeyDown:
			e.chosen = (e.chosen + 1) % len(e.found)
			return true
		case fluidui.KeyUp:
			e.chosen = (e.chosen + len(e.found) - 1) % len(e.found)
			return true
		case fluidui.KeyEnter, fluidui.KeyTab:
			e.accept(e.found[e.chosen])
			return true
		case fluidui.KeyEscape:
			e.hide()
			return true
		case fluidui.KeyLeft, fluidui.KeyRight, fluidui.KeyHome, fluidui.KeyEnd, fluidui.KeyPageUp, fluidui.KeyPageDown:
			e.hide()
			return false
		}
	}
	leaves := e.tabLeaves
	e.tabLeaves = key == fluidui.KeyEscape
	from, to := e.selection()
	switch {
	case key == fluidui.KeyEscape: // on its own it takes the focus away
	case key == fluidui.KeyEnter && command:
		e.hide()
		e.onRun(mods.Shift)
	case key == fluidui.KeySpace && mods.Control:
		e.suggest(true)
	case key == fluidui.KeyTab && !command && !leaves:
		start, end, text, a, b := indent(e.text, from, to, mods.Shift)
		e.put(start, end, text, a, b)
	case key == fluidui.KeyEnter && !mods.Shift && !mods.Alt:
		text := "\n" + indentation(e.text, from)
		at := from + len([]rune(text))
		e.put(from, to, text, at, at)
	case key == fluidui.KeySlash && command:
		start, end, text, a, b := toggleComment(e.text, from, to)
		e.put(start, end, text, a, b)
	default:
		return false
	}
	return true
}

func (e *editor) menu(x, y float64) []menuItem {
	from, to := e.selection()
	if at, ok := e.ui.TextOffsetAt(e.id, x, y); ok && (at < from || at > to) {
		e.must(e.ui.SetSelection(e.id, at, at))
		from, to = at, at
	}
	keys := func(key string) string {
		if runtime.GOOS == "darwin" {
			return "⌘" + key
		}
		return "Ctrl+" + key
	}
	return []menuItem{
		{Label: "Cut", Shortcut: keys("X"), Disabled: from == to, Do: func() { e.must(e.ui.Cut(e.id)) }},
		{Label: "Copy", Shortcut: keys("C"), Disabled: from == to, Do: func() { e.must(e.ui.Copy(e.id)) }},
		{Label: "Paste", Shortcut: keys("V"), Do: func() { e.must(e.ui.Paste(e.id)) }},
		{},
		{Label: "Format Query", Do: func() { e.format(db.FormatQuery) }},
		{Label: "Format Case", Do: func() { e.format(db.FormatCase) }},
		{},
		{Label: "Select All", Shortcut: keys("A"), Do: func() { e.must(e.ui.SetSelection(e.id, 0, len([]rune(e.text)))) }},
	}
}

// format rewrites the selection, or the query under the cursor, or everything if there is none.
func (e *editor) format(how func(engine, text string) (string, error)) {
	engine := e.engine()
	if engine == "" {
		engine = db.Postgres // there may be no connection yet
	}
	runes := []rune(e.text)
	from, to := e.selection()
	empty := from == to
	if empty {
		at := from
		from, to = 0, len(runes)
		for _, s := range e.b.Statements(engine, e.text, 0, 0, true) {
			// The last statement may reach over empty lines to the end of the text.
			if written := strings.TrimRight(string(runes[s.From:s.To]), " \t\r\n"); at >= s.From && at <= s.From+len([]rune(written)) {
				from, to = s.From, s.From+len([]rune(s.Text))
				break
			}
		}
	}
	// The space around it stays, as it separates it from other queries.
	all := string(runes[from:to])
	text := strings.TrimSpace(all)
	from += len([]rune(all)) - len([]rune(strings.TrimLeftFunc(all, unicode.IsSpace)))
	to = from + len([]rune(text))
	next, err := how(engine, text)
	if err != nil {
		e.fail(err)
		return
	}
	end := from + len([]rune(next))
	if empty {
		e.put(from, to, next, end, end)
	} else {
		e.put(from, to, next, from, end)
	}
}

// Suggestions

func (e *editor) suggest(explicit bool) {
	e.hide()
	e.chosen = 0
	from, to := e.selection()
	if from != to || e.ui.Focused() != e.id {
		return
	}
	e.at = from
	runes := []rune(e.text)
	before, after := string(runes[:from]), string(runes[from:])
	engine := e.engine()
	if insideText(before) || engineOf(engine).lines && !firstWord.MatchString(before) {
		return
	}
	complete := suggest
	if engineOf(engine).calls {
		complete = suggestCalls
	}
	e.replace, e.found = complete(before, after, names{schemas: e.schemas(), home: e.home(), qualify: engineOf(engine).qualified, keywords: db.Keywords(engine), quote: func(name string) string { return quoteIfNeeded(engine, name) }}, explicit)
	if word := strings.ToLower(string(runes[from-e.replace : from])); len(e.found) == 1 && strings.ToLower(e.found[0].label) == word {
		e.found = nil // it is written already
	}
	caret, ok := e.ui.CaretBounds(e.id)
	if len(e.found) == 0 || !ok {
		e.found = nil
		return
	}
	window, _ := e.ui.Bounds("root")
	height := float64(min(len(e.found), popupRows))*popupRow + 8
	b := fluidui.Rect{X: max(8, min(caret.X-30, window.W-popupWidth-8)), Y: caret.Y + caret.H + 4, W: popupWidth, H: height}
	if b.Y+b.H > window.H {
		b.Y = max(8, caret.Y-b.H-4)
	}
	popup := fluidui.NewCustom(e.paintFound).ID(e.id + "-found").WithBounds(b)
	found := e.found // a press takes the focus from the editor first, which hides the popup and clears e.found
	popup.Widget.OnPointer = func(p fluidui.PointerEvent) bool {
		if row := e.first() + int((p.Y-4)/popupRow); p.Phase == fluidui.PointerPress && row >= 0 && row < len(found) {
			e.accept(found[row])
			e.must(e.ui.Focus(e.id))
		}
		return true
	}
	e.must(e.ui.AddTree(popup))
}

var firstWord = regexp.MustCompile(`(?:^|\n)\s*\w*$`)

// first is the first suggestion in view.
func (e *editor) first() int { return max(0, e.chosen-popupRows+1) }

func (e *editor) paintFound(r *fluidui.Renderer, b fluidui.Rect) {
	r.Shadow(b, 6, 12, color.NRGBA{A: 60})
	r.Fill(b, 6, r.Theme.Popover)
	r.Border(b, 6, 1, r.Theme.Border)
	icons := map[string]lucide.Icon{"keyword": lucide.CaseSensitive, "table": lucide.Table, "column": lucide.Columns3, "schema": lucide.Folder, "function": lucide.SquareFunction}
	for i := e.first(); i < min(len(e.found), e.first()+popupRows); i++ {
		s := e.found[i]
		row := fluidui.Rect{X: b.X + 4, Y: b.Y + 4 + float64(i-e.first())*popupRow, W: b.W - 8, H: popupRow}
		ink, detail := r.Theme.PopoverForeground, r.Theme.MutedForeground
		if i == e.chosen {
			r.Fill(row, 4, r.Theme.Primary)
			ink, detail = r.Theme.PrimaryForeground, r.Theme.PrimaryForeground
		}
		_ = r.DrawIcon(fluidui.Rect{X: row.X + 6, Y: row.Y + 5, W: 14, H: 14}, icons[s.kind], fluidui.IconOptions{Color: detail})
		used := drawText(r, fluidui.Rect{X: row.X + 26, Y: row.Y, W: row.W - 32, H: row.H}, s.label, 13, 400, ink)
		if room := row.W - 44 - used; room > 20 {
			drawText(r, fluidui.Rect{X: row.X + 38 + used, Y: row.Y, W: room, H: row.H}, s.detail, 12, 400, detail)
		}
	}
}

func (e *editor) accept(s suggestion) {
	e.hide()
	at, to := e.selection()
	if at != e.at || to != e.at { // the menu of the system can select, too
		return
	}
	start := at - e.replace
	end := start + len([]rune(s.apply))
	e.put(start, at, s.apply, end, end)
}

func (e *editor) hide() {
	if e.found != nil {
		e.remove(e.id + "-found")
	}
	e.found = nil
}

// Lines. All of these count characters, not bytes.

// lines returns the start and end of the lines that from and to touch.
func lines(runes []rune, from, to int) (start, end int) {
	for start = from; start > 0 && runes[start-1] != '\n'; start-- {
	}
	if to > from && runes[to-1] == '\n' {
		to-- // a selection that ends at the start of a line does not mean that line
	}
	for end = to; end < len(runes) && runes[end] != '\n'; end++ {
	}
	return start, end
}

func indentation(text string, at int) string {
	runes := []rune(text)
	start, _ := lines(runes, at, at)
	end := start
	for end < at && (runes[end] == ' ' || runes[end] == '\t') {
		end++
	}
	return string(runes[start:end])
}

// indent moves the selected lines, or inserts spaces at the cursor. It returns what to replace, with what, and the new selection.
func indent(text string, from, to int, back bool) (start, end int, out string, newFrom, newTo int) {
	runes := []rune(text)
	if !back && !slices.Contains(runes[from:to], '\n') {
		return from, to, "  ", from + 2, from + 2
	}
	return eachLine(runes, from, to, func(line string) string {
		if !back {
			if line == "" {
				return line
			}
			return "  " + line
		}
		if rest, ok := strings.CutPrefix(line, "\t"); ok {
			return rest
		}
		return strings.TrimPrefix(strings.TrimPrefix(line, " "), " ")
	})
}

func toggleComment(text string, from, to int) (start, end int, out string, newFrom, newTo int) {
	runes := []rune(text)
	start, end = lines(runes, from, to)
	commented := true
	for line := range strings.SplitSeq(string(runes[start:end]), "\n") {
		line = strings.TrimSpace(line)
		commented = commented && (line == "" || strings.HasPrefix(line, "--"))
	}
	if strings.TrimSpace(string(runes[start:end])) == "" {
		commented = false
	}
	return eachLine(runes, from, to, func(line string) string {
		rest := strings.TrimLeft(line, " \t")
		space := line[:len(line)-len(rest)]
		if commented {
			return space + strings.TrimPrefix(strings.TrimPrefix(rest, "--"), " ")
		}
		if rest == "" && from != to {
			return line
		}
		return space + "-- " + rest
	})
}

func eachLine(runes []rune, from, to int, change func(string) string) (start, end int, out string, newFrom, newTo int) {
	start, end = lines(runes, from, to)
	parts := strings.Split(string(runes[start:end]), "\n")
	for i := range parts {
		parts[i] = change(parts[i])
	}
	out = strings.Join(parts, "\n")
	length := len([]rune(out))
	if from == to {
		at := min(max(from+length-(end-start), start), start+length)
		return start, end, out, at, at
	}
	return start, end, out, start, start + length
}
