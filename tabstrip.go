package main

import (
	"math"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
)

const stripHeight = 36

// tabStrip is a row of tabs with a button after them that adds one. If they do not fit, the wheel moves them sideways,
// and on the right there are arrows and the button.
type tabStrip struct {
	*screen
	id       string
	tab      string // what the IDs of its tabs start with
	label    string
	addLabel string
	add      func()
	wheel    *fluidui.PanZoom
	tabs     []stripTab
	renaming string // the key of the tab whose name is an input
	selected string // the ID of a tab
	edge     string // the ID of what should be in view to the right of it
	revealed string // the selected tab that was scrolled into view
}

// stripTab is a tab in a tabStrip.
type stripTab struct {
	key, label, tip string
	paint           func(*fluidui.Renderer, fluidui.Rect)
	row             func(name, closeButton fluidui.Element, renaming bool) []fluidui.Element // lays the two out
	choose, close   func()
	rename          func(label string) // nil if it cannot be renamed
}

// closeAt takes a tab out of a list. If it was the selected one, its neighbour is selected.
func closeAt[T any](tabs []T, at int, selected string, key func(T) string) (left []T, next string) {
	closed := key(tabs[at])
	left = slices.Delete(tabs, at, at+1)
	if closed != selected {
		return left, selected
	}
	if len(left) == 0 {
		return left, ""
	}
	return left, key(left[min(at, len(left)-1)])
}

func (t *tabStrip) build() fluidui.Element {
	// The scrollbar would cover the tabs, so the scroll area is taller than the strip, which cuts it off.
	area := fluidui.NewScrollArea(fluidui.ScrollAreaProps{}).ID(t.id + "-scroll").
		WithFlex(fluidui.FlexStyle{Height: fluidui.Px(stripHeight + 20), Grow: 1, MinWidth: fluidui.Px(0), Basis: fluidui.Px(0)})
	// A scroll area cannot turn the wheel of a mouse sideways. PanZoom is the only widget that gets the wheel when the
	// pointer is on a button inside it, so it is here for that alone.
	wheel := fluidui.NewPanZoom(fluidui.PanZoomOptions{Background: fluidui.FlowBackgroundNone, MinZoom: 0.001, MaxZoom: 1000, OnViewportChange: t.wheeled}).
		ID(t.id + "-wheel").Into(&t.wheel).
		WithFlex(fluidui.FlexStyle{Height: fluidui.Percent(100), Grow: 1, MinWidth: fluidui.Px(0), Basis: fluidui.Px(0)})
	wheel.Widget.OnPointer, wheel.Widget.CursorOverride = nil, nil // no dragging
	wheel.Children = append(wheel.Children, fluidui.FlexRow(area).Fill().Align(fluidui.AlignStart))
	arrows := fluidui.FlexRow(
		iconButton(t.id+"-left", "Scroll tabs left", lucide.ChevronLeft, func() { t.page(-1) }),
		iconButton(t.id+"-right", "Scroll tabs right", lucide.ChevronRight, func() { t.page(1) }),
		t.addButton("-add-fixed"),
	).ID(t.id + "-arrows").NoShrink()
	arrows.Widget.Hidden = true
	strip := fluidui.FlexRow(wheel, arrows, fluidui.NewCustomElement(t, fluidui.CustomElementOptions{})).
		ID(t.id).Height(fluidui.Px(stripHeight)).Align(fluidui.AlignCenter)
	strip.Widget.LayoutGroup = &fluidui.Transition{} // no animation, as Reveal would go by a size that still changes
	return strip
}

func (t *tabStrip) addButton(suffix string) fluidui.Element {
	return iconButton(t.id+suffix, t.addLabel, lucide.Plus, t.add)
}

// set replaces the tabs, and scrolls to the selected one if that is another one than before.
func (t *tabStrip) set(selected string, tabs []stripTab) {
	if t.renaming != "" && !slices.EqualFunc(t.tabs, tabs, func(a, b stripTab) bool { return a.key == b.key }) {
		// A tab opened or closed, perhaps this one, as shortcuts also work now. Leaving the input saves the name.
		if t.ui.Focused() == "rename-"+t.tab {
			t.ui.Blur()
		}
		t.renaming = ""
	}
	t.selected, t.edge, t.tabs = t.tab+"-"+selected, "close-"+t.tab+"-"+selected, tabs
	t.draw()
}

func (t *tabStrip) draw() {
	input := "rename-" + t.tab
	if _, typing := t.ui.Lookup(input); typing && t.renaming != "" {
		return // drawing it again would lose what was typed
	}
	var row []fluidui.Element
	for _, tab := range t.tabs {
		id, renaming := t.tab+"-"+tab.key, tab.key == t.renaming
		var name fluidui.Element
		if renaming {
			name = t.renameInput(input, tab)
		} else {
			name = t.tabButton(id, tab)
		}
		row = append(row, tab.row(name, iconButton("close-"+id, "Close "+tab.label, lucide.X, tab.close), renaming)...)
	}
	add := t.addButton("-add")
	if arrows, ok := t.ui.Lookup(t.id + "-arrows"); ok {
		add.Widget.Hidden = !arrows.Hidden
	}
	content := fluidui.FlexRow(append(row, add)...).Height(fluidui.Px(stripHeight)).Align(fluidui.AlignCenter).NoShrink()
	content.Widget.Accessibility = &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityTabList, Label: &t.label}
	t.swap(t.id+"-scroll", content)
	if t.renaming != "" {
		t.must(t.ui.Focus(input))
		if w, ok := t.ui.Lookup(input); ok {
			t.must(t.ui.SetSelection(input, 0, len([]rune(w.Text))))
		}
	}
}

