package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/teeaa/wails-shared/about"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// Connections

var tlsModes = []option{{"disable", "Off"}, {"prefer", "Use if available"}, {"require", "Required, any certificate"}, {"verify-full", "Required, verified certificate"}}

// missing names the first field that has to be filled in.
func missing(c db.Connection) string {
	switch engineOf(c.Engine).form {
	case "server":
		if c.Host == "" {
			return "Fill in the host."
		}
		if strings.Contains(c.Host, "@") { // it would be saved as plain text
			return "Remove the user and password from the host, and write them in their own fields."
		}
		if c.Port < 1 || c.Port > 65535 {
			return "The port has to be a number from 1 to 65535."
		}
	case "file":
		if c.File == "" {
			return "Choose a file first."
		}
	case "aws":
		if c.Region == "" && c.Profile == "" {
			return "Fill in the region, or a profile that has one."
		}
	}
	return ""
}

// editConnection edits a saved connection, or adds one if it has no ID.
func (s *screen) editConnection(c db.Connection) {
	var password *string // nil keeps the saved one
	saved := ""          // only read to show it
	title := "Edit connection"
	if c.ID == "" {
		title = "Add connection"
		c = db.Connection{Engine: db.Postgres, Host: "localhost", Port: 5432, TLS: "prefer"}
		password = new("")
	} else if c.Name == defaultName(c) {
		c.Name = "" // a name nobody chose keeps following the address
	}
	shown, busy, worked, problem := false, "", false, ""
	var redraw func()
	redraw = s.dialog(dialogOptions{title: title, width: 512, stay: true, focus: "dialog" + strconv.Itoa(s.dialogs+1) + "-name", busy: func() bool { return busy == "save" }}, func(id string, closeDialog func()) []fluidui.Element {
		quiet := func() { // what it says is about the old values
			s.show(id+"-message", false)
			worked, problem = false, ""
			if w, ok := s.ui.Lookup(id + "-name"); ok {
				w.Placeholder = defaultName(c)
			}
		}
		text := func(name, label, placeholder string, value *string) fluidui.Element {
			return textField(id+"-"+name, label, *value, placeholder, func(text string) {
				*value = text
				quiet()
			})
		}
		half := func(a, b fluidui.Element) fluidui.Element {
			return fluidui.FlexRow(a.Grow(1).Basis(fluidui.Px(0)).MinWidth(fluidui.Px(0)), b.Grow(1).Basis(fluidui.Px(0)).MinWidth(fluidui.Px(0))).Gap(12).Fluid()
		}
		secret := func(label string) fluidui.Element {
			value, placeholder, icon, does := "", "", lucide.Eye, "Show "
			if shown {
				value, icon, does = saved, lucide.EyeOff, "Hide "
			}
			keeps := c.ID != "" && !shown && (password == nil || *password != "") // left empty, the saved one stays
			if password != nil {
				value = *password
			} else if shown {
				placeholder = "None saved"
			}
			if keeps {
				placeholder = "Leave as saved"
			}
			input := fluidui.NewInput(fluidui.InputProps{Value: value, Placeholder: placeholder, OnChange: func(text string) {
				password = &text
				if keeps && text == "" {
					password = nil
				}
				quiet()
			}}).ID(id + "-password").AccessibleName(label).Grow(1).MinWidth(fluidui.Px(0))
			input.Widget.Password = !shown
			return field(label, fluidui.FlexRow(input, iconButton(id+"-reveal", does+strings.ToLower(label), icon, func() {
				if shown || password != nil {
					shown = !shown
					redraw()
					return
				}
				got := ""
				s.work(func() (err error) { got, err = s.b.Password(c.ID); return err }, func() { saved, shown = got, true; redraw() })
			})).Gap(4))
		}
		complete := func() bool {
			worked, problem = false, missing(c)
			if problem != "" {
				redraw()
			}
			return problem == ""
		}
		// attempt runs work on another thread, so it may not use what the form still changes.
		attempt := func(kind string, work func() error, done func()) {
			busy = kind
			redraw()
			go func() {
				err := work()
				s.post(func() {
					busy, worked, problem = "", false, ""
					if err != nil {
						problem = err.Error()
						redraw()
						return
					}
					done()
				})
			}()
		}

		e := engineOf(c.Engine)
		var engines []option
		for _, e := range engineList {
			engines = append(engines, option{e.id, e.label})
		}
		about := "Passwords and keys stay in your system keychain."
		if e.form == "file" {
			about = "Opens a database file on this computer."
		}
		if e.formHint != "" {
			about += " " + e.formHint
		}
		form := []fluidui.Element{
			muted(about),
			field("Database type", choice(id+"-engine", c.Engine, engines, func(engine string) {
				c.Engine, c.Port, worked, problem = engine, engineOf(engine).port, false, ""
				if c.Port == 0 {
					c.Host = ""
				} else {
					c.Host = cmp.Or(c.Host, "localhost")
				}
				c.TLS = cmp.Or(c.TLS, "prefer")
				redraw()
			})),
			text("name", "Name", defaultName(c), &c.Name),
			field("Colour", s.colorPicker(id, &c, func() { redraw() })),
		}
		switch e.form {
		case "server":
			port := ""
			if c.Port != 0 {
				port = strconv.Itoa(c.Port)
			}
			place := ""
			if e.schemas == "databases" {
				place = "All databases"
			}
			form = append(form,
				half(text("host", "Host", "", &c.Host), textField(id+"-port", "Port", port, "", func(text string) {
					c.Port, _ = strconv.Atoi(strings.TrimSpace(text)) // missing complains about 0
					quiet()
				})),
				half(text("user", "User", "", &c.User), secret("Password")),
				half(text("database", "Database", place, &c.Database),
					field("Encryption (TLS)", choice(id+"-tls", c.TLS, tlsModes, func(mode string) { c.TLS = mode; quiet() }))))
		case "file":
			pick := func(ask func() (string, error)) func() {
				return func() {
					path := ""
					s.work(func() (err error) { path, err = ask(); return err }, func() {
						if path != "" {
							c.File, worked, problem = path, false, ""
							redraw()
						}
					})
				}
			}
			form = append(form, text("file", "File", "/path/to/"+e.file, &c.File), fluidui.FlexRow(
				fluidui.Button("Choose file…").ID(id+"-choose").Variant(fluidui.Outline).OnClick(pick(s.b.ChooseFile)),
				fluidui.Button("Create a new database…").ID(id+"-create").Variant(fluidui.Outline).OnClick(pick(func() (string, error) { return s.b.CreateDatabaseFile(e.file) })),
			).Gap(8))
		case "aws":
			form = append(form,
				half(text("region", "Region", "eu-west-1", &c.Region), text("profile", "AWS profile", "default", &c.Profile)),
				half(text("user", "Access key ID", "Not needed with a profile", &c.User), secret("Secret access key")),
				text("endpoint", "Endpoint", "Only for DynamoDB Local, e.g. http://localhost:8000", &c.Endpoint))
		}
		if worked {
			form = append(form, fluidui.Text("The connection works.").Tone(fluidui.ToneSuccess).ID(id+"-message"))
		} else if problem != "" {
			form = append(form, s.problem(id+"-message", problem))
		}
		row := []fluidui.Element{}
		if busy != "" {
			row = append(row, fluidui.NewSpinner())
		}
		return append(form, buttons(append(row,
			fluidui.Button("Test connection").ID(id+"-test").Variant(fluidui.Outline).Disabled(busy != "").OnClick(func() {
				if !complete() {
					return
				}
				tested, typed := c, password
				attempt("test", func() error { return s.b.TestConnection(context.Background(), tested, typed) }, func() {
					worked = c == tested && password == typed
					redraw()
				})
			}),
			fluidui.Button("Save connection").ID(id+"-save").Disabled(busy != "").OnClick(func() {
				if !complete() {
					return
				}
				next, typed := c, password
				next.Name = cmp.Or(strings.TrimSpace(c.Name), defaultName(c), e.label)
				ends := s.b.leadsElsewhere(next, typed)
				save := func() {
					if ends {
						s.stopSchema(c.ID)
					}
					attempt("save", func() (err error) { next, err = s.b.SaveConnection(next, typed); return err }, func() {
						closeDialog()
						if ends {
							s.forgetSchema(next.ID)
						}
						s.reloadConnections()
					})
				}
				busy = "save" // not s.ending, so that nothing else starts while it finds out what is lost
				redraw()
				s.losing(func(_, connectionID string) bool { return ends && connectionID == next.ID }, func(lost []string) {
					if len(lost) == 0 {
						save()
						return
					}
					busy = ""
					redraw()
					s.askToLose("Save and disconnect?", "Save connection", lost, save)
				})
			}),
		)...))
	})
}

