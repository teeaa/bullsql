package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image/color"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/teeaa/wails-shared/menus"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

type message struct {
	statement string // shown when there are several messages
	text      string
	failed    bool
}

// pane is a tab for a result.
type pane struct {
	key, label string
	grid       *grid // nil without rows
	messages   []message
	openedBy   string // the pane whose run opened this one. Running there again replaces both.
}

type queryTab struct {
	*screen
	tab      store.Tab
	update   func(id string, change func(*store.Tab)) // saves the tab
	inWindow bool                                     // in a window of its own, which frees the results itself
	editor   *editor
	limit    int // chosen here; -1 for the one in the settings

	panes     []*pane
	strip     *tabStrip // of the panes
	active    string    // results go to this pane
	running   bool
	at, of    int       // the statement that runs
	began     time.Time // when it did
	cancelled atomic.Bool
	gone      atomic.Bool
}

func newQueryTab(s *screen, t store.Tab, update func(string, func(*store.Tab))) *queryTab {
	q := &queryTab{screen: s, tab: t, update: update, limit: -1}
	q.editor = &editor{screen: s, id: "sql-" + t.ID,
		engine:  func() string { return q.connection(q.tab.ConnectionID).Engine },
		schemas: func() []db.Schema { return q.known(q.tab.ConnectionID) },
		home:    func() string { return homeSchema(q.connection(q.tab.ConnectionID)) },
		onRun:   q.run,
		onChange: func(sql string) {
			q.change(func(t *store.Tab) { t.SQL = sql })
			if id := q.connection(q.tab.ConnectionID).ID; id != "" && q.schemas[id] == nil {
				q.loadSchema(id) // for suggestions
			}
		}}
	q.strip = &tabStrip{screen: s, id: "results-" + t.ID, tab: "pane" + t.ID, label: "Results", addLabel: "New result tab. Queries put their result in the selected tab.", add: func() {
		q.active = q.addPane().key
		q.post(q.refresh)
	}}
	q.active = q.addPane().key
	return q
}

func (q *queryTab) change(change func(*store.Tab)) {
	change(&q.tab)
	q.update(q.tab.ID, change)
}

func (q *queryTab) build() fluidui.Element {
	id, top := q.tab.ID, 45.0
	if q.inWindow {
		top = 25
	}
	split := fluidui.ResizableOptions{Vertical: true, Panels: map[string]fluidui.ResizablePanelOptions{
		"top-" + id: {Size: top, MinSize: 12}, "bottom-" + id: {Size: 100 - top, MinSize: 12},
	}}
	return fluidui.FlexColumn(
		fluidui.FlexRow().ID("bar-"+id).Height(fluidui.Px(40)).Fluid().NoShrink(),
		fluidui.NewSeparator(),
		fluidui.NewResizable(fluidui.ResizableProps{Options: split},
			fluidui.FlexColumn(q.editor.build(q.tab.SQL)).ID("top-"+id),
			fluidui.FlexColumn(
				q.strip.build().Fluid().NoShrink().Background(fluidui.Solid(fluidui.ColorSidebar)),
				fluidui.NewSeparator(),
				fluidui.FlexColumn().ID("result-"+id).Fluid().Grow(1).MinHeight(fluidui.Px(0)),
			).ID("bottom-"+id),
		).ID("split-"+id).Fluid().Grow(1).MinHeight(fluidui.Px(0)),
	)
}

func (q *queryTab) started() {
	q.refresh()
	q.must(q.ui.Focus(q.editor.id))
}

func (q *queryTab) refresh() {
	if i := slices.IndexFunc(q.panes, func(p *pane) bool { return p.key == q.active }); i < 0 {
		q.active = q.panes[0].key
	}
	q.editor.look()
	q.drawBar()
	q.drawPanes()
	q.drawResult()
}

func (q *queryTab) closed() {
	q.gone.Store(true)
	q.editor.hide()
	if !q.inWindow {
		go q.b.CloseTab(q.tab.ID)
	}
}

func runKeys(all bool) string {
	switch {
	case runtime.GOOS == "darwin" && all:
		return "⇧⌘↩"
	case runtime.GOOS == "darwin":
		return "⌘↩"
	case all:
		return "Ctrl+Shift+Enter"
	}
	return "Ctrl+Enter"
}