// tabButton is a tab of its own drawing. F2 or a double click renames it, Delete closes it, and arrows move to its
// neighbours without opening them, because showing a tab can open a connection.
func (t *tabStrip) tabButton(id string, tab stripTab) fluidui.Element {
	selected := id == t.selected
	rename := func() {
		if tab.rename != nil {
			t.renaming = tab.key
			t.post(t.draw)
		}
	}
	e := fluidui.Button(tab.label).ID(id).Variant(fluidui.Ghost).Height(fluidui.Percent(100)).WithTooltip(tab.tip).OnClick(func() {
		if t.clicks.is(id) {
			rename()
		} else if !selected {
			tab.choose()
		}
	})
	e.Widget.Accessibility = &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityTab, Label: &tab.label}
	e.Widget.Checked = selected
	e.Widget.PaintControl = func(r *fluidui.Renderer, w *fluidui.Widget, state fluidui.ControlState) bool {
		if state.Hovered && !selected {
			r.Fill(w.Bounds, 0, r.Theme.SidebarAccent)
		}
		tab.paint(r, w.Bounds)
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
			tab.close()
		case fluidui.KeyLeft, fluidui.KeyRight, fluidui.KeyHome, fluidui.KeyEnd:
			t.moveFocus(tab.key, key)
		default:
			return false
		}
		return true
	}
	return e
}

// moveFocus goes from one tab to another.
func (t *tabStrip) moveFocus(from string, key fluidui.Key) {
	at, last := slices.IndexFunc(t.tabs, func(tab stripTab) bool { return tab.key == from }), len(t.tabs)-1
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
	t.must(t.ui.Focus(t.tab + "-" + t.tabs[at].key))
}

// renameInput replaces a label while it is renamed. Enter or leaving it saves, Escape does not.
func (t *tabStrip) renameInput(id string, tab stripTab) fluidui.Element {
	next, finished := tab.label, false
	finish := func(label string) {
		if finished {
			return
		}
		finished, t.renaming = true, ""
		if label != tab.label {
			tab.rename(label)
		} else {
			t.post(t.draw)
		}
	}
	e := fluidui.NewInput(fluidui.InputProps{Value: tab.label, OnChange: func(text string) { next = text }}).ID(id).
		AccessibleName("New name for "+tab.label).Height(fluidui.Px(26)).Grow(1).MinWidth(fluidui.Px(80)).Margin(0, 4)
	save := func() {
		if next = strings.TrimSpace(next); next == "" {
			next = tab.label
		}
		finish(next)
	}
	e.Widget.OnKey = func(key fluidui.Key, _ fluidui.Modifiers) bool {
		switch key {
		case fluidui.KeyEnter:
			save()
		case fluidui.KeyEscape:
			finish(tab.label)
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

// wheeled scrolls by what the wheel did to the viewport: a trackpad moves it and the wheel of a mouse zooms it.
func (t *tabStrip) wheeled(v flow.Viewport) {
	by := -v.X
	if v.Zoom != 1 {
		by = math.Log(v.Zoom) / math.Log(flow.WheelZoom(1, 1))
	} else if math.Abs(v.Y) > math.Abs(v.X) {
		by = -v.Y
	}
	if by == 0 {
		return // this is the reset below
	}
	t.wheel.SetViewport(flow.Viewport{Zoom: 1})
	if w, ok := t.ui.Lookup(t.id + "-scroll"); ok {
		t.must(t.ui.ScrollTo(w.ID, w.ScrollX+by, 0))
	}
}

// page scrolls by most of the width, so that a tab from before stays in view.
func (t *tabStrip) page(direction float64) {
	if w, ok := t.ui.Lookup(t.id + "-scroll"); ok {
		t.must(t.ui.ScrollToSmooth(w.ID, w.ScrollX+direction*w.Bounds.W*0.75, 0))
	}
}

// Layout runs after the strip got its size, which is when it is known whether the tabs fit. As a custom element the
// strip draws nothing.
func (t *tabStrip) Layout(fluidui.ElementSize) {
	if t.ui == nil {
		return
	}
	strip, _ := t.ui.Bounds(t.id)
	tabs, _ := t.ui.Bounds(t.id + "-scroll-body")
	arrows, ok := t.ui.Lookup(t.id + "-arrows")
	needed := tabs.W
	if ok && !arrows.Hidden { // the button among the tabs is hidden, but has to fit again before the arrows go
		add, _ := t.ui.Bounds(t.id + "-add-fixed")
		needed += add.W
	}
	if fits := needed <= strip.W; ok && fits != arrows.Hidden {
		t.revealed = "" // the arrows can cover the selected tab
		t.post(func() {
			t.show(t.id+"-arrows", !fits)
			t.show(t.id+"-add", fits)
			from, to := t.id+"-add", t.id+"-add-fixed"
			if fits {
				from, to = to, from
			}
			if t.ui.Focused() == from {
				t.ui.RestoreFocus(to)
			}
		})
	} else if t.revealed != t.selected {
		t.revealed = t.selected
		t.post(func() {
			t.ui.Reveal(t.edge)
			t.ui.Reveal(t.selected)
		})
	}
}

func (t *tabStrip) Measure(fluidui.ElementConstraints) fluidui.ElementSize {
	return fluidui.ElementSize{}
}

func (t *tabStrip) Paint(*fluidui.Renderer, fluidui.CustomPaintContext) {}
