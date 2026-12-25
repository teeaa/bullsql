package db

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// The kinds of things that have a definition.
const (
	View            = "view"
	ScalarFunction  = "function"
	TableFunction   = "table function"   // is read like a table
	TriggerFunction = "trigger function" // only the database can call it
	Procedure       = "procedure"
)

// Function is a function, procedure or macro that someone added to the database.
type Function struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	ID   string `json:"id"`   // tells functions with the same name apart, where the database allows them
	Args string `json:"args"` // such as "email text, amount integer"
	Call string `json:"call"` // a statement that runs it, with a comment in place of each value. Empty if nobody can.
}

// Definer is implemented by the engines that have views or functions.
type Definer interface {
	// Definition returns the statement that creates a view or function. id is empty for a view.
	Definition(ctx context.Context, kind, schema, name, id string) (string, error)
}

func (c *sqlConn) Definition(ctx context.Context, kind, schema, name, id string) (string, error) {
	text, err := c.dialect.definition(ctx, c, kind, schema, name, id)
	if err != nil {
		return "", err
	}
	return definitionOf(name, text)
}

func definitionOf(name, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("The database does not give the definition of " + name + ". Refresh the connection to see whether it still exists. If it does, it is encrypted or your user may not read it.")
	}
	return strings.TrimSuffix(text, ";") + ";", nil
}

// addFunctions puts the functions into their schemas.
func (c *sqlConn) addFunctions(ctx context.Context, schemas []Schema) error {
	rows, err := c.dialect.listFunctions(ctx, c)
	if err != nil {
		return err
	}
	for len(rows) > 0 {
		first := rows[0]
		var args [][2]string
		n := 0
		for ; n < len(rows) && slices.Equal(rows[n][:4], first[:4]); n++ {
			if arg := [2]string{rows[n][4], rows[n][5]}; arg != [2]string{} {
				args = append(args, arg)
			}
		}
		rows = rows[n:]
		at := slices.IndexFunc(schemas, func(s Schema) bool { return s.Name == first[0] })
		if at < 0 {
			continue
		}
		f := Function{Name: first[1], Kind: first[2], ID: first[3]}
		texts := make([]string, len(args))
		for i, arg := range args {
			texts[i] = strings.TrimSpace(arg[0] + " " + arg[1])
		}
		f.Args = strings.Join(texts, ", ")
		if f.Kind != TriggerFunction {
			f.Call = c.dialect.call(f.Kind, c.table(first[0], f.Name), args)
		}
		schemas[at].Functions = append(schemas[at].Functions, f)
	}
	return nil
}

// blank stands for a value that has to be filled in. Until then the statement is not valid, so it cannot run by accident.
func blank(text string) string {
	return "/* " + strings.ReplaceAll(strings.TrimSpace(text), "*/", "* /") + " */"
}

func (standard) call(kind, name string, args [][2]string) string {
	blanks := make([]string, len(args))
	for i, arg := range args {
		blanks[i] = blank(arg[0] + " " + arg[1])
	}
	verb := map[string]string{ScalarFunction: "SELECT ", TableFunction: "SELECT * FROM ", Procedure: "CALL "}[kind]
	return verb + name + "(" + strings.Join(blanks, ", ") + ");"
}

func (standard) listFunctions(context.Context, *sqlConn) ([][]string, error) { return nil, nil }

// lookupText returns the first cell of a catalog query, or "" without rows.
func lookupText(ctx context.Context, c *sqlConn, query string, args ...any) (string, error) {
	rows, err := lookup(ctx, c.db, query, args...)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0][0], nil
}