func (q *queryTab) unconnected() bool {
	c := q.connection(q.tab.ConnectionID)
	return c.ID != "" && !q.b.Connected(c.ID)
}

func (q *queryTab) rowLimit() int {
	if q.limit < 0 {
		return q.settings.RowLimit
	}
	return q.limit
}

func (q *queryTab) drawBar() {
	id, c := q.tab.ID, q.connection(q.tab.ConnectionID)
	var bar []fluidui.Element
	if q.running {
		bar = append(bar, fluidui.Button("Cancel").ID("cancel-"+id).Icon("square").Variant(fluidui.Outline).OnClick(q.cancel).NoShrink())
	} else if q.unconnected() {
		bar = append(bar, q.connectButton("connect-"+id, c))
	} else {
		run := fluidui.Button("Run").ID("run-" + id).Icon("play").WithTooltip(runKeys(false)).OnClick(func() { q.run(false) })
		more := menus.Dropdown("", fluidui.DropdownMenuProps{Variant: fluidui.Default}, []menuItem{
			{Label: "Run selection or query", Shortcut: runKeys(false), Do: func() { q.run(false) }},
			{Label: "Run all queries", Shortcut: runKeys(true), Do: func() { q.run(true) }},
		}).ID("ways-" + id).Icon("chevron-down").AccessibleName("More ways to run")
		group := fluidui.NewButtonGroup(fluidui.ButtonGroupOptions{}, run, more).NoShrink()
		if fill, ok := colors[c.Color]; ok { // the button has the colour of the database it is about to touch
			group.Widget.Theme = q.recolored(fill, c.Color)
		}
		bar = append(bar, group)
	}
	var connections []option
	for _, c := range q.connections {
		connections = append(connections, option{c.ID, c.Name})
	}
	bar = append(bar, mark(c, engineOf(c.Engine).icon),
		choice("connection-"+id, c.ID, connections, func(connection string) {
			q.moveTo(connection)
		}).Placeholder("Choose a connection").AccessibleName("Connection").Disabled(q.running).Width(fluidui.Px(200)))
	limits := []option{{"0", "No row limit"}}
	for _, n := range rowLimits {
		limits = append(limits, option{strconv.Itoa(n), humanize.Comma(int64(n)) + " rows at most"})
	}
	bar = append(bar, choice("limit-"+id, strconv.Itoa(q.rowLimit()), limits, func(n string) { q.limit, _ = strconv.Atoi(n) }).AccessibleName("Row limit").Width(fluidui.Px(190)))
	if q.running {
		bar = append(bar, fluidui.NewSpinner(), fluidui.Text(q.progress()).Muted().ID("progress-"+id))
	} else if hint := engineOf(c.Engine).queryHint; hint != "" {
		bar = append(bar, muted(hint).Truncate().Grow(1).MinWidth(fluidui.Px(0)))
	}
	q.fill("bar-"+id, fluidui.FlexRow(bar...).Gap(8).Padding(0, 8).Align(fluidui.AlignCenter).Fluid().Grow(1))
}

// progress says which statement runs, and for how long once that is a second.
func (q *queryTab) progress() string {
	text := "Running"
	if q.of > 1 {
		text = fmt.Sprintf("Running %d of %d", q.at, q.of)
	}
	if took := time.Since(q.began).Truncate(time.Second); took > 0 {
		text += " · " + took.String()
	}
	return text
}

// moveTo changes the connection, which ends the session on the old one.
func (q *queryTab) moveTo(connection string) {
	mine := func(tabID, connectionID string) bool { return tabID == q.tab.ID && connectionID != connection }
	change := func() {
		q.change(func(t *store.Tab) { t.ConnectionID = connection })
		q.screen.refresh()
	}
	q.ending("Change the connection of this query?", "Change connection", nil, mine, func() {
		if !q.b.HasSessions(mine) {
			change()
			return
		}
		q.work(func() error { q.b.CloseSession(q.tab.ID); return nil }, change)
	})
	q.screen.refresh() // the dropdown shows the old one until then
}

