package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	"github.com/wailsapp/wails/v3/pkg/fluidui/syntax"

	"bullsql/internal/db"
)

// engineInfo is what the interface has to know about a database type. See docs/adding-a-database.md.
type engineInfo struct {
	id    string
	label string
	short string // in the names of connections
	icon  lucide.Icon
	// language colours the queries in the editor. Without one they stay plain, as the toolkit does not know every language.
	language syntax.Language
	// form says which fields the connection dialog shows: server (an address and login), file, or aws.
	form     string
	port     int    // 0 unless the form is "server"
	file     string // the name of a new database, if the form is "file"
	formHint string // shown in the connection dialog
	// schemas says whether a connection holds named groups of tables, and what they are: schemas, databases or none.
	schemas string
	// home is the schema whose tables need no prefix, if it is not the database of the connection.
	home       string
	qualified  bool // functions need their schema, even the home one
	designer   *designerInfo
	json       bool                              // imports and exports JSON instead of SQL and CSV
	noTransfer bool                              // cannot import or export
	lines      bool                              // each line is a command, so suggestions only fit at its start
	calls      bool                              // queries are method calls, such as db.users.find()
	query      func(schema, table string) string // reads a table, if not SELECT
	unpaged    bool                              // tables cannot be sorted or read page by page
	queryHint  string
	exportHint string
	importHint string // not shown for CSV
}

// designerInfo is for the table designer. It is nil if tables have no fixed structure.
type designerInfo struct {
	types              []string // suggestions
	id                 string   // type of the first column of a new table
	text               string   // type of other new columns
	keyActions         []string // what a foreign key can do when the row it refers to changes
	unnamedConstraints bool     // unique constraints cannot have a name
}