func (s *screen) colorPicker(id string, c *db.Connection, changed func()) fluidui.Element {
	var dots []fluidui.Element
	for _, name := range append([]string{""}, colorNames...) {
		label := cmp.Or(name, "No colour")
		dot := fluidui.NewButton(label, fluidui.ButtonProps{Variant: fluidui.Ghost, IconOnly: true, OnClick: func() {
			c.Color = name
			changed()
		}}).ID(id + "-color-" + name).AccessibleName(label).WithTooltip(label)
		dot.Widget.Checked = c.Color == name
		dot.Widget.Accessibility = &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityRadio, Label: &label}
		dot.Widget.PaintControl = func(r *fluidui.Renderer, w *fluidui.Widget, state fluidui.ControlState) bool {
			b := w.Bounds
			circle := fluidui.Rect{X: b.X + b.W/2 - 9, Y: b.Y + b.H/2 - 9, W: 18, H: 18}
			ink := r.Theme.Foreground
			if fill, ok := colors[name]; ok {
				r.Fill(circle, 9, fill)
				ink = inkOn(name)
			}
			r.Border(circle, 9, 1, r.Theme.Input)
			if w.Checked {
				_ = r.DrawIcon(circle.Inset(3), lucide.Check, fluidui.IconOptions{Color: ink, StrokeWidth: 3})
			}
			if state.Focused {
				r.Border(circle.Inset(-3), 12, 2, r.Theme.Ring)
			}
			return true
		}
		dots = append(dots, dot)
	}
	return fluidui.FlexColumn(fluidui.FlexRow(dots...).Gap(2),
		checkbox(id+"-emphasize", "Emphasise with a frame and banner", c.Emphasize && c.Color != "", func(on bool) { c.Emphasize = on }, c.Color == "")).Gap(8)
}

