package db

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var errUnreadable = errors.New("This SQL could not be read, so it was not changed. Check it for mistakes such as a missing bracket.")

// Keywords lists the words that a script for this engine can use, in capitals.
func Keywords(engine string) []string {
	s := engines[engine].syntax
	return strings.Fields(s.reserved + " " + s.words)
}

type lexeme struct {
	token        // kind c is a comment
	space string // before it
}

const operators = "=<>!~+-*/|&^%#@:?"

// lexemes reads the whole text, or fails if it has a quote or bracket without a partner.
func lexemes(engine, text string) ([]lexeme, error) {
	s := engines[engine].syntax
	if s.tokens == nil {
		return nil, errors.New("Only SQL can be formatted.")
	}
	var out []lexeme
	end, depth := 0, 0
	const spaces = " \t\n\f\r"
	for rest := strings.TrimLeft(text, spaces); rest != ""; rest = strings.TrimLeft(text[end:], spaces) {
		m := s.tokens.FindStringSubmatchIndex(rest)
		length, comment := commentOrDollarQuote(s, rest)
		switch {
		case comment:
			length = len(strings.TrimSuffix(rest[:length], "\n"))
		case m[2] >= 0: // Splitter knows better, as with the minus signs of 5--3 in MySQL
			length = 1
		default:
			length = m[1]
		}
		start := len(text) - len(rest)
		l := lexeme{token{text: rest[:length], kind: 'p'}, text[end:start]}
		end = start + length
		first, _ := utf8.DecodeRuneInString(l.text)
		switch {
		case comment:
			l.kind = 'c'
			if strings.HasPrefix(l.text, "/*") && (len(l.text) < 4 || !strings.HasSuffix(l.text, "*/")) {
				return nil, errUnreadable
			}
		case m[4] >= 0:
			l.kind = 's'
		case m[6] >= 0:
			l.kind = 'q'
		case isWord(first):
			l.kind = 'w'
			l.upper = strings.ToUpper(l.text)
			if s.dollarQuotes && len(l.text) > 2 && l.text[0] == '$' && strings.HasSuffix(l.text, "$") {
				return nil, fmt.Errorf("SQL with %s strings cannot be formatted. Select only the queries around them.", l.text)
			}
		case l.text == "'" || l.text == `"` || l.text == "`":
			return nil, errUnreadable
		case l.text == "(":
			depth++
		case l.text == ")":
			if depth--; depth < 0 {
				return nil, errUnreadable
			}
		case strings.Contains(operators, l.text) && l.space == "" && len(out) > 0:
			if last := &out[len(out)-1]; last.kind == 'p' && strings.Contains(operators, last.text[:1]) {
				last.text += l.text
				if strings.HasSuffix(last.text, "/*") {
					return nil, errUnreadable
				}
				continue
			}
		}
		if l.upper == "" {
			l.upper = l.text
		}
		out = append(out, l)
	}
	if depth != 0 {
		return nil, errUnreadable
	}
	return out, nil
}

// FormatCase turns reserved words into capital letters, and changes nothing else.
func FormatCase(engine, text string) (string, error) {
	words, err := lexemes(engine, text)
	if err != nil {
		return "", err
	}
	reserved := strings.Fields(engines[engine].syntax.reserved)
	var out strings.Builder
	for i, l := range words {
		out.WriteString(l.space)
		inName := i > 0 && words[i-1].text == "." || i+1 < len(words) && words[i+1].text == "."
		if l.kind == 'w' && !inName && slices.Contains(reserved, l.upper) {
			out.WriteString(l.upper)
		} else {
			out.WriteString(l.text)
		}
	}
	out.WriteString(text[len(strings.TrimRight(text, " \t\r\n")):])
	return out.String(), nil
}

// The formatter takes these for SQL and would join them with their neighbours.
var commandLine = regexp.MustCompile(`(?im)^\s*(?:(delimiter)\s|(go)\s*(?:--.*)?$)`)

