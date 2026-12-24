package db

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var zzBlock = regexp.MustCompile("(?s)(## Book club)|```(?:sql|redis)\n(.*?)```")

func TestZZExamples(t *testing.T) {
	lite := filepath.Join(t.TempDir(), "x.db")
	os.WriteFile(lite, nil, 0o600)
	for _, e := range []struct {
		name, file string
		c          Connection
	}{
		{"postgres", "postgres", Connection{Engine: Postgres, Host: "127.0.0.1", Port: 55001, User: "postgres", Database: "shop", TLS: "prefer"}},
		{"mysql", "mysql", Connection{Engine: MySQL, Host: "127.0.0.1", Port: 55002, User: "root", Database: "shop", TLS: "prefer"}},
		{"mariadb", "mysql", Connection{Engine: MySQL, Host: "127.0.0.1", Port: 55003, User: "root", Database: "shop", TLS: "prefer"}},
		{"sqlserver", "sqlserver", Connection{Engine: SQLServer, Host: "127.0.0.1", Port: 55004, User: "sa", Database: "shop", TLS: "prefer"}},
		{"sqlite", "sqlite", Connection{Engine: SQLite, File: lite}},
		{"dynamodb", "dynamodb", Connection{Engine: Dynamo, Endpoint: "http://127.0.0.1:55005", Region: "eu-west-1", User: "test"}},
		{"redis", "redis", Connection{Engine: Redis, Host: "127.0.0.1", Port: 55006, TLS: "prefer"}},
	} {
		t.Run(e.name, func(t *testing.T) {
			text, err := os.ReadFile("../../docs/example-queries/" + e.file + ".md")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := Open(t.Context(), e.c, "test")
			if err != nil {
				t.Fatal(err)
			}
			snap := func() string {
				s := conn.Session()
				defer s.Close()
				var b strings.Builder
				qs := []string{"users", "products", "orders", "order_items"}
				if e.c.Engine == Redis {
					qs = []string{"*"}
				}
				if e.c.Engine == Dynamo {
					qs = []string{"shop-users", "shop-orders", "bookclub-books", "bookclub-loans"}
				}
				schema := map[string]string{Postgres: "public", MySQL: "shop", SQLServer: "dbo", SQLite: "main"}[e.c.Engine]
				for _, q := range qs {
					r, err := s.Browse(t.Context(), BrowseRequest{Schema: schema, Table: q})
					if err != nil {
						return "no snapshot: " + err.Error()
					}
					if e.c.Engine == Redis {
						for _, row := range r.Rows {
							row[2] = nil
						}
					}
					fmt.Fprintf(&b, "%s %d\n%s", q, len(r.Rows), rowsJSON(t, r))
				}
				return b.String()
			}
			before := snap()
			s := conn.Session()
			for i, m := range zzBlock.FindAllStringSubmatch(string(text), -1) {
				if m[1] != "" {
					if e.c.Engine == Postgres || e.c.Engine == SQLServer {
						c := e.c
						c.Database = "bookclub"
						bc, err := Open(t.Context(), c, "test")
						if err != nil {
							t.Fatal(err)
						}
						s = bc.Session()
					}
					continue
				}
				for _, st := range Split(e.c.Engine, m[2]) {
					short := strings.Join(strings.Fields(st.body()), " ")
					if len(short) > 110 {
						short = short[:110]
					}
					r, err := s.Run(t.Context(), st.Text, 0)
					if err != nil {
						t.Errorf("FAILED %s\n   %v", short, err)
						continue
					}
					js := ""
					if len(r.Rows) > 0 {
						js = strings.Join(strings.SplitN(rowsJSON(t, r), "\n", 3)[:1], " | ")
						if len(js) > 230 {
							js = js[:230]
						}
					}
					fmt.Printf("[%s] %s\n    rows=%d affected=%d notice=%q risk=%q %s\n", e.name, short, len(r.Rows), r.Affected, r.Notice, Risk(e.c.Engine, st.Text), js)
				}
				if e.name == "sqlite" && i == 0 {
					before = snap()
				}
			}
			s.Close()
			if after := snap(); after != before || strings.HasPrefix(before, "no snap") {
				t.Errorf("data changed: %d %d %.200s", len(before), len(after), before)
			}
		})
	}
}
