package db

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestDynamo(t *testing.T) {
	if os.Getenv("BULLSQL_TEST_DB") == "" {
		t.Skip("run with task test:db")
	}
	t.Parallel()
	d, err := openDynamo(t.Context(), Connection{Engine: Dynamo, Region: "eu-west-1", User: "test", Endpoint: "http://127.0.0.1:18000"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src", "dst"} {
		d.client.DeleteTable(t.Context(), &dynamodb.DeleteTableInput{TableName: &name}) // from an earlier run
		if _, err := d.client.CreateTable(t.Context(), &dynamodb.CreateTableInput{TableName: &name, BillingMode: types.BillingModePayPerRequest,
			KeySchema:            []types.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash}},
			AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS}}}); err != nil {
			t.Fatal(err)
		}
	}
	schema, err := d.Schema(t.Context())
	if names := tableNames(schema); err != nil || !slices.Contains(names, "dst") || !slices.Contains(names, "src") {
		t.Fatalf("%v %+v", err, schema)
	}
	run(t, d.Session(), `-- comment above
INSERT INTO "src" VALUE {'pk': 'a', 'n': 12345678901234567890123, 'nested': {'l': [1, true, null], 's': <<'x', 'y'>>}, 'gone': null}`)
	for _, pk := range strings.Fields("b c d e f g h i j k l m n o p q r s t u v w x y z aa bb cc dd") {
		run(t, d.Session(), `INSERT INTO src VALUE {'pk': '`+pk+`', 'other': 'é'}`)
	}
	r := run(t, d.Session(), `SELECT * FROM "src" WHERE pk = 'a'`)
	if got := rowsJSON(t, r); got != `{ "pk": "a", "gone": null, "n": 12345678901234567890123, "nested": { "l": [ 1, true, null ], "s": [ "x", "y" ] } }`+"\n" {
		t.Errorf("got %s", got)
	}
	if r, err := d.Run(t.Context(), "SELECT * FROM src", 10); err != nil || len(r.Rows) != 10 || !r.Truncated {
		t.Errorf("limit: %v %+v", err, r)
	}
	if r := run(t, d.Session(), "SELECT * FROM src"); len(r.Rows) != 30 || r.Truncated {
		t.Errorf("all: %d rows", len(r.Rows))
	}
	if _, err := d.Run(t.Context(), "SELECT * FROM nope", 10); err == nil || strings.Contains(err.Error(), "RequestID") {
		t.Errorf("error: %v", err)
	}

	path := filepath.Join(t.TempDir(), "items.json")
	if _, err := d.Export(t.Context(), path, TransferRequest{Tables: []string{"src"}}, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if err := d.Import(t.Context(), path, TransferRequest{Tables: []string{"dst"}}, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if a, b := rowsJSON(t, run(t, d.Session(), "SELECT * FROM src")), rowsJSON(t, run(t, d.Session(), "SELECT * FROM dst")); a != b {
		t.Errorf("the copy differs:\n%s\n%s", a, b)
	}
	os.WriteFile(path, []byte(`{"pk": "plain json"}`), 0o600)
	if err := d.Import(t.Context(), path, TransferRequest{Tables: []string{"dst"}}, func(int64) {}); err == nil || !strings.Contains(err.Error(), `"Item"`) {
		t.Errorf("got %v", err)
	}
}

func tableNames(schemas []Schema) (names []string) {
	for _, s := range schemas {
		for _, t := range s.Tables {
			names = append(names, t.Name)
		}
	}
	return names
}