// Phrases that start a line. What belongs to a clause goes below it, further in.
var (
	clausePhrases = phrases("SELECT DISTINCT", "SELECT ALL", "SELECT", "FROM", "WHERE", "GROUP BY", "ORDER BY", "PARTITION BY", "HAVING", "WINDOW", "LIMIT", "OFFSET", "SET", "VALUES", "VALUE", "WITH RECURSIVE", "WITH", "RETURNING", "INSERT INTO")
	setPhrases    = phrases("UNION ALL", "UNION DISTINCT", "UNION", "INTERSECT ALL", "INTERSECT", "EXCEPT ALL", "EXCEPT")
	joinPhrases   = phrases("JOIN", "INNER JOIN", "CROSS JOIN", "NATURAL JOIN", "LEFT JOIN", "LEFT OUTER JOIN", "RIGHT JOIN", "RIGHT OUTER JOIN", "FULL JOIN", "FULL OUTER JOIN",
		"NATURAL LEFT JOIN", "CROSS APPLY", "OUTER APPLY", "ON CONFLICT", "ON DUPLICATE KEY UPDATE")
)

func phrases(list ...string) [][]string {
	out := make([][]string, len(list))
	for i, p := range list {
		out[i] = strings.Fields(p)
	}
	return out
}

// starts returns how many words of the first phrase that fits here there are, or 0.
func starts(words []lexeme, list [][]string) int {
	for _, p := range list {
		if len(p) <= len(words) && !slices.ContainsFunc(words[:len(p)], func(l lexeme) bool { return l.kind != 'w' }) &&
			slices.EqualFunc(p, words[:len(p)], func(want string, l lexeme) bool { return want == l.upper }) {
			return len(p)
		}
	}
	return 0
}

// layout is a statement, or what is between brackets or CASE and END.
type layout struct {
	kind    byte // s: has clauses, l: a long list, i: all on one line, c: CASE
	indent  int
	clause  string // the last one, if any
	between bool   // the next AND belongs to BETWEEN
}

func (l *layout) body() int {
	if l.clause != "" {
		return l.indent + 1
	}
	return l.indent
}

const inlineWidth = 50