// recolored is the theme with another colour for buttons.
func (s *screen) recolored(fill color.NRGBA, name string) *fluidui.Theme {
	if s.view == nil {
		return nil
	}
	theme := s.view.Theme
	theme.Primary, theme.PrimaryForeground = fill, inkOn(name)
	return &theme
}

// Results

func (q *queryTab) addPane() *pane {
	var taken []string
	for _, p := range q.panes {
		taken = append(taken, p.label)
	}
	p := &pane{key: rand.Text(), label: nextName("Result", taken)}
	q.panes = append(q.panes, p)
	return p
}

func (q *queryTab) shown() *pane {
	for _, p := range q.panes {
		if p.key == q.active {
			return p
		}
	}
	return q.panes[0]
}

func (q *queryTab) release(p *pane) {
	if p.grid != nil {
		q.b.ReleaseResults([]string{p.grid.result.ID})
		p.grid = nil
	}
}

func (q *queryTab) closePane(p *pane) {
	at := slices.Index(q.panes, p)
	if q.running || at < 0 || len(q.panes) == 1 {
		return
	}
	q.release(p)
	q.panes, q.active = closeAt(q.panes, at, q.active, func(p *pane) string { return p.key })
	q.post(q.refresh)
}

func (q *queryTab) drawPanes() {
	var tabs []stripTab
	for _, p := range q.panes {
		tip := "Double-click to rename"
		if p.grid != nil {
			tip = p.grid.result.Statement + "\n\n" + tip
		}
		tabs = append(tabs, stripTab{key: p.key, label: p.label, tip: tip,
			choose: func() {
				q.active = p.key
				q.post(q.refresh)
			},
			close: func() { q.closePane(p) },
			rename: func(label string) {
				p.label, p.openedBy = label, "" // a pane someone named is there to stay
				q.post(q.refresh)
			},
			paint: func(r *fluidui.Renderer, b fluidui.Rect) {
				ink, weight := r.Theme.MutedForeground, 400
				if p.key == q.active {
					ink, weight = r.Theme.Foreground, 500
					r.Fill(fluidui.Rect{X: b.X, Y: b.Y + b.H - 2, W: b.W, H: 2}, 0, ink)
				}
				drawText(r, fluidui.Rect{X: b.X + 10, Y: b.Y, W: b.W - 12, H: b.H}, p.label, 13, weight, ink)
			},
			row: func(name, closeButton fluidui.Element, renaming bool) []fluidui.Element {
				width := min(max(float64(len([]rune(p.label)))*7.5+24, 60), 224)
				if renaming {
					return []fluidui.Element{name.Width(fluidui.Px(width + 40))}
				}
				name = name.Width(fluidui.Px(width)).NoShrink()
				if len(q.panes) == 1 {
					return []fluidui.Element{name}
				}
				return []fluidui.Element{name, closeButton.Disabled(q.running)}
			}})
	}
	q.strip.set(q.active, tabs)
}

func (q *queryTab) drawResult() {
	id, p := "result-"+q.tab.ID, q.shown()
	var content []fluidui.Element
	switch {
	case p.grid != nil:
		content = append(content, p.grid.build())
	case !q.running && len(p.messages) == 0 && !q.unconnected():
		content = append(content, fluidui.FlexColumn(fluidui.Text("Press "+runKeys(false)+" to run the query under the cursor.").Muted()).Center().Fluid().Grow(1))
	}
	if len(p.messages) > 0 {
		content = append(content, q.messages("messages-"+q.tab.ID, p.messages, p.grid == nil))
	}
	q.fill(id, content...)
	if p.grid != nil {
		p.grid.drawTools()
	}
}

