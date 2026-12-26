package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	"github.com/wailsapp/wails/v3/pkg/fluidui/skins"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

//go:embed theme.json
var themeFile []byte

// theme reads theme.json. Comfortable makes every control larger.
func theme(density string) (skins.Family, error) {
	data := themeFile
	if density == "comfortable" {
		var file map[string]any
		if err := json.Unmarshal(data, &file); err != nil {
			return skins.Family{}, err
		}
		metrics := file["metrics"].(map[string]any)
		for name, size := range metrics {
			if strings.HasSuffix(name, "Height") {
				metrics[name] = size.(float64) + 6
			}
		}
		var err error
		if data, err = json.Marshal(file); err != nil {
			return skins.Family{}, err
		}
	}
	return skins.ParseTheme("bullsql", data)
}

// schemaState is what is known about the tables of a connection. While loading, it keeps the last ones.
type schemaState struct {
	loading bool
	cancel  context.CancelFunc // while loading
	ready   bool               // schemas are valid
	schemas []db.Schema
	err     string
}

// screen is what every window has. Its fields and methods belong to the UI thread of the window, apart from work and post.
type screen struct {
	b      *Backend
	ui     *fluidui.UI
	opened atomic.Pointer[fluidui.UI] // the same, for other threads
	view   *window.View
	toasts *fluidui.Toaster
	system fluidui.SystemPreferences

	connections []db.Connection
	settings    store.Settings
	schemas     map[string]*schemaState

	render    func() // shows the current state
	onSchemas func() // also shows the schemas, while a dialog needs that
	waiting   bool   // render will run
	dialogs   int    // how many were ever opened, for their IDs
	clicks    doubleClick
	question  string // the dialog that asks before work is lost
}

func newScreen(b *Backend) *screen {
	return &screen{b: b, connections: b.Connections(), settings: b.Settings(), schemas: map[string]*schemaState{}, render: func() {}}
}

// open shows a window. Content only lays it out; start fills it, once there is a UI.
func (s *screen) open(o application.FluidUIWindowOptions, content fluidui.Element, start func()) (*application.WebviewWindow, error) {
	family, err := theme(s.settings.Density)
	if err != nil {
		return nil, err
	}
	o.Content = window.Content(func() fluidui.Element { return s.root(content) }, window.Theme(family), window.WithView(func(v *window.View) {
		s.view = v
		v.OnSystemPreferences = func(p fluidui.SystemPreferences) {
			s.system = s.system.Merge(p)
			s.applyLook()
		}
		s.start(v.UI, start)
	}))
	return application.Get().Window.NewFluidUIWindow(o), nil
}

func (s *screen) root(content fluidui.Element) fluidui.Element {
	return fluidui.FlexColumn(content.Fluid().Grow(1).MinHeight(fluidui.Px(0)),
		fluidui.NewToaster(fluidui.ToasterOptions{MaxVisible: 4}).ID("toasts").Into(&s.toasts)).ID("root")
}

func (s *screen) start(ui *fluidui.UI, start func()) {
	s.ui = ui
	s.b.watch(ui, s.refresh)
	s.applyLook()
	start()
	s.render()
	s.opened.Store(ui)
}

// applyLook follows the theme and density in the settings.
func (s *screen) applyLook() {
	family, err := theme(s.settings.Density)
	if err != nil || s.view == nil { // the file was read before, and tests have no view
		return
	}
	p := s.system
	if s.settings.Theme != "system" {
		p.Known |= fluidui.PreferenceColorScheme
		p.Dark = s.settings.Theme == "dark"
	}
	s.ui.SetSkin(family.Skin)
	s.view.Theme = fluidui.PreferenceTheme(family.Light, family.Dark, p, fluidui.PreferenceColorScheme|fluidui.PreferenceHighContrast)
	if p.Known&fluidui.PreferenceTextScale != 0 {
		_ = s.ui.SetTextScale(p.TextScale) // an odd scale leaves the text as it is
	}
	s.view.Invalidate()
}

// refresh shows the state soon. Handlers use it, as the widget that called them may not survive.
func (s *screen) refresh() {
	if s.waiting {
		return
	}
	s.waiting = true
	s.post(func() {
		s.waiting = false
		s.render()
		if s.onSchemas != nil {
			s.onSchemas()
		}
	})
}

