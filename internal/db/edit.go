package db

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Field is one cell of a row that is being edited, with its whole value.
type Field struct {
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	Value  *string `json:"value"` // null is SQL NULL
	Key    bool    `json:"key"`
	Locked string  `json:"locked"` // why it cannot be edited, or empty
}

type Change struct {
	Column int     `json:"column"` // position in the result
	Value  *string `json:"value"`
}

type token struct {
	text  string
	upper string
	kind  byte // w: bare word, q: quoted name, s: string, p: anything else
	group int  // tokens inside the same parentheses share a number
}

func (t token) is(words ...string) bool {
	return (t.kind == 'w' || t.kind == 'p') && slices.Contains(words, t.upper)
}

// name returns the identifier as the database stores it, or "".
func (t token) name(engine string) string {
	switch {
	case t.kind == 'q':
		q := t.text[len(t.text)-1:]
		return strings.ReplaceAll(t.text[1:len(t.text)-1], q+q, q)
	case t.kind != 'w' || t.text[0] >= '0' && t.text[0] <= '9':
		return ""
	case engines[engine].syntax.lowersNames:
		return strings.ToLower(t.text)
	}
	return t.text
}

// Patterns for tokenRE.
const (
	plainString    = `'(?:[^']|'')*'`
	escapedString  = `'(?:\\.|''|[^'\\])*'`
	backtickName   = "`(?:[^`]|``)*`"
	quotedName     = `"(?:[^"]|"")*"`
	bracketName    = `\[(?:[^\]]|\]\])*\]`
	dashComment    = `--[^\n]*`
	hashComment    = `#[^\n]*`
	blockComment   = `/\*.*?\*/`
	dollarString   = `\$\$.*?\$\$`
	doubleQuoteStr = `"(?:\\.|[^"\\])*"`
)

// tokenRE finds comments, strings, quoted names and anything else, in groups 1 to 4.
func tokenRE(comments, strs, names []string) *regexp.Regexp {
	group := func(patterns []string) string { return "(" + strings.Join(patterns, "|") + ")|" }
	return regexp.MustCompile(`(?s)` + group(comments) + group(strs) + group(names) + `([\w$\x{80}-\x{10ffff}]+|\S)`)
}

// conditionalRE is how a comment starts that MySQL or MariaDB runs, perhaps from some version on.
var conditionalRE = regexp.MustCompile(`^/\*M?!\d*`)

func tokens(engine, stmt string) []token {
	const spaces = " \t\n\f\r"
	syn := engines[engine].syntax
	var out []token
	open, groups := []int{0}, 0
	for stmt = strings.TrimLeft(stmt, spaces); stmt != ""; stmt = strings.TrimLeft(stmt, spaces) {
		if syn.mysqlComments {
			// A group of its own, so that a WHERE that the server may skip does not count for what is outside.
			if start := conditionalRE.FindString(stmt); start != "" {
				groups++
				open, stmt = append(open, groups), stmt[len(start):]
				continue
			}
			if strings.HasPrefix(stmt, "*/") {
				open, stmt = open[:max(len(open)-1, 1)], stmt[2:]
				continue
			}
		}
		length, comment := commentOrDollarQuote(syn, stmt)
		if comment {
			stmt = stmt[length:]
			continue
		}
		t := token{text: stmt[:length], kind: 's'}
		if length == 0 {
			m := syn.tokens.FindStringSubmatch(stmt)
			if m[1] != "" { // Splitter knows better, as with the minus signs of 5--3 in MySQL
				m[0] = stmt[:1]
			}
			t = token{text: m[0], upper: strings.ToUpper(m[0]), kind: 'p'}
			switch {
			case m[2] != "":
				t.kind = 's'
			case m[3] != "":
				t.kind = 'q'
			case isWord([]rune(m[0])[0]):
				t.kind = 'w'
			}
		}
		stmt = stmt[len(t.text):]
		if t.is(")") && len(open) > 1 {
			open = open[:len(open)-1]
		}
		t.group = open[len(open)-1]
		out = append(out, t)
		if t.is("(") {
			groups++
			open = append(open, groups)
		}
	}
	return out
}