// FormatQuery puts each part of a query on lines of its own. It only ever changes white space.
func FormatQuery(engine, text string) (string, error) {
	if m := commandLine.FindStringSubmatch(text); m != nil && (engines[engine].syntax.delimiters && m[1] != "" || engines[engine].syntax.batches && m[2] != "") {
		return "", fmt.Errorf("SQL with %s lines cannot be formatted. Select only the queries between them.", strings.ToUpper(m[1]+m[2]))
	}
	words, err := lexemes(engine, text)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	lineIndent, newLine := 0, false
	breakLine := func(indent int) { newLine, lineIndent = true, indent }
	stack := []*layout{{kind: 's'}}
	first := 0 // where the statement starts
	comparison := func(l lexeme) bool {
		return l.kind == 'p' && slices.Contains([]string{"=", "<", ">", "<=", ">=", "<>", "!=", "=="}, l.text)
	}
	write := func(i int) {
		l := words[i]
		if out.Len() > 0 && newLine {
			out.WriteString("\n" + strings.Repeat("  ", lineIndent))
		} else if i > 0 {
			prev := words[i-1]
			tight := prev.text == "(" || prev.text == ";" || slices.Contains([]string{")", ",", ";"}, l.text)
			if !tight && (l.space != "" || prev.text == "," || comparison(prev) || comparison(l)) {
				out.WriteByte(' ')
			}
		}
		newLine = false
		out.WriteString(l.text)
	}

	for i := 0; i < len(words); i++ {
		l, top := words[i], stack[len(stack)-1]
		var prev lexeme
		if i > first {
			prev = words[i-1]
		}
		// A comment stays beside what it was beside. A break between two strings joins them.
		if broken := strings.Contains(l.space, "\n"); broken && i > first && (l.kind == 'c' || prev.kind == 'c' || l.kind == 's' && prev.kind == 's') && !newLine {
			breakLine(lineIndent)
		} else if !broken && l.kind == 'c' && prev.is(",") {
			newLine = false
		}
		if top.kind == 's' {
			if n := starts(words[i:], clausePhrases); n > 0 && isClause(words, first, i, top) {
				breakLine(top.indent)
				for j := range n {
					write(i + j)
				}
				top.clause, i = l.upper, i+n-1
				breakLine(top.indent + 1)
				continue
			}
			if n := starts(words[i:], setPhrases); n > 0 {
				breakLine(top.indent)
				for j := range n {
					write(i + j)
				}
				top.clause, i = "", i+n-1
				breakLine(top.indent)
				continue
			}
			if n := starts(words[i:], joinPhrases); n > 0 && top.clause != "" && !slices.Contains([]string{"NATURAL", "LEFT", "RIGHT", "FULL", "OUTER", "INNER", "CROSS"}, prev.upper) {
				breakLine(top.body())
			}
		}
		switch {
		case l.kind == 'c':
			write(i)
			if !strings.HasPrefix(l.text, "/*") {
				breakLine(lineIndent)
			}
			continue
		case l.is(";"):
			newLine = false
			if prev.kind == 'c' && !strings.HasPrefix(prev.text, "/*") {
				newLine = true
			}
			write(i)
			if i+1 < len(words) {
				// A comment on the same line is about the statement that ended.
				if next := words[i+1]; next.kind == 'c' && !strings.Contains(next.space, "\n") {
					out.WriteByte(' ')
					out.WriteString(next.text)
					i++
				}
				out.WriteByte('\n')
				breakLine(0)
			}
			stack, first = []*layout{{kind: 's'}}, i+1
			continue
		case l.is("("):
			write(i)
			next := &layout{kind: bracket(words[i:]), indent: lineIndent + 1}
			if top.kind == 'i' {
				next.kind = 'i'
			}
			stack = append(stack, next)
			if next.kind != 'i' {
				breakLine(next.indent)
			}
			continue
		case l.is(")"):
			for len(stack) > 1 && stack[len(stack)-1].kind == 'c' { // CASE without END
				stack = stack[:len(stack)-1]
			}
			if done := stack[len(stack)-1]; done.kind != 'i' && len(stack) > 1 {
				breakLine(done.indent - 1)
			}
			stack = stack[:max(1, len(stack)-1)]
			write(i)
			continue
		case l.is(",") && top.kind != 'i' && top.clause != "LIMIT":
			newLine = newLine && prev.kind == 'c'
			write(i)
			breakLine(top.body())
			continue
		case l.is("BETWEEN"):
			top.between = true
		case l.is("AND") && top.between:
			top.between = false
		case l.is("AND", "OR") && (top.kind == 'l' || top.clause != "" && top.kind == 's'):
			breakLine(top.body())
		case l.is("CASE") && top.kind != 'i':
			write(i)
			stack = append(stack, &layout{kind: 'c', indent: lineIndent + 1})
			continue
		case l.is("WHEN", "ELSE") && top.kind == 'c':
			breakLine(top.indent)
		case l.is("END") && top.kind == 'c':
			breakLine(top.indent - 1)
			stack = stack[:len(stack)-1]
		}
		write(i)
	}
	result := out.String()
	after, err := lexemes(engine, result)
	if err != nil || !slices.EqualFunc(words, after, func(a, b lexeme) bool { return a.text == b.text }) {
		return "", errUnreadable
	}
	return result, nil
}

// isClause tells clauses from the same words used for something else.
func isClause(words []lexeme, first, i int, in *layout) bool {
	var prev lexeme
	if i > first {
		prev = words[i-1]
	}
	for first < i && words[first].kind == 'c' {
		first++
	}
	statement := words[first].upper
	if statement == "GRANT" || statement == "REVOKE" {
		return false
	}
	switch words[i].upper {
	case "FROM":
		return !prev.is("DELETE", "DISTINCT")
	case "SET":
		return slices.Contains([]string{"UPDATE", "INSERT", "MERGE", "WITH"}, statement) && !prev.is("DELETE")
	case "WITH":
		return in.clause == "" && (i == first || prev.is("(", "AS"))
	case "VALUES":
		return prev.kind != 'p' || prev.is(")")
	case "VALUE":
		return in.clause == "INSERT"
	}
	return true
}

// bracket decides how to write what follows an opening bracket.
func bracket(words []lexeme) byte {
	depth, width, kind := 0, 0, byte('l')
	for i, l := range words {
		width += min(len(l.space), 1) + utf8.RuneCountInString(l.text)
		switch {
		case l.is("("):
			depth++
		case l.is(")"):
			depth--
		case l.is("SELECT") && depth == 1 && kind == 'l' && i <= 2, l.is("WITH") && i == 1:
			return 's'
		case l.is("SELECT"), l.kind == 'c':
			width += inlineWidth
		case depth == 1 && l.is("BY"):
			kind = 's'
		}
		if depth == 0 {
			break
		}
	}
	if width <= inlineWidth {
		return 'i'
	}
	return kind
}
