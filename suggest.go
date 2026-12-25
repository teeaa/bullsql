package main

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"bullsql/internal/db"
)

type suggestion struct {
	label  string
	kind   string // keyword, table, column, function or schema
	detail string
	apply  string // what to insert
}

type names struct {
	schemas  []db.Schema
	home     string   // the schema whose tables need no prefix
	qualify  bool     // functions need a prefix even there
	keywords []string // upper case, except where case matters
	quote    func(name string) string
}

const quotedPattern = "(?:\"[^\"]+\"|`[^`]+`|\\[(?:[^\\]]|\\]\\])+\\]|[\\p{L}\\d_$]+)"

var (
	commonWords = strings.Fields("SELECT FROM WHERE INSERT INTO VALUES UPDATE SET DELETE JOIN LEFT INNER ON GROUP ORDER BY HAVING LIMIT OFFSET AND OR NOT NULL IN IS LIKE AS DISTINCT CREATE TABLE ALTER DROP UNION WITH")
	beforeTable = strings.Fields("FROM JOIN INTO UPDATE TABLE TRUNCATE")
	clauseWords = strings.Fields("SELECT FROM JOIN INTO UPDATE TABLE TRUNCATE WHERE ON SET BY HAVING VALUES LIMIT OFFSET USING AND OR NOT IN IS LIKE BETWEEN CASE WHEN THEN ELSE DISTINCT RETURNING UNION ALL")

	afterTables    = regexp.MustCompile(`(?i)[()]|\b(?:select|from|join|where|on|set|values|left|right|inner|outer|full|cross|natural|group|order|having|limit|offset|union|using|returning|default)\b`)
	tableReference = regexp.MustCompile(`(?i)^\s*(?:(` + quotedPattern + `)\s*\.\s*)?(` + quotedPattern + `)(?:\s+(?:as\s+)?(` + quotedPattern + `))?`)
	tablesFollow   = regexp.MustCompile(`(?i)\b(?:from|join|update|into)\s+`)
	lastWord       = regexp.MustCompile(`[\p{L}\d_$]*$`)
	anyWord        = regexp.MustCompile(`[\w$]+`)
	stringLiteral  = regexp.MustCompile(`'[^']*'`)
	comment        = regexp.MustCompile(`--.*|(?s:/\*.*?\*/)`)
	qualifierAtEnd = regexp.MustCompile(`(` + quotedPattern + `)\.$`)
	newName        = regexp.MustCompile(`(?i)\b(create\s+table|(key|do|for)\s+update)\s*$`)
	upsert         = regexp.MustCompile(`(?i)\b(key|do)\s+update$`)
	closedText     = regexp.MustCompile("'[^']*'|\"[^\"]*\"|`[^`]*`|--[^\\n]*\\n|(?s:/\\*.*?\\*/)")
	openText       = regexp.MustCompile("['\"`]|--|/\\*")
	wantsValueEnd  = regexp.MustCompile(`[,(=<>+\-/|%]$`)
)

func bareName(name string) string {
	if strings.HasPrefix(name, "[") {
		return strings.ReplaceAll(name[1:len(name)-1], "]]", "]")
	}
	return strings.Trim(name, "\"`")
}

type usedTable struct {
	name  string
	table db.Table
}

// homeFirst puts the tables that need no prefix before the others.
func (n names) homeFirst() []db.Schema {
	out := slices.Clone(n.schemas)
	slices.SortStableFunc(out, func(a, b db.Schema) int {
		if (a.Name == n.home) == (b.Name == n.home) {
			return 0
		} else if a.Name == n.home {
			return -1
		}
		return 1
	})
	return out
}

// mentioned lists the tables a statement uses, with the names it uses for them.
func (n names) mentioned(statement string) []usedTable {
	var out []usedTable
	schemas := n.homeFirst()
	for _, at := range tablesFollow.FindAllStringIndex(statement, -1) {
		list := statement[at[1]:]
		if end := afterTables.FindStringIndex(list); end != nil {
			list = list[:end[0]]
		}
		for part := range strings.SplitSeq(list, ",") {
			m := tableReference.FindStringSubmatch(part)
			if m == nil {
				continue
			}
			if table, ok := find(schemas, m[1], m[2]); ok {
				out = append(out, usedTable{bareName(cmp.Or(m[3], m[2])), table})
			}
		}
	}
	return out
}