// engineList is in the order the connection dialog shows.
var engineList = []*engineInfo{
	{
		id: db.Postgres, label: "PostgreSQL", short: "psql", icon: lucide.Database, language: syntax.SQL, form: "server", port: 5432, schemas: "schemas", home: "public",
		designer: &designerInfo{
			types: []string{"bigint", "integer", "smallint", "numeric(10,2)", "double precision", "boolean", "text", "varchar(255)", "uuid", "date", "timestamp", "timestamptz", "time", "interval", "jsonb", "bytea", "text[]"},
			id:    "bigint", text: "varchar(255)",
			keyActions: []string{"NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"},
		},
	},
	{
		id: db.MySQL, label: "MySQL / MariaDB", short: "mysql", icon: lucide.Fish, language: syntax.SQL, form: "server", port: 3306, schemas: "databases",
		designer: &designerInfo{
			types: []string{"bigint", "int", "smallint", "tinyint(1)", "decimal(10,2)", "double", "varchar(255)", "text", "longtext", "char(36)", "date", "datetime", "timestamp", "time", "json", "blob", "enum('a','b')"},
			id:    "bigint", text: "varchar(255)",
			keyActions: []string{"NO ACTION", "RESTRICT", "CASCADE", "SET NULL"},
		},
		importHint: "MySQL cannot undo changes to tables. If the file fails partway, the statements before the error stay applied.",
	},
	{
		id: db.SQLServer, label: "SQL Server", short: "mssql", icon: lucide.Server, language: syntax.SQL, form: "server", port: 1433, schemas: "schemas", home: "dbo", qualified: true,
		designer: &designerInfo{
			types: []string{"bigint", "int", "smallint", "tinyint", "bit", "decimal(10,2)", "money", "float", "nvarchar(255)", "nvarchar(max)", "varchar(255)", "uniqueidentifier", "date", "datetime2", "datetimeoffset", "time", "varbinary(max)", "xml"},
			id:    "bigint", text: "nvarchar(255)",
			keyActions: []string{"NO ACTION", "CASCADE", "SET NULL", "SET DEFAULT"},
		},
	},
	{
		id: db.SQLite, label: "SQLite", short: "sqlite", icon: lucide.Feather, language: syntax.SQL, form: "file", file: "database.sqlite", schemas: "none", home: "main",
		designer: &designerInfo{
			types: []string{"INTEGER", "TEXT", "REAL", "NUMERIC", "BLOB", "DATE", "DATETIME", "BOOLEAN"},
			id:    "INTEGER", text: "TEXT", unnamedConstraints: true,
			keyActions: []string{"NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"},
		},
	},
	{
		id: db.DuckDB, label: "DuckDB", short: "duckdb", icon: lucide.Bird, language: syntax.SQL, form: "file", file: "database.duckdb", schemas: "schemas", home: "main",
		designer: &designerInfo{
			types: []string{"BIGINT", "INTEGER", "SMALLINT", "HUGEINT", "DECIMAL(10,2)", "DOUBLE", "BOOLEAN", "VARCHAR", "UUID", "DATE", "TIMESTAMP", "TIMESTAMPTZ", "TIME", "INTERVAL", "JSON", "BLOB", "VARCHAR[]"},
			id:    "BIGINT", text: "VARCHAR", unnamedConstraints: true,
			keyActions: []string{"NO ACTION", "RESTRICT"},
		},
	},
	{
		id: db.MongoDB, label: "MongoDB", short: "mongodb", icon: lucide.Leaf, language: syntax.JavaScript, form: "server", port: 27017, schemas: "databases", json: true, calls: true,
		formHint: "The host can also be a whole mongodb:// or mongodb+srv:// address, without the user and password.",
		query: func(database, collection string) string {
			return "db.getSiblingDB(" + quoteJSON(database) + ")." + collectionCall(collection) + ".find();"
		},
		queryHint:  "Write statements like db.users.find({age: 5}), and end each with a semicolon.",
		importHint: "Documents with the same _id as one in the file will be replaced.",
	},
	{
		id: db.Dynamo, label: "DynamoDB", short: "dynamodb", icon: lucide.Zap, language: syntax.SQL, form: "aws", schemas: "none", home: "Tables", json: true, unpaged: true,
		queryHint:  "Without a key in WHERE, SELECT scans the whole table and uses read capacity.",
		exportHint: "This reads the whole table and uses read capacity.",
		importHint: "Items with the same key as an item in the file will be replaced.",
	},
	{
		id: db.Redis, label: "Redis", short: "redis", icon: lucide.Layers, form: "server", port: 6379, schemas: "none", home: "Keys", noTransfer: true, lines: true, unpaged: true,
		query:     func(_, pattern string) string { return "SCAN 0 MATCH " + quoteJSON(pattern) + " COUNT 1000" },
		queryHint: "Write each command on a line of its own.",
	},
}

// engineOf describes the type of a connection. Without one, it is plain SQL.
func engineOf(engine string) *engineInfo {
	for _, e := range engineList {
		if e.id == engine {
			return e
		}
	}
	return &engineInfo{icon: lucide.Database, language: syntax.SQL}
}

// homeSchema is the schema whose tables need no prefix.
func homeSchema(c db.Connection) string {
	if home := engineOf(c.Engine).home; home != "" {
		return home
	}
	return c.Database
}

func quoteJSON(text string) string {
	quoted, _ := json.Marshal(text) // a string always works
	return string(quoted)
}

// collectionCall is how a MongoDB collection is written after "db.".
func collectionCall(name string) string {
	if plainName.MatchString(name) {
		return name
	}
	return "getCollection(" + quoteJSON(name) + ")"
}

var (
	plainName = regexp.MustCompile(`^[\p{L}_][\p{L}\d_$]*$`)
	reserved  = strings.Fields("user order group table select from where limit default check references column constraint primary index key values set to")
)

// isPlain says whether a name means the same with and without quotes.
func isPlain(engine, name string) bool {
	lower := strings.ToLower(name)
	return plainName.MatchString(name) && !slices.Contains(reserved, lower) && (!db.LowersNames(engine) || name == lower)
}

// quoteIfNeeded is for SQL that people read.
func quoteIfNeeded(engine, name string) string {
	if isPlain(engine, name) {
		return name
	}
	return db.QuoteName(engine, name)
}

func fileName(path string) string { return filepath.Base(strings.ReplaceAll(path, `\`, "/")) }