// commentOrDollarQuote returns the length of the comment or $$text$$ at the start of text, or 0.
// It asks Splitter, because a pattern cannot follow nested comments or find the same $tag$ again.
func commentOrDollarQuote(syn syntax, text string) (length int, comment bool) {
	if !strings.ContainsRune("-#/$", rune(text[0])) {
		return 0, false
	}
	s := &Splitter{r: bufio.NewReader(strings.NewReader(text)), syntax: syn}
	r, _ := s.read() // a strings.Reader only ever returns io.EOF, here and below
	comment, _ = s.comment(r, 0)
	if r == '$' && syn.dollarQuotes {
		_ = s.dollarQuote()
	}
	if s.buf.Len() == 1 {
		return 0, false
	}
	return s.buf.Len(), comment
}

// Risk says why running a statement could lose more data than intended, or
// returns "". It is a safety net and not a parser, so it can miss things.
func Risk(engine, stmt string) string {
	if risk := engines[engine].syntax.risk; risk != nil {
		return risk(stmt)
	}
	t := tokens(engine, stmt)
	if engines[engine].syntax.doBlocks && len(t) > 0 && t[0].is("DO") {
		for _, code := range t {
			if code.kind != 's' {
				continue
			}
			for _, part := range blockParts(tokens(engine, code.content())) {
				if found := risk(part); found != "" {
					return found
				}
			}
		}
		return ""
	}
	if !engines[engine].syntax.batches {
		return risk(t)
	}
	var words []string
	for _, w := range t[:min(len(t), 4)] {
		words = append(words, w.upper)
	}
	if createsModule(words) { // which does not run its body
		return ""
	}
	for _, part := range batchParts(t) {
		if found := risk(part); found != "" {
			return found
		}
	}
	return ""
}

// changesSchema reports whether a statement creates, changes or removes something the sidebar lists.
func changesSchema(engine, stmt string) bool {
	syn := engines[engine].syntax
	if syn.changesSchema != nil {
		return syn.changesSchema(stmt)
	}
	t := tokens(engine, stmt)
	parts := [][]token{t}
	if syn.batches {
		parts = batchParts(t)
	}
	return slices.ContainsFunc(parts, func(part []token) bool {
		return len(part) > 0 && part[0].is("CREATE", "ALTER", "DROP", "RENAME")
	})
}

