package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// TableDef describes a table in the designer. Orig fields hold the name an
// object has in the database now; they are empty for new objects.
type TableDef struct {
	Schema      string       `json:"schema"`
	Orig        string       `json:"orig"`
	Name        string       `json:"name"`
	Columns     []ColumnDef  `json:"columns"`
	PrimaryKey  []string     `json:"primaryKey"`
	Indexes     []IndexDef   `json:"indexes"`
	ForeignKeys []ForeignKey `json:"foreignKeys"`

	pkName string // Postgres and SQL Server
	pkKind string // SQL Server: CLUSTERED or NONCLUSTERED, or empty if making the key again would lose options
	// SQLite and DuckDB: why the table cannot be rebuilt, and what a rebuild must restore.
	noRebuild string
	triggers  []string
}

type ColumnDef struct {
	ID       string `json:"id"` // only for the designer, whose keys and indexes use it while names change
	Orig     string `json:"orig"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Default  string `json:"default"` // SQL expression, empty for none
	AutoInc  bool   `json:"autoInc"`
	Locked   string `json:"locked"` // why the designer cannot change it, or empty

	// MySQL drops whatever MODIFY COLUMN does not repeat.
	collation, onUpdate, comment string // SQL Server uses the first too
	defaultName                  string // SQL Server: the name of its constraint. DuckDB: the nextval of a sequence
}

type IndexDef struct {
	Orig    string   `json:"orig"`
	Name    string   `json:"name"`
	Unique  bool     `json:"unique"`
	Columns []string `json:"columns"`
	// Definition is set for indexes the designer can only keep or drop.
	Definition string `json:"definition"`
	// Constraint marks a unique constraint, which is dropped differently.
	Constraint bool `json:"constraint"`
}

type ForeignKey struct {
	Orig       string   `json:"orig"`
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"refSchema"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
	OnUpdate   string   `json:"onUpdate"`
	OnDelete   string   `json:"onDelete"`
}

// Designer is implemented by the engines that have tables with a fixed structure.
type Designer interface {
	TableDef(ctx context.Context, schema, table string) (*TableDef, error)
	Plan(ctx context.Context, want TableDef) ([]string, error)
	Apply(ctx context.Context, stmts []string) error
}

func (c *sqlConn) TableDef(ctx context.Context, schema, table string) (*TableDef, error) {
	t := &TableDef{Schema: schema, Orig: table, Name: table,
		Columns: []ColumnDef{}, PrimaryKey: []string{}, Indexes: []IndexDef{}, ForeignKeys: []ForeignKey{}}
	err := c.dialect.loadTable(ctx, c, t)
	if err == nil && len(t.Columns) == 0 {
		err = fmt.Errorf("Table %s was not found.", table)
	}
	return t, err
}

const generatedColumn = "Generated columns can only be changed with SQL."

// Apply runs a plan in order on its own session.
func (c *sqlConn) Apply(ctx context.Context, stmts []string) error {
	s := &sqlSession{c: c}
	defer s.Close() // also rolls back whatever is still open
	if _, err := s.acquire(ctx); err != nil {
		return err
	}
	const check = "PRAGMA foreign_key_check"
	run := func(stmt string) (rows int, err error) {
		_, err = s.stream(ctx, stmt, 0, func([]Column) error { return nil }, func([]any) error { rows++; return nil })
		return rows, err
	}
	broken := 0
	if slices.Contains(stmts, check) {
		var err error
		if broken, err = run(check); err != nil {
			return err
		}
	}
	for i, stmt := range stmts {
		rows, err := run(stmt)
		if err == nil && stmt == check && rows > broken {
			err = errors.New("The change would leave rows whose foreign key points to nothing.")
		}
		if err != nil && !c.dialect.undoesTableChanges() && i > 0 {
			return fmt.Errorf("%w\nStatement %d of %d failed. This database cannot undo the ones before it.", err, i+1, len(stmts))
		}
		if err != nil {
			return fmt.Errorf("%w\nNothing was changed.", err)
		}
	}
	return nil
}
