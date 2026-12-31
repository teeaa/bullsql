package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/teeaa/wails-shared/menus"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// designer edits the structure of a table. It shows the SQL of the changes and runs exactly that.
type designer struct {
	*app
	id      string // of the container it fills
	tab     store.Tab
	applied func(name string)

	saved, def db.TableDef // keys and indexes hold the IDs of columns, see named
	ready      bool
	busy       bool
}

func newTable(schema, engine string) db.TableDef {
	return db.TableDef{Schema: schema, PrimaryKey: []string{"id"},
		Columns: []db.ColumnDef{{Name: "id", Type: engineOf(engine).designer.id, AutoInc: true}}}
}

// copyDef makes a copy that shares nothing. JSON also leaves out what only the database code knows, which Plan reads for itself.
func copyDef(def db.TableDef) db.TableDef {
	var out db.TableDef
	data, err := json.Marshal(def)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		panic(err) // it only holds text and lists
	}
	return out
}

// named returns a copy with names where the designer has the IDs of columns, which is what the database code takes.
func named(def db.TableDef) db.TableDef {
	out := copyDef(def)
	names := map[string]string{}
	for _, c := range out.Columns {
		names[c.ID] = c.Name
	}
	name := func(columns []string) {
		for i, id := range columns {
			columns[i] = names[id]
		}
	}
	name(out.PrimaryKey)
	for _, x := range out.Indexes {
		if x.Definition == "" {
			name(x.Columns)
		}
	}
	for _, k := range out.ForeignKeys {
		name(k.Columns)
	}
	return out
}

// removeColumn also takes a column out of keys and indexes, and drops the foreign keys that used it and the indexes that
// are left without columns.
func removeColumn(def *db.TableDef, id string) {
	is := func(other string) bool { return other == id }
	def.Columns = slices.DeleteFunc(def.Columns, func(c db.ColumnDef) bool { return is(c.ID) })
	def.PrimaryKey = slices.DeleteFunc(def.PrimaryKey, is)
	for i := range def.Indexes {
		def.Indexes[i].Columns = slices.DeleteFunc(def.Indexes[i].Columns, is)
	}
	def.Indexes = slices.DeleteFunc(def.Indexes, func(x db.IndexDef) bool { return x.Definition == "" && len(x.Columns) == 0 })
	def.ForeignKeys = slices.DeleteFunc(def.ForeignKeys, func(k db.ForeignKey) bool { return slices.ContainsFunc(k.Columns, is) })
}

func droppedColumns(saved, def db.TableDef) []string {
	var out []string
	for _, c := range saved.Columns {
		if c.Orig != "" && !slices.ContainsFunc(def.Columns, func(d db.ColumnDef) bool { return d.Orig == c.Orig }) {
			out = append(out, c.Orig)
		}
	}
	return out
}

// gone says whether nothing shows this designer any more, as its tab was closed or its connection was deleted or
// changed. Answers that arrive after that have nowhere to go.
func (d *designer) gone() bool {
	page, ok := d.pages[d.tab.ID].(*tableTab)
	return !ok || page.designer != d || engineOf(d.connection(d.tab.ConnectionID).Engine).designer == nil
}

func (d *designer) load() {
	take := func(def db.TableDef) {
		for i := range def.Columns {
			def.Columns[i].ID = def.Columns[i].Name
		}
		d.saved, d.def, d.ready = copyDef(def), copyDef(def), true
		d.build()
	}
	c := d.connection(d.tab.ConnectionID)
	if d.tab.Table == "" {
		take(newTable(d.tab.Schema, c.Engine))
		d.must(d.ui.Focus(d.id + "-name"))
		return
	}
	if !d.ready {
		d.fill(d.id, loading("Loading the structure…"))
	}
	go func() {
		def, err := d.b.TableDef(context.Background(), c.ID, d.tab.Schema, d.tab.Table)
		d.post(func() {
			if d.gone() {
				return
			}
			if err != nil {
				d.fill(d.id, d.failure(d.id, err.Error(), func() { d.post(d.load) }))
				return
			}
			take(*def)
		})
	}()
}

