package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"bullsql/internal/db"
	"bullsql/internal/store"
)

// Backend does the work behind the interface. Its methods may be slow, so the interface calls most of them through screen.work.
type Backend struct {
	store *store.Store

	notifier  *notifications.NotificationService
	notifyErr error // why the system cannot show notifications

	mu       sync.Mutex
	conns    map[string]*connSlot
	sessions map[string]tabSession
	results  map[string]*heldResult
	tasks    map[string]context.CancelFunc
}

// connSlot has its own lock, so that connecting to a slow server does not
// block the others and two callers never open the same connection twice.
type connSlot struct {
	mu   sync.Mutex
	conn db.Conn
}

type tabSession struct {
	connectionID string
	db.Session
}

// heldResult belongs to one tab or window, and is freed at the latest when that closes.
type heldResult struct {
	*db.Result
	tabID, connectionID string
}

func newBackend(s *store.Store) *Backend {
	return &Backend{store: s, notifier: notifications.New(), conns: map[string]*connSlot{}, sessions: map[string]tabSession{},
		results: map[string]*heldResult{}, tasks: map[string]context.CancelFunc{}}
}

// ServiceStartup is called by Wails. The notifier is not a service of its own,
// because the app would then not start where notifications do not work.
func (b *Backend) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	b.notifyErr = b.notifier.ServiceStartup(ctx, options)
	return nil
}

func (b *Backend) shutdown() error {
	err := b.store.Flush()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, cancel := range b.tasks {
		cancel()
	}
	return err
}

// Saved connections

func (b *Backend) Connections() []db.Connection { return b.store.Connections() }

// SaveConnection gives new connections an ID. A nil password keeps the stored one.
func (b *Backend) SaveConnection(c db.Connection, password *string) (db.Connection, error) {
	if c.ID == "" {
		c.ID = rand.Text()
		c.Created = time.Now().UnixMilli()
	}
	before, _ := b.store.Connection(c.ID)
	if err := b.store.SaveConnection(c, password); err != nil {
		return c, err
	}
	// A new name or look is no reason to end open sessions.
	before.Name, before.Color, before.Emphasize, before.Hidden = c.Name, c.Color, c.Emphasize, c.Hidden
	before.Created, before.LastUsed = c.Created, c.LastUsed
	if before != c || password != nil {
		b.Disconnect(c.ID)
	}
	return c, nil
}

// Password returns the saved password, to show it or to clone its connection.
func (b *Backend) Password(id string) (string, error) { return b.store.Password(id) }

func (b *Backend) OrderConnections(ids []string) error { return b.store.OrderConnections(ids) }

func (b *Backend) DeleteConnection(id string) error {
	b.Disconnect(id)
	return b.store.DeleteConnection(id)
}

func (b *Backend) TestConnection(ctx context.Context, c db.Connection, password *string) error {
	conn, err := b.open(ctx, c, password)
	if err != nil {
		return err
	}
	return conn.Close()
}

func (b *Backend) open(ctx context.Context, c db.Connection, password *string) (db.Conn, error) {
	if password == nil {
		stored, err := b.store.Password(c.ID)
		if err != nil {
			return nil, err
		}
		password = &stored
	}
	return db.Open(ctx, c, *password)
}

func (b *Backend) conn(ctx context.Context, id string) (db.Conn, error) {
	b.mu.Lock()
	slot := b.conns[id]
	if slot == nil {
		slot = &connSlot{}
		b.conns[id] = slot
	}
	b.mu.Unlock()
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.conn != nil {
		return slot.conn, nil
	}
	c, err := b.store.Connection(id)
	if err != nil {
		return nil, err
	}
	conn, err := b.open(ctx, c, nil)
	if err != nil {
		return nil, err
	}
	slot.conn = conn
	return conn, nil
}

func (b *Backend) Disconnect(id string) {
	b.mu.Lock()
	slot := b.conns[id]
	delete(b.conns, id)
	var tabs []string
	for tab, s := range b.sessions {
		if s.connectionID == id {
			tabs = append(tabs, tab)
		}
	}
	b.mu.Unlock()
	for _, tab := range tabs {
		b.CloseSession(tab)
	}
	if slot != nil {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		if slot.conn != nil {
			slot.conn.Close()
			slot.conn = nil
		}
	}
}