// post runs fn on the UI thread. Any thread may call it.
func (s *screen) post(fn func()) {
	s.ui.Post(fn)
}

// work does something slow off the UI thread, then calls done on it. An error is shown instead.
func (s *screen) work(slow func() error, done func()) {
	go func() {
		err := slow()
		s.post(func() {
			if err != nil {
				s.fail(err)
			} else if done != nil {
				done()
			}
		})
	}()
}

func (s *screen) toast(o fluidui.ToastOptions) {
	if o.ID != "" {
		_ = s.toasts.Dismiss(o.ID) // it may be gone already
	}
	if _, err := s.toasts.Add(o); err != nil {
		s.ui.ReportError("toast", err)
	}
}

func (s *screen) say(text string) { s.toast(fluidui.ToastOptions{Title: text}) }

func (s *screen) fail(err error) {
	s.toast(fluidui.ToastOptions{Title: err.Error(), Variant: fluidui.Destructive})
}

// must reports a mistake in how the interface is put together, such as an ID used twice.
func (s *screen) must(err error) {
	if err != nil {
		s.ui.ReportError("interface", err)
	}
}

// fill replaces what a container shows, and keeps the focus if its widget is still there.
func (s *screen) fill(id string, content ...fluidui.Element) {
	s.swap(id, fluidui.FlexColumn(content...).Fluid().Grow(1).MinHeight(fluidui.Px(0)))
}

// swap is fill for a single element that brings its own layout.
func (s *screen) swap(id string, content fluidui.Element) {
	focused := s.ui.Focused()
	body := id + "-body"
	if _, ok := s.ui.Lookup(body); ok {
		s.must(s.ui.RemoveTree(body))
	}
	s.must(s.ui.AddChildTree(id, content.ID(body)))
	if focused != "" && s.ui.Focused() == "" {
		s.ui.RestoreFocus(focused)
	}
}

func (s *screen) show(id string, visible bool) {
	if w, ok := s.ui.Lookup(id); ok {
		w.Hidden = !visible
	}
}

// remove takes away something that may have gone already.
func (s *screen) remove(id string) {
	if _, ok := s.ui.Lookup(id); ok {
		s.must(s.ui.RemoveTree(id))
	}
}

type dialogOptions struct {
	title, description string
	width              float64
	focus              string      // what to focus, if not the first control
	stay               bool        // a press outside does not close it, as that would lose what was typed
	busy               func() bool // while true, it cannot be closed
	onClose            func()
}

// dialog opens a dialog with what draw returns. The function it returns draws it again, for changes that an input
// does not show by itself.
func (s *screen) dialog(o dialogOptions, draw func(id string, closeDialog func()) []fluidui.Element) (redraw func()) {
	s.dialogs++
	id := fmt.Sprintf("dialog%d", s.dialogs)
	closed := false
	closeDialog := func() {
		if closed {
			return
		}
		closed = true
		s.post(func() {
			if _, ok := s.ui.Lookup(id); ok {
				s.must(s.ui.CloseOverlay(id)) // this gives the focus back, removing it does not
				s.remove(id)
			}
			// The toolkit draws a ring around whatever gets the focus back. Focusing it again without one
			// keeps the focus, and the next key press shows the ring.
			focused := s.ui.Focused()
			s.ui.Blur()
			s.ui.RestoreFocus(focused)
		})
		if o.onClose != nil {
			o.onClose()
		}
	}
	s.must(s.ui.AddTree(fluidui.NewDialog(fluidui.DialogProps{
		Title: o.title, Description: o.description, Options: fluidui.DialogOptions{StayOpen: o.stay},
		OnOpenChange: func(open bool) {
			if !open && o.busy != nil && o.busy() {
				s.post(func() { s.must(s.ui.OpenOverlay(id)) })
			} else if !open {
				closeDialog()
			}
		},
	}, fluidui.FlexColumn().ID(id+"-content").Fluid()).ID(id).Width(fluidui.Px(o.width)).MaxWidth(fluidui.Percent(95)))) // without a MaxWidth it stops at 512
	show := func() {
		if !closed {
			s.fill(id+"-content", fluidui.FlexColumn(draw(id, closeDialog)...).Gap(14).Fluid())
		}
	}
	show()
	s.must(s.ui.OpenOverlay(id))
	if o.focus != "" {
		s.must(s.ui.Focus(o.focus))
	}
	return func() { s.post(show) }
}

