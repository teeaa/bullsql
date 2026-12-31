package db

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRedisArgs(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []any
	}{
		{"-- note\n  GET  a ", []any{"GET", "a"}},
		{`SET "a b" ""`, []any{"SET", "a b", ""}},
		{`SET a "\x00\xff\n\"\q"`, []any{"SET", "a", "\x00\xff\n\"q"}},
		{`SET a 'it\'s \n'`, []any{"SET", "a", `it's \n`}},
		{`SET a {"b":"it's"}`, []any{"SET", "a", `{"b":"it's"}`}},
		{`SET a '{"b": 1}'`, []any{"SET", "a", `{"b": 1}`}},
		{`SET a "b`, nil},
		{`SET a "b"c`, nil},
		{"", nil},
	} {
		if got, err := redisArgs(tc.in); !reflect.DeepEqual(got, tc.want) || (err == nil) != (tc.want != nil) {
			t.Errorf("%s: got %q, %v", tc.in, got, err)
		}
	}
}

func TestSpeaksPlainRedis(t *testing.T) {
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	if speaksPlainRedis(t.Context(), s.Listener.Addr().String()) {
		t.Error("a TLS port was taken for a plain one")
	}
}

func TestRedis(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	c := Connection{Engine: Redis, Host: "127.0.0.1", Port: 63799, Database: "15", TLS: "prefer"}
	conn, err := Open(t.Context(), c, "test")
	if err != nil {
		t.Fatal(err)
	}
	for password, want := range map[string]string{"": "needs a password", "wrong": "did not accept this login"} {
		if _, err := Open(t.Context(), c, password); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("password %q: %v", password, err)
		}
	}
	s := conn.Session()
	defer s.Close()
	run(t, s, "FLUSHDB") // from an earlier run
	defer run(t, s, "FLUSHDB")

	if r := run(t, s, "SET plain 007"); len(r.Columns) != 0 || r.Affected != -1 || r.Notice != "OK" {
		t.Errorf("status: %+v", r)
	}
	run(t, s, "SET ok OK")
	run(t, s, `SET user:1:bin "\xff\x00" EX 1000`)
	run(t, s, "HSET user:1 name Ann age 30")
	run(t, s, "RPUSH user:list a b")
	run(t, s, "ZADD odd*:z 1.5 a inf b")
	run(t, s, "XADD odd*:s 1-1 f v")
	run(t, s, "EVAL \"for i=1,1001 do redis.call('SADD','big',i) end\" 0")
	for stmt, want := range map[string]string{
		"GET plain":                     `{ "value": "007" }`,
		"GET nope":                      `{ "value": null }`,
		"GET ok":                        `{ "value": "OK" }`,
		"SET ok OK GET":                 `{ "value": "OK" }`,
		"ECHO QUEUED":                   `{ "value": "QUEUED" }`,
		"GET user:1:bin":                `{ "value": "0xff00" }`,
		"STRLEN plain":                  `{ "value": 3 }`,
		"HGETALL user:1":                `{ "field": "age", "value": "30" } { "field": "name", "value": "Ann" }`,
		"LRANGE user:list 0 -1":         `{ "value": "a" } { "value": "b" }`,
		"ZRANGE odd*:z 0 -1 WITHSCORES": `{ "value": [ "a", 1.5 ] } { "value": [ "b", "+Inf" ] }`,
		"XRANGE odd*:s - +":             `{ "value": [ "1-1", [ "f", "v" ] ] }`,
	} {
		if got := strings.Join(strings.Fields(rowsJSON(t, run(t, s, stmt))), " "); got != want {
			t.Errorf("%s: got %s", stmt, got)
		}
	}
	if r, err := s.Run(t.Context(), "LRANGE user:list 0 -1", 1); err != nil || len(r.Rows) != 1 || !r.Truncated {
		t.Errorf("limit: %v %+v", err, r)
	}
	for _, stmt := range []string{"NOPE", "LPUSH plain a", "MONITOR", `GET "a`} {
		if _, err := s.Run(t.Context(), stmt, 0); err == nil || strings.Contains(err.Error(), "session was closed") {
			t.Errorf("%s: %v", stmt, err)
		}
	}

	schema, err := conn.Schema(t.Context())
	if got := strings.Join(tableNames(schema), " "); err != nil || got != `* odd\*:* user:*` {
		t.Errorf("%v %s", err, got)
	}
	load := `FUNCTION LOAD REPLACE "#!lua name=bulltest\nredis.register_function('bulltest', function() return \"a\\\\b\" end)"`
	run(t, s, load)
	defer run(t, s, "FUNCTION DELETE bulltest")
	schema, err = conn.Schema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(schema[0].Functions, func(f Function) bool { return f.Name == "bulltest" })
	if at < 0 || schema[0].Functions[at].Call != "FCALL bulltest 0" {
		t.Fatalf("got %+v", schema[0].Functions)
	}
	if got := rowsJSON(t, run(t, s, "FCALL bulltest 0")); got != `{ "value": "a\\b" }`+"\n" {
		t.Errorf("got %s", got)
	}
	if got, err := conn.(Definer).Definition(t.Context(), ScalarFunction, "Keys", "bulltest", "bulltest"); err != nil || got != load {
		t.Errorf("%v: got %s, want %s", err, got, load)
	}
	r, err := s.Browse(t.Context(), BrowseRequest{Table: "user:*"})
	if err != nil || len(r.Rows) != 3 || r.Rows[1][2] == nil {
		t.Fatalf("%v %+v", err, r)
	}
	r.Rows[1][2] = nil // the time left changes
	if got, want := strings.Join(strings.Fields(rowsJSON(t, r)), " "), `{ "key": "user:1", "type": "hash", "ttl": null, "size": 2, "value": { "age": "30", "name": "Ann" } } `+
		`{ "key": "user:1:bin", "type": "string", "ttl": null, "size": 2, "value": "0xff00" } { "key": "user:list", "type": "list", "ttl": null, "size": 2, "value": [ "a", "b" ] }`; got != want {
		t.Errorf("got %s", got)
	}
	if r, err := s.Browse(t.Context(), BrowseRequest{Table: "big"}); err != nil || r.Rows[0][3] != int64(1001) || r.Rows[0][4] != nil || r.Notice == "" {
		t.Errorf("a big value: %v %+v", err, r)
	}
	if r, err := s.Browse(t.Context(), BrowseRequest{Table: "*", Limit: 2}); err != nil || len(r.Rows) != 2 || !r.Truncated {
		t.Errorf("limit: %v %+v", err, r)
	}

	run(t, s, "MULTI")
	if !s.(Transactor).InTransaction(t.Context()) {
		t.Error("it does not see the open MULTI")
	}
	if r := run(t, s, "SET plain 1"); r.Notice != "QUEUED" {
		t.Errorf("queued: %+v", r)
	}
	if r := run(t, conn.Session(), "GET plain"); r.Rows[0][0] != "007" {
		t.Error("another session saw an open MULTI")
	}
	run(t, s, "EXEC")
	if s.(Transactor).InTransaction(t.Context()) {
		t.Error("EXEC did not end it")
	}

	// Cancelling must end a command that waits, and say that SELECT is forgotten.
	run(t, s, "SELECT 14")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	started := time.Now()
	if _, err := s.Run(ctx, "BLPOP nothing 0", 0); err == nil || !strings.Contains(err.Error(), "Cancelled") || !strings.Contains(err.Error(), "database 15") {
		t.Errorf("cancel: %v", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Error("the cancel took too long")
	}
	// So must a connection that the server drops, instead of opening another one unseen.
	id := cellText(run(t, s, "CLIENT ID").Rows[0][0])
	if r := run(t, s, "GET plain"); r.Rows[0][0] != "1" {
		t.Errorf("after the cancel: %+v", r)
	}
	run(t, s, "SELECT 14")
	other := conn.Session()
	defer other.Close()
	run(t, other, "CLIENT KILL ID "+id)
	if _, err := s.Run(t.Context(), "FLUSHDB", 0); err == nil || !strings.Contains(err.Error(), "database 15") {
		t.Errorf("dropped: %v", err)
	}
	if r := run(t, s, "GET plain"); r.Rows[0][0] != "1" {
		t.Error("a command ran in another database")
	}
}