// messages tell below a result what the queries behind it did, or in its place if there is none.
func (s *screen) messages(id string, messages []message, fill bool) fluidui.Element {
	var rows []fluidui.Element
	var all []string
	for _, m := range messages {
		all = append(all, m.text)
		text := fluidui.Text(m.text).FontSize(12).Grow(1).MinWidth(fluidui.Px(0))
		if m.failed {
			text = text.Tone(fluidui.ToneDestructive)
		}
		if len(messages) == 1 {
			rows = append(rows, text.Fluid())
			continue
		}
		rows = append(rows, fluidui.FlexRow(
			muted(oneLine(m.statement)).WithFontFamily(fluidui.MonospaceFont).Truncate().Width(fluidui.Percent(40)).NoShrink(), text,
		).Gap(12).Fluid().NoShrink())
	}
	list := fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexColumn(rows...).Gap(4).Padding(6, 12).Fluid().NoShrink()).ID(id).AccessibleName("Messages").Fluid()
	menu := func(float64, float64) []menuItem {
		return []menuItem{{Label: "Copy messages", Do: func() { s.copyText(strings.Join(all, "\n"), "Copied the messages") }}}
	}
	if fill {
		return s.contextMenu(id+"-menu", menu, list.Grow(1).MinHeight(fluidui.Px(0))).Fluid().Grow(1).MinHeight(fluidui.Px(0))
	}
	height := 0
	for _, m := range messages {
		height += 20 * (1 + strings.Count(m.text, "\n") + len(m.text)/140)
	}
	tall := fluidui.Px(float64(min(height+8, 128)))
	return fluidui.FlexColumn(fluidui.NewSeparator(), s.contextMenu(id+"-menu", menu, list.Height(tall)).Basis(tall)).
		Fluid().NoShrink().Background(fluidui.Solid(fluidui.ColorSidebar))
}

// Running

func (q *queryTab) run(all bool) {
	if q.running {
		return
	}
	c := q.connection(q.tab.ConnectionID)
	if c.ID == "" {
		q.fail(errors.New("Choose a connection for this query first."))
		return
	}
	if !q.needs(c) {
		return
	}
	from, to := q.editor.selection()
	statements := q.b.Statements(c.Engine, q.editor.text, from, to, all)
	if len(statements) == 0 {
		q.say("There is no statement to run here.")
		return
	}
	var risky []fluidui.Element
	height := 0.0
	for i, s := range statements {
		if s.Risk != "" {
			lines := 0
			for line := range strings.SplitSeq(s.Text, "\n") {
				lines += 1 + len(line)/45
			}
			// shortcut: a scroll area cannot measure what it holds, so this guesses, and one that is too low scrolls
			height += (float64(min(lines, 18))*20+20)*q.ui.TextScale() + 34
			risky = append(risky, fluidui.FlexColumn(
				fluidui.Text(s.Risk).Weight(500).Tone(fluidui.ToneDestructive),
				q.readOnly(fmt.Sprintf("risky-%s-%d", q.tab.ID, i), s.Text),
			).Gap(4).Fluid().NoShrink())
		}
	}
	if !q.settings.ConfirmRisky || len(risky) == 0 {
		q.execute(c, statements)
		return
	}
	q.confirm(fmt.Sprintf("Run this on “%s”?", c.Name), "", "Run anyway", func() { q.execute(c, statements) },
		fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexColumn(risky...).Gap(12).Fluid().NoShrink()).ID("risky-"+q.tab.ID).Fluid().Height(fluidui.Px(min(height, 260))),
		muted("You can turn this warning off in Settings."))
}

func (q *queryTab) execute(c db.Connection, statements []db.Statement) {
	if q.running || q.gone.Load() {
		return
	}
	target := q.shown()
	q.panes = slices.DeleteFunc(q.panes, func(p *pane) bool {
		if p == target || p.openedBy != target.key {
			return false
		}
		q.release(p)
		return true
	})
	q.release(target)
	target.messages, target.openedBy = nil, ""
	q.running = true
	q.at, q.of, q.began = 1, len(statements), time.Now()
	q.cancelled.Store(false)
	limit, title, started := q.rowLimit(), q.tab.Title+" finished", time.Now()
	q.refresh()
	showProgress := func() { q.setText("progress-"+q.tab.ID, q.progress()) }
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(200 * time.Millisecond) // once a second would skip some when it is a little late
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				q.post(showProgress)
			case <-done:
				return
			}
		}
	}()
	go func() {
		defer close(done)
		defer func() {
			if q.gone.Load() { // the tab may have closed before the session or the result was there
				q.b.CloseTab(q.tab.ID)
			}
		}()
		grids, last := 0, ""
		for i, s := range statements {
			if q.gone.Load() {
				return
			}
			if q.cancelled.Load() {
				q.post(func() { q.tell(target, message{s.Text, "Not run.", true}) })
				break
			}
			q.post(func() {
				q.at, q.began = i+1, time.Now()
				showProgress()
			})
			result, err := q.b.Run(context.Background(), q.tab.ID, c.ID, s.Text, limit)
			if err != nil {
				text := err.Error()
				if rest := len(statements) - i - 1; rest > 0 {
					text += "\n" + count(int64(rest), "later statement") + " did not run."
				}
				last = text
				q.post(func() { q.tell(target, message{s.Text, text, true}) })
				break
			}
			last = summary(result)
			extra := grids > 0
			if len(result.Columns) > 0 {
				grids++
			}
			q.post(func() { q.took(target, s.Text, result, extra) })
		}
		if !q.gone.Load() && !q.cancelled.Load() && ranLong(time.Since(started), q.b.Settings()) {
			// Not in finished: posted work waits while the window is hidden or minimised.
			q.work(func() error { return q.b.NotifyFinished(title, last) }, nil)
		}
		q.post(func() { q.finished(c, statements) })
	}()
}