func buttons(row ...fluidui.Element) fluidui.Element {
	return fluidui.FlexRow(row...).Gap(8).Justify(fluidui.JustifyEnd).Align(fluidui.AlignCenter).Fluid()
}

// confirm asks before something that cannot be undone. The focus starts on Cancel. An alert dialog
// would hold nothing but buttons, and some of these also show SQL.
func (s *screen) confirm(title, description, action string, onYes func(), more ...fluidui.Element) {
	s.dialog(dialogOptions{title: title, description: description, width: 480, stay: true, focus: fmt.Sprintf("dialog%d-cancel", s.dialogs+1)},
		func(id string, closeDialog func()) []fluidui.Element {
			return append(more, buttons(
				fluidui.Button("Cancel").ID(id+"-cancel").Variant(fluidui.Outline).OnClick(closeDialog),
				fluidui.Button(action).ID(id+"-yes").Variant(fluidui.Destructive).OnClick(func() {
					closeDialog()
					onYes()
				}),
			))
		})
}

// What windows share about connections

func (s *screen) connection(id string) db.Connection {
	for _, c := range s.connections {
		if c.ID == id {
			return c
		}
	}
	return db.Connection{}
}

func (s *screen) reloadConnections() {
	s.connections = s.b.Connections()
	s.refresh()
}

// known returns the tables of a connection, or nil before they are loaded.
func (s *screen) known(id string) []db.Schema {
	if state := s.schemas[id]; state != nil {
		return state.schemas
	}
	return nil
}

// status tells whether a connection is open.
func (s *screen) status(id string) string {
	state := s.schemas[id]
	switch {
	case s.b.Connected(id):
		return "Connected"
	case state != nil && state.loading:
		return "Connecting…"
	case state != nil && state.err != "":
		return "Connection failed"
	}
	return "Not connected"
}

// connect opens a connection and reads its tables. Only the user starts this, so nothing connects by surprise.
func (s *screen) connect(id string) { s.readSchema(id, true) }

// loadSchema reads the tables of a connection again. Without a connection it does nothing.
func (s *screen) loadSchema(id string) {
	if s.b.Connected(id) {
		s.readSchema(id, false)
	}
}

func (s *screen) readSchema(id string, connect bool) {
	s.stopSchema(id)
	ctx, cancel := context.WithCancel(context.Background())
	state := &schemaState{loading: true, cancel: cancel, schemas: s.known(id)}
	s.schemas[id] = state
	s.refresh()
	go func() {
		defer cancel()
		var schemas []db.Schema
		var err error
		if connect {
			err = s.b.Connect(ctx, id)
		}
		if err == nil {
			schemas, err = s.b.Schema(ctx, id)
		}
		s.post(func() {
			if s.schemas[id] != state { // cancelled, disconnected, or loading again
				return
			}
			if err != nil {
				s.schemas[id] = &schemaState{err: err.Error()}
				if connect { // the sidebar may be hidden or closed
					s.fail(err)
				}
			} else {
				s.schemas[id] = &schemaState{ready: true, schemas: schemas}
			}
			s.refresh()
		})
	}()
}

// stopSchema stops loading. The caller replaces the state, so that the result is ignored.
func (s *screen) stopSchema(id string) {
	if state := s.schemas[id]; state != nil && state.loading {
		state.cancel()
	}
}

// cancelSchema stops loading and goes back to the tables known before, if there are any.
func (s *screen) cancelSchema(id string) {
	state := s.schemas[id]
	if state == nil || !state.loading { // it finished while the menu was open
		return
	}
	s.stopSchema(id)
	if state.schemas != nil {
		s.schemas[id] = &schemaState{ready: true, schemas: state.schemas}
	} else if s.b.Connected(id) {
		s.schemas[id] = &schemaState{err: "Cancelled."}
	} else {
		delete(s.schemas, id)
	}
	s.refresh()
}

func (s *screen) forgetSchema(id string) {
	s.stopSchema(id)
	delete(s.schemas, id)
	s.refresh()
}

