package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"bullsql/internal/db"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStateSurvivesReopening(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	s := open(t, dir)
	secret := "hunter2"
	c := db.Connection{ID: "1", Name: "prod", Engine: db.Postgres, Color: "red", Created: 1}
	if err := s.SaveConnection(c, &secret); err != nil {
		t.Fatal(err)
	}
	c.Name = "production"
	if err := s.SaveConnection(c, nil); err != nil {
		t.Fatal(err)
	}
	tabs := Tabs{Active: "a", Tabs: []Tab{{ID: "a", Kind: "query", ConnectionID: "1", SQL: "select 'ä😀'"}}}
	s.SaveTabs(Tabs{Tabs: []Tab{{ID: "old"}}})
	s.SaveTabs(tabs)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	s = open(t, dir)
	if got := s.Tabs(); !reflect.DeepEqual(got, tabs) {
		t.Errorf("tabs: %+v", got)
	}
	if got := s.Connections(); !reflect.DeepEqual(got, []db.Connection{c}) {
		t.Errorf("connections: %+v", got)
	}
	if got, err := s.Password("1"); got != secret || err != nil {
		t.Errorf("password: %q, %v", got, err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "connections.json"))
	if strings.Contains(string(data), secret) {
		t.Error("the password was written to disk")
	}

	if err := s.DeleteConnection("1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Password("1"); got != "" || len(open(t, dir).Connections()) != 0 {
		t.Error("the connection or its password was not deleted")
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir)
	want := s.Settings()
	if want.Theme != "dark" || !want.ConfirmRisky || want.FontSize != 13 || want.RowLimit != 1000 || want.PageSize != 1000 || want.NotifyAfter != 10 {
		t.Errorf("missing fields must keep their default: %+v", want)
	}
	want.ConfirmRisky = false
	want.RowLimit, want.PageSize = 0, 0 // someone who chose no limit keeps none
	want.NotifyAfter = 45
	if err := s.SaveSettings(want); err != nil {
		t.Fatal(err)
	}
	if got := open(t, dir).Settings(); got != want {
		t.Errorf("got %+v", got)
	}
	if s.SaveSettings(Settings{}) == nil {
		t.Error("a text size of 0 would hide the editor")
	}
	want.NotifyAfter = 0
	if s.SaveSettings(want) == nil {
		t.Error("after 0 seconds every query would notify")
	}
}

func TestDamagedFilesAreMovedAside(t *testing.T) {
	keyring.MockInit()
	healthy := map[string]string{
		"connections.json": `[{"id":"1","name":"prod"}]`,
		"settings.json":    `{"theme":"dark"}`,
		"tabs.json":        `{"active":"a","tabs":[{"id":"a","sql":"select 1"}]}`,
	}
	// The last text of each is valid JSON that fails halfway, after some of it was read.
	for name, damaged := range map[string][]string{
		"connections.json": {"", "\x00\x00\x00", `[{"id":"1"`, `[{"id":"1"},{"id":2}]`},
		"settings.json":    {"", "\x00\x00\x00", `{"theme":`, `{"theme":"dark","fontSize":"x"}`},
		"tabs.json":        {"", "\x00\x00\x00", "{oops", `{"active":"a","tabs":[{"id":"a"},{"id":2}]}`},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, name)
		aside := func(i int) string {
			if i == 0 {
				return path + ".damaged"
			}
			return fmt.Sprintf("%s.damaged-%d", path, i+1)
		}
		empty := open(t, t.TempDir())
		for i, text := range damaged {
			for file, content := range healthy {
				if file == name {
					content = text
				}
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			s := open(t, dir)
			if s.Damaged == nil || !strings.Contains(s.Damaged.Error(), aside(i)+": ") || strings.Contains(s.Damaged.Error(), "\n") {
				t.Errorf("%s with %q: reported %v", name, text, s.Damaged)
			}
			if got := len(s.Connections()) == 0; got != (name == "connections.json") {
				t.Errorf("%s with %q: connections %+v", name, text, s.Connections())
			}
			if got := s.Settings() == empty.Settings(); got != (name == "settings.json") {
				t.Errorf("%s with %q: settings %+v", name, text, s.Settings())
			}
			if got := reflect.DeepEqual(s.Tabs(), empty.Tabs()); got != (name == "tabs.json") {
				t.Errorf("%s with %q: tabs %+v", name, text, s.Tabs())
			}

			s.SaveTabs(Tabs{Tabs: []Tab{{ID: "new"}}})
			if err := errors.Join(s.SaveConnection(db.Connection{ID: "new"}, nil), s.SaveSettings(s.Settings()), s.Flush()); err != nil {
				t.Fatal(err)
			}
			if s := open(t, dir); s.Damaged != nil {
				t.Errorf("%s with %q: reported again: %v", name, text, s.Damaged)
			}
		}
		for i, text := range damaged { // neither saving nor later damage replaced it
			if data, err := os.ReadFile(aside(i)); err != nil || string(data) != text {
				t.Errorf("%s holds %q, %v; want %q", aside(i), data, err, text)
			}
		}
	}
}

