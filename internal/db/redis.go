package db

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

var redisSyntax = syntax{lines: true, risk: redisRisk, changesSchema: redisChangesSchema, words: redisWords}

type redisConn struct {
	address, user, password string
	database                int
	tls                     *tls.Config // nil for none
}

func openRedis(ctx context.Context, c Connection, password string) (*redisConn, error) {
	r := &redisConn{address: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), user: c.User, password: password}
	if c.Database != "" {
		n, err := strconv.Atoi(c.Database)
		if err != nil || n < 0 {
			return nil, errors.New("Redis databases have numbers. Write one such as 0 as the database, or leave it empty.")
		}
		r.database = n
	}
	switch c.TLS {
	case "disable":
	case "verify-full":
		r.tls = &tls.Config{ServerName: c.Host}
	case "require":
		r.tls = &tls.Config{InsecureSkipVerify: true}
	default:
		if !speaksPlainRedis(ctx, r.address) {
			r.tls = &tls.Config{InsecureSkipVerify: true}
		}
	}
	s := &redisSession{c: r}
	defer s.Close()
	return r, s.connect(ctx)
}

// speaksPlainRedis asks without a password, because Redis cannot negotiate TLS:
// a port either uses it or not.
func speaksPlainRedis(ctx context.Context, address string) bool {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil {
		return false
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if _, err := io.WriteString(conn, "PING\r\n"); err != nil {
		return false
	}
	reply := make([]byte, 1)
	_, err = io.ReadFull(conn, reply)
	return err == nil && (reply[0] == '+' || reply[0] == '-') // PONG, or that it wants a password
}

func (c *redisConn) Close() error     { return nil }
func (c *redisConn) Session() Session { return &redisSession{c: c} }

func (c *redisConn) dial(ctx context.Context) (net.Conn, error) {
	if c.tls == nil {
		return new(net.Dialer).DialContext(ctx, "tcp", c.address)
	}
	return (&tls.Dialer{Config: c.tls}).DialContext(ctx, "tcp", c.address)
}

// redisSession owns one connection, which holds its MULTI, WATCH and SELECT.
type redisSession struct {
	c  *redisConn
	mu sync.Mutex

	raw      net.Conn
	client   *redis.Client
	conn     *redis.Conn // nil until it is needed
	database int         // that SELECT chose, or -1 if that is not certain
	multi    bool        // MULTI waits for its EXEC
}

func (s *redisSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discard()
}

func (s *redisSession) discard() {
	if s.conn != nil {
		s.raw.Close()
		s.conn.Close()
		s.client.Close()
		s.conn, s.multi = nil, false
	}
}

func (s *redisSession) InTransaction(context.Context) bool {
	if !s.mu.TryLock() { // a command runs
		return true
	}
	defer s.mu.Unlock()
	return s.multi
}

func (s *redisSession) connect(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	raw, err := s.c.dial(ctx)
	if err != nil {
		return err
	}
	// The client may use this connection only. If it opened another one by itself,
	// the next command could run in the wrong database.
	only := make(chan net.Conn, 1)
	only <- raw
	s.raw, s.database = raw, s.c.database
	s.client = redis.NewClient(&redis.Options{
		Addr: s.c.address, Username: s.c.user, Password: s.c.password, DB: s.c.database,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			select {
			case conn := <-only:
				return conn, nil
			default:
				return nil, errors.New("The server closed the connection.")
			}
		},
		DialerRetries: 1, MaxRetries: -1, ReadTimeout: -1, WriteTimeout: -1, DisableIdentity: true,
	})
	s.conn = s.client.Conn()
	defer context.AfterFunc(ctx, func() { raw.Close() })()
	if err := s.conn.Ping(ctx).Err(); err != nil {
		s.discard()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, io.EOF) {
			return errors.New("The server closed the connection. Check the port, and whether the server needs encryption (TLS).")
		}
		if redis.HasErrorPrefix(err, "NOAUTH") {
			return errors.New("This server needs a password. Leave the user empty unless the server has one set up for you.")
		}
		if redis.HasErrorPrefix(err, "WRONGPASS") {
			return errors.New("The server did not accept this login. Check the password, and leave the user empty unless the server has one set up for you.")
		}
		return err
	}
	_ = s.conn.ClientSetName(ctx, appName).Err() // not every login may do this
	return nil
}

