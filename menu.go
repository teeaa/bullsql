package main

import (
	"github.com/teeaa/wails-shared/menus"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// menuItem is a row of a menu. One without a label is a separator.
type menuItem = menus.Item

// contextMenu asks for its items each time it opens, with the place that was clicked in the window. The caller has to
// give it a size: from its basis of 0 it can grow, while by itself it would squeeze what is beside it.
func (s *screen) contextMenu(id string, at func(x, y float64) []menuItem, content fluidui.Element) fluidui.Element {
	return menus.Context(content, at).ID(id).Basis(fluidui.Px(0)).WithTabStop(func() bool { return false })
}