// Open tabs

func (b *Backend) Tabs() store.Tabs         { return b.store.Tabs() }
func (b *Backend) SaveTabs(tabs store.Tabs) { b.store.SaveTabs(tabs) }

func (b *Backend) Settings() store.Settings            { return b.store.Settings() }
func (b *Backend) SaveSettings(s store.Settings) error { return b.store.SaveSettings(s) }

// Version is "dev" unless the build was given one.
func (b *Backend) Version() string { return strings.TrimPrefix(version, "v") }

// AllowNotifications asks the user for permission if the system wants that.
func (b *Backend) AllowNotifications() error {
	if b.notifyErr != nil {
		return fmt.Errorf("Notifications do not work here: %w", b.notifyErr)
	}
	if ok, _ := b.notifier.RequestNotificationAuthorization(); !ok {
		return errors.New("Notifications from BullSQL are not allowed. Allow them in the settings of your system, then try again.")
	}
	return nil
}

// NotifyFinished shows a system notification, if the user wants them and is in another app.
func (b *Backend) NotifyFinished(title, text string) error {
	if !b.store.Settings().Notify || slices.ContainsFunc(application.Get().Window.GetAll(), application.Window.IsFocused) {
		return nil
	}
	if b.notifyErr != nil {
		return b.notifyErr
	}
	return b.notifier.SendNotification(notifications.NotificationOptions{ID: rand.Text(), Title: title, Body: text})
}

// Browsing and queries

