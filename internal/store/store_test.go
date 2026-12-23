package store

import (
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
	if want.Theme != "dark" || !want.ConfirmRisky || want.FontSize != 13 || want.RowLimit != 0 {
		t.Errorf("missing fields must keep their default: %+v", want)
	}
	want.ConfirmRisky = false
	if err := s.SaveSettings(want); err != nil {
		t.Fatal(err)
	}
	if got := open(t, dir).Settings(); got != want {
		t.Errorf("got %+v", got)
	}
	if s.SaveSettings(Settings{}) == nil {
		t.Error("a text size of 0 would hide the editor")
	}
}

func TestDamagedFileIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tabs.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("expected an error")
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
