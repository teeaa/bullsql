package db

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Plan returns the SQL that turns the table as it is now into want.
func (c *sqlConn) Plan(ctx context.Context, want TableDef) ([]string, error) {
	if err := want.validate(); err != nil {
		return nil, err
	}
	if err := c.dialect.checkTable(want); err != nil {
		return nil, err
	}
	want.fillNames()
	if want.Orig == "" {
		return c.createTable(want), nil
	}
	have, err := c.TableDef(ctx, want.Schema, want.Orig)
	if err != nil {
		return nil, err
	}
	d, err := compare(*have, want)
	if err != nil {
		return nil, err
	}
	return c.dialect.plan(c, *have, want, d)
}

func (t *TableDef) validate() error {
	if t.Name == "" {
		return errors.New("the table needs a name")
	}
	if len(t.Columns) == 0 {
		return errors.New("the table needs at least one column")
	}
	names := map[string]bool{}
	for _, col := range t.Columns {
		if col.Name == "" {
			return errors.New("every column needs a name")
		}
		if names[col.Name] {
			return fmt.Errorf("two columns are named %s", col.Name)
		}
		names[col.Name] = true
	}
	use := func(what string, cols []string) error {
		if len(cols) == 0 {
			return fmt.Errorf("%s needs at least one column", what)
		}
		for _, name := range cols {
			if !names[name] {
				return fmt.Errorf("%s uses column %q, which is not in the table", what, name)
			}
		}
		return nil
	}
	if len(t.PrimaryKey) > 0 {
		if err := use("the primary key", t.PrimaryKey); err != nil {
			return err
		}
	}
	for _, ix := range t.Indexes {
		if ix.Definition != "" {
			continue
		}
		if err := use("index "+ix.Name, ix.Columns); err != nil {
			return err
		}
	}
	for _, fk := range t.ForeignKeys {
		if fk.RefTable == "" {
			return errors.New("every foreign key needs a table to refer to")
		}
		if err := use("the foreign key to "+fk.RefTable, fk.Columns); err != nil {
			return err
		}
		if len(fk.RefColumns) != len(fk.Columns) && len(fk.RefColumns) > 0 {
			return fmt.Errorf("the foreign key to %s needs as many referenced columns as columns", fk.RefTable)
		}
	}
	return nil
}

func (t *TableDef) fillNames() {
	t.Indexes, t.ForeignKeys = slices.Clone(t.Indexes), slices.Clone(t.ForeignKeys)
	for i := range t.Indexes {
		if ix := &t.Indexes[i]; ix.Name == "" {
			ix.Name = t.Name + "_" + strings.Join(ix.Columns, "_") + "_idx"
		}
	}
	for i := range t.ForeignKeys {
		if fk := &t.ForeignKeys[i]; fk.Name == "" {
			fk.Name = t.Name + "_" + strings.Join(fk.Columns, "_") + "_fkey"
		}
	}
}

func (c *sqlConn) createTable(t TableDef) []string {
	stmts := append(c.dialect.beforeTable(c, t), c.dialect.createTable(c, t, t.Name))
	for _, ix := range t.Indexes {
		stmts = append(stmts, c.dialect.createIndex(c, t, ix))
	}
	return c.inTransaction(stmts)
}

func (c *sqlConn) inTransaction(stmts []string) []string {
	if !c.dialect.undoesTableChanges() || len(stmts) < 2 {
		return stmts
	}
	return slices.Concat([]string{c.dialect.begin()}, stmts, []string{"COMMIT"})
}

func (ix IndexDef) kind() string {
	if ix.Unique {
		return "UNIQUE INDEX "
	}
	return "INDEX "
}

// diff lists what changed between two versions of a table.
type diff struct {
	renames                  [][2]string
	dropped                  []ColumnDef
	added                    []ColumnDef
	changed                  [][2]ColumnDef // old and new, apart from the name
	key                      bool
	dropIndexes, addIndexes  []IndexDef
	dropForeign, addForeign  []ForeignKey
	uniqueConstraintsChanged bool
}