// Settings

func (a *app) openSettings() {
	if _, open := a.ui.Lookup(a.settingsID); open { // the shortcut also works then
		return
	}
	a.settingsID = fmt.Sprintf("dialog%d", a.dialogs+1)
	set := func(change func(*store.Settings)) { a.changeSettings(change) }
	a.dialog(dialogOptions{title: "Settings", description: "Changes are saved right away.", width: 460}, func(id string, _ func()) []fluidui.Element {
		row := func(name, label, hint string, control fluidui.Element) fluidui.Element {
			about := []fluidui.Element{fluidui.NewLabel(label).For(id + name).Weight(400)}
			if hint != "" {
				about = append(about, muted(hint))
			}
			return fluidui.FlexRow(fluidui.FlexColumn(about...).Gap(2).Grow(1).MinWidth(fluidui.Px(0)), control.NoShrink()).Gap(16).Align(fluidui.AlignCenter).Fluid()
		}
		pick := func(name, label, hint, value string, options []option, onChange func(string)) fluidui.Element {
			return row(name, label, hint, choice(id+name, value, options, onChange).AccessibleName(label).Width(fluidui.Px(150)))
		}
		tick := func(name, label, hint string, on bool, onChange func(bool)) fluidui.Element {
			return row(name, label, hint, fluidui.NewCheckbox(fluidui.CheckboxProps{Checked: on, OnChange: onChange}).ID(id+name).AccessibleName(label))
		}
		number := func(name, label, hint string, value int, options []option, onChange func(int)) fluidui.Element {
			if n := strconv.Itoa(value); !slices.ContainsFunc(options, func(o option) bool { return o.value == n }) {
				options = append(options, option{n, n})
			}
			return pick(name, label, hint, strconv.Itoa(value), options, func(text string) {
				if n, err := strconv.Atoi(text); err == nil {
					onChange(n)
				}
			})
		}
		rows := func(values ...int) []option {
			out := []option{{"0", "No limit"}}
			for _, n := range values {
				out = append(out, option{strconv.Itoa(n), count(int64(n), "row")})
			}
			return out
		}
		var sizes []option
		for _, n := range []int{11, 12, 13, 14, 16, 18, 20} {
			sizes = append(sizes, option{strconv.Itoa(n), fmt.Sprintf("%d px", n)})
		}
		group := func(title string, rows ...fluidui.Element) fluidui.Element {
			return fluidui.FlexColumn(append([]fluidui.Element{fluidui.Text(title).Weight(600)}, rows...)...).Gap(8).Fluid()
		}
		s := a.settings
		height := 28.0 // of the other controls, see theme. A number input does not follow it.
		if s.Density == "comfortable" {
			height += 6
		}
		return []fluidui.Element{
			group("Appearance",
				pick("-theme", "Theme", "", s.Theme, []option{{"system", "System"}, {"light", "Light"}, {"dark", "Dark"}}, func(v string) { set(func(s *store.Settings) { s.Theme = v }) }),
				pick("-density", "Spacing", "", s.Density, []option{{"compact", "Compact"}, {"comfortable", "Comfortable"}}, func(v string) { set(func(s *store.Settings) { s.Density = v }) })),
			group("Editor",
				pick("-syntax", "Colours", "", s.SyntaxTheme, []option{{"default", "Default"}, {"github", "GitHub"}, {"one", "One"}, {"solarized", "Solarized"}, {"dracula", "Dracula"}, {"monokai", "Monokai"}, {"nord", "Nord"}},
					func(v string) { set(func(s *store.Settings) { s.SyntaxTheme = v }) }),
				number("-size", "Text size", "", s.FontSize, sizes, func(n int) { set(func(s *store.Settings) { s.FontSize = n }) })),
			group("Rows",
				number("-limit", "Row limit", "For the results of queries", s.RowLimit, rows(rowLimits...), func(n int) { set(func(s *store.Settings) { s.RowLimit = n }) }),
				number("-page", "Rows per page", "When you open a table", s.PageSize, rows(100, 500, 1000, 5000), func(n int) { set(func(s *store.Settings) { s.PageSize = n }) })),
			group("Queries",
				tick("-risky", "Warn before risky queries", "UPDATE or DELETE without WHERE, DROP, TRUNCATE, and importing SQL files", s.ConfirmRisky, func(on bool) { set(func(s *store.Settings) { s.ConfirmRisky = on }) }),
				tick("-notify", "Notify when long queries finish", "While BullSQL is in the background", s.Notify, func(on bool) {
					a.notifyAsks++
					ask := a.notifyAsks
					go func() { // the system may ask first
						var err error
						if on {
							err = a.b.AllowNotifications()
						}
						a.post(func() {
							if ask != a.notifyAsks { // it was changed again while the system asked
								return
							}
							if err != nil {
								a.fail(err)
								if w, ok := a.ui.Lookup(id + "-notify"); ok {
									w.Checked = false
								}
								return
							}
							set(func(s *store.Settings) { s.Notify = on })
						})
					}()
				}),
				row("-after::input", "Notify after", "How long a query has to run", fluidui.NewNumberInput(fluidui.NumberInputOptions{
					Label: "Seconds before a notification", Suffix: "seconds", Value: fluidui.NumberValue{Number: float64(s.NotifyAfter)}, Min: fluidui.NumberLimit(1), Max: fluidui.NumberLimit(86400),
					OnCommit: func(v fluidui.NumberValue) { set(func(s *store.Settings) { s.NotifyAfter = int(v.Number) }) },
				}).ID(id+"-after").Width(fluidui.Px(150)).Height(fluidui.Px(height)))),
		}
	})
}