func (d *designer) build() {
	d.fill(d.id,
		fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexColumn().ID(d.id+"-form").Fluid().NoShrink()).ID(d.id+"-scroll").Fluid().Grow(1).MinHeight(fluidui.Px(0)),
		fluidui.NewSeparator(),
		buttons(
			fluidui.Button("Discard changes").ID(d.id+"-discard").Variant(fluidui.Outline).OnClick(func() {
				d.def = copyDef(d.saved)
				d.redraw()
			}),
			fluidui.Button("Review SQL").ID(d.id+"-review").OnClick(d.review),
		).Padding(8).NoShrink())
	d.draw()
}

// redraw follows a change that adds, removes or renames something. Typing does not need it.
func (d *designer) redraw() { d.post(d.draw) }

// unsaved says whether there are changes that were not applied.
func (d *designer) unsaved() bool { return d.ready && !reflect.DeepEqual(d.def, d.saved) }

func (d *designer) changed() {
	same := !d.unsaved()
	d.noteDrafts()
	d.enable(d.id+"-discard", !same && !d.busy)
	d.enable(d.id+"-review", !d.busy && (d.def.Orig == "" || !same))
}

func (d *designer) draw() {
	if _, ok := d.ui.Lookup(d.id + "-form"); !ok {
		return
	}
	name := textField(d.id+"-name", "Table name", d.def.Name, "", func(text string) {
		d.def.Name = text
		d.changed()
	}).Width(fluidui.Px(320))
	d.fill(d.id+"-form", fluidui.FlexColumn(name, d.columns(), fluidui.FlexColumn().ID(d.id+"-keys").Fluid().NoShrink()).Gap(28).Padding(16).Fluid().NoShrink())
	d.drawKeys()
	d.changed()
}

// drawKeys shows the indexes and foreign keys, which also show the names of columns.
func (d *designer) drawKeys() {
	if _, ok := d.ui.Lookup(d.id + "-keys"); ok {
		d.fill(d.id+"-keys", fluidui.FlexColumn(d.indexes(), d.foreignKeys()).Gap(28).Fluid().NoShrink())
	}
}

func (d *designer) section(title, add string, head fluidui.Element, rows []fluidui.Element, onAdd func()) fluidui.Element {
	parts := []fluidui.Element{fluidui.Text(title).FontSize(16).Weight(600)}
	if len(rows) > 0 {
		parts = append(append(parts, head), rows...)
	}
	parts = append(parts, fluidui.Button(add).ID(d.id+"-"+strings.ReplaceAll(add, " ", "-")).Icon("plus").Variant(fluidui.Outline).OnClick(func() {
		onAdd()
		d.redraw()
	}).AlignSelf(fluidui.AlignStart))
	return fluidui.FlexColumn(parts...).Gap(6).Fluid().NoShrink()
}

// tableRow lines up cells with those above. A width of 0 shares what is left.
func tableRow(widths []float64, cells ...fluidui.Element) fluidui.Element {
	for i, w := range widths {
		if w == 0 {
			cells[i] = fluidui.FlexRow(cells[i]).Align(fluidui.AlignCenter).Grow(1).Basis(fluidui.Px(0)).MinWidth(fluidui.Px(0))
		} else {
			cells[i] = fluidui.FlexRow(cells[i]).Align(fluidui.AlignCenter).Width(fluidui.Px(w)).NoShrink()
		}
	}
	return fluidui.FlexRow(cells...).Gap(8).Align(fluidui.AlignCenter).Fluid().MaxWidth(fluidui.Px(1024)).NoShrink()
}

func heads(widths []float64, names ...string) fluidui.Element {
	var cells []fluidui.Element
	for _, name := range names {
		cells = append(cells, muted(name).Weight(500))
	}
	return tableRow(widths, cells...)
}

func (d *designer) input(id, name, value string, disabled bool, onChange func(string)) fluidui.Element {
	return fluidui.NewInput(fluidui.InputProps{Value: value, Disabled: disabled, OnChange: func(text string) {
		onChange(text)
		d.changed()
	}}).ID(id).AccessibleName(name).Fluid()
}

