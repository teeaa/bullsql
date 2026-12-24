package main

import (
	"testing"

	"bullsql/internal/db"
)

func TestQuoteName(t *testing.T) {
	for _, tc := range [][3]string{{db.MySQL, "a`b", "`a``b`"}, {db.Postgres, `a"b`, `"a""b"`}, {db.SQLServer, "a]b[", "[a]]b[]"}} {
		if got := quoteName(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%s: got %s, want %s", tc[0], got, tc[2])
		}
	}
}

func TestHomeSchema(t *testing.T) {
	for engine, want := range map[string]string{db.Postgres: "public", db.MySQL: "shop", "": "shop"} {
		if got := homeSchema(db.Connection{Engine: engine, Database: "shop"}); got != want {
			t.Errorf("%q: got %q, want %q", engine, got, want)
		}
	}
}

func TestEveryEngineIsDescribed(t *testing.T) {
	for _, id := range []string{db.Postgres, db.MySQL, db.SQLite, db.SQLServer, db.Dynamo, db.Redis} {
		if engineOf(id).label == "" || len(db.Keywords(id)) == 0 {
			t.Errorf("%s has no label or no keywords", id)
		}
	}
}
