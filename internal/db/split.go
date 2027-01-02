package db

import (
	"bufio"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Statement is one SQL statement. Offsets count characters, as the editor does.
type Statement struct {
	Text  string `json:"text"`  // without the terminator, starting at From
	From  int    `json:"from"`  // first character, including comments above it
	Start int    `json:"start"` // first character that is not a comment
	To    int    `json:"to"`    // after the terminator
	Risk  string `json:"risk"`  // why it may lose data, or empty; only set by Pick
	// ChangesSchema is whether the sidebar may be out of date after it ran; only set by Pick.
	ChangesSchema bool `json:"changesSchema"`
}

// body is the text without leading comments.
func (s Statement) body() string {
	n := s.Start - s.From
	for i := range s.Text {
		if n <= 0 {
			return s.Text[i:]
		}
		n--
	}
	return ""
}

// syntax describes how an engine writes SQL, as far as reading it needs. What
// is left out is not recognised.
type syntax struct {
	tokens      *regexp.Regexp // from tokenRE
	reserved    string         // words that FormatCase writes in capitals
	words       string         // more words to suggest
	lowersNames bool           // names without quotes become lower case, and names compare exactly
	dotsNest    bool           // a.b is always field b of a, never column b of table a
	// risk replaces the rules of SQL in Risk, for engines without it.
	risk func(stmt string) string
	// changesSchema does the same for changesSchema.
	changesSchema func(stmt string) bool

	// The rest is for splitting scripts.
	lines          bool // each line is a statement, or a comment if it starts with --
	backticks      bool // `name`
	brackets       bool // [name]
	backslashes    bool // a backslash escapes in every string
	escapeStrings  bool // a backslash escapes in E'text'
	dollarQuotes   bool // $tag$text$tag$
	nestedComments bool // /* /* */ */
	mysqlComments  bool // # starts one, -- only before a space, and the server runs /*! */
	delimiters     bool // the DELIMITER command
	doBlocks       bool // DO $$text$$ runs the text
	psqlCommands   bool // a line that starts with a backslash
	javascript     bool // comments that start with //, and /patterns/
	// batches is for T-SQL. A line that says GO ends a statement, and one statement can
	// hold several, because semicolons between them are optional and variables last until GO.
	batches bool
	// endsHere reports whether the semicolon just read ends the statement. Nil means always.
	endsHere func(s *Splitter) bool
}

// Splitter reads statements one at a time, so large files need not fit in memory.
type Splitter struct {
	r         *bufio.Reader
	syntax    syntax
	delimiter string
	pos       int

	buf   strings.Builder
	from  int
	start int // -1 until a non-comment character is seen
	prev  rune
	words []string // leading keywords, enough to recognise CREATE TRIGGER and friends
	paren int
	depth int // open BEGIN/CASE blocks in a routine body
	// lastWord and afterSemicolon find the "; END ;" that closes a SQLite trigger.
	lastWord       string
	afterSemicolon bool
	batch          bool // only GO ends this
}

func NewSplitter(r io.Reader, engine string) *Splitter {
	return &Splitter{r: bufio.NewReaderSize(r, 1<<16), syntax: engines[engine].syntax, delimiter: ";"}
}

func Split(engine, text string) []Statement {
	s := NewSplitter(strings.NewReader(text), engine)
	out := []Statement{}
	for {
		stmt, err := s.Next()
		if err != nil { // a strings.Reader only ever returns io.EOF
			return out
		}
		out = append(out, stmt)
	}
}

// Pick returns the statements to run: all of them, those in the selection, or
// the one under the cursor when from == to.
func Pick(engine, text string, from, to int, all bool) []Statement {
	stmts := pick(engine, text, from, to, all)
	for i := range stmts {
		stmts[i].Risk = Risk(engine, stmts[i].Text)
		stmts[i].ChangesSchema = changesSchema(engine, stmts[i].Text)
	}
	return stmts
}

func pick(engine, text string, from, to int, all bool) []Statement {
	if all {
		return Split(engine, text)
	}
	if from != to {
		return Split(engine, slice(text, from, to))
	}
	return UnderCursor(Split(engine, text), text, from)
}

// UnderCursor returns the one of the statements in text that runs when the cursor is at this character, or none.
func UnderCursor(stmts []Statement, text string, at int) []Statement {
	best := -1
	for i, s := range stmts {
		if at >= s.Start && at <= s.To {
			return stmts[i : i+1]
		}
		if s.To < at {
			best = i
		}
	}
	// Between statements: one ending earlier on this line wins over a comment
	// that belongs to the next statement.
	if best >= 0 && !strings.Contains(slice(text, stmts[best].To, at), "\n") {
		return stmts[best : best+1]
	}
	if next := best + 1; next < len(stmts) && (at >= stmts[next].From || best < 0) {
		return stmts[next : next+1]
	}
	if best >= 0 {
		return stmts[best : best+1]
	}
	return []Statement{}
}

func slice(text string, from, to int) string {
	r := []rune(text)
	return string(r[min(from, len(r)):min(to, len(r))])
}

// read consumes one rune into the current statement, keeping invalid UTF-8 as is.
func (s *Splitter) read() (rune, error) {
	r, size, err := s.r.ReadRune()
	if err != nil {
		return 0, err
	}
	if r == utf8.RuneError && size == 1 {
		if err := s.r.UnreadRune(); err != nil {
			return 0, err
		}
		b, err := s.r.ReadByte()
		if err != nil {
			return 0, err
		}
		s.buf.WriteByte(b)
	} else {
		s.buf.WriteRune(r)
	}
	s.pos++
	return r, nil
}

func (s *Splitter) peek(text string) bool {
	b, _ := s.r.Peek(len(text))
	return string(b) == text
}

func (s *Splitter) reset() {
	s.buf.Reset()
	s.from, s.start, s.prev, s.words, s.paren, s.depth = s.pos, -1, 0, nil, 0, 0
	s.lastWord, s.afterSemicolon, s.batch = "", false, false
}

// Next returns io.EOF after the last statement.
func (s *Splitter) Next() (Statement, error) {
	s.reset()
	if s.syntax.lines {
		return s.nextLine()
	}
	for {
		if s.start >= 0 && s.delimiter != ";" && s.peek(s.delimiter) {
			text := s.buf.String()
			for range s.delimiter {
				if _, err := s.read(); err != nil {
					return Statement{}, err
				}
			}
			return s.finish(text), nil
		}
		if s.start < 0 && s.syntax.delimiters && (s.prev == 0 || s.prev == '\n') && s.delimiterCommand() {
			line, err := s.skipLine()
			if err != nil && !errors.Is(err, io.EOF) {
				return Statement{}, err
			}
			if fields := strings.Fields(line); len(fields) > 1 {
				s.delimiter = fields[1]
			}
			s.reset()
			continue
		}
		if s.syntax.batches && (s.prev == 0 || s.prev == '\n') {
			if separator := s.goCommand(); separator > 0 {
				stmt := s.finish(s.buf.String())
				for range separator {
					if _, err := s.read(); err != nil {
						return Statement{}, err
					}
				}
				if stmt.Start < 0 {
					s.reset()
					continue
				}
				stmt.To = s.pos
				return stmt, nil
			}
		}
		at := s.pos
		r, err := s.read()
		if errors.Is(err, io.EOF) && s.start >= 0 {
			return s.finish(s.buf.String()), nil
		}
		if err != nil {
			return Statement{}, err
		}
		if s.start < 0 && (unicode.IsSpace(r) || r == '\uFEFF') {
			if strings.TrimFunc(s.buf.String(), func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }) == "" {
				s.buf.Reset()
				s.from = s.pos
			}
			s.prev = r
			continue
		}
		if comment, err := s.comment(r, at); err != nil {
			return Statement{}, err
		} else if comment {
			s.prev = ' '
			if s.start < 0 || r != '/' { // the others end with their line
				s.prev = '\n'
			}
			continue
		}
		if r == ';' && s.delimiter == ";" && s.start < 0 {
			s.reset() // empty statement
			continue
		}
		if s.start < 0 {
			s.start = at
			if r == '\\' && s.syntax.psqlCommands { // psql command, takes the whole line
				line, err := s.skipLine()
				if err != nil && !errors.Is(err, io.EOF) {
					return Statement{}, err
				}
				if strings.HasPrefix(line, "restrict") || strings.HasPrefix(line, "unrestrict") {
					s.reset() // pg_dump adds these; they mean nothing outside psql
					continue
				}
				return s.finish(strings.TrimSpace(s.buf.String())), nil
			}
		}
		switch {
		case r == ';' && s.delimiter == ";":
			if s.syntax.endsHere == nil || s.syntax.endsHere(s) {
				text := s.buf.String()
				return s.finish(text[:len(text)-1]), nil
			}
			s.afterSemicolon, s.lastWord = true, ""
		case r == '\'' || r == '"' || r == '`' && s.syntax.backticks:
			escapes := s.syntax.backslashes && r != '`' ||
				s.syntax.escapeStrings && r == '\'' && s.escapeString()
			err = s.until(r, escapes)
		case r == '[' && s.syntax.brackets:
			err = s.until(']', false)
		case r == '$' && s.syntax.dollarQuotes && !isWord(s.prev):
			err = s.dollarQuote()
		case r == '/' && s.syntax.javascript && s.startsPattern():
			err = s.pattern()
		case r == '(':
			s.paren++
		case r == ')':
			s.paren--
		case isWord(r) && !isWord(s.prev):
			r, err = s.word(r)
		}
		if err != nil && !errors.Is(err, io.EOF) { // an unterminated quote runs to the end
			return Statement{}, err
		}
		s.prev = r
	}
}