// Import and export

type transferTarget struct {
	c             db.Connection
	schema, table string // empty for all
}

const everySchema = "*"

func (s *screen) transferDialog(target transferTarget, export bool) {
	c := target.c
	e := engineOf(c.Engine)
	path, schema, chosen, table := "", target.schema, "sql", target.table
	tables := map[string]bool{}
	if table != "" {
		tables[table] = true
	}
	emptyAsNull, running, done := true, false, int64(0)
	var said, problem string
	var notes []string
	if state := s.schemas[c.ID]; state == nil || state.err != "" {
		s.loadSchema(c.ID)
	}
	title, about := "Export from "+c.Name, "SQL files hold the structure and rows of tables. CSV holds the rows of one table."
	switch {
	case !export && e.json:
		title, about = "Import into "+c.Name, "Reads a JSON file exported from "+e.label+", with one item per line."
	case !export:
		title, about = "Import into "+c.Name, "Runs an SQL file, or adds the rows of a CSV file to an existing table."
	case e.json:
		about = "Saves every item of a table as JSON. " + e.exportHint
	}
	// The format of an import comes from the name of its file.
	kind := func() string {
		switch {
		case e.json:
			return "json"
		case export:
			return chosen
		case strings.HasSuffix(strings.ToLower(path), ".csv"):
			return "csv"
		}
		return "sql"
	}
	var redraw func()
	redraw = s.dialog(dialogOptions{title: title, description: about, width: 512, busy: func() bool { return running }, onClose: func() { s.onSchemas = nil }}, func(id string, closeDialog func()) []fluidui.Element {
		state, list := s.schemas[c.ID], s.known(c.ID)
		format := kind()
		single := format != "sql" // CSV and JSON hold one table
		all := e.schemas == "schemas" && !single && export
		at := schema
		if at == everySchema && !all {
			at = ""
		}
		if at == "" && all {
			at = everySchema
		} else if at == "" && len(list) > 0 {
			at = list[0].Name
			if home := homeSchema(c); slices.ContainsFunc(list, func(s db.Schema) bool { return s.Name == home }) {
				at = home
			}
		}
		var options []string
		for _, s := range list {
			for _, t := range s.Tables {
				if s.Name == at && !t.View {
					options = append(options, t.Name)
				}
			}
		}
		ready := func() bool { return (export || path != "") && (!single || slices.Contains(options, table)) }
		start := func() {
			running, done, said, problem, notes = true, 0, "", "", nil
			req := db.TransferRequest{Schema: at, Format: format, EmptyAsNull: emptyAsNull, Tables: slices.Sorted(maps.Keys(tables))}
			name := c.Name
			if at == everySchema {
				req.Schema = ""
			}
			if single {
				req.Tables = []string{table}
			}
			if len(req.Tables) == 1 {
				name = req.Tables[0]
			}
			redraw()
			file := path // the input still works until it is drawn again
			progress := func(n int64) {
				unit := "row"
				if !export && format == "sql" {
					unit = "statement"
				}
				s.post(func() {
					done = n
					s.setText(id+"-done", count(done, unit))
				})
			}
			go func() {
				var err error
				var saved ExportResult
				if export {
					saved, err = s.b.Export(context.Background(), c.ID, name, req, progress)
				} else {
					err = s.b.Import(context.Background(), c.ID, file, req, progress)
				}
				s.post(func() {
					running = false
					switch {
					case err != nil:
						problem = err.Error()
					case !export:
						said = "The import is complete."
					case saved.Path != "":
						said, notes = "Saved to "+saved.Path, saved.Notes
					}
					if !export {
						s.loadSchema(c.ID)
					}
					redraw()
				})
			}()
		}

		begin := start
		if !export && format == "sql" && s.settings.ConfirmRisky {
			begin = func() {
				s.confirm(fmt.Sprintf("Import into “%s”?", c.Name), "This runs every statement in "+fileName(path)+". They can also change or remove what is already there.",
					"Run the file", start, muted("You can turn this warning off in Settings."))
			}
		}

		var out []fluidui.Element
		if !export {
			out = append(out, field("File", fluidui.FlexRow(
				fluidui.NewInput(fluidui.InputProps{Value: path, OnChange: func(text string) {
					before := kind()
					if path = text; kind() != before {
						redraw()
					}
					s.enable(id+"-start", ready())
				}}).ID(id+"-path").AccessibleName("File").Disabled(running).Grow(1).MinWidth(fluidui.Px(0)),
				fluidui.Button("Choose file…").ID(id+"-choose").Variant(fluidui.Outline).Disabled(running).NoShrink().OnClick(func() {
					file := ""
					s.work(func() (err error) { file, err = s.b.ChooseFile(); return err }, func() {
						if file != "" {
							path = file
							redraw()
						}
					})
				}),
			).Gap(8)))
		} else if !e.json {
			out = append(out, field("Format", choice(id+"-format", format, []option{{"sql", "SQL"}, {"csv", "CSV"}}, func(name string) {
				chosen = name
				redraw()
			}).Disabled(running)))
		}
		if e.schemas != "none" && (export || format != "sql" || e.schemas != "schemas") {
			label, names := "Schema", []option{}
			if e.schemas == "databases" {
				label = "Database"
			}
			if all {
				names = append(names, option{everySchema, "All schemas"})
			}
			for _, s := range list {
				names = append(names, option{s.Name, s.Name})
			}
			out = append(out, field(label, choice(id+"-schema", at, names, func(name string) {
				schema, table = name, ""
				clear(tables)
				redraw()
			}).Disabled(running)))
		}
		if single {
			out = append(out, field("Table", s.suggestInput(id+"-table", "Table", table, options, func(text string) {
				table = text
				s.enable(id+"-start", ready())
			}, running)))
		} else if export && at != everySchema && len(options) > 0 {
			label := func() string {
				if len(tables) == 0 {
					return "All tables"
				}
				return fmt.Sprintf("%d of %s", len(tables), count(int64(len(options)), "table"))
			}
			var ticks []fluidui.Element
			for i, name := range options {
				ticks = append(ticks, checkbox(id+"-tick"+strconv.Itoa(i), name, tables[name], func(on bool) {
					if on {
						tables[name] = true
					} else {
						delete(tables, name)
					}
					s.setText(id+"-count", label())
				}, running).NoShrink())
			}
			out = append(out, fluidui.FlexColumn(
				fluidui.Text(label()).ID(id+"-count").Weight(500),
				fluidui.NewScrollArea(fluidui.ScrollAreaProps{}, fluidui.FlexColumn(ticks...).Gap(6).Padding(8).Fluid().NoShrink()).ID(id+"-tables").Fluid().Height(fluidui.Px(min(float64(len(options))*26+14, 176))),
				muted("Tick tables to export only those."),
			).Gap(6).Fluid())
		}
		if !export && format == "csv" {
			out = append(out, checkbox(id+"-null", "Store empty fields as NULL", emptyAsNull, func(on bool) { emptyAsNull = on }, running))
		} else if !export && e.importHint != "" {
			out = append(out, fluidui.Text(e.importHint).Fluid())
		}
		if state != nil && state.err != "" {
			out = append(out, s.problem(id+"-schema-problem", state.err))
		}
		if problem != "" {
			out = append(out, s.problem(id+"-problem", problem))
		} else if said != "" {
			text := said
			for _, note := range notes {
				text += "\nNot included: " + note
			}
			out = append(out, s.readOnly(id+"-said", text))
		}
		if running {
			return append(out, buttons(fluidui.NewSpinner(), fluidui.Text("").Muted().ID(id+"-done"), spacer(),
				fluidui.Button("Cancel").ID(id+"-cancel").Variant(fluidui.Outline).OnClick(func() { s.b.Cancel("transfer") })))
		}
		action := "Import"
		if export {
			action = "Export…"
		}
		return append(out, buttons(
			fluidui.Button("Close").ID(id+"-close").Variant(fluidui.Outline).OnClick(closeDialog),
			fluidui.Button(action).ID(id+"-start").Disabled(!ready()).OnClick(begin)))
	})
	s.onSchemas = redraw
}

// About

const homePage = "https://github.com/teeaa/bullsql"

func (a *app) openAbout() {
	if _, ok := a.ui.Lookup("about"); ok {
		return
	}
	a.must(a.ui.AddTree(about.Dialog(about.Info{
		Icon: iconFile, Name: "BullSQL", Description: "A desktop client for your databases", Version: version,
		LinkText: "BullSQL on GitHub", URL: homePage, OnError: a.fail,
	}).ID("about").OnOpenChange(func(open bool) {
		if !open {
			a.post(func() {
				a.remove("about")
				a.hideRing()
			})
		}
	})))
	a.must(a.ui.OpenOverlay("about"))
	a.ui.Blur() // or its first control would look chosen
}