func (d *designer) tick(id, name string, on, disabled bool, onChange func(bool)) fluidui.Element {
	return fluidui.NewCheckbox(fluidui.CheckboxProps{Checked: on, Disabled: disabled, OnChange: func(on bool) {
		onChange(on)
		d.redraw() // one tick can change another
	}}).ID(id).AccessibleName(name)
}

func (d *designer) remove(id, name string, do func()) fluidui.Element {
	return iconButton(id, name, lucide.Trash, func() {
		do()
		d.redraw()
	})
}

func (d *designer) columns() fluidui.Element {
	engine := engineOf(d.connection(d.tab.ConnectionID).Engine).designer
	widths := []float64{0, 0, 0, 64, 80, 104, 56}
	var rows []fluidui.Element
	for i := range d.def.Columns {
		c := &d.def.Columns[i]
		id, label, locked := fmt.Sprintf("%s-column%d", d.id, i), columnLabel(i, *c), c.Locked != ""
		kind := d.suggestInput(id+"-type", "Type of "+label, c.Type, engine.types, func(text string) {
			c.Type = text
			d.changed()
		})
		if locked {
			kind = d.input(id+"-type", "Type of "+label, c.Type, true, func(string) {})
		}
		last := []fluidui.Element{d.remove(id+"-remove", "Remove "+label, func() { removeColumn(&d.def, c.ID) })}
		if locked {
			last = append(last, fluidui.NewIcon(lucide.Lock, fluidui.IconOptions{}).Size(14, 14).AccessibleName(c.Locked).WithTooltip(c.Locked))
		}
		rows = append(rows, tableRow(widths,
			d.input(id+"-name", "Column name", c.Name, false, func(text string) {
				c.Name = text
				d.post(d.drawKeys)
			}),
			kind,
			d.input(id+"-default", "Default of "+label, c.Default, locked, func(text string) { c.Default = text }),
			d.tick(id+"-nullable", label+" is nullable", c.Nullable && !c.AutoInc, locked || c.AutoInc, func(on bool) { c.Nullable = on }),
			d.tick(id+"-key", label+" is in the primary key", slices.Contains(d.def.PrimaryKey, c.ID), false, func(on bool) {
				if on {
					d.def.PrimaryKey = append(d.def.PrimaryKey, c.ID)
					c.Nullable = false
				} else {
					d.def.PrimaryKey = slices.DeleteFunc(d.def.PrimaryKey, func(n string) bool { return n == c.ID })
				}
			}),
			d.tick(id+"-auto", label+" is auto-increment", c.AutoInc, locked, func(on bool) {
				if c.AutoInc = on; on {
					c.Default, c.Nullable = "", false
				}
			}),
			fluidui.FlexRow(last...).Gap(4).Align(fluidui.AlignCenter)))
	}
	return d.section("Columns", "Add column", heads(widths, "Name", "Type", "Default (SQL)", "Nullable", "Primary key", "Auto-increment", ""), rows, func() {
		d.def.Columns = append(d.def.Columns, db.ColumnDef{ID: rand.Text(), Type: engine.text, Nullable: true})
	})
}

// columnPicker picks columns in the order they are clicked, which is their order in the key.
func (d *designer) columnPicker(id, label string, options []option, value *[]string) fluidui.Element {
	labels := map[string]string{}
	text := func() string {
		var out []string
		for _, v := range *value {
			out = append(out, cmp.Or(labels[v], v))
		}
		return cmp.Or(strings.Join(out, ", "), "Choose columns")
	}
	var items []menuItem
	for _, o := range options {
		labels[o.value] = o.label
		items = append(items, menuItem{Label: o.label, Kind: fluidui.MenuCheckbox, Checked: slices.Contains(*value, o.value), Do: func() {
			if i := slices.Index(*value, o.value); i >= 0 {
				*value = slices.Delete(*value, i, i+1)
			} else {
				*value = append(*value, o.value)
			}
			d.setText(id, text())
			d.changed()
		}})
	}
	return menus.Dropdown(text(), fluidui.DropdownMenuProps{Variant: fluidui.Outline, Disabled: len(items) == 0}, items).ID(id).AccessibleName(label).Fluid()
}