// do runs work on the session's connection. Redis cannot stop a command, so a
// cancel closes the connection.
func (s *redisSession) do(ctx context.Context, work func(*redis.Conn) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		if err := s.connect(ctx); err != nil {
			return err
		}
	}
	raw := s.raw // a late cancel must not close the next one
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	err := work(s.conn)
	cancelled := !stop()
	if _, answered := errors.AsType[redis.Error](err); !cancelled && (err == nil || answered) {
		return err
	}
	s.discard()
	if cancelled {
		err = errors.New("Cancelled. The server may still finish this command.")
	}
	return fmt.Errorf("%w\nThe session was closed, so any open MULTI is gone and the next command runs in database %d.", err, s.c.database)
}

var (
	redisArg    = regexp.MustCompile(`^(?s:"((?:\\.|[^"\\])*)"|'((?:\\'|[^'])*)'|([^\s"']\S*))(?:\s+|$)`)
	redisEscape = regexp.MustCompile(`(?s)\\(?:x[0-9a-fA-F]{2}|.)`)
)

// redisArgs reads a command as redis-cli does, except that a quote inside a word
// is part of it. The command is the last line; those above it are comments.
func redisArgs(stmt string) ([]any, error) {
	line := strings.TrimSpace(stmt[strings.LastIndexByte(stmt, '\n')+1:])
	var args []any
	for line != "" {
		m := redisArg.FindStringSubmatch(line)
		if m == nil {
			return nil, errors.New(`Check the quotes in this command. Each one needs a partner with a space after it, and a quote inside quotes is written as \" or \'.`)
		}
		switch line[0] {
		case '"':
			args = append(args, redisEscape.ReplaceAllStringFunc(m[1], func(e string) string {
				if len(e) == 4 && e[1] == 'x' {
					b, _ := strconv.ParseUint(e[2:], 16, 8) // the pattern only lets digits through
					return string([]byte{byte(b)})
				}
				if at := strings.Index("nrtba", e[1:]); at >= 0 {
					return "\n\r\t\b\a"[at : at+1]
				}
				return e[1:]
			}))
		case '\'':
			args = append(args, strings.ReplaceAll(m[2], `\'`, `'`))
		default:
			args = append(args, m[3])
		}
		line = line[len(m[0]):]
	}
	if len(args) == 0 {
		return nil, errors.New("There is no command here.")
	}
	return args, nil
}

func redisRisk(stmt string) string {
	args, err := redisArgs(stmt)
	if err != nil { // then it does not run either
		return ""
	}
	switch strings.ToUpper(args[0].(string)) {
	case "FLUSHALL":
		return "Permanently removes every key in every database."
	case "FLUSHDB":
		return "Permanently removes every key in the database."
	case "FUNCTION":
		if len(args) > 1 && strings.EqualFold(args[1].(string), "FLUSH") {
			return "Permanently removes every function on the server."
		}
	case "SHUTDOWN":
		return "Stops the server."
	case "REPLICAOF", "SLAVEOF":
		if len(args) != 3 || !strings.EqualFold(args[1].(string), "NO") || !strings.EqualFold(args[2].(string), "ONE") {
			return "Replaces every key on this server with those of another one."
		}
	}
	return ""
}

// redisChangesSchema is about functions only, because any command can add a key.
func redisChangesSchema(stmt string) bool {
	args, err := redisArgs(stmt)
	return err == nil && strings.EqualFold(args[0].(string), "FUNCTION")
}