// Schema connects if needed and lists every table.
func (b *Backend) Schema(ctx context.Context, connectionID string) ([]db.Schema, error) {
	conn, err := b.conn(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	return conn.Schema(ctx)
}

// Definition returns the statement that creates a view or function.
func (b *Backend) Definition(ctx context.Context, connectionID, kind, schema, name, id string) (string, error) {
	conn, err := b.conn(ctx, connectionID)
	if err != nil {
		return "", err
	}
	if d, ok := conn.(db.Definer); ok {
		return d.Definition(ctx, kind, schema, name, id)
	}
	return "", errors.New("this database has no views or functions")
}

// Statements picks what to run: everything, the selection, or the statement
// under the cursor when from equals to.
func (b *Backend) Statements(engine, text string, from, to int, all bool) []db.Statement {
	return db.Pick(engine, text, from, to, all)
}

func (b *Backend) Run(ctx context.Context, tabID, connectionID, statement string, limit int) (*db.ResultView, error) {
	return b.query(ctx, tabID, connectionID, func(ctx context.Context, s db.Session) (*db.Result, error) {
		return s.Run(ctx, statement, limit)
	})
}

func (b *Backend) Browse(ctx context.Context, tabID, connectionID string, req db.BrowseRequest) (*db.ResultView, error) {
	return b.query(ctx, tabID, connectionID, func(ctx context.Context, s db.Session) (*db.Result, error) {
		return s.Browse(ctx, req)
	})
}

func (b *Backend) query(ctx context.Context, tabID, connectionID string, run func(context.Context, db.Session) (*db.Result, error)) (*db.ResultView, error) {
	ctx, done := b.task(ctx, tabID)
	defer done()
	conn, err := b.conn(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	b.store.Touch(connectionID)
	b.mu.Lock()
	s, ok := b.sessions[tabID]
	if ok && s.connectionID != connectionID {
		go s.Close()
		ok = false
	}
	if !ok {
		s = tabSession{connectionID, conn.Session()}
		b.sessions[tabID] = s
	}
	b.mu.Unlock()
	result, err := run(ctx, s.Session)
	if err != nil {
		return nil, err
	}
	return result.View(b.hold(heldResult{result, tabID, connectionID})), nil
}

func (b *Backend) hold(r heldResult) string {
	id := rand.Text()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.results[id] = &r
	return id
}

// task makes work cancellable by ID. Starting a task cancels an older one with the same ID.
func (b *Backend) task(ctx context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if old := b.tasks[id]; old != nil {
		old()
	}
	b.tasks[id] = cancel
	return ctx, cancel
}

// Cancel stops the work running under a tab's ID, or "transfer" for an import
// or export. The running call then returns what really happened.
func (b *Backend) Cancel(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cancel := b.tasks[id]; cancel != nil {
		cancel()
	}
}

// CloseSession ends a tab's session, which rolls back its open transaction.
func (b *Backend) CloseSession(tabID string) {
	b.Cancel(tabID)
	b.mu.Lock()
	s, ok := b.sessions[tabID]
	delete(b.sessions, tabID)
	delete(b.tasks, tabID)
	b.mu.Unlock()
	if ok {
		s.Close()
	}
}

// CloseTab ends a tab's session and frees its results.
func (b *Backend) CloseTab(tabID string) {
	b.CloseSession(tabID)
	b.mu.Lock()
	defer b.mu.Unlock()
	maps.DeleteFunc(b.results, func(_ string, r *heldResult) bool { return r.tabID == tabID })
}

// Results

func (b *Backend) result(id string) (heldResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r := b.results[id]; r != nil {
		return *r, nil
	}
	return heldResult{}, errors.New("this result is no longer available; run the query again")
}

func (b *Backend) Result(id string) (*db.ResultView, error) {
	r, err := b.result(id)
	if err != nil {
		return nil, err
	}
	return r.View(id), nil
}

func (b *Backend) ReleaseResults(ids []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		delete(b.results, id)
	}
}

// shareResult gives a result to a new window. The window is a tab of its own, so closing either one leaves the other alone.
func (b *Backend) shareResult(id string) (share, tabID, connectionID string, err error) {
	r, err := b.result(id)
	if err != nil {
		return "", "", "", err
	}
	r.tabID = rand.Text()
	return b.hold(r), r.tabID, r.connectionID, nil
}

// CopyJSON puts the chosen rows and columns on the clipboard. An empty list means all.
func (b *Backend) CopyJSON(id string, rows, columns []int) error {
	r, err := b.result(id)
	if err != nil {
		return err
	}
	part, err := r.Pick(rows, columns)
	if err != nil {
		return err
	}
	text, err := part.JSON(len(rows) == 1)
	if err != nil {
		return err
	}
	if !application.Get().Clipboard.SetText(text) {
		return errors.New("the clipboard is not available")
	}
	return nil
}

// SaveCSV asks where to save the chosen rows and columns; an empty list means
// all. It returns "" if the user backs out.
func (b *Backend) SaveCSV(id, name string, rows, columns []int) (string, error) {
	r, err := b.result(id)
	if err != nil {
		return "", err
	}
	part, err := r.Pick(rows, columns)
	if err != nil {
		return "", err
	}
	path, err := saveDialog(name + ".csv")
	if err != nil || path == "" {
		return "", err
	}
	return path, db.WriteCSV(path, part)
}

// EditRow returns the whole values of a row, or says why it cannot be edited.
func (b *Backend) EditRow(ctx context.Context, id string, row int) ([]db.Field, error) {
	r, s, done, err := b.editor(ctx, id)
	if err != nil {
		return nil, err
	}
	defer done()
	return s.Fields(ctx, r.Result, row)
}

// UpdateRow saves changes to one row and returns its cells as they are now.
func (b *Backend) UpdateRow(ctx context.Context, id string, row int, changes []db.Change) ([]*string, error) {
	r, s, done, err := b.editor(ctx, id)
	if err != nil {
		return nil, err
	}
	defer done()
	cells, err := s.UpdateRow(ctx, r.Result, row, changes)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if held := b.results[id]; held != nil {
		// An export may be reading the old one, so replace it instead of changing it.
		next := *held.Result
		next.Rows = slices.Clone(next.Rows)
		next.Rows[row] = cells
		held.Result = &next
	}
	return db.ViewRow(cells), nil
}

// editor picks the session that ran the query, since it may hold an open
// transaction, or a temporary one if that session has ended.
func (b *Backend) editor(ctx context.Context, id string) (heldResult, db.Session, func(), error) {
	r, err := b.result(id)
	if err != nil {
		return r, nil, nil, err
	}
	b.mu.Lock()
	s, ok := b.sessions[r.tabID]
	b.mu.Unlock()
	if ok && s.connectionID == r.connectionID {
		return r, s, func() {}, nil
	}
	conn, err := b.conn(ctx, r.connectionID)
	if err != nil {
		return r, nil, nil, err
	}
	temporary := conn.Session()
	return r, temporary, temporary.Close, nil
}

// Table designer

func (b *Backend) designer(ctx context.Context, connectionID string) (db.Designer, error) {
	conn, err := b.conn(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	if d, ok := conn.(db.Designer); ok {
		return d, nil
	}
	return nil, errors.New("this database has no table editor")
}

func (b *Backend) TableDef(ctx context.Context, connectionID, schema, table string) (*db.TableDef, error) {
	d, err := b.designer(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	return d.TableDef(ctx, schema, table)
}

// PlanTable returns the SQL that would turn the table into def, without running it.
func (b *Backend) PlanTable(ctx context.Context, connectionID string, def db.TableDef) ([]string, error) {
	d, err := b.designer(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	return d.Plan(ctx, def)
}

func (b *Backend) ApplyTable(ctx context.Context, connectionID string, statements []string) error {
	d, err := b.designer(ctx, connectionID)
	if err != nil {
		return err
	}
	return d.Apply(ctx, statements)
}

// Import and export

type ExportResult struct {
	Path  string   // empty if the user backed out
	Notes []string // what the file does not contain
}

func (b *Backend) Export(ctx context.Context, connectionID, name string, req db.TransferRequest, progress func(int64)) (ExportResult, error) {
	conn, err := b.conn(ctx, connectionID)
	if err != nil {
		return ExportResult{}, err
	}
	path, err := saveDialog(name + "." + req.Format)
	if err != nil || path == "" {
		return ExportResult{}, err
	}
	ctx, done := b.task(ctx, "transfer")
	defer done()
	notes, err := conn.Export(ctx, path, req, sometimes(progress))
	return ExportResult{path, notes}, err
}

func (b *Backend) Import(ctx context.Context, connectionID, path string, req db.TransferRequest, progress func(int64)) error {
	conn, err := b.conn(ctx, connectionID)
	if err != nil {
		return err
	}
	ctx, done := b.task(ctx, "transfer")
	defer done()
	return conn.Import(ctx, path, req, sometimes(progress))
}

// sometimes passes on at most ten numbers a second.
func sometimes(progress func(int64)) func(int64) {
	var last time.Time
	return func(n int64) {
		if now := time.Now(); now.Sub(last) > 100*time.Millisecond {
			last = now
			progress(n)
		}
	}
}

// ChooseFile returns "" if the user backs out.
func (b *Backend) ChooseFile() (string, error) {
	path, err := application.Get().Dialog.OpenFileWithOptions(&application.OpenFileDialogOptions{
		CanChooseFiles: true, ShowHiddenFiles: true, Window: application.Get().Window.Current(),
	}).PromptForSingleSelection()
	return path, ignoreCancel(err)
}

// CreateDatabaseFile makes an empty database. SQLite and DuckDB treat an empty file as one.
func (b *Backend) CreateDatabaseFile(name string) (string, error) {
	path, err := saveDialog(name)
	if err != nil || path == "" {
		return "", err
	}
	// Never empty a database that is already there.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return "", errors.New(filepath.Base(path) + " already exists. Use Choose file to open it.")
	}
	if err != nil {
		return "", err
	}
	return path, f.Close()
}

func saveDialog(name string) (string, error) {
	path, err := application.Get().Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Filename: strings.ReplaceAll(name, "/", "-"), CanCreateDirectories: true, AllowOtherFileTypes: true, Window: application.Get().Window.Current(),
	}).PromptForSingleSelection()
	return path, ignoreCancel(err)
}

// ignoreCancel: some platforms report a dismissed dialog as an error.
func ignoreCancel(err error) error {
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "cancel") {
		return nil
	}
	return err
}