// TestRedisBrowseChanges has a server whose keys expire or get another type while they are read.
func TestRedisBrowseChanges(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	replies := map[string]string{
		"PING": "+PONG", "SCAN": "*2\r\n$1\r\n0\r\n*5\r\n$1\r\na\r\n$1\r\nb\r\n$1\r\nc\r\n$1\r\nd\r\n$1\r\ne",
		"TYPE a": "+none", "TYPE": "+string", "TTL b": ":-2", "TTL": ":-1", "STRLEN c": "-WRONGTYPE it is a list now", "STRLEN": ":1", "GET": "$1\r\nv",
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for in := bufio.NewReader(conn); ; {
			var count, length int
			if _, err := fmt.Fscanf(in, "*%d\r\n", &count); err != nil {
				return
			}
			args := make([]string, count)
			for i := range args {
				fmt.Fscanf(in, "$%d\r\n", &length)
				arg := make([]byte, length+2)
				io.ReadFull(in, arg)
				args[i] = string(arg[:length])
			}
			name := strings.ToUpper(args[0])
			reply := "-ERR unknown command"
			if r, ok := replies[name]; ok {
				reply = r
			}
			if count > 1 {
				if r, ok := replies[name+" "+args[1]]; ok {
					reply = r
				}
			}
			io.WriteString(conn, reply+"\r\n")
		}
	}()
	s := (&redisConn{address: listener.Addr().String()}).Session()
	defer s.Close()
	r, err := s.Browse(t.Context(), BrowseRequest{Table: "*", Limit: 2})
	if err != nil || !r.Truncated {
		t.Fatalf("%v %+v", err, r)
	}
	if got, want := strings.Join(strings.Fields(rowsJSON(t, r)), " "), `{ "key": "c", "type": "string", "ttl": null, "size": null, "value": null } `+
		`{ "key": "d", "type": "string", "ttl": null, "size": 1, "value": "v" }`; got != want {
		t.Errorf("got %s", got)
	}
}