// connectButton opens a connection, or stops trying to.
func (s *screen) connectButton(id string, c db.Connection) fluidui.Element {
	if state := s.schemas[c.ID]; state != nil && state.loading {
		return fluidui.FlexRow(fluidui.NewSpinner(), fluidui.Button("Cancel").ID(id).AccessibleName("Stop connecting to "+c.Name).Variant(fluidui.Outline).
			OnClick(func() { s.cancelSchema(c.ID) })).Gap(8).Align(fluidui.AlignCenter).NoShrink()
	}
	return fluidui.Button("Connect").ID(id).AccessibleName("Connect to " + c.Name).Icon("plug").NoShrink().OnClick(func() { s.connect(c.ID) })
}

// needs says whether a connection is open, and offers to open it if not.
func (s *screen) needs(c db.Connection) bool {
	if s.b.Connected(c.ID) {
		return true
	}
	s.toast(fluidui.ToastOptions{Title: "Connect to “" + c.Name + "” first.", ActionLabel: "Connect", OnAction: func() { s.connect(c.ID) }})
	return false
}

// notConnected stands in for what takes a connection to show.
func (s *screen) notConnected(id string, c db.Connection) fluidui.Element {
	return fluidui.FlexColumn(fluidui.Text("Not connected to “"+c.Name+"”.").Muted(), s.connectButton(id, c)).Center().Gap(12).Fluid().Grow(1)
}

// losing finds out what is lost when the sessions of these tabs end.
func (s *screen) losing(concerns func(tabID, connectionID string) bool, then func(lost []string)) {
	if !s.b.HasSessions(concerns) {
		then(nil)
		return
	}
	go func() {
		lost := s.b.Unfinished(concerns)
		s.post(func() { then(lost) })
	}()
}

// ending asks before do ends the sessions of these tabs, if that loses anything. drafts is what only the interface knows about.
func (s *screen) ending(title, action string, drafts []string, concerns func(tabID, connectionID string) bool, do func()) {
	s.losing(concerns, func(lost []string) {
		if lost = append(drafts, lost...); len(lost) == 0 {
			do()
		} else {
			s.askToLose(title, action, lost, do)
		}
	})
}

// askToLose does nothing while it is asking already, as shortcuts also work then.
func (s *screen) askToLose(title, action string, lost []string, do func()) {
	if _, asking := s.ui.Lookup(s.question); asking {
		return
	}
	s.confirm(title, "", action, do, lossList(lost)...)
	s.question = fmt.Sprintf("dialog%d", s.dialogs)
}

func lossList(lost []string) []fluidui.Element {
	if len(lost) == 0 {
		return nil
	}
	var lines []fluidui.Element
	for _, text := range lost {
		lines = append(lines, fluidui.Text(text).Fluid())
	}
	return []fluidui.Element{fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexColumn(lines...).Gap(8).Fluid().NoShrink()).
		Fluid().Height(fluidui.Px(float64(min(len(lost)*48, 260))))}
}

func (s *screen) changeSettings(change func(*store.Settings)) {
	before := s.settings
	change(&s.settings)
	if err := s.b.SaveSettings(s.settings); err != nil {
		s.settings = before
		s.fail(fmt.Errorf("Could not save the settings: %w", err))
	}
	s.applyLook()
	s.refresh()
}

// Drawing

// Dark enough for white text, apart from yellow.
var colors = map[string]color.NRGBA{
	"red": fluidui.RGB(0xc62a2f), "orange": fluidui.RGB(0xbd4b00), "yellow": fluidui.RGB(0xffc53d), "green": fluidui.RGB(0x18794e),
	"teal": fluidui.RGB(0x0c7792), "blue": fluidui.RGB(0x0b68cb), "purple": fluidui.RGB(0x793aaf), "pink": fluidui.RGB(0xb5267e),
}

var colorNames = []string{"red", "orange", "yellow", "green", "teal", "blue", "purple", "pink"}

// inkOn is readable on the colour of a connection.
func inkOn(name string) color.NRGBA {
	if name == "yellow" {
		return fluidui.RGB(0x1c1c1c)
	}
	return fluidui.RGB(0xffffff)
}

// emphasized says whether the colour of a connection should fill the window.
func emphasized(c db.Connection) bool {
	_, known := colors[c.Color]
	return c.Emphasize && known
}