func (s *Splitter) nextLine() (Statement, error) {
	for {
		line, err := s.skipLine()
		if err != nil && !errors.Is(err, io.EOF) {
			return Statement{}, err
		}
		end := s.pos
		if err == nil {
			end-- // the line break, so that a cursor after it is on the next statement
		}
		text := strings.TrimLeftFunc(line, unicode.IsSpace)
		if text != "" && !strings.HasPrefix(text, "--") {
			s.start = end - utf8.RuneCountInString(text)
			stmt := s.finish(s.buf.String())
			stmt.To = end
			return stmt, nil
		}
		if err != nil {
			return Statement{}, err
		}
		if strings.TrimSpace(s.buf.String()) == "" {
			s.reset()
		}
	}
}

func (s *Splitter) finish(text string) Statement {
	return Statement{Text: strings.TrimRightFunc(text, unicode.IsSpace), From: s.from, Start: s.start, To: s.pos}
}

var delimiterRE = regexp.MustCompile(`(?i)^delimiter[ \t]`)

func (s *Splitter) delimiterCommand() bool {
	b, _ := s.r.Peek(len("delimiter "))
	return delimiterRE.Match(b)
}

var goRE = regexp.MustCompile(`(?i)^([ \t]*GO)[ \t]*(?:--|\r?\n|($))`)