func compare(have, want TableDef) (diff, error) {
	var d diff
	name := map[string]string{} // old to new
	old := map[string]ColumnDef{}
	for _, col := range have.Columns {
		old[col.Orig] = col
	}
	for _, col := range want.Columns {
		if col.Orig == "" {
			d.added = append(d.added, col)
			continue
		}
		before, ok := old[col.Orig]
		if !ok {
			return d, fmt.Errorf("column %s no longer exists; reload the table", col.Orig)
		}
		name[col.Orig] = col.Name
		if col.Name != col.Orig {
			d.renames = append(d.renames, [2]string{col.Orig, col.Name})
		}
		col.collation, col.onUpdate, col.comment = before.collation, before.onUpdate, before.comment
		if col.Type != before.Type || col.Nullable != before.Nullable || col.Default != before.Default || col.AutoInc != before.AutoInc {
			if before.Locked != "" {
				return d, fmt.Errorf("%s: %s", col.Orig, before.Locked)
			}
			d.changed = append(d.changed, [2]ColumnDef{before, col})
		}
	}
	for _, col := range have.Columns {
		if _, kept := name[col.Orig]; !kept {
			d.dropped = append(d.dropped, col)
		}
	}
	renamed := func(cols []string) []string {
		out := make([]string, len(cols))
		for i, col := range cols {
			out[i] = name[col]
		}
		return out
	}
	d.key = !slices.Equal(renamed(have.PrimaryKey), want.PrimaryKey)

	keepIndex := map[string]bool{}
	for _, ix := range want.Indexes {
		i := slices.IndexFunc(have.Indexes, func(o IndexDef) bool { return o.Orig == ix.Orig })
		if ix.Orig != "" && i < 0 {
			return d, fmt.Errorf("index %s no longer exists; reload the table", ix.Orig)
		}
		if i >= 0 && (have.Indexes[i].Definition != "" || ix.Name == ix.Orig && ix.Unique == have.Indexes[i].Unique && slices.Equal(renamed(have.Indexes[i].Columns), ix.Columns)) {
			keepIndex[ix.Orig] = true
			continue
		}
		d.addIndexes = append(d.addIndexes, ix)
		d.uniqueConstraintsChanged = d.uniqueConstraintsChanged || ix.Constraint
	}
	for _, ix := range have.Indexes {
		if !keepIndex[ix.Orig] {
			d.dropIndexes = append(d.dropIndexes, ix)
			d.uniqueConstraintsChanged = d.uniqueConstraintsChanged || ix.Constraint
		}
	}

	keepForeign := map[string]bool{}
	for _, fk := range want.ForeignKeys {
		i := slices.IndexFunc(have.ForeignKeys, func(o ForeignKey) bool { return o.Orig == fk.Orig })
		if fk.Orig != "" && i < 0 {
			return d, fmt.Errorf("foreign key %s no longer exists; reload the table", fk.Orig)
		}
		if i >= 0 {
			o := have.ForeignKeys[i]
			sameName := o.Name == "" || o.Name == fk.Name // SQLite does not report names
			if sameName && slices.Equal(renamed(o.Columns), fk.Columns) && o.RefSchema == fk.RefSchema && o.RefTable == fk.RefTable &&
				slices.Equal(o.RefColumns, fk.RefColumns) && o.OnUpdate == fk.OnUpdate && o.OnDelete == fk.OnDelete {
				keepForeign[fk.Orig] = true
				continue
			}
		}
		d.addForeign = append(d.addForeign, fk)
	}
	for _, fk := range have.ForeignKeys {
		if !keepForeign[fk.Orig] {
			d.dropForeign = append(d.dropForeign, fk)
		}
	}
	return d, nil
}

// copyRows returns the statement that fills a rebuilt table from the old one.
func (c *sqlConn) copyRows(cols []ColumnDef, from, to string) string {
	var names, values []string
	for _, col := range cols {
		if col.Orig != "" && col.Locked == "" {
			names, values = append(names, col.Name), append(values, c.ident(col.Orig))
		}
	}
	if len(names) == 0 { // every column is new: fill one with its default, or the rows would be lost
		names, values = []string{cols[0].Name}, []string{cmp.Or(cols[0].Default, "NULL")}
	}
	return fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s", to, c.idents(names), strings.Join(values, ", "), from)
}

// renameColumns goes through temporary names when a new name is still taken,
// as when two columns swap names.
func (c *sqlConn) renameColumns(table string, have TableDef, d diff) []string {
	taken := map[string]bool{}
	for _, col := range have.Columns {
		taken[col.Orig] = true
	}
	for _, col := range d.dropped {
		delete(taken, col.Orig)
	}
	var first, second []string
	for i, r := range d.renames {
		from := r[0]
		if taken[r[1]] {
			from = fmt.Sprintf("bullsql_tmp_%d", i)
			first = append(first, c.dialect.renameColumn(c, table, r[0], from))
		}
		second = append(second, c.dialect.renameColumn(c, table, from, r[1]))
	}
	// Names freed by the first group are only free once all of it has run, and
	// a rename whose target is itself about to be renamed has to wait for that.
	return append(first, orderRenames(second, d.renames, taken)...)
}

// orderRenames puts renames that vacate a name before those that take it.
func orderRenames(stmts []string, renames [][2]string, taken map[string]bool) []string {
	var early, late []string
	for i, r := range renames {
		if taken[r[1]] {
			late = append(late, stmts[i])
		} else {
			early = append(early, stmts[i])
		}
	}
	return append(early, late...)
}