func find(schemas []db.Schema, schema, table string) (db.Table, bool) {
	for _, s := range schemas {
		if schema != "" && !strings.EqualFold(s.Name, bareName(schema)) {
			continue
		}
		for _, t := range s.Tables {
			if strings.EqualFold(t.Name, bareName(table)) {
				return t, true
			}
		}
	}
	return db.Table{}, false
}

// suggest finds what fits at the cursor: tables where a table is expected, columns of the
// tables in use where a value is, and keywords elsewhere. It returns how many characters
// before the cursor the suggestions replace.
func suggest(before, after string, n names, explicit bool) (int, []suggestion) {
	word := lastWord.FindString(before)
	start := strings.LastIndex(before, ";") + 1
	clean := func(sql string) string {
		return comment.ReplaceAllString(stringLiteral.ReplaceAllString(sql, "''"), " ")
	}
	if start > len(before)-len(word) {
		start = len(before) - len(word)
	}
	head := clean(before[start : len(before)-len(word)])
	clause, rest := "", strings.TrimSpace(head)
	for _, m := range slices.Backward(anyWord.FindAllStringIndex(head, -1)) {
		if w := strings.ToUpper(head[m[0]:m[1]]); slices.Contains(clauseWords, w) {
			clause, rest = w, strings.TrimSpace(head[m[1]:])
			break
		}
	}
	after, _, _ = strings.Cut(after, ";")
	used := n.mentioned(clean(before[start:] + after))

	needle := strings.ToLower(word)
	startsFirst := func(options []suggestion) []suggestion {
		var starts, contains []suggestion
		for _, o := range options {
			if label := strings.ToLower(o.label); strings.HasPrefix(label, needle) {
				starts = append(starts, o)
			} else if strings.Contains(label, needle) {
				contains = append(contains, o)
			}
		}
		return append(starts, contains...)
	}
	tables := func(s db.Schema, prefix bool) []suggestion {
		var out []suggestion
		for _, t := range s.Tables {
			apply := n.quote(t.Name)
			if prefix {
				apply = n.quote(s.Name) + "." + apply
			}
			out = append(out, suggestion{t.Name, "table", s.Name, apply})
		}
		return out
	}
	functions := func(s db.Schema, prefix bool, kinds ...string) []suggestion {
		var out []suggestion
		for _, f := range s.Functions {
			if !slices.Contains(kinds, f.Kind) {
				continue
			}
			apply := n.quote(f.Name) + "("
			if prefix {
				apply = n.quote(s.Name) + "." + apply
			}
			out = append(out, suggestion{f.Name, "function", f.Args, apply})
		}
		return out
	}
	columns := func(from []db.Table) []suggestion {
		var out []suggestion
		seen := map[string]bool{}
		for _, t := range from {
			for _, c := range t.Columns {
				if !seen[c.Name] {
					seen[c.Name] = true
					out = append(out, suggestion{c.Name, "column", c.Type, n.quote(c.Name)})
				}
			}
		}
		return startsFirst(out)
	}
	result := func(options []suggestion) (int, []suggestion) {
		return utf8.RuneCountInString(word), options[:min(len(options), 100)]
	}

	if q := qualifierAtEnd.FindStringSubmatch(head); q != nil {
		name := bareName(q[1])
		for _, u := range used {
			if strings.EqualFold(u.name, name) || strings.EqualFold(u.table.Name, name) {
				return result(columns([]db.Table{u.table}))
			}
		}
		for _, s := range n.schemas {
			if strings.EqualFold(s.Name, name) {
				return result(startsFirst(append(tables(s, false), functions(s, false, db.ScalarFunction, db.TableFunction, db.Procedure)...)))
			}
		}
		return 0, nil
	}

	wantsTable := slices.Contains(beforeTable, clause) && (rest == "" || clause == "FROM" && strings.HasSuffix(rest, ",")) && !newName.MatchString(head)
	if word == "" && !explicit && (!wantsTable || len(n.schemas) == 0) {
		return 0, nil
	}
	if wantsTable {
		var options []suggestion
		schemas := n.homeFirst()
		for _, s := range schemas {
			options = append(options, tables(s, s.Name != n.home)...)
		}
		if clause == "FROM" || clause == "JOIN" {
			for _, s := range schemas {
				options = append(options, functions(s, n.qualify || s.Name != n.home, db.TableFunction)...)
			}
		}
		if len(schemas) > 1 {
			for _, s := range schemas {
				options = append(options, suggestion{s.Name, "schema", "schema", n.quote(s.Name)})
			}
		}
		return result(startsFirst(options))
	}

	rank := func(k string) int {
		if i := slices.Index(commonWords, k); i >= 0 {
			return i
		}
		return len(commonWords)
	}
	var words []string
	for _, k := range n.keywords {
		if strings.HasPrefix(k, strings.ToUpper(word)) {
			words = append(words, k)
		}
	}
	slices.SortFunc(words, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	var keywords []suggestion
	for _, k := range words {
		keywords = append(keywords, suggestion{k, "keyword", "", k})
	}
	// Right after the name of a table comes a keyword, unless this lists the columns of an INSERT.
	if clause == "" || slices.Contains(beforeTable, clause) && (clause != "INTO" || !strings.Contains(rest, "(")) && !upsert.MatchString(strings.TrimSpace(head)) {
		return result(keywords)
	}
	var from []db.Table
	for _, u := range used {
		from = append(from, u.table)
	}
	if len(from) == 0 {
		for _, s := range n.schemas {
			from = append(from, s.Tables...)
		}
	}
	var scalars []suggestion
	for _, s := range n.homeFirst() {
		scalars = append(scalars, functions(s, n.qualify || s.Name != n.home, db.ScalarFunction)...)
	}
	values := append(columns(from), startsFirst(scalars)...)
	if rest == "" || wantsValueEnd.MatchString(rest) {
		return result(append(values, keywords...))
	}
	return result(append(keywords, values...))
}

var (
	afterDatabase    = regexp.MustCompile(`\bdb\s*(?:\.\s*getSiblingDB\(\s*["']([^"']+)["']\s*\)\s*)?\.\s*$`)
	usedCollection   = regexp.MustCompile(`\bdb\s*(?:\.\s*getSiblingDB\(\s*["']([^"']+)["']\s*\)\s*)?\.\s*(?:getCollection\(\s*["']([^"']+)["']|([\w$]+)\s*\.)`)
	beforeMethodName = regexp.MustCompile(`\.\s*$`)
)

// suggestCalls is suggest for statements such as db.users.find({age: 5}): collections after
// the database, methods after a collection, and fields with everything else inside a call.
func suggestCalls(before, after string, n names, explicit bool) (int, []suggestion) {
	word := lastWord.FindString(before)
	head := before[:len(before)-len(word)]
	statement := head[strings.LastIndex(head, ";")+1:]
	place := afterDatabase.FindStringSubmatch(head)
	if word == "" && !explicit && place == nil {
		return 0, nil
	}
	var options []suggestion
	if place != nil {
		for _, s := range n.schemas {
			if s.Name == cmp.Or(place[1], n.home) {
				for _, t := range s.Tables {
					options = append(options, suggestion{t.Name, "table", s.Name, collectionCall(t.Name)})
				}
			}
		}
	} else if used := usedCollection.FindStringSubmatch(statement); used != nil && !beforeMethodName.MatchString(head) {
		if t, ok := find(n.homeFirst(), used[1], used[2]+used[3]); ok {
			for _, c := range t.Columns {
				apply := c.Name
				if !plainName.MatchString(apply) {
					apply = quoteJSON(apply)
				}
				options = append(options, suggestion{c.Name, "column", c.Type, apply})
			}
		}
	}
	for _, k := range n.keywords {
		options = append(options, suggestion{k, "keyword", "", k})
	}
	needle := strings.ToLower(word)
	options = slices.DeleteFunc(options, func(o suggestion) bool { return !strings.HasPrefix(strings.ToLower(o.label), needle) })
	return utf8.RuneCountInString(word), options[:min(len(options), 100)]
}

// insideText says whether sql ends in a string, comment or quoted name, where suggestions only get in the way.
func insideText(sql string) bool {
	return openText.MatchString(closedText.ReplaceAllString(sql, " "))
}
