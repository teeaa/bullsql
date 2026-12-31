package db

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestViewRow(t *testing.T) {
	// Counted in characters, so that a long text is never cut inside one.
	fits, long := strings.Repeat("é", maxCellRunes), strings.Repeat("😀", maxCellRunes+2)
	cells := ViewRow([]any{nil, "", fits, long})
	if cells[0] != nil || cells[1] == nil || *cells[1] != "" {
		t.Error("NULL and empty text must stay different")
	}
	if *cells[2] != fits {
		t.Error("a text of exactly the limit was cut")
	}
	if want := strings.Repeat("😀", maxCellRunes) + "… (2 more characters)"; *cells[3] != want {
		t.Errorf("got the end %q", (*cells[3])[len(*cells[3])-40:])
	}
}

func TestNormalise(t *testing.T) {
	for _, tc := range []struct {
		in     any
		dbType string
		want   any
	}{
		{float32(0.1), "FLOAT", json.Number("0.1")},
		{math.Inf(-1), "DOUBLE", "-Inf"},
		{0.5, "DOUBLE", 0.5},
		{time.Date(2024, 2, 29, 23, 59, 59, 120_000_000, time.UTC), "DATETIME", "2024-02-29 23:59:59.12"},
		{[]byte{0, 255}, "BLOB", []byte{0, 255}},
		{[]byte("12345678901234567890.10"), "DECIMAL", json.Number("12345678901234567890.10")},
		{[]byte("18446744073709551615"), "UNSIGNED BIGINT", json.Number("18446744073709551615")},
		{[]byte(`{"a":1}`), "JSON", json.RawMessage(`{"a":1}`)},
		{[]byte("{oops"), "JSON", "{oops"},
		{[]byte("text"), "VARCHAR", "text"},
		{nil, "INT", nil},
	} {
		if got := normalise(tc.in, tc.dbType); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v as %s: got %#v", tc.in, tc.dbType, got)
		}
	}
	for _, s := range []string{"NaN", "Infinity", "0x10", "1_000", ""} { // Go reads some of these, JSON does not
		if got := number(s); got != s {
			t.Errorf("%q became %#v", s, got)
		}
	}
}

func TestLargeFloatsHaveNoExponent(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want string
	}{
		{1234567.5, "1234567.5"},
		{-1e8, "-100000000"},
		{1e20, "100000000000000000000"},
		{1e300, "1e+300"},
		{0.1, "0.1"},
		{1e-7, "1e-07"},
		{0.0, "0"},
		{normalise(float32(1234567.5), "FLOAT"), "1234567.5"},
		{normalise(float32(math.Inf(1)), "FLOAT"), "+Inf"},
		{mssqlValue(1234567.5, "REAL"), "1234567.5"},
		{pgValue(pgtype.Float4OID, "1.2345675e+06"), "1234567.5"},
		{pgValue(pgtype.Float4OID, "1e+08"), "100000000"},
		{pgValue(pgtype.Float4OID, "-Infinity"), "-Infinity"},
		{pgValue(pgtype.Float4OID, "NaN"), "NaN"},
	} {
		if got := cellText(tc.in); got != tc.want {
			t.Errorf("%#v: got %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestDynamoCell(t *testing.T) {
	got, err := dynamoCell(&types.AttributeValueMemberM{Value: map[string]types.AttributeValue{
		"n":    &types.AttributeValueMemberN{Value: "12345678901234567890123"},
		"nums": &types.AttributeValueMemberNS{Value: []string{"1", "2.50"}},
		"bins": &types.AttributeValueMemberBS{Value: [][]byte{{1}}},
		"none": &types.AttributeValueMemberNULL{Value: true},
		"list": &types.AttributeValueMemberL{},
	}})
	if want := `{"bins":["AQ=="],"list":[],"n":12345678901234567890123,"none":null,"nums":[1,2.50]}`; err != nil || cellText(got) != want {
		t.Errorf("%v %s", err, cellText(got))
	}
}

func TestPgError(t *testing.T) {
	err := pgError(&pgconn.PgError{Message: "bad name", Position: 11, Detail: "Some detail.", Hint: "A hint.", Code: "42703"}, "select\n  é, nope", 0)
	if want := "bad name (line 2)\nSome detail.\nA hint.\nSQLSTATE 42703"; err.Error() != want {
		t.Errorf("got %q", err)
	}
	if other := errors.New("other"); !errors.Is(pgError(other, "", 0), other) {
		t.Error("an error from elsewhere was changed")
	}
}

func TestShorten(t *testing.T) {
	if got := shorten("select 1"); got != "select 1" {
		t.Errorf("got %q", got)
	}
	if got := []rune(shorten(strings.Repeat("é", 5000))); len(got) != 301 || got[300] != '…' {
		t.Errorf("%d characters", len(got))
	}
}

func TestWriteCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.csv")
	if err := WriteCSV(path, &Result{Columns: []Column{{Name: "a"}, {Name: "b"}}, Rows: [][]any{{int64(1), "x,y"}, {nil, "z"}}}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "a,b\n1,\"x,y\"\n,z\n" {
		t.Errorf("got %q", data)
	}
}
