// Package db talks to the supported databases.
package db

import (
	"context"
	"errors"
	"fmt"
)

const (
	Postgres  = "postgres"
	MySQL     = "mysql"
	SQLite    = "sqlite"
	SQLServer = "sqlserver"
	Dynamo    = "dynamodb"
	Redis     = "redis"
	DuckDB    = "duckdb"
	MongoDB   = "mongodb"
)

// Connection is a saved connection. The password is never part of it.
type Connection struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Color  string `json:"color"`
	// Emphasize fills the window with the colour, to warn about production databases.
	Emphasize bool   `json:"emphasize"`
	Hidden    bool   `json:"hidden"` // in the sidebar
	Host      string `json:"host"`
	Port      int    `json:"port"`
	User      string `json:"user"` // the access key ID for DynamoDB
	Database  string `json:"database"`
	TLS       string `json:"tls"`  // disable, prefer, require or verify-full
	File      string `json:"file"` // SQLite and DuckDB
	Profile   string `json:"profile"`
	Region    string `json:"region"`
	Endpoint  string `json:"endpoint"`
	// For sorting, in Unix milliseconds. Only the store changes them once a connection is saved.
	Created  int64 `json:"created"`
	LastUsed int64 `json:"lastUsed"` // 0 is never
}

type Schema struct {
	Name      string     `json:"name"`
	Tables    []Table    `json:"tables"`
	Functions []Function `json:"functions"`
}

type Table struct {
	Name    string       `json:"name"`
	View    bool         `json:"view"`
	Columns []ColumnInfo `json:"columns"`
}

type ColumnInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
	PK   bool   `json:"pk"`
}

type BrowseRequest struct {
	Schema  string `json:"schema"`
	Table   string `json:"table"`
	OrderBy string `json:"orderBy"`
	Desc    bool   `json:"desc"`
	Limit   int    `json:"limit"` // 0 means every row
	Offset  int    `json:"offset"`
}

// TransferRequest selects what to export or where to import.
type TransferRequest struct {
	Schema string   `json:"schema"` // empty: every schema, for engines that have them
	Tables []string `json:"tables"` // empty: every table
	Format string   `json:"format"` // sql, csv or json
	// EmptyAsNull makes CSV import store empty fields as NULL.
	EmptyAsNull bool `json:"emptyAsNull"`
}

// Conn is an open connection to one saved database.
type Conn interface {
	Schema(ctx context.Context) ([]Schema, error)
	// Session returns an independent session; the caller must close it.
	Session() Session
	Export(ctx context.Context, path string, req TransferRequest, progress func(rows int64)) (notes []string, err error)
	Import(ctx context.Context, path string, req TransferRequest, progress func(rows int64)) error
	Close() error
}

// Session keeps state such as open transactions between runs.
type Session interface {
	Run(ctx context.Context, stmt string, limit int) (*Result, error)
	Browse(ctx context.Context, req BrowseRequest) (*Result, error)
	// Fields returns a row for editing, or says why it cannot be edited.
	Fields(ctx context.Context, r *Result, row int) ([]Field, error)
	// UpdateRow saves changes to one row and returns it as the database now has it.
	UpdateRow(ctx context.Context, r *Result, row int, changes []Change) ([]any, error)
	Close()
}

// Transactor is a Session that can have a transaction open, which Close rolls back.
type Transactor interface {
	// InTransaction also returns true if it cannot find out.
	InTransaction(ctx context.Context) bool
}

// appName is what servers show in their lists of connections.
const appName = "BullSQL"

// engine is one database type.
type engine struct {
	open   func(ctx context.Context, c Connection, password string) (Conn, error)
	syntax syntax
	quote  func(name string) string // if not standard
}

// engines holds every database type by the name that connections are saved with.
var engines = map[string]engine{
	Postgres:  openWith(func() dialect { return postgresDialect{} }, postgresSyntax),
	MySQL:     openWith(func() dialect { return &mysqlDialect{} }, mysqlSyntax),
	SQLite:    openWith(func() dialect { return sqliteDialect{} }, sqliteSyntax),
	SQLServer: openWith(func() dialect { return mssqlDialect{} }, mssqlSyntax),
	Dynamo: {open: func(ctx context.Context, c Connection, password string) (Conn, error) {
		return openDynamo(ctx, c, password)
	}, syntax: dynamoSyntax},
	Redis: {open: func(ctx context.Context, c Connection, password string) (Conn, error) {
		return openRedis(ctx, c, password)
	}, syntax: redisSyntax},
	DuckDB: openWith(func() dialect { return duckdbDialect{} }, duckdbSyntax),
	MongoDB: {open: func(ctx context.Context, c Connection, password string) (Conn, error) {
		return openMongo(ctx, c, password)
	}, syntax: mongoSyntax},
}

// QuoteName quotes a name the way the engine does in its own statements.
func QuoteName(engine, name string) string {
	if quote := engines[engine].quote; quote != nil {
		return quote(name)
	}
	return standard{}.ident(name)
}

// LowersNames says whether names without quotes become lower case.
func LowersNames(engine string) bool { return engines[engine].syntax.lowersNames }

func Open(ctx context.Context, c Connection, password string) (Conn, error) {
	e, ok := engines[c.Engine]
	if !ok {
		return nil, fmt.Errorf("Unknown database type %q.", c.Engine)
	}
	return e.open(ctx, c, password)
}

var errStop = errors.New("stop")
