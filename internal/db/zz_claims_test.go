package db

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestZZClaims(t *testing.T) {
	lite := filepath.Join(t.TempDir(), "x.db")
	os.WriteFile(lite, nil, 0o600)
	count := "SELECT u.country, COUNT(DISTINCT o.id) AS n FROM users u JOIN orders o ON o.user_id = u.id WHERE o.status <> 'cancelled' GROUP BY u.country ORDER BY n"
	pg := Connection{Engine: Postgres, Host: "127.0.0.1", Port: 55001, User: "postgres", Database: "shop", TLS: "prefer"}
	my := Connection{Engine: MySQL, Host: "127.0.0.1", Port: 55002, User: "root", Database: "shop", TLS: "prefer"}
	ma := my
	ma.Port = 55003
	for _, e := range []struct {
		name  string
		c     Connection
		stmts []string
	}{
		{"pg", pg, []string{count, "SELECT * FROM bookclub.public.books", "BEGIN", "SELECT nope", "SELECT 1", "ROLLBACK", `\d users`, "COPY users FROM stdin"}},
		{"mysql", my, []string{count, "DELETE FROM orders WHERE id = 99999 RETURNING *", "SELECT 1 FROM users FULL OUTER JOIN orders ON 1=1", "SELECT attributes->>'$.weight_g' FROM products LIMIT 1"}},
		{"maria", ma, []string{count, "DELETE FROM orders WHERE id = 99999 RETURNING *", "INSERT INTO orders (user_id, ordered_at) SELECT 1, NOW() FROM users WHERE id = 0 RETURNING *", "UPDATE orders SET status='paid' WHERE id = 99999 RETURNING *", "SELECT users.id FROM users FULL OUTER JOIN orders ON 1=1", "SELECT attributes->>'$.weight_g' FROM products LIMIT 1"}},
		{"mssql", Connection{Engine: SQLServer, Host: "127.0.0.1", Port: 55004, User: "sa", Database: "shop", TLS: "prefer"}, []string{count, "DECLARE @a INT = 1; SELECT @a AS first; SELECT 2 AS second;", "SELECT * FROM users LIMIT 1", "DELETE FROM users WHERE id = 1"}},
		{"sqlite", Connection{Engine: SQLite, File: lite}, []string{"TRUNCATE TABLE x", ".tables", "CREATE TABLE a (n NUMERIC)", "INSERT INTO a VALUES (0.1), (0.2)", "SELECT sum(n) FROM a", "SELECT 'É' LIKE 'é', 'E' LIKE 'e'", "DELETE FROM a"}},
		{"dynamo", Connection{Engine: Dynamo, Endpoint: "http://127.0.0.1:55005", Region: "eu-west-1", User: "test"}, []string{
			`SELECT COUNT(*) FROM "shop-users"`, `SELECT DISTINCT country FROM "shop-users"`, `SELECT * FROM "shop-users" LIMIT 1`, `SELECT * FROM "shop-users" WHERE name LIKE 'User%'`,
			`SELECT * FROM "shop-users" ORDER BY age`, `SELECT * FROM "shop-orders" ORDER BY orderedAt`, `SELECT * FROM "shop-orders" WHERE email = 'user1@example.com' ORDER BY total`,
			`SELECT * FROM "shop-users" u, "shop-orders" o WHERE u.email = o.email`, `SELECT country FROM "shop-users" GROUP BY country`,
			`DELETE FROM "shop-users" WHERE country = 'FI'`, `UPDATE "shop-users" SET age = 1`, `INSERT INTO "shop-users" VALUE {'email': 'user1@example.com'}`,
			`UPDATE "shop-users" SET email = 'x' WHERE email = 'user1@example.com'`, "BEGIN", `CREATE TABLE x (id INT)`, `SELECT * FROM shop-users`, `SELECT * FROM "shop-users" WHERE contains(name, 'user')`}},
		{"redis", Connection{Engine: Redis, Host: "127.0.0.1", Port: 55006, TLS: "prefer"}, []string{"JSON.GET x", "FT.SEARCH i x", "MULTI", "SET zz:a hi", "INCR zz:a", "SET zz:b 1", "EXEC", "GET zz:b", "DEL zz:a zz:b", "MONITOR", "SUBSCRIBE a", "PSUBSCRIBE a"}},
	} {
		conn, err := Open(t.Context(), e.c, "test")
		if err != nil {
			t.Fatal(err)
		}
		s := conn.Session()
		for _, st := range e.stmts {
			r, err := s.Run(t.Context(), st, 0)
			if err != nil {
				fmt.Printf("[%s] %.90s\n    ERR %.200v\n", e.name, st, err)
				continue
			}
			js := rowsJSON(t, r)
			fmt.Printf("[%s] %.90s\n    ok rows=%d notice=%q risk=%q %.330q\n", e.name, st, len(r.Rows), r.Notice, Risk(e.c.Engine, st), js)
		}
		s.Close()
		conn.Close()
	}
}