func columnLabel(i int, c db.ColumnDef) string { return cmp.Or(c.Name, fmt.Sprintf("column %d", i+1)) }

func (d *designer) columnOptions() []option {
	var out []option
	for i, c := range d.def.Columns {
		out = append(out, option{c.ID, columnLabel(i, c)})
	}
	return out
}

func (d *designer) indexes() fluidui.Element {
	engine := engineOf(d.connection(d.tab.ConnectionID).Engine).designer
	widths := []float64{0, 0, 64, 36}
	var rows []fluidui.Element
	for i := range d.def.Indexes {
		x := &d.def.Indexes[i]
		id := fmt.Sprintf("%s-index%d", d.id, i)
		columns := d.columnPicker(id+"-columns", "Index columns", d.columnOptions(), &x.Columns)
		if x.Definition != "" {
			columns = muted(x.Definition).WithFontFamily(fluidui.MonospaceFont).Truncate().WithTooltip(x.Definition).Grow(1).MinWidth(fluidui.Px(0))
		}
		rows = append(rows, tableRow(widths,
			d.input(id+"-name", "Index name", x.Name, x.Definition != "" || x.Constraint && engine.unnamedConstraints, func(text string) { x.Name = text }).Placeholder("Named automatically"),
			columns,
			d.tick(id+"-unique", "Unique", x.Unique, x.Definition != "" || x.Constraint, func(on bool) { x.Unique = on }),
			d.remove(id+"-remove", strings.TrimSpace("Remove index "+x.Name), func() { d.def.Indexes = slices.Delete(d.def.Indexes, i, i+1) })))
	}
	return d.section("Indexes", "Add index", heads(widths, "Name", "Columns", "Unique", ""), rows, func() {
		d.def.Indexes = append(d.def.Indexes, db.IndexDef{})
	})
}

func (d *designer) foreignKeys() fluidui.Element {
	c := d.connection(d.tab.ConnectionID)
	own := d.tab.Schema // as keys to tables next to this one have it
	if engineOf(c.Engine).schemas == "none" {
		own = ""
	}
	find := func(k *db.ForeignKey) *db.Table {
		schema := k.RefSchema
		if schema == "" {
			schema = d.tab.Schema
		}
		for _, s := range d.known(c.ID) {
			for _, t := range s.Tables {
				if s.Name == schema && t.Name == k.RefTable {
					return &t
				}
			}
		}
		return nil
	}
	var tables []string
	for _, s := range d.known(c.ID) {
		for _, t := range s.Tables {
			if s.Name == d.tab.Schema && !t.View {
				tables = append(tables, t.Name)
			}
		}
	}
	actions := func(now string) []option {
		var out []option
		for _, a := range engineOf(c.Engine).designer.keyActions {
			out = append(out, option{a, a})
		}
		if !slices.Contains(out, option{now, now}) { // whatever the table has now
			out = append(out, option{now, now})
		}
		return out
	}
	widths := []float64{0, 0, 0, 130, 130, 36}
	var rows []fluidui.Element
	for i := range d.def.ForeignKeys {
		k := &d.def.ForeignKeys[i]
		id := fmt.Sprintf("%s-key%d", d.id, i)
		schema := k.RefSchema
		targets := func() fluidui.Element {
			var options []option
			if t := find(k); t != nil {
				for _, c := range t.Columns {
					options = append(options, option{c.Name, c.Name})
				}
			} else {
				for _, name := range k.RefColumns {
					options = append(options, option{name, name})
				}
			}
			return d.columnPicker(id+"-targets", "Referenced columns", options, &k.RefColumns)
		}
		rows = append(rows, tableRow(widths,
			d.columnPicker(id+"-columns", "Foreign key columns", d.columnOptions(), &k.Columns),
			d.suggestInput(id+"-table", "Referenced table", k.RefTable, tables, func(text string) {
				k.RefSchema, k.RefTable, k.RefColumns = schema, text, nil
				if slices.Contains(tables, text) {
					k.RefSchema = own
				}
				if t := find(k); t != nil {
					for _, c := range t.Columns {
						if c.PK {
							k.RefColumns = append(k.RefColumns, c.Name)
						}
					}
				}
				d.must(d.ui.RemoveTree(id + "-targets"))
				d.must(d.ui.AddChildTree(id+"-target", targets()))
				d.changed()
			}),
			fluidui.FlexRow(targets()).ID(id+"-target").Fluid(),
			choice(id+"-delete", k.OnDelete, actions(k.OnDelete), func(a string) { k.OnDelete = a; d.changed() }).AccessibleName("When deleted").Fluid(),
			choice(id+"-update", k.OnUpdate, actions(k.OnUpdate), func(a string) { k.OnUpdate = a; d.changed() }).AccessibleName("When updated").Fluid(),
			d.remove(id+"-remove", "Remove foreign key", func() { d.def.ForeignKeys = slices.Delete(d.def.ForeignKeys, i, i+1) })))
	}
	return d.section("Foreign keys", "Add foreign key", heads(widths, "Columns", "Refers to table", "Referenced columns", "When deleted", "When updated", ""), rows, func() {
		d.def.ForeignKeys = append(d.def.ForeignKeys, db.ForeignKey{RefSchema: own, OnUpdate: "NO ACTION", OnDelete: "NO ACTION"})
	})
}