func TestFilesThatCannotBeReadAreNotReplaced(t *testing.T) {
	keyring.MockInit()
	secret := "hunter2"
	for name, save := range map[string]func(*Store) error{
		"connections.json": func(s *Store) error { return s.SaveConnection(db.Connection{ID: "new"}, &secret) },
		"settings.json":    func(s *Store) error { return s.SaveSettings(s.Settings()) },
		"tabs.json":        nil, // saved in the background
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o700); err != nil { // reading a folder fails, for every user and on every system
			t.Fatal(err)
		}
		s := open(t, dir)
		if s.Unreadable == nil || !strings.Contains(s.Unreadable.Error(), path) || s.Damaged != nil {
			t.Errorf("%s: reported %v, damaged %v", name, s.Unreadable, s.Damaged)
		}
		if save != nil {
			if err := save(s); err == nil || !strings.Contains(err.Error(), "start BullSQL again") {
				t.Errorf("%s: saving gave %v", name, err)
			}
		}
		if got, _ := s.Password("new"); got != "" {
			t.Errorf("%s: a password was kept for a connection that was not saved", name)
		}
		s.SaveTabs(Tabs{Tabs: []Tab{{ID: "new"}}})
		if err := s.Flush(); err != nil { // it would be reported again and again while the user types
			t.Errorf("%s: saving the tabs gave %v", name, err)
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Errorf("%s was replaced", name)
		}
		if got := len(open(t, dir).Tabs().Tabs) == 1; got != (name != "tabs.json") {
			t.Errorf("%s: tabs saved: %v", name, got)
		}
	}
}

func TestTabsAreSavedInTheBackground(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	s.SaveTabs(Tabs{Tabs: []Tab{{ID: "a", SQL: "select 1"}}})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := open(t, dir).Tabs(); len(got.Tabs) == 1 && got.Tabs[0].SQL == "select 1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tabs never reached the disk")
		}
	}
}

func TestFailedSaves(t *testing.T) {
	keyring.MockInit()
	dir := filepath.Join(t.TempDir(), "data")
	s := open(t, dir)
	kept := db.Connection{ID: "1", Name: "kept"}
	if err := s.SaveConnection(kept, nil); err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 1)
	s.OnError = func(err error) { failed <- err }
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	// What the app shows must match what is on disk.
	if err := s.SaveConnection(db.Connection{ID: "2"}, nil); err == nil {
		t.Error("expected an error for the connection")
	}
	if got := s.Connections(); !reflect.DeepEqual(got, []db.Connection{kept}) {
		t.Errorf("connections: %+v", got)
	}
	before := s.Settings()
	changed := before
	changed.Theme = "dark"
	if s.SaveSettings(changed) == nil || s.Settings() != before {
		t.Error("settings that were not saved are in use")
	}

	s.SaveTabs(Tabs{})
	select {
	case <-failed:
	case <-time.After(10 * time.Second):
		t.Error("the failed background save was not reported")
	}
}

func TestConnectionOrder(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	// Saved by a version without times.
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte(`[{"id":"a"},{"id":"b"},{"id":"c"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir)
	uses := 0
	s.OnUse = func() { uses++ }
	s.Touch("b")
	s.Touch("b")
	s.Touch("a")
	s.Touch("deleted")
	if uses != 2 {
		t.Errorf("reported %d uses", uses)
	}
	if err := s.OrderConnections([]string{"c", "deleted", "a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConnection(db.Connection{ID: "a", Name: "renamed"}, nil); err != nil {
		t.Fatal(err)
	}

	got := open(t, dir).Connections()
	if len(got) != 3 || got[0].ID != "c" || got[1].ID != "a" || got[2].ID != "b" {
		t.Fatalf("order: %+v", got)
	}
	c, a, b := got[0], got[1], got[2]
	if a.Created != 1 || b.Created != 2 || c.Created != 3 {
		t.Errorf("created: %+v", got)
	}
	if a.Name != "renamed" || a.LastUsed <= b.LastUsed || b.LastUsed == 0 || c.LastUsed != 0 {
		t.Errorf("last used: %+v", got)
	}
}