// drawMark draws an icon on the colour of a connection, or alone if it has none.
func drawMark(r *fluidui.Renderer, b fluidui.Rect, icon lucide.Icon, c db.Connection, ink color.Color) {
	if fill, ok := colors[c.Color]; ok {
		r.Fill(b, 4, fill)
		b, ink = b.Inset(2), inkOn(c.Color)
	}
	_ = r.DrawIcon(b, icon, fluidui.IconOptions{Color: ink, StrokeWidth: 1.75}) // only an icon without paths fails
}

// drawStatus draws a dot 8 wide: full for an open connection, and a ring for a closed one, so that it takes no colour to tell.
func drawStatus(r *fluidui.Renderer, x, middle float64, status string) {
	dot := fluidui.Rect{X: x, Y: middle - 4, W: 8, H: 8}
	shade := 0
	if r.Theme.Dark {
		shade = 1
	}
	switch status {
	case "Connected":
		r.Fill(dot, 4, [2]color.NRGBA{fluidui.RGB(0x16a34a), fluidui.RGB(0x22c55e)}[shade])
	case "Connecting…":
		r.Fill(dot, 4, [2]color.NRGBA{fluidui.RGB(0xd97706), fluidui.RGB(0xf59e0b)}[shade])
	case "Connection failed":
		r.Border(dot, 4, 2, r.Theme.Destructive)
	default:
		r.Border(dot, 4, 1.5, r.Theme.MutedForeground)
	}
}

func mark(c db.Connection, icon lucide.Icon) fluidui.Element {
	return fluidui.NewCustom(func(r *fluidui.Renderer, b fluidui.Rect) { drawMark(r, b, icon, c, r.Theme.Foreground) }).
		Width(fluidui.Px(16)).Height(fluidui.Px(16)).NoShrink()
}

// drawText draws one line in the middle of b, cut off with an ellipsis where it does not fit. It returns the width used.
func drawText(r *fluidui.Renderer, b fluidui.Rect, text string, size float64, weight int, ink color.Color) float64 {
	text = shorten(text, func(t string) bool {
		w, _ := r.Measure(t, size, weight)
		return w <= b.W
	})
	w, h := r.Measure(text, size, weight)
	r.Text(fluidui.Rect{X: b.X, Y: b.Y + (b.H-h)/2, W: max(b.W, w), H: h}, text, size, weight, ink, false)
	return w
}

