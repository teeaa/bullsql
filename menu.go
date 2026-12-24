package main

import (
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// menuItem is a row of a menu. One without a label is a separator.
type menuItem struct {
	label    string
	do       func()
	icons    fluidui.IconSlots
	shortcut string
	disabled bool
	danger   bool
	kind     fluidui.MenuItemKind // checkbox or radio, for checked
	checked  bool
	children []menuItem
}

// menuOptions turns items into what the toolkit shows, and a function that does the chosen one.
func menuOptions(items []menuItem) ([]fluidui.SelectOption, func(value string)) {
	var actions []func()
	var convert func(items []menuItem) []fluidui.SelectOption
	convert = func(items []menuItem) []fluidui.SelectOption {
		var out []fluidui.SelectOption
		for _, item := range items {
			o := fluidui.SelectOption{Value: strconv.Itoa(len(actions)), Label: item.label, Icons: item.icons, Shortcut: item.shortcut,
				Disabled: item.disabled, Kind: item.kind, Checked: item.checked}
			actions = append(actions, item.do)
			if item.label == "" {
				o.Kind = fluidui.MenuSeparator
			}
			if item.kind == fluidui.MenuRadio {
				o.Group = "choice"
			}
			if item.danger {
				o.Variant = fluidui.Destructive
			}
			o.Children = convert(item.children)
			out = append(out, o)
		}
		return out
	}
	options := convert(items)
	return options, func(value string) {
		if i, err := strconv.Atoi(value); err == nil && i < len(actions) && actions[i] != nil {
			actions[i]()
		}
	}
}

// contextMenu asks for its items each time it opens, with the place that was clicked in the window.
func (s *screen) contextMenu(id string, at func(x, y float64) []menuItem, content fluidui.Element) fluidui.Element {
	act := func(string) {}
	e := fluidui.NewContextMenu(fluidui.ContextMenuProps{
		OnAction: func(value string) { act(value) },
		OnChange: func(change fluidui.MenuChange) { act(change.Value) },
	}, fluidui.FlexColumn(content).Fluid().Grow(1).MinHeight(fluidui.Px(0))). // a custom element right inside has no width
											ID(id).Direction(fluidui.Column).WithTabStop(func() bool { return false })
	e.Widget.OptionsAt = func(x, y float64) []fluidui.SelectOption {
		var options []fluidui.SelectOption
		options, act = menuOptions(at(x, y))
		return options
	}
	return e
}

func dropdown(label string, props fluidui.DropdownMenuProps, items []menuItem) fluidui.Element {
	options, act := menuOptions(items)
	props.Options = options
	props.OnAction = act
	props.OnChange = func(change fluidui.MenuChange) { act(change.Value) }
	return fluidui.NewDropdownMenu(label, props)
}
