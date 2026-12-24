package main

import (
	"context"

	"github.com/dustin/go-humanize"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// tableTab shows the rows of a table, and its structure where that can change.
type tableTab struct {
	*app
	tab      store.Tab
	view     string // data or structure
	designer *designer

	grid    *grid
	err     string
	busy    bool
	request int // the latest one; the answers to older ones are dropped
	page    int
	orderBy string
	desc    bool
	size    int // rows per page, as last loaded
}

func newTableTab(a *app, t store.Tab) *tableTab {
	b := &tableTab{app: a, tab: t, view: "data"}
	if t.Table == "" {
		b.view = "structure"
	}
	return b
}

func (t *tableTab) build() fluidui.Element {
	id := t.tab.ID
	part := func(name string) fluidui.Element {
		return fluidui.FlexColumn().ID(name + "-" + id).Fluid().Grow(1).MinHeight(fluidui.Px(0))
	}
	return fluidui.FlexColumn(fluidui.FlexColumn().ID("views-"+id).Fluid().NoShrink(), part("data"), part("structure"))
}

func (t *tableTab) started() {
	if t.tab.Table != "" {
		t.load()
	}
	t.refresh()
}

// editable says whether the designer can show this table.
func (t *tableTab) editable(c db.Connection) bool {
	if engineOf(c.Engine).designer == nil {
		return false
	}
	for _, s := range t.known(c.ID) {
		for _, table := range s.Tables {
			if s.Name == t.tab.Schema && table.Name == t.tab.Table {
				return !table.View
			}
		}
	}
	return true
}

func (t *tableTab) refresh() {
	id, c := t.tab.ID, t.connection(t.tab.ConnectionID)
	if c.ID == "" {
		t.show("structure-"+id, false)
		t.show("views-"+id, false)
		t.show("data-"+id, true)
		t.fill("data-"+id, fluidui.FlexColumn(fluidui.Text("The connection of this tab was deleted.").Muted()).Padding(16))
		return
	}
	editable := t.editable(c)
	views := t.tab.Table != "" && editable
	t.show("views-"+id, views)
	if views {
		t.fill("views-"+id, fluidui.FlexRow(fluidui.NewTabs(fluidui.TabsProps{
			Items: []fluidui.TabItem{{Value: "data", Text: "Data"}, {Value: "structure", Text: "Structure"}}, Value: t.view,
			OnChange: func(view string) {
				t.view = view
				t.app.screen.refresh()
			},
		}).ID("view-"+id)).Padding(5, 8).Fluid(), fluidui.NewSeparator())
	}
	t.show("data-"+id, t.view == "data")
	t.show("structure-"+id, t.view == "structure" && editable)
	if t.view == "structure" && editable && t.designer == nil { // from then on it stays, with the changes not applied yet
		t.designer = &designer{app: t.app, id: "structure-" + id, tab: t.tab, applied: t.applied}
		t.designer.load()
	}
	if t.tab.Table != "" {
		if t.size != t.settings.PageSize && t.request > 0 {
			t.page = 0
			t.load()
			return
		}
		t.drawData()
	}
}

// applied follows a change the designer made. A new or renamed table has another name.
func (t *tableTab) applied(name string) {
	t.tab.Table = name
	t.updateTab(t.tab.ID, func(tab *store.Tab) { tab.Table = name })
	t.page = 0
	t.load()
	t.loadSchema(t.tab.ConnectionID)
}

func (t *tableTab) closed() {
	t.request++
	go t.b.CloseTab(t.tab.ID)
}

func (t *tableTab) load() {
	t.request++
	request := t.request
	t.busy = true
	t.size = t.settings.PageSize
	req := db.BrowseRequest{Schema: t.tab.Schema, Table: t.tab.Table, OrderBy: t.orderBy, Desc: t.desc, Limit: t.size, Offset: t.page * t.size}
	t.drawData()
	go func() {
		result, err := t.b.Browse(context.Background(), t.tab.ID, t.tab.ConnectionID, req)
		t.post(func() {
			if request != t.request {
				if err == nil {
					t.b.ReleaseResults([]string{result.ID})
				}
				return
			}
			t.busy, t.err = false, ""
			if err != nil {
				t.err = err.Error()
			} else {
				old := t.grid
				t.grid = newGrid(t.screen, "grid-"+t.tab.ID, t.tab.Table, result)
				t.grid.firstRow, t.grid.sort, t.grid.desc, t.grid.controls = req.Offset+1, req.OrderBy, req.Desc, t.controls
				if t.paged() {
					t.grid.onSort = t.sortBy
				}
				if old != nil {
					t.grid.resized = old.resized
					t.b.ReleaseResults([]string{old.result.ID})
				}
			}
			t.drawData()
		})
	}()
}

func (t *tableTab) paged() bool {
	return !engineOf(t.connection(t.tab.ConnectionID).Engine).unpaged
}

// sortBy sorts up on the first click, down on the second, and goes back to the default order on the third.
func (t *tableTab) sortBy(column string) {
	switch {
	case t.orderBy != column:
		t.orderBy, t.desc = column, false
	case t.desc:
		t.orderBy, t.desc = "", false
	default:
		t.desc = true
	}
	t.page = 0
	t.post(t.load)
}

func (t *tableTab) turn(by int) func() {
	return func() {
		t.page += by
		t.post(t.load)
	}
}

func (t *tableTab) controls() []fluidui.Element {
	id := t.tab.ID
	refresh := iconButton("reload-"+id, "Refresh", lucide.RefreshCw, func() { t.post(t.load) }).Disabled(t.busy)
	if t.busy {
		refresh = fluidui.FlexRow(fluidui.NewSpinner()).Center().Size(28, 28).NoShrink()
	}
	out := []fluidui.Element{refresh}
	if t.paged() && t.size > 0 {
		out = append(out,
			iconButton("back-"+id, "Previous page", lucide.ChevronLeft, t.turn(-1)).Disabled(t.busy || t.page == 0),
			fluidui.Text("Page "+humanize.Comma(int64(t.page+1))).FontSize(12).NoShrink(),
			iconButton("on-"+id, "Next page", lucide.ChevronRight, t.turn(1)).Disabled(t.busy || !t.grid.result.Truncated))
	}
	return out
}

func (t *tableTab) drawData() {
	id := "data-" + t.tab.ID
	switch {
	case t.err != "":
		t.fill(id, t.failure("table-"+t.tab.ID, t.err, func() { t.post(t.load) }))
	case t.grid == nil:
		t.fill(id, loading("Loading "+t.tab.Table+"…"))
	default:
		t.fill(id, t.grid.build(), t.messages("messages-"+t.tab.ID, []message{{text: summary(t.grid.result)}}, false))
		t.grid.drawTools()
	}
}
