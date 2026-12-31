package db

import (
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestIncludedColumnsAreNotPartOfTheKey(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	c := fresh(t, "postgres", 1)[0]
	runAll(t, c, "CREATE TABLE t (b int, a int, extra int, PRIMARY KEY (a, b) INCLUDE (extra))")
	if keys, err := lookup(t.Context(), c.db, c.dialect.keyQuery(c, "public", "t")); err != nil || !reflect.DeepEqual(keys, [][]string{{"a"}, {"b"}}) {
		t.Errorf("got %v, %v", keys, err)
	}
	schemas, err := c.Schema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range schemas[0].Tables[0].Columns {
		if col.PK != (col.Name != "extra") {
			t.Errorf("%+v", col)
		}
	}
}

func TestBytesInEitherFormat(t *testing.T) {
	for text, want := range map[string]string{`\xcafe`: "\xca\xfe", `cafe`: "cafe", `a\\b\000\377`: "a\\b\x00\xff", `\\xcafe`: `\xcafe`, ``: ""} {
		if got, ok := pgValue(pgtype.ByteaOID, text).([]byte); !ok || string(got) != want {
			t.Errorf("%s: got %q, want %q", text, got, want)
		}
	}
}