// shorten cuts text to the longest part that fits with an ellipsis after it. Line breaks become spaces.
func shorten(text string, fits func(string) bool) string {
	const most = 500 // far more than any width holds, so that huge values are not measured
	runes := []rune(text)
	cut := len(runes) > most
	runes = runes[:min(len(runes), most)]
	for i, r := range runes {
		if unicode.IsControl(r) {
			runes[i] = ' '
		}
	}
	if !cut && fits(string(runes)) {
		return string(runes)
	}
	low, high := 0, len(runes) // low fits
	for low < high {
		if middle := (low + high + 1) / 2; fits(string(runes[:middle]) + "…") {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return string(runes[:low]) + "…"
}

// iconButton shows only an icon. The label is its tooltip and its name for screen readers.
func iconButton(id, label string, icon lucide.Icon, onClick func()) fluidui.Element {
	return fluidui.NewButton(label, fluidui.ButtonProps{Variant: fluidui.Ghost, IconOnly: true, Icons: fluidui.IconSlots{Leading: icon}, OnClick: onClick}).
		ID(id).AccessibleName(label).WithTooltip(label).NoShrink()
}

func muted(text string) fluidui.Element { return fluidui.Text(text).FontSize(12).Muted() }

func spacer() fluidui.Element { return fluidui.FlexRow().Grow(1) }

// failure shows what went wrong in place of something, and a way to try again.
func (s *screen) failure(id, text string, retry func()) fluidui.Element {
	return fluidui.FlexColumn(
		s.problem(id+"-text", text),
		fluidui.Button("Try again").ID(id+"-retry").Variant(fluidui.Outline).OnClick(retry),
	).Gap(12).Padding(16).Align(fluidui.AlignStart).Fluid()
}

func loading(text string) fluidui.Element {
	return fluidui.FlexRow(fluidui.NewSpinner(), fluidui.Text(text).Muted()).Gap(8).Padding(16).Align(fluidui.AlignCenter)
}

// readOnly is text that can be selected and copied.
func readOnly(id, text string) fluidui.Element {
	lines := 0
	for line := range strings.SplitSeq(text, "\n") {
		lines += 1 + len(line)/90 // long lines wrap
	}
	e := fluidui.NewTextarea(fluidui.TextareaProps{Value: text}).ID(id).WithFontFamily(fluidui.MonospaceFont).FontSize(13).Fluid().
		Height(fluidui.Px(float64(min(max(lines, 1), 18))*20 + 18))
	e.Widget.ReadOnly = true
	return e
}

// problem is an error message. It can be copied, for looking it up.
func (s *screen) problem(id, text string) fluidui.Element {
	e := readOnly(id, text)
	if s.view != nil {
		e.Widget.Recolor = &fluidui.Recolor{Ink: s.view.Theme.Destructive}
	}
	return e
}

func (s *screen) copyText(text, said string) {
	if application.Get().Clipboard.SetText(text) {
		s.say(said)
	} else {
		s.fail(errors.New("The clipboard is not available."))
	}
}

type option struct{ value, label string }

func choice(id, value string, options []option, onChange func(string)) fluidui.Element {
	list := make([]fluidui.SelectOption, len(options))
	for i, o := range options {
		list[i] = fluidui.SelectOption{Value: o.value, Label: o.label}
	}
	return fluidui.NewSelect(fluidui.SelectProps{Value: value, Options: list, OnChange: onChange}).ID(id)
}

// textField is an input with a label above it.
func textField(id, label, value, placeholder string, onChange func(string)) fluidui.Element {
	return field(label, fluidui.NewInput(fluidui.InputProps{Value: value, Placeholder: placeholder, OnChange: onChange}).ID(id))
}

func field(label string, control fluidui.Element) fluidui.Element {
	return fluidui.NewField(fluidui.FieldProps{Label: label}, control.Fluid()).Fluid()
}

func checkbox(id, label string, checked bool, onChange func(bool), disabled ...bool) fluidui.Element {
	return fluidui.FlexRow(
		fluidui.NewCheckbox(fluidui.CheckboxProps{Checked: checked, OnChange: onChange, Disabled: len(disabled) > 0 && disabled[0]}).ID(id).AccessibleName(label),
		fluidui.NewLabel(label).For(id).Weight(400),
	).Gap(8).Align(fluidui.AlignCenter)
}

// suggestInput takes any text, and offers some in a menu.
func (s *screen) suggestInput(id, name, value string, options []string, onChange func(string)) fluidui.Element {
	var items []menuItem
	for _, o := range options {
		items = append(items, menuItem{label: o, do: func() {
			if w, ok := s.ui.Lookup(id); ok {
				w.Text = o
			}
			onChange(o)
		}})
	}
	return fluidui.FlexRow(
		fluidui.NewInput(fluidui.InputProps{Value: value, OnChange: onChange}).ID(id).AccessibleName(name).Grow(1).MinWidth(fluidui.Px(0)),
		dropdown("", fluidui.DropdownMenuProps{Variant: fluidui.Ghost, Disabled: len(items) == 0}, items).ID(id+"-options").Icon("chevron-down").AccessibleName("Suggestions for "+name).NoShrink(),
	).Align(fluidui.AlignCenter).Fluid()
}

// setText changes the text of a widget, and with it nothing else.
func (s *screen) setText(id, text string) {
	if w, ok := s.ui.Lookup(id); ok {
		w.Text = text
	}
}

func (s *screen) enable(id string, on bool) {
	if w, ok := s.ui.Lookup(id); ok {
		w.Disabled = !on
	}
}

//go:embed build/appicon.png
var iconFile []byte

// logoFile is the icon without its margins, at the size the sidebar shows it on a sharp screen. The toolkit makes
// large pictures jagged when it shrinks them.
//
//go:embed build/logo.png
var logoFile []byte

func bitmap(file []byte) (*fluidui.Bitmap, error) {
	picture, err := png.Decode(bytes.NewReader(file))
	if err != nil {
		return nil, err
	}
	return fluidui.NewBitmap(picture)
}