// escapeSequences are those of E'text' that matter to Risk. A \r ends a comment just as \n does.
var escapeSequences = strings.NewReplacer("''", "'", `\'`, "'", `\\`, `\`, `\n`, "\n", `\r`, "\n", `\t`, "\t", `\f`, "\f")

// content is the text inside a string.
func (t token) content() string {
	if t.text[0] == '$' {
		tag := t.text[:strings.IndexByte(t.text[1:], '$')+2]
		return strings.TrimSuffix(t.text[len(tag):], tag)
	}
	before, text, _ := strings.Cut(t.text, "'")
	text = strings.TrimSuffix(text, "'")
	if before != "" { // the E of E'text'
		return escapeSequences.Replace(text)
	}
	return strings.ReplaceAll(text, "''", "'")
}

// blockParts cuts PL/pgSQL where a statement that Risk has to judge by itself begins.
func blockParts(t []token) [][]token {
	var out [][]token
	from := 0
	for i := 1; i < len(t); i++ {
		// THEN and ELSE also stand before values, in CASE.
		if t[i-1].is(";") || t[i-1].is("BEGIN", "THEN", "ELSE", "LOOP", "IN") && t[i].is("UPDATE", "DELETE", "DROP", "TRUNCATE", "ALTER") {
			out = append(out, t[from:i])
			from = i
		}
	}
	return append(out, t[from:])
}

// batchParts cuts a T-SQL batch where a statement that Risk has to judge by
// itself begins, because nothing has to stand between two statements.
func batchParts(t []token) [][]token {
	var out [][]token
	from := 0
	for i := 1; i < len(t); i++ {
		// These words mean something else in ON DELETE, FOR UPDATE, GRANT DELETE,
		// WHEN MATCHED THEN UPDATE, @delete, UPDATE STATISTICS and ALTER TABLE … DROP COLUMN.
		if t[i].group != 0 || !t[i].is("SELECT", "UPDATE", "DELETE", "DROP", "TRUNCATE", "ALTER", "CREATE") ||
			t[i-1].is("ON", "FOR", "GRANT", "DENY", "REVOKE", "THEN", ",", "@", "#") ||
			i+1 < len(t) && (t[i].is("UPDATE") && t[i+1].is("STATISTICS") || t[i].is("DROP") && t[i+1].is("COLUMN", "CONSTRAINT", "MEMBER")) {
			continue
		}
		out = append(out, t[from:i])
		from = i
	}
	return append(out, t[from:])
}

func risk(t []token) string {
	if len(t) == 0 {
		return ""
	}
	switch {
	case t[0].is("DROP"):
		what := "something"
		if len(t) > 1 {
			what = "a " + strings.ToLower(t[1].text)
			if strings.ContainsAny(t[1].upper[:min(len(t[1].upper), 1)], "AEIO") { // not U, as in "a user"
				what = "an" + what[1:]
			}
		}
		return "Permanently removes " + what + "."
	case t[0].is("TRUNCATE"):
		return "Removes every row of the table."
	case len(t) > 3 && t[0].is("CREATE") && t[1].is("OR") && t[2].is("REPLACE") && (t[3].is("TABLE") || t[3].is("TEMP", "TEMPORARY") && len(t) > 4 && t[4].is("TABLE")):
		return "Permanently removes the table that has this name, with its data."
	case t[0].is("ALTER"):
		for i := range t[:len(t)-1] {
			if t[i].is("DROP") && !t[i+1].is("NOT", "DEFAULT", "CONSTRAINT", "INDEX", "KEY", "PRIMARY", "FOREIGN", "CHECK", "IDENTITY", "EXPRESSION") {
				return "Permanently removes part of the table, with its data."
			}
		}
	}
	for i, verb := range t {
		if !verb.is("UPDATE", "DELETE") {
			continue
		}
		before := i - 1
		for before > 0 && t[before].is("VERBOSE", "FORMAT", "=", "JSON") { // options of ANALYZE, which runs the statement
			before--
		}
		// Elsewhere these words mean something else, as in FOR UPDATE or ON DELETE.
		if i > 0 && !t[before].is("(", ")", "ANALYZE", "ANALYSE") {
			continue
		}
		if !slices.ContainsFunc(t[i:], func(w token) bool { return w.group == verb.group && w.is("WHERE") }) {
			if verb.is("DELETE") {
				return "Deletes every row: there is no WHERE."
			}
			return "Changes every row: there is no WHERE."
		}
	}
	return ""
}

// sourceTable returns the name, as [schema, table] or [table], when each result
// row is one row of one table and each column is shown under its own name.
// Anything it does not recognise returns nil, so edits never hit the wrong data.
func sourceTable(engine, stmt string) []string {
	t := tokens(engine, stmt)
	is := func(words ...string) bool { return len(t) > 0 && t[0].is(words...) }
	name := func(star bool) (parts []string) {
		for len(t) > 0 {
			part := t[0].name(engine)
			if star && is("*") {
				part = "*"
			}
			if part == "" {
				return nil
			}
			parts, t = append(parts, part), t[1:]
			if !is(".") || part == "*" {
				return parts
			}
			t = t[1:]
		}
		return nil
	}
	if !is("SELECT") {
		return nil
	}
	if len(t) > 2 && t[1].is("TOP") { // T-SQL's LIMIT: TOP 5 or TOP (5)
		if t[2].is("(") && len(t) > 4 && t[4].is(")") {
			t = slices.Concat(t[:1], t[5:])
		} else if t[2].kind == 'w' && t[2].name(engine) == "" {
			t = slices.Concat(t[:1], t[3:])
		}
	}
	var columns [][]string
	for first := true; first || is(","); first = false {
		t = t[1:] // SELECT or a comma
		column := name(true)
		if column == nil {
			return nil
		}
		columns = append(columns, column)
	}
	if !is("FROM") {
		return nil
	}
	t = t[1:]
	table := name(false)
	owner := table // what may stand before a column
	after := []string{"WHERE", "ORDER", "LIMIT", "OFFSET", "FETCH", "FOR"}
	if len(t) > 0 && !is(after...) { // an alias
		if is("AS") {
			t = t[1:]
		}
		if owner = name(false); owner == nil {
			return nil
		}
	}
	if engines[engine].syntax.dotsNest {
		owner = nil
	}
	for _, column := range columns { // s.a may also be field a of column s
		before := column[:len(column)-1]
		if len(before) > len(owner) || !slices.EqualFunc(before, owner[len(owner)-len(before):], strings.EqualFold) {
			return nil
		}
	}
	if len(table) > 2 || len(t) > 0 && !is(after...) || slices.ContainsFunc(t, func(w token) bool { return w.is("UNION", "INTERSECT", "EXCEPT") }) {
		return nil
	}
	return table
}

var (
	errNoSource = errors.New("Only rows that come straight from one table can be modified. Joined, grouped, renamed or calculated columns cannot.")
	errStale    = errors.New("This row was changed or deleted after the query ran. Run the query again, then modify it.")
	errIgnored  = errors.New("The database left this row as it was. A trigger or an access rule may have refused the change, or the new value means the same as the old one.")
)

// keyColumns finds the key in the result, so that a row can be told from the others.
func (r *Result) keyColumns(keys []string, same func(a, b string) bool) ([]int, error) {
	if len(keys) == 0 {
		return nil, errors.New("This table has no primary key, so a single row cannot be modified safely.")
	}
	var at []int
	for _, key := range keys {
		i := slices.IndexFunc(r.Columns, func(c Column) bool { return same(c.Name, key) })
		if i < 0 {
			return nil, fmt.Errorf("Add the primary key column “%s” to the query to modify its rows.", key)
		}
		at = append(at, i)
	}
	return at, nil
}

func (r *Result) row(i int) ([]any, error) {
	if i < 0 || i >= len(r.Rows) {
		return nil, fmt.Errorf("Row %d is not in this result.", i)
	}
	return r.Rows[i], nil
}

func (r *Result) fields(row int, keys []int, locked func(column int, value any) string) ([]Field, error) {
	values, err := r.row(row)
	if err != nil {
		return nil, err
	}
	out := make([]Field, len(values))
	for i, v := range values {
		out[i] = Field{Name: r.Columns[i].Name, Type: r.Columns[i].Type, Key: slices.Contains(keys, i), Locked: locked(i, v)}
		if v != nil {
			s := cellText(v)
			out[i].Value = &s
		}
	}
	return out, nil
}

func parseHex(text string) ([]byte, error) {
	digits, ok := strings.CutPrefix(text, "0x")
	data, err := hex.DecodeString(digits)
	if !ok || err != nil {
		return nil, errors.New("Write binary values as 0x followed by hexadecimal digits.")
	}
	return data, nil
}

// SQL databases

// primaryKey asks the session itself, because only it knows its search path,
// current database and temporary tables.
func (s *sqlSession) primaryKey(ctx context.Context, schema, table string) ([]string, error) {
	found, err := s.Run(ctx, s.c.dialect.keyQuery(s.c, schema, table), 0)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, row := range found.Rows {
		names = append(names, cellText(row[0]))
	}
	return names, nil
}

func (s *sqlSession) source(ctx context.Context, r *Result) (table string, keys []int, err error) {
	path := sourceTable(s.c.engine, r.Statement)
	if path == nil {
		return "", nil, errNoSource
	}
	schema, name := "", path[len(path)-1]
	if len(path) == 2 {
		schema = path[0]
	}
	table = s.c.table(schema, name)
	names, err := s.primaryKey(ctx, schema, name)
	if err != nil {
		return "", nil, err
	}
	same := strings.EqualFold
	if engines[s.c.engine].syntax.lowersNames {
		same = func(a, b string) bool { return a == b }
	}
	keys, err = r.keyColumns(names, same)
	return table, keys, err
}

func (s *sqlSession) Fields(ctx context.Context, r *Result, row int) ([]Field, error) {
	_, keys, err := s.source(ctx, r)
	if err != nil {
		return nil, err
	}
	return r.fields(row, keys, func(int, any) string { return "" })
}

// typed turns edited text into a value; the database converts the rest.
func (s *sqlSession) typed(c Column, old any, text *string) (any, error) {
	if text == nil {
		return nil, nil
	}
	_, binary := old.([]byte)
	if old == nil {
		binary = s.c.dialect.isBinary(c.Type)
	}
	if binary {
		return parseHex(*text)
	}
	switch old.(type) {
	case int64, float64: // SQLite columns without a type would store text
		return number(*text), nil
	}
	return *text, nil
}

func (s *sqlSession) UpdateRow(ctx context.Context, r *Result, row int, changes []Change) ([]any, error) {
	table, keys, err := s.source(ctx, r)
	if err != nil {
		return nil, err
	}
	old, err := r.row(row)
	if err != nil {
		return nil, err
	}
	where := func(row []any) string {
		parts := make([]string, len(keys))
		for i, key := range keys {
			parts[i] = s.c.ident(r.Columns[key].Name) + " = " + s.c.dialect.literal(row[key])
			if row[key] == nil {
				parts[i] = s.c.ident(r.Columns[key].Name) + " IS NULL"
			}
		}
		return " WHERE " + strings.Join(parts, " AND ")
	}
	type runner func(ctx context.Context, stmt string, limit int) (*Result, error)
	read := func(run runner, from string) ([]any, error) {
		got, err := run(ctx, "SELECT "+s.c.idents(columnNames(r.Columns))+" FROM "+from, 0)
		if err != nil {
			return nil, err
		}
		if len(got.Rows) != 1 {
			return nil, errStale
		}
		return got.Rows[0], nil
	}
	next, set := slices.Clone(old), []string{}
	for _, c := range changes {
		if c.Column < 0 || c.Column >= len(old) {
			return nil, fmt.Errorf("Column %d is not in this result.", c.Column)
		}
		if next[c.Column], err = s.typed(r.Columns[c.Column], old[c.Column], c.Value); err != nil {
			return nil, fmt.Errorf("%s: %w", r.Columns[c.Column].Name, err)
		}
		set = append(set, s.c.ident(r.Columns[c.Column].Name)+" = "+s.c.dialect.literal(next[c.Column]))
	}
	if len(set) == 0 {
		return old, nil
	}
	err = s.atomically(ctx, func() error {
		// Comparing the whole row also catches a session that now points at another
		// database with a table of the same name.
		now, err := read(s.run, s.c.dialect.lockRow(table, where(old)))
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(now, old) {
			return errStale
		}
		done, err := s.run(ctx, "UPDATE "+table+" SET "+strings.Join(set, ", ")+where(old), 0)
		if err == nil && done.Affected == 0 {
			return errIgnored
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	saved, err := read(s.Run, table+where(next))
	if err != nil {
		return nil, fmt.Errorf("The change was saved, but the row could not be read again. Run the query again to see it.\n%w", err)
	}
	return saved, nil
}