// goCommand returns the length of a GO that has the line to itself, or 0. "GO 5"
// is not recognised, so that it fails instead of running once.
func (s *Splitter) goCommand() int {
	b, err := s.r.Peek(512)
	if m := goRE.FindSubmatch(b); m != nil && (m[2] == nil || errors.Is(err, io.EOF)) { // the text ends there, or only what was read
		return len(m[1])
	}
	return 0
}

func (s *Splitter) skipLine() (string, error) {
	var line strings.Builder
	for {
		r, err := s.read()
		if err != nil || r == '\n' {
			return line.String(), err
		}
		line.WriteRune(r)
	}
}

func (s *Splitter) comment(r rune, at int) (bool, error) {
	var err error
	switch {
	case r == '-' && s.peek("-"):
		if s.syntax.mysqlComments { // needs whitespace after it, so 5--3 stays arithmetic
			if b, _ := s.r.Peek(2); len(b) == 2 && b[1] > ' ' {
				return false, nil
			}
		}
		_, err = s.skipLine()
	case r == '#' && s.syntax.mysqlComments:
		_, err = s.skipLine()
	case r == '/' && s.syntax.javascript && s.peek("/"):
		_, err = s.skipLine()
	case r == '/' && s.peek("*"):
		if s.syntax.mysqlComments && s.start < 0 && (s.peek("*!") || s.peek("*M!")) {
			s.start = at // the server runs these
		}
		if _, err = s.read(); err != nil {
			break
		}
		for depth := 1; depth > 0 && err == nil; {
			r, err = s.read()
			if r == '*' && s.peek("/") {
				_, err = s.read()
				depth--
			} else if r == '/' && s.syntax.nestedComments && s.peek("*") {
				_, err = s.read()
				depth++
			}
		}
	default:
		return false, nil
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return true, err
}

// until reads up to the closing quote. A doubled quote does not close anything.
func (s *Splitter) until(quote rune, escapes bool) error {
	for {
		r, err := s.read()
		if err != nil || r == quote && !s.peek(string(quote)) {
			return err
		}
		if r == quote || r == '\\' && escapes {
			if _, err := s.read(); err != nil {
				return err
			}
		}
	}
}

// startsPattern reports whether the slash just read stands where a value belongs.
func (s *Splitter) startsPattern() bool {
	text := s.buf.String()
	before := strings.TrimRightFunc(text[:len(text)-1], unicode.IsSpace)
	return before != "" && strings.ContainsRune(":,([", rune(before[len(before)-1]))
}

// pattern reads the rest of a /pattern/, where a slash inside [] does not end it.
func (s *Splitter) pattern() error {
	for inClass := false; ; {
		r, err := s.read()
		if err != nil || r == '\n' || r == '/' && !inClass {
			return err
		}
		switch r {
		case '\\':
			_, err = s.read()
		case '[':
			inClass = true
		case ']':
			inClass = false
		}
		if err != nil {
			return err
		}
	}
}

// escapeString reports whether the quote just read opens an E'...' string.
func (s *Splitter) escapeString() bool {
	if s.prev != 'e' && s.prev != 'E' {
		return false
	}
	text := s.buf.String()
	if len(text) < 3 {
		return true
	}
	before, _ := utf8.DecodeLastRuneInString(text[:len(text)-2])
	return !isWord(before)
}

func (s *Splitter) dollarQuote() error {
	peeked, _ := s.r.Peek(128)
	end := strings.IndexByte(string(peeked), '$')
	if end < 0 {
		return nil
	}
	for i, r := range string(peeked[:end]) {
		if !isWord(r) || r == '$' || i == 0 && unicode.IsDigit(r) {
			return nil
		}
	}
	tag := "$" + string(peeked[:end+1])
	for range []rune(tag)[1:] {
		if _, err := s.read(); err != nil {
			return err
		}
	}
	for {
		if s.peek(tag) {
			for range []rune(tag) {
				if _, err := s.read(); err != nil {
					return err
				}
			}
			return nil
		}
		if _, err := s.read(); err != nil {
			return err
		}
	}
}

func isWord(r rune) bool {
	return r == '_' || r == '$' || r > 127 || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// word reads the rest of a bare word and returns its last character.
func (s *Splitter) word(r rune) (rune, error) {
	w := []rune{r}
	for {
		b, _ := s.r.Peek(1)
		if len(b) == 0 || !isWord(rune(b[0])) || s.delimiter != ";" && s.peek(s.delimiter) { // which can be $$
			break
		}
		next, err := s.read()
		if err != nil {
			return r, err
		}
		r = next
		if len(w) < 32 {
			w = append(w, r)
		}
	}
	before := s.lastWord
	s.lastWord = strings.ToUpper(string(w))
	if len(s.words) < 5 {
		s.words = append(s.words, s.lastWord)
	}
	if s.syntax.batches {
		s.batch = s.batch || s.lastWord == "DECLARE" || opensBlock(before, s.lastWord) || createsModule(s.words) ||
			len(s.words) == 1 && (s.lastWord == "IF" || s.lastWord == "WHILE")
	}
	if s.paren == 0 && s.createsRoutine() {
		switch s.lastWord {
		case "BEGIN":
			s.depth++
		case "CASE":
			if s.depth > 0 {
				s.depth++
			}
		case "END":
			if s.depth > 0 {
				s.depth--
			}
		}
	}
	return r, nil
}

func (s *Splitter) createsRoutine() bool {
	w := s.words
	if len(w) > 3 && w[0] == "CREATE" && w[1] == "OR" && w[2] == "REPLACE" {
		w = w[2:]
	}
	return len(w) > 1 && (w[0] == "CREATE" || w[0] == "REPLACE") && (w[1] == "FUNCTION" || w[1] == "PROCEDURE")
}

// opensBlock reports whether BEGIN starts a block, and not a transaction.
func opensBlock(word, next string) bool {
	return word == "BEGIN" && next != "TRAN" && next != "TRANSACTION" && next != "DISTRIBUTED"
}

// createsModule recognises T-SQL whose body is everything up to GO.
func createsModule(w []string) bool {
	if len(w) > 3 && w[1] == "OR" && w[2] == "ALTER" {
		w = w[2:]
	}
	return len(w) > 1 && (w[0] == "CREATE" || w[0] == "ALTER") && slices.Contains([]string{"PROC", "PROCEDURE", "FUNCTION", "TRIGGER"}, w[1])
}

var identRE = regexp.MustCompile(`"[^"]*"|'[^']*'|` + "`[^`]*`" + `|\[[^\]]*\]|--[^\n]*|/\*(?s:.*?)\*/`)

// bareWords returns the upper-cased words outside quotes and comments.
func bareWords(sql string) []string {
	return strings.FieldsFunc(strings.ToUpper(identRE.ReplaceAllString(sql, " ")), func(r rune) bool { return !isWord(r) })
}