// ranLong says whether a query took long enough to notify about.
func ranLong(took time.Duration, s store.Settings) bool {
	return took.Seconds() >= float64(s.NotifyAfter)
}

func (q *queryTab) tell(p *pane, m message) {
	p.messages = append(p.messages, m)
	if !q.gone.Load() {
		q.drawResult()
	}
}

// took shows a result, in a pane of its own if the run had one with rows before.
func (q *queryTab) took(target *pane, statement string, result *db.ResultView, extra bool) {
	rows := len(result.Columns) > 0
	if q.gone.Load() || !rows {
		q.b.ReleaseResults([]string{result.ID})
	}
	if q.gone.Load() {
		return
	}
	m := message{statement: statement, text: summary(result)}
	if rows {
		p := target
		if extra {
			p = q.addPane()
			p.openedBy, p.messages = target.key, []message{m}
			q.drawPanes()
		}
		p.grid = newGrid(q.screen, "grid-"+p.key, q.tab.Title+" "+p.label, result)
	}
	q.tell(target, m)
}

func (q *queryTab) finished(c db.Connection, statements []db.Statement) {
	q.running = false
	if q.gone.Load() {
		return
	}
	q.refresh()
	if q.schemas[c.ID] == nil || slices.ContainsFunc(statements, func(s db.Statement) bool { return s.ChangesSchema }) {
		q.loadSchema(c.ID)
	}
}

func (q *queryTab) cancel() {
	q.cancelled.Store(true)
	q.b.Cancel(q.tab.ID)
}

// openResultWindow opens a window with an editor of its own that starts with a result.
func (s *screen) openResultWindow(id, title string) {
	s.work(func() error {
		share, tabID, connectionID, err := s.b.shareResult(id)
		if err != nil {
			return err
		}
		result, err := s.b.Result(share)
		if err != nil {
			return err
		}
		w := newScreen(s.b)
		q := newQueryTab(w, store.Tab{ID: tabID, Kind: "query", ConnectionID: connectionID, Title: title, SQL: result.Statement}, func(string, func(*store.Tab)) {})
		q.inWindow = true
		q.panes[0].grid = newGrid(w, "grid-"+q.active, title, result)
		q.panes[0].messages = []message{{text: summary(result)}}
		w.render = func() {
			w.emphasize("banner", "main", w.connection(q.tab.ConnectionID))
			q.refresh()
		}
		content := fluidui.FlexColumn(fluidui.FlexColumn().ID("banner").Fluid().NoShrink(), q.build().Fluid().Grow(1).MinHeight(fluidui.Px(0))).ID("main")
		window, err := w.open(application.FluidUIWindowOptions{Title: title, Width: 1000, Height: 700, UseApplicationMenu: true}, content, q.started)
		if err != nil {
			return err
		}
		var sure atomic.Bool // that nothing is lost, or that the user agreed
		window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
			if sure.Load() || w.opened.Load() == nil { // a window that fails to open is closed too
				return
			}
			e.Cancel()
			w.post(func() {
				w.ending("Close this window?", "Close window", nil, func(tab, _ string) bool { return tab == tabID }, func() {
					sure.Store(true)
					go window.Close()
				})
			})
		})
		window.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
			q.gone.Store(true)
			s.b.CloseTab(tabID)
		})
		return nil
	}, nil)
}