func (d *designer) review() {
	d.busy = true
	d.changed()
	want := named(d.def)
	go func() {
		sql, err := d.b.PlanTable(context.Background(), d.tab.ConnectionID, want)
		d.post(func() {
			d.busy = false
			d.changed()
			switch {
			case d.gone():
			case err != nil:
				d.fail(err)
			case len(sql) == 0:
				d.say("There is nothing to change.")
			default:
				d.plan(want, sql)
			}
		})
	}()
}

// plan shows the SQL, and runs it as it is.
func (d *designer) plan(want db.TableDef, sql []string) {
	c := d.connection(d.tab.ConnectionID)
	dropped := droppedColumns(d.saved, want)
	script := strings.Join(sql, ";\n") + ";"
	title, action, said := "Create "+want.Name, "Create table", "Created "+want.Name
	if want.Orig != "" {
		title, action, said = "Change "+want.Orig, "Change table", "Changed "+want.Name
	}
	busy, problem := false, ""
	var redraw func()
	redraw = d.dialog(dialogOptions{title: title, description: "This SQL will run on " + c.Name + ".", width: 672, busy: func() bool { return busy }}, func(id string, closeDialog func()) []fluidui.Element {
		apply := func() {
			busy, problem = true, ""
			redraw()
			go func() {
				err := d.b.ApplyTable(context.Background(), c.ID, sql)
				d.post(func() {
					if busy = false; err != nil {
						problem = err.Error()
						redraw()
						return
					}
					closeDialog()
					d.say(said)
					if d.gone() {
						d.loadSchema(c.ID)
						return
					}
					d.tab.Table = want.Name
					d.applied(want.Name)
					d.load()
				})
			}()
		}
		var out []fluidui.Element
		variant := fluidui.Default
		if len(dropped) > 0 {
			variant = fluidui.Destructive
			columns := "column "
			if len(dropped) > 1 {
				columns = "columns "
			}
			out = append(out, fluidui.Text("This permanently deletes the data in "+columns+strings.Join(dropped, ", ")+".").Tone(fluidui.ToneDestructive).Fluid())
		}
		out = append(out, d.readOnly(id+"-sql", script).WithSyntax("sql"))
		if problem != "" {
			out = append(out, d.problem(id+"-problem", problem))
		}
		return append(out, buttons(
			fluidui.Button("Open in a query tab").ID(id+"-open").Variant(fluidui.Outline).Disabled(busy).OnClick(func() {
				closeDialog()
				d.openQuery(c.ID, script)
			}),
			fluidui.Button(action).ID(id+"-apply").Variant(variant).Disabled(busy).OnClick(apply),
		))
	})
}
