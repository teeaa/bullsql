// BullSQL is a desktop client for Postgres, MySQL, SQL Server, SQLite, DuckDB, MongoDB, DynamoDB and Redis.
package main

import (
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
	main := newApp(backend)

	var window *application.WebviewWindow
	wails := application.New(application.Options{
		Name:        "BullSQL",
		Description: "Desktop database client",
		Services:    []application.Service{application.NewService(backend)},
		// Two copies would overwrite each other's saved tabs.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "app.bullsql.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				window.Restore()
				window.Focus()
			},
		},
		ShouldQuit: func() bool {
			ok := main.mayQuit(application.Get().Quit)
			if !ok { // the question is in the window
				go func() {
					window.UnMinimise()
					window.Focus()
				}()
			}
			return ok
		},
		OnShutdown: func() {
			if err := backend.shutdown(); err != nil {
				log.Print("could not save the open tabs: ", err)
			}
		},
	})
	// Menus and the store may call before the window has opened, or on other threads.
	onMain := func(do func()) func() {
		return func() {
			if ui := main.opened.Load(); ui != nil {
				ui.Post(do)
			}
		}
	}
	state.OnError = func(err error) { onMain(func() { main.fail(err) })() }
	state.OnUse = onMain(main.reloadConnections)

	addSettings := func(m *application.Menu) {
		open := onMain(main.openSettings)
		m.Add("Settings…").SetAccelerator("CmdOrCtrl+,").OnClick(func(*application.Context) { open() })
	}
	addAbout := func(m *application.Menu) {
		m.Add("About BullSQL").OnClick(func(*application.Context) {
			if w, ok := wails.Window.GetByName("about"); ok {
				w.Focus()
			} else if err := backend.about(); err != nil {
				onMain(func() { main.fail(err) })()
			}
		})
	}
	menu := wails.NewMenu()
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
	newQuery, closeTab := onMain(main.newQuery), onMain(func() { main.closeTab(main.tabs.Active) })
	file.Add("New Query").SetAccelerator("CmdOrCtrl+T").OnClick(func(*application.Context) { newQuery() })
	file.Add("Close Tab").SetAccelerator("CmdOrCtrl+W").OnClick(func(*application.Context) {
		if w := wails.Window.Current(); w != nil && w.Name() != "main" {
			w.Close()
			return
		}
		closeTab()
	})
	if runtime.GOOS != "darwin" {
		file.AddSeparator()
		addSettings(file)
		addAbout(file)
	}
	menu.AddRole(application.EditMenu)
	menu.AddRole(application.WindowMenu)
	wails.Menu.SetApplicationMenu(menu)

	window, err = main.open(application.FluidUIWindowOptions{
		Name: "main", Title: "BullSQL", Width: 1280, Height: 800, MinWidth: 800, MinHeight: 500, UseApplicationMenu: true,
	}, main.content(), main.showDamaged)
	if err != nil {
		return err
	}
	// Closing this window quits, and quitting closes it, unless the user wants to keep what would be lost.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		go wails.Quit()
	})
	return wails.Run()
}