func TestRedisEdit(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	conn, err := Open(t.Context(), Connection{Engine: Redis, Host: "127.0.0.1", Port: 63799, Database: "13", TLS: "disable"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	s, other := conn.Session(), conn.Session()
	defer s.Close()
	defer other.Close()
	run(t, s, "FLUSHDB") // from an earlier run
	defer run(t, other, "FLUSHDB")
	value := func(stmt string) string {
		t.Helper()
		r := run(t, other, stmt)
		return cellText(r.Rows[0][len(r.Columns)-1])
	}
	save := func(r *Result, row, column int, text string) ([]any, error) {
		return s.UpdateRow(t.Context(), r, row, []Change{{Column: column, Value: &text}})
	}

	// A string, from its group, keeps its time to live.
	run(t, s, "SET a:1 old EX 1000")
	r, err := s.Browse(t.Context(), BrowseRequest{Table: "a:*"})
	if err != nil {
		t.Fatal(err)
	}
	if f, err := s.Fields(t.Context(), r, 0); err != nil || f[0].Locked == "" || !f[0].Key || f[4].Locked != "" || *f[4].Value != "old" {
		t.Errorf("fields: %v %+v", err, f)
	}
	if row, err := save(r, 0, 4, "néw"); err != nil || row[4] != "néw" || row[3] != int64(4) || value("GET a:1") != "néw" {
		t.Errorf("string: %v %v", err, row)
	}
	if value("TTL a:1") == "-1" {
		t.Error("the key no longer expires")
	}
	if _, err := save(r, 0, 4, "again"); !errors.Is(err, errStale) || value("GET a:1") != "néw" {
		t.Errorf("a changed value was overwritten: %v", err)
	}
	if _, err := save(r, 0, 0, "b"); err == nil {
		t.Error("the key was modified")
	}
	if _, err := s.UpdateRow(t.Context(), r, 0, []Change{{Column: 4}}); err == nil || !strings.Contains(err.Error(), "NULL") {
		t.Errorf("null: %v", err)
	}

	// A field of a hash keeps its own time to live, and the other fields.
	run(t, s, `HSET h f old g "\xff" n 1`)
	run(t, s, "HEXPIRE h 1000 FIELDS 1 f")
	r = run(t, s, "-- note\nhgetall h")
	if row, err := save(r, 0, 1, ""); err != nil || row[1] != "" || value("HGET h f") != "" || value("HGET h n") != "1" {
		t.Errorf("field: %v %v", err, row)
	}
	if value("HTTL h FIELDS 1 f") == "-1" {
		t.Error("the field no longer expires")
	}
	if _, err := save(r, 1, 1, "text"); err == nil {
		t.Error("text was taken for binary")
	}
	if _, err := save(r, 1, 1, "0xfe00"); err != nil || value("HGET h g") != "0xfe00" {
		t.Errorf("binary: %v", err)
	}
	run(t, s, "HDEL h n")
	if _, err := save(r, 2, 1, "2"); !errors.Is(err, errStale) {
		t.Errorf("a removed field came back: %v", err)
	}

	// The row's own database is changed, whatever the session does in the meantime.
	run(t, s, "SET same x")
	r = run(t, s, "GET same")
	run(t, s, "SELECT 12")
	run(t, s, "SET same x EX 60")
	run(t, s, "MULTI")
	run(t, s, "SET same y")
	if _, err := save(r, 0, 0, "z"); err != nil || value("GET same") != "z" {
		t.Errorf("another database: %v", err)
	}
	run(t, s, "SELECT 13")
	run(t, s, "DISCARD")
	r = run(t, s, "GET same")
	if _, err := save(r, 0, 0, "z"); r.Rows[0][0] != "x" || err == nil || !strings.Contains(err.Error(), "inside MULTI") {
		t.Errorf("an uncertain database: %v %v", err, r.Rows)
	}
	run(t, s, "DEL same")
	run(t, s, "SELECT 13")

	run(t, s, "SET same 1")
	r = run(t, s, "GET same")
	run(t, s, "DEL same")
	run(t, s, "RPUSH same 1")
	if _, err := save(r, 0, 0, "2"); !errors.Is(err, errStale) {
		t.Errorf("another type: %v", err)
	}
	for _, stmt := range []string{"LRANGE same 0 -1", "GET nope", "STRLEN a:1"} {
		if _, err := s.Fields(t.Context(), run(t, s, stmt), 0); err == nil {
			t.Errorf("%s can be modified", stmt)
		}
	}
	if r, err = s.Browse(t.Context(), BrowseRequest{Table: "h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fields(t.Context(), r, 0); err == nil || !strings.Contains(err.Error(), `HGETALL "h"`) {
		t.Errorf("a whole hash: %v", err)
	}
}
