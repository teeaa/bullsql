// Package store keeps saved connections and open tabs on disk, and passwords
// in the system keychain.
package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/zalando/go-keyring"

	"bullsql/internal/db"
)

const (
	service   = "BullSQL"
	saveDelay = 500 * time.Millisecond
)

type Tab struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"` // query or table
	ConnectionID string `json:"connectionId"`
	Title        string `json:"title"`
	SQL          string `json:"sql"`
	Schema       string `json:"schema"`
	Table        string `json:"table"`
}

type Tabs struct {
	Active string `json:"active"`
	Tabs   []Tab  `json:"tabs"`
}

// Settings apply to the whole app. Fields missing from the file keep their default.
type Settings struct {
	Theme          string `json:"theme"`   // system, light or dark
	Density        string `json:"density"` // compact or comfortable
	FontSize       int    `json:"fontSize"`
	SyntaxTheme    string `json:"syntaxTheme"` // see schemes in editor.go
	RowLimit       int    `json:"rowLimit"`    // of queries; 0 for none
	PageSize       int    `json:"pageSize"`    // when browsing a table; 0 for every row
	Notify         bool   `json:"notify"`      // when a long query ends in the background
	ConfirmRisky   bool   `json:"confirmRisky"`
	ConnectionSort string `json:"connectionSort"` // user, created or used
}

type Store struct {
	dir string
	// Damaged says which files Open could not read and where it moved them, or is nil.
	Damaged error
	// OnError reports a failed background save.
	OnError func(error)
	// OnUse reports that another connection became the last one used.
	OnUse func()

	mu          sync.Mutex
	connections []db.Connection
	tabs        Tabs
	settings    Settings
	timer       *time.Timer // set while tabs wait to be written
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, OnError: func(error) {}, OnUse: func() {}, connections: []db.Connection{}, tabs: Tabs{Tabs: []Tab{}},
		settings: Settings{Theme: "system", Density: "compact", FontSize: 13, SyntaxTheme: "default", RowLimit: 1000, PageSize: 1000, ConfirmRisky: true, ConnectionSort: "user"}}
	if err := errors.Join(load(s, "connections.json", &s.connections), load(s, "settings.json", &s.settings), load(s, "tabs.json", &s.tabs)); err != nil {
		return nil, err
	}
	for i := range s.connections {
		// Older versions saved no time, but kept connections in the order they were added.
		if s.connections[i].Created == 0 {
			s.connections[i].Created = int64(i + 1)
		}
	}
	return s, nil
}

// load leaves into as it is if the file is missing or damaged. A damaged file is moved away, as the next save would overwrite it.
func load[T any](s *Store, name string, into *T) error {
	path := filepath.Join(s.dir, name)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	before := *into
	damage := json.Unmarshal(data, into)
	if damage == nil {
		return nil
	}
	*into = before // it can be half filled
	aside := path + ".damaged"
	for i := 2; ; i++ { // an earlier one may still wait to be repaired
		if _, err := os.Lstat(aside); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return err
		}
		aside = fmt.Sprintf("%s.damaged-%d", path, i)
	}
	if err := os.Rename(path, aside); err != nil {
		return fmt.Errorf("%s is damaged (%w) and could not be moved away: %w", path, damage, err)
	}
	s.Damaged = errors.Join(s.Damaged, fmt.Errorf("%s: %w", aside, damage))
	return nil
}

func (s *Store) write(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, name)
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync() // or a power cut can leave the new name on an empty file
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (s *Store) Connections() []db.Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.connections)
}

func (s *Store) Connection(id string) (db.Connection, error) {
	for _, c := range s.Connections() {
		if c.ID == id {
			return c, nil
		}
	}
	return db.Connection{}, errors.New("this connection no longer exists")
}

// SaveConnection adds or replaces a connection. A nil password keeps the stored one.
// Replacing keeps the times, because the caller's copy may be out of date.
func (s *Store) SaveConnection(c db.Connection, password *string) error {
	if password != nil {
		if err := setPassword(c.ID, *password); err != nil {
			return fmt.Errorf("could not save the password in the keychain: %w", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.Clone(s.connections)
	if i := slices.IndexFunc(next, func(o db.Connection) bool { return o.ID == c.ID }); i >= 0 {
		c.Created, c.LastUsed = next[i].Created, next[i].LastUsed
		next[i] = c
	} else {
		next = append(next, c)
	}
	return s.setConnections(next)
}

func (s *Store) DeleteConnection(id string) error {
	if err := setPassword(id, ""); err != nil {
		return fmt.Errorf("could not remove the password from the keychain: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setConnections(slices.DeleteFunc(slices.Clone(s.connections), func(c db.Connection) bool { return c.ID == id }))
}

// OrderConnections puts the connections in the order of ids. Any that ids leaves out go last.
func (s *Store) OrderConnections(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	place := func(c db.Connection) int {
		if i := slices.Index(ids, c.ID); i >= 0 {
			return i
		}
		return len(ids)
	}
	next := slices.Clone(s.connections)
	slices.SortStableFunc(next, func(a, b db.Connection) int { return cmp.Compare(place(a), place(b)) })
	return s.setConnections(next)
}

// Touch records that a connection is in use.
func (s *Store) Touch(id string) {
	changed, err := s.touch(id)
	if err != nil {
		s.OnError(fmt.Errorf("could not save when the connection was last used: %w", err))
	} else if changed {
		s.OnUse()
	}
}

// touch writes nothing while the same connection stays in use, as that does not change the order.
func (s *Store) touch(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.Clone(s.connections)
	i := slices.IndexFunc(next, func(c db.Connection) bool { return c.ID == id })
	if i < 0 {
		return false, nil
	}
	last := slices.MaxFunc(next, func(a, b db.Connection) int { return cmp.Compare(a.LastUsed, b.LastUsed) })
	if last.ID == id && last.LastUsed > 0 {
		return false, nil
	}
	next[i].LastUsed = max(time.Now().UnixMilli(), last.LastUsed+1)
	return true, s.setConnections(next)
}

func (s *Store) setConnections(next []db.Connection) error {
	if err := s.write("connections.json", next); err != nil {
		return err
	}
	s.connections = next
	return nil
}

func setPassword(id, password string) error {
	if password != "" {
		return keyring.Set(service, id, password)
	}
	if err := keyring.Delete(service, id); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

func (s *Store) Password(id string) (string, error) {
	password, err := keyring.Get(service, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("could not read the password from the keychain: %w", err)
	}
	return password, nil
}

func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Store) SaveSettings(settings Settings) error {
	if settings.RowLimit < 0 || settings.PageSize < 0 || settings.FontSize < 1 {
		return errors.New("limits cannot be negative, and the text size must be at least 1")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.write("settings.json", settings); err != nil {
		return err
	}
	s.settings = settings
	return nil
}

func (s *Store) Tabs() Tabs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tabs
}

// SaveTabs remembers the tabs at once and writes them to disk shortly after.
func (s *Store) SaveTabs(t Tabs) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tabs = t
	if s.timer == nil {
		s.timer = time.AfterFunc(saveDelay, func() {
			if err := s.Flush(); err != nil {
				s.OnError(fmt.Errorf("could not save your open queries: %w", err))
			}
		})
	}
}

// Flush writes tabs that are still waiting. Call it before quitting.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer == nil {
		return nil
	}
	s.timer.Stop()
	s.timer = nil
	return s.write("tabs.json", s.tabs)
}
