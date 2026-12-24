// BullSQL is a desktop client for Postgres, MySQL, SQL Server, SQLite, DynamoDB and Redis.
package main

import (
	"embed"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"bullsql/internal/store"
)

// version is set by release builds, with -ldflags "-X main.version=…".
var version = "dev"

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	application.RegisterEvent[int64]("transfer") // rows or statements done so far
	application.RegisterEvent[string]("error")   // a background save failed
	application.RegisterEvent[string]("menu")    // new-query, close-tab or settings
	application.RegisterEvent[application.Void]("connection-used")
	// From the editor's right-click menu, with the --custom-contextmenu-data of that editor.
	application.RegisterEvent[string]("format-query")
	application.RegisterEvent[string]("format-case")
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	dir := os.Getenv("BULLSQL_DATA_DIR")
	if dir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(config, "BullSQL")
	}
	state, err := store.Open(dir)
	if err != nil {
		return err
	}
	backend := newBackend(state)

	var main *application.WebviewWindow
	app := application.New(application.Options{
		Name:        "BullSQL",
		Description: "Desktop database client",
		Services:    []application.Service{application.NewService(backend)},
		Assets:      application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		// Two copies would overwrite each other's saved tabs.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "app.bullsql.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				main.Restore()
				main.Focus()
			},
		},
		OnShutdown: func() {
			if err := backend.shutdown(); err != nil {
				log.Print("could not save the open tabs: ", err)
			}
		},
	})
	state.OnError = func(err error) { app.Event.Emit("error", err.Error()) }
	state.OnUse = func() { app.Event.Emit("connection-used") }

	addSettings := func(m *application.Menu) {
		m.Add("Settings…").SetAccelerator("CmdOrCtrl+,").OnClick(func(*application.Context) { app.Event.Emit("menu", "settings") })
	}
	addAbout := func(m *application.Menu) {
		m.Add("About BullSQL").OnClick(func(*application.Context) {
			if w, ok := app.Window.GetByName("about"); ok {
				w.Focus()
				return
			}
			app.Window.NewWithOptions(application.WebviewWindowOptions{
				Name: "about", Title: "About BullSQL", Width: 380, Height: 400, DisableResize: true, URL: "/?about",
			})
		})
	}
	menu := app.NewMenu()
	if runtime.GOOS == "darwin" {
		// The AppMenu role has no place for Settings.
		m := menu.AddSubmenu("BullSQL")
		addAbout(m)
		m.AddSeparator()
		addSettings(m)
		m.AddSeparator()
		m.AddRole(application.ServicesMenu).AddSeparator()
		m.AddRole(application.Hide).AddRole(application.HideOthers).AddRole(application.UnHide).AddSeparator()
		m.AddRole(application.Quit)
	}
	file := menu.AddSubmenu("File")
	file.Add("New Query").SetAccelerator("CmdOrCtrl+T").OnClick(func(*application.Context) { app.Event.Emit("menu", "new-query") })
	file.Add("Close Tab").SetAccelerator("CmdOrCtrl+W").OnClick(func(*application.Context) {
		if w := app.Window.Current(); w != nil && w.Name() != "main" {
			w.Close()
			return
		}
		app.Event.Emit("menu", "close-tab")
	})
	if runtime.GOOS != "darwin" {
		file.AddSeparator()
		addSettings(file)
		addAbout(file)
	}
	menu.AddRole(application.EditMenu)
	menu.AddRole(application.WindowMenu)
	app.Menu.SetApplicationMenu(menu)

	// Right-click menus. index.css says which elements open them.
	edit := app.ContextMenu.New()
	edit.AddRole(application.Cut).AddRole(application.Copy).AddRole(application.Paste).AddSeparator()
	edit.AddRole(application.SelectAll)
	app.ContextMenu.Add("edit", edit)
	sql := app.ContextMenu.New()
	sql.AddRole(application.Cut).AddRole(application.Copy).AddRole(application.Paste).AddSeparator()
	sql.Add("Format Query").OnClick(func(c *application.Context) { app.Event.Emit("format-query", c.ContextMenuData()) })
	sql.Add("Format Case").OnClick(func(c *application.Context) { app.Event.Emit("format-case", c.ContextMenuData()) })
	sql.AddSeparator()
	sql.AddRole(application.SelectAll)
	app.ContextMenu.Add("sql", sql)
	text := app.ContextMenu.New()
	text.AddRole(application.Copy)
	app.ContextMenu.Add("text", text)

	main = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "BullSQL", Width: 1280, Height: 800, MinWidth: 800, MinHeight: 500, URL: "/",
	})
	main.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { app.Quit() })
	return app.Run()
}
