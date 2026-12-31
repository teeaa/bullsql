package main

import (
	"testing"

	"bullsql/internal/db"
)

func TestDefaultName(t *testing.T) {
	for want, c := range map[string]db.Connection{
		"ann@db/shop (psql)": {Engine: db.Postgres, Host: "db", Port: 5432, User: "ann", Database: "shop"},
		"db:3307 (mysql)":    {Engine: db.MySQL, Host: "db", Port: 3307},
		"shop.db (sqlite)":   {Engine: db.SQLite, File: `C:\data\shop.db`},
		"ann@mongodb+srv://x.example.net/shop (mongodb)": {Engine: db.MongoDB, Host: "mongodb+srv://x.example.net", Port: 27018, User: "ann", Database: "shop"},
		"eu-west-1 (dynamodb)":                           {Engine: db.Dynamo, Region: "eu-west-1"},
		"":                                               {Engine: db.Dynamo},
	} {
		if got := defaultName(c); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := defaultName(db.Connection{Engine: db.SQLite}); got != "" {
		t.Errorf("no file yet: got %q", got)
	}
}

func TestMissingMongoAddress(t *testing.T) {
	if got := missing(db.Connection{Engine: db.MongoDB, Host: "mongodb://ann:secret@db", Port: 27017}); got == "" {
		t.Error("a password in the host would be saved as plain text")
	}
	if got := missing(db.Connection{Engine: db.MongoDB, Host: "mongodb://db", Port: 27017}); got != "" {
		t.Error(got)
	}
}

func TestNextName(t *testing.T) {
	if a, b := nextName("Query", nil), nextName("Query", []string{"Query 1", "Query 3"}); a != "Query 1" || b != "Query 2" {
		t.Errorf("got %q and %q", a, b)
	}
}

func TestSummary(t *testing.T) {
	for want, r := range map[string]*db.Result{
		"1 row returned in 1 ms, more available. Careful": {Columns: []db.Column{{Name: "id"}}, Rows: [][]any{{"1"}}, DurationMS: 1, Truncated: true, Notice: "Careful"},
		"0 rows returned in 1 ms":                         {Rows: [][]any{}, DurationMS: 1}, // MongoDB and DynamoDB have no columns then
		"2 rows returned in 1 ms":                         {Rows: [][]any{{}, {}}, DurationMS: 1},
		"0 rows affected in 1 ms":                         {DurationMS: 1},
		"2,000 rows affected in 1 ms":                     {Affected: 2000, DurationMS: 1},
		"Done in 1 ms. OK":                                {Affected: -1, DurationMS: 1, Notice: "OK"},
	} {
		if got := summary(r.View("")); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
