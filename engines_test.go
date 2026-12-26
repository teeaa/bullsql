package main

import (
	"slices"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"bullsql/internal/db"
)

func TestHomeSchema(t *testing.T) {
	for engine, want := range map[string]string{db.Postgres: "public", db.MySQL: "shop", "": "shop"} {
		if got := homeSchema(db.Connection{Engine: engine, Database: "shop"}); got != want {
			t.Errorf("%q: got %q, want %q", engine, got, want)
		}
	}
}

func TestTableQuery(t *testing.T) {
	for want, engine := range map[string]string{
		`SELECT * FROM "a"."b-c";`:                          db.DuckDB,
		`db.getSiblingDB("a").getCollection("b-c").find();`: db.MongoDB,
		`SCAN 0 MATCH "b-c" COUNT 1000`:                     db.Redis,
	} {
		if got := tableQuery(db.Connection{Engine: engine}, "a", "b-c"); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestEveryEngineIsDescribed(t *testing.T) {
	icons := map[lucide.Icon]string{}
	for _, id := range []string{db.Postgres, db.MySQL, db.SQLite, db.DuckDB, db.SQLServer, db.MongoDB, db.Dynamo, db.Redis} {
		if engineOf(id).label == "" || len(db.Keywords(id)) == 0 {
			t.Errorf("%s has no label or no keywords", id)
		}
		icon := engineOf(id).icon
		if other, taken := icons[icon]; taken || icon == lucide.Invalid {
			t.Errorf("%s has no icon of its own, %q has it", id, other)
		}
		icons[icon] = id
		if e := engineOf(id); e.designer != nil && !slices.Contains(e.designer.keyActions, "NO ACTION") {
			t.Errorf("%s has no actions for foreign keys", id) // the designer starts with this one
		}
	}
}