// returnsValue reports whether an OK is a stored text. The client reads it like the OK of a command that worked.
func returnsValue(name string, args []any) bool {
	if name == "SET" { // SET key value GET returns the old value
		return slices.ContainsFunc(args[min(len(args), 3):], func(arg any) bool { return strings.EqualFold(arg.(string), "GET") })
	}
	return slices.Contains([]string{"GET", "GETDEL", "GETEX", "GETSET", "GETRANGE", "SUBSTR", "LCS", "HGET", "HRANDFIELD",
		"LINDEX", "LPOP", "RPOP", "LMOVE", "BLMOVE", "RPOPLPUSH", "BRPOPLPUSH", "SPOP", "SRANDMEMBER", "RANDOMKEY",
		"ECHO", "PING", "EVAL", "EVAL_RO", "EVALSHA", "EVALSHA_RO", "FCALL", "FCALL_RO"}, name)
}

func (s *redisSession) Run(ctx context.Context, stmt string, limit int) (*Result, error) {
	args, err := redisArgs(stmt)
	if err != nil {
		return nil, err
	}
	name := strings.ToUpper(args[0].(string))
	if slices.Contains([]string{"MONITOR", "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "SYNC", "PSYNC"}, name) {
		return nil, fmt.Errorf("%s keeps sending replies, which cannot be shown here. Use redis-cli for it.", name)
	}
	started := time.Now()
	r := &Result{Statement: stmt, Columns: []Column{{Name: "value"}}}
	var reply any
	queued := false
	err = s.do(ctx, func(c *redis.Conn) (err error) {
		reply, err = c.Do(ctx, args...).Result()
		if name == "MULTI" && err == nil {
			s.multi = true
		} else if slices.Contains([]string{"EXEC", "DISCARD", "RESET"}, name) {
			s.multi = false
		}
		queued = s.multi && reply == "QUEUED"
		if err == nil && name == "RESET" {
			s.database = 0
		}
		if err == nil && name == "SELECT" {
			s.database = -1 // queued, and EXEC may never come
			if n, err := strconv.Atoi(args[1].(string)); err == nil && reply == "OK" {
				s.database = n
			}
		}
		r.database = s.database
		if errors.Is(err, redis.Nil) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	switch v := reply.(type) {
	case map[any]any:
		r.Columns = []Column{{Name: "field"}, {Name: "value"}}
		for field, value := range v {
			r.Rows = append(r.Rows, []any{redisCell(field), redisCell(value)})
		}
		sortByKey(r.Rows)
	case []any:
		for _, value := range v {
			r.Rows = append(r.Rows, []any{redisCell(value)})
		}
	default:
		if queued || v == "OK" && !returnsValue(name, args) {
			r.Columns, r.Affected, r.Notice = []Column{}, -1, v.(string)
			break
		}
		r.Rows = [][]any{{redisCell(v)}}
	}
	if limit > 0 && len(r.Rows) > limit {
		r.Rows, r.Truncated = r.Rows[:limit], true
	}
	r.DurationMS = time.Since(started).Milliseconds()
	return r, nil
}

func sortByKey(rows [][]any) {
	slices.SortFunc(rows, func(a, b []any) int { return strings.Compare(cellText(a[0]), cellText(b[0])) })
}

// redisCell keeps scalars as they are and turns nested values into JSON.
func redisCell(v any) any {
	plain := redisPlain(v)
	switch plain.(type) {
	case map[string]any, []any:
		data, err := marshal(plain)
		if err != nil {
			return err.Error()
		}
		return json.RawMessage(data)
	}
	return plain
}

func redisPlain(v any) any {
	switch v := v.(type) {
	case string:
		if !utf8.ValidString(v) {
			return []byte(v)
		}
	case float64:
		return normalise(v, "") // JSON has no infinity
	case *big.Int:
		return json.Number(v.String())
	case error: // of one command inside EXEC
		return v.Error()
	case []any:
		list := make([]any, len(v))
		for i := range v {
			list[i] = redisPlain(v[i])
		}
		return list
	case map[any]any:
		m := make(map[string]any, len(v))
		for name, value := range v {
			m[cellText(redisPlain(name))] = redisPlain(value)
		}
		return m
	}
	return v
}

// redisScan calls each with batches of keys until that returns an error. A key can come twice.
func redisScan(ctx context.Context, c *redis.Conn, match string, each func(keys []string) error) error {
	for cursor := uint64(0); ; {
		keys, next, err := c.Scan(ctx, cursor, match, 1000).Result()
		if err == nil {
			err = each(keys)
		}
		if errors.Is(err, errStop) || err == nil && next == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		cursor = next
	}
}

var globEscape = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// Schema lists patterns instead of tables: every key, and one for each beginning up to a colon.
func (c *redisConn) Schema(ctx context.Context) ([]Schema, error) {
	s := &redisSession{c: c}
	defer s.Close()
	groups, read := map[string]bool{}, 0
	var functions []Function
	err := s.do(ctx, func(conn *redis.Conn) error {
		libraries, err := conn.FunctionList(ctx, redis.FunctionListQuery{}).Result()
		if _, answered := errors.AsType[redis.Error](err); err != nil && !answered { // older servers and some users have no access to them
			return err
		}
		for _, library := range libraries {
			for _, f := range library.Functions {
				functions = append(functions, Function{Name: f.Name, Kind: ScalarFunction, ID: library.Name, Call: "FCALL " + f.Name + " 0"})
			}
		}
		slices.SortFunc(functions, func(a, b Function) int { return strings.Compare(a.Name, b.Name) })
		return redisScan(ctx, conn, "*", func(keys []string) error {
			for _, key := range keys {
				if group, _, ok := strings.Cut(key, ":"); ok && utf8.ValidString(group) {
					groups[globEscape.Replace(group)+":*"] = true
				}
			}
			// shortcut: groups past these limits are not listed, raise them if people miss some
			if read += len(keys); read >= 100_000 || len(groups) >= 1000 {
				return errStop
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	tables := []Table{{Name: "*", Columns: []ColumnInfo{}}}
	for group := range groups {
		tables = append(tables, Table{Name: group, Columns: []ColumnInfo{}})
	}
	slices.SortFunc(tables[1:], func(a, b Table) int { return strings.Compare(a.Name, b.Name) })
	return []Schema{{Name: "Keys", Tables: tables, Functions: functions}}, nil
}

var redisQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)

// Definition returns the command that loads the library of a function, which is its ID.
func (c *redisConn) Definition(ctx context.Context, _, _, name, id string) (string, error) {
	s := &redisSession{c: c}
	defer s.Close()
	var code string
	err := s.do(ctx, func(conn *redis.Conn) error {
		found, err := conn.FunctionList(ctx, redis.FunctionListQuery{LibraryNamePattern: globEscape.Replace(id), WithCode: true}).Result()
		if len(found) > 0 {
			code = found[0].Code
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if code == "" {
		return definitionOf(name, "")
	}
	return `FUNCTION LOAD REPLACE "` + redisQuote.Replace(code) + `"`, nil
}

// redisReads says how to read each type, unless its size is over the limit:
// reading a huge value would hold up every other client of the server.
var redisReads = map[any]struct {
	size  string
	limit int64
	read  func(key string) []any
}{
	"string": {"STRLEN", 100_000, func(key string) []any { return []any{"GET", key} }},
	"list":   {"LLEN", 1000, func(key string) []any { return []any{"LRANGE", key, 0, -1} }},
	"hash":   {"HLEN", 1000, func(key string) []any { return []any{"HGETALL", key} }},
	"set":    {"SCARD", 1000, func(key string) []any { return []any{"SMEMBERS", key} }},
	"zset":   {"ZCARD", 1000, func(key string) []any { return []any{"ZRANGE", key, 0, -1, "WITHSCORES"} }},
	"stream": {"XLEN", 1000, func(key string) []any { return []any{"XRANGE", key, "-", "+"} }},
}

// redisEach runs a command for each key at once. It leaves out those that are nil,
// and the reply is nil for a key that has got another type since it was asked for.
func redisEach(ctx context.Context, c *redis.Conn, keys []string, command func(i int, key string) []any) ([]any, error) {
	p := c.Pipeline()
	sent, out := make([]*redis.Cmd, len(keys)), make([]any, len(keys))
	for i, key := range keys {
		if args := command(i, key); args != nil {
			sent[i] = p.Do(ctx, args...)
		}
	}
	_, _ = p.Exec(ctx) // each command has its own error
	for i, cmd := range sent {
		if cmd == nil {
			continue
		}
		v, err := cmd.Result()
		if err != nil && !errors.Is(err, redis.Nil) && !redis.HasErrorPrefix(err, "WRONGTYPE") {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// redisBrowsed is what Browse returns. No command has as many columns.
var redisBrowsed = []Column{{Name: "key"}, {Name: "type"}, {Name: "ttl", Type: "seconds"}, {Name: "size"}, {Name: "value"}}

func (s *redisSession) Browse(ctx context.Context, req BrowseRequest) (*Result, error) {
	started := time.Now()
	r := &Result{Statement: "SCAN 0 MATCH " + strconv.Quote(req.Table), Columns: redisBrowsed}
	seen := map[string]bool{}
	err := s.do(ctx, func(c *redis.Conn) error {
		r.database = s.database
		return redisScan(ctx, c, req.Table, func(keys []string) error {
			keys = slices.DeleteFunc(keys, func(key string) bool {
				again := seen[key]
				seen[key] = true
				return again
			})
			for rest := keys; len(rest) > 0; {
				keys := rest
				if req.Limit > 0 { // one more tells whether there are more
					keys = rest[:min(len(rest), req.Limit+1-len(r.Rows))]
				}
				rest = rest[len(keys):] // needed if some of the others are gone
				types, err := redisEach(ctx, c, keys, func(_ int, key string) []any { return []any{"TYPE", key} })
				if err != nil {
					return err
				}
				ttls, err := redisEach(ctx, c, keys, func(_ int, key string) []any { return []any{"TTL", key} })
				if err != nil {
					return err
				}
				sizes, err := redisEach(ctx, c, keys, func(i int, key string) []any {
					if how, ok := redisReads[types[i]]; ok {
						return []any{how.size, key}
					}
					return nil
				})
				if err != nil {
					return err
				}
				values, err := redisEach(ctx, c, keys, func(i int, key string) []any {
					how := redisReads[types[i]]
					if size, ok := sizes[i].(int64); ok && size <= how.limit {
						return how.read(key)
					}
					if types[i] != "none" {
						r.Notice = "Values that are very large or of a special type are left empty. Read them with a command."
					}
					return nil
				})
				if err != nil {
					return err
				}
				for i, key := range keys {
					if types[i] == "none" || ttls[i] == int64(-2) { // expired since the scan
						continue
					}
					if ttls[i] == int64(-1) {
						ttls[i] = nil
					}
					r.Rows = append(r.Rows, []any{redisCell(key), types[i], ttls[i], sizes[i], redisCell(values[i])})
				}
				if req.Limit > 0 && len(r.Rows) > req.Limit {
					r.Rows, r.Truncated = r.Rows[:req.Limit], true
					return errStop
				}
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sortByKey(r.Rows)
	r.DurationMS = time.Since(started).Milliseconds()
	return r, nil
}

var errRedisEdit = errors.New("Only strings and the fields of hashes can be modified here. Change other values with a command.")

// redisSource finds the string, or the field of a hash, that a row shows, and which column has its value.
func redisSource(r *Result, row int) (key string, field *string, column int, err error) {
	values, err := r.row(row)
	if err != nil {
		return "", nil, 0, err
	}
	args, err := redisArgs(r.Statement)
	if err != nil {
		return "", nil, 0, err
	}
	command := strings.ToUpper(args[0].(string))
	switch {
	case len(r.Columns) == len(redisBrowsed):
		key, column = redisText(values[0]), 4
		if values[1] == "hash" {
			return "", nil, 0, fmt.Errorf("Run HGETALL %s in a query, then modify a row of its result.", strconv.Quote(key))
		}
		if values[1] != "string" {
			return "", nil, 0, errRedisEdit
		}
	case command == "HGETALL" && len(r.Columns) == 2: // one column if the server is too old to name fields
		name := redisText(values[0])
		key, field, column = args[1].(string), &name, 1
	case command == "GET":
		key = args[1].(string)
	default:
		return "", nil, 0, errRedisEdit
	}
	if values[column] == nil {
		return "", nil, 0, errors.New("There is no value to modify here, because the key does not exist or its value is too large. Use a command such as SET.")
	}
	if r.database < 0 {
		return "", nil, 0, errors.New("SELECT ran inside MULTI, so it is not certain which database this row is in. Run SELECT and the query again, then modify it.")
	}
	return key, field, column, nil
}

// redisText undoes redisCell for a string.
func redisText(cell any) string {
	if b, ok := cell.([]byte); ok {
		return string(b)
	}
	return cell.(string)
}

func (s *redisSession) Fields(_ context.Context, r *Result, row int) ([]Field, error) {
	_, _, column, err := redisSource(r, row)
	if err != nil {
		return nil, err
	}
	var keys []int
	if column > 0 {
		keys = []int{0}
	}
	return r.fields(row, keys, func(i int, _ any) string {
		if i != column {
			return "Only the value can be modified"
		}
		return ""
	})
}

// UpdateRow uses a connection of its own, in the database the row came from:
// the session may have moved to another one, or have a MULTI open.
func (s *redisSession) UpdateRow(ctx context.Context, r *Result, row int, changes []Change) ([]any, error) {
	key, field, column, err := redisSource(r, row)
	if err != nil {
		return nil, err
	}
	old := r.Rows[row]
	if len(changes) == 0 {
		return old, nil
	}
	if len(changes) > 1 || changes[0].Column != column {
		return nil, errors.New("Only the value can be modified.")
	}
	if changes[0].Value == nil {
		return nil, errors.New("Redis has no NULL. Remove a key with DEL, or a field with HDEL.")
	}
	text := *changes[0].Value
	if _, binary := old[column].([]byte); binary {
		data, err := parseHex(text)
		if err != nil {
			return nil, err
		}
		text = string(data)
	}

	c := *s.c
	c.database = r.database
	edit := &redisSession{c: &c}
	defer edit.Close()
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := edit.connect(ctx); err != nil {
		return nil, err
	}
	raw := edit.raw
	defer context.AfterFunc(ctx, func() { raw.Close() })()

	// From WATCH on, the change is refused if anyone else touches the key.
	if err := edit.conn.Do(ctx, "WATCH", key).Err(); err != nil {
		return nil, err
	}
	read, write := []any{"GET", key}, []any{"SET", key, text, "KEEPTTL"}
	if field != nil {
		read, write = []any{"HGET", key, *field}, []any{"HSET", key, *field, text}
	}
	now, err := edit.conn.Do(ctx, read...).Result()
	if errors.Is(err, redis.Nil) || err != nil && strings.HasPrefix(err.Error(), "WRONGTYPE") {
		return nil, errStale
	}
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(redisCell(now), old[column]) {
		return nil, errStale
	}
	var expires int64 // of the field, which HSET would forget
	if field != nil {
		reply, err := edit.conn.Do(ctx, "HPEXPIRETIME", key, "FIELDS", 1, *field).Int64Slice()
		if err != nil && !strings.Contains(err.Error(), "unknown command") { // before Redis 7.4 fields could not expire
			return nil, err
		}
		if len(reply) == 1 {
			expires = reply[0]
		}
	}
	_, err = edit.conn.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Do(ctx, write...)
		if expires > 0 {
			p.Do(ctx, "HPEXPIREAT", key, expires, "FIELDS", 1, *field)
		}
		return nil
	})
	if errors.Is(err, redis.TxFailedErr) {
		return nil, errStale
	}
	if err != nil {
		return nil, err
	}
	next := slices.Clone(old)
	next[column] = redisCell(text)
	if len(next) == len(redisBrowsed) {
		next[3] = int64(len(text))
	}
	return next, nil
}

var errRedisTransfer = errors.New("Redis keys cannot be exported or imported here.")

func (c *redisConn) Export(context.Context, string, TransferRequest, func(int64)) ([]string, error) {
	return nil, errRedisTransfer
}

func (c *redisConn) Import(context.Context, string, TransferRequest, func(int64)) error {
	return errRedisTransfer
}
