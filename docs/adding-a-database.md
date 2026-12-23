# Adding a new database type

A database type lives in two places: one Go file in `internal/db`, and one entry in `frontend/src/lib/engines.ts`. Shared code never checks which database it has. If you find yourself writing `if engine == …` there, add a method or a field instead.

| What | Where |
|---|---|
| The list of types | `engines` in `internal/db/db.go` |
| How to connect, query, and read and change tables | `dialect` in `internal/db/dialect.go`, or `Conn` and `Session` in `db.go` |
| How to read its SQL | `syntax` in `internal/db/split.go` |
| What the app shows | `Engine` in `frontend/src/lib/engines.ts` |

## 1. Choose an interface

- **It has a `database/sql` driver.** Implement `dialect`. Sessions, transactions, editing rows, the table designer's comparison, CSV and SQL imports all come with it. Start from `sqlite.go` or `postgres.go`.
- **It does not**, or it is not an SQL database. Implement `Conn` and `Session` yourself, as `dynamo.go` does. Also implement `Designer` if its tables have a fixed structure. Then skip to step 3.

## 2. Write the dialect

Create `internal/db/<name>.go` with a type that embeds `standard`:

```go
type exampleDialect struct{ standard }
```

`standard` has no version of these methods, so you must write them:

| Method | What it does |
|---|---|
| `open` | Turns a `Connection` into a pool. Set timeouts and TLS here. |
| `stream` | Runs one statement. Must stop the query on the server when `ctx` ends, and report affected rows. `readRows` does the reading. |
| `listColumns` | Lists every schema, table and column for the sidebar. |
| `keyQuery` | Finds the primary key of a table, so that its rows can be edited. |
| `loadTable` | Reads one table for the designer. Set `Locked` on columns and `Definition` on indexes the designer would damage. |
| `columnSQL` | Defines one column. |
| `plan` | Changes a table. `diff` already says what changed. |
| `dump` | Exports as SQL. Call `d.skip` for whatever the file leaves out. |

The other methods have a default in `standard`. Read through them and replace those that are wrong for your database:

| Method | Default |
|---|---|
| `ident` | `"name"` |
| `literal` | `'text'`, `x'00ff'`. Must be safe for any text, whatever the session settings are. |
| `placeholder` | `?` |
| `maxParameters` | 30000 in one statement |
| `begin` | `BEGIN` |
| `page` | `LIMIT … OFFSET …` |
| `isBinary` | Types named like `BLOB`, `BINARY`, `BYTEA` or `BIT` |
| `undoesTableChanges` | `true`: `CREATE` and `ALTER` can be rolled back |
| `checkTable` | Allows everything |
| `createTable`, `createIndex`, `foreignKeySQL` | Standard SQL |
| `beforeImport` | Does nothing |

To extend a default instead of replacing it, call it: `standard{}.literal(v)`.

A dialect is made for each connection, so it can keep what it learns about the server. `mysqlDialect` remembers whether that is MariaDB. State that belongs to one session goes on `sqlSession`, and `acquire` resets it.

## 3. Describe its syntax

Fill in a `syntax`. It decides where statements end, which ones ask before they run, and whether a result can be edited. Its `tokens` pattern comes from `tokenRE`, with the patterns above that function. If the database has a rule that no field covers, add a field to `syntax` and check it in `Splitter`.

Mistakes here are dangerous: a string that is read wrongly can hide a `DELETE` without a `WHERE`.

## 4. Register it

In `internal/db/db.go`, add a constant and an entry in `engines`:

```go
Example: {openWith(func() dialect { return exampleDialect{} }), exampleSyntax},
```

The constant's value is saved in people's connections, so never change it later. The driver goes into `go.mod` with the next `task build`.

## 5. Add it to the frontend

Add an entry to `engines` in `frontend/src/lib/engines.ts`, under the same name as the Go constant. TypeScript lists the required fields, and the comments on `Engine` explain them. Set `formatter` if [sql-formatter](https://github.com/sql-formatter-org/sql-formatter) has a dialect for the database. Two decide most of what the app shows:

- `form` picks the fields of the connection dialog. If none of the forms fits, add one in `ConnectionDialog.tsx`, and a line to `defaultName` in `lib/api.ts`. A new field on `Connection` also has to be added in Go, followed by `task common:generate:bindings`. Never put a secret there: it is saved as plain text. Use the password, which goes into the keychain.
- `schemas` is `"schemas"` when one connection reaches several schemas in one database, like PostgreSQL. The export then offers "All schemas", which `dump` receives as an empty `req.Schema`. It is `"databases"` when a connection can switch between databases, like MySQL, and `"none"` when there is nothing to choose.

## 6. Test it

1. Add the server to `docker-compose.yml` with a health check, and sample data in `docker/`.
2. In `internal/db/engines_test.go`, add it to `servers` and to the list in `eachEngine`. The tests then create and drop their own databases on it.
3. Add its version of whatever the tests keep per engine, such as `awkward`. Search the tests for `c.engine` to find the rest.
4. Add cases to `split_test.go` for its strings, comments and procedures, and to `edit_test.go` for `Risk` and `sourceTable`.
5. Run `task db-stop`, `task test:db`, `task test`, `task lint` and `task build`.
6. Try it in the app with `task dev`: connect, cancel a slow query, edit a row, change a table, and export and import.

Then add it to the lists in `README.md`, `DEVELOPMENT.md` and `CLAUDE.md`.

## Example: what SQL Server would need

It has a `database/sql` driver, `github.com/microsoft/go-mssqldb`, so it would be a `dialect`. These are the differences to expect. Check them against its documentation when you write it.

| Part | Difference |
|---|---|
| `ident` | `[name]`, with `]` doubled. `bracketName` and the splitter do not know doubled brackets yet, because SQLite has none. |
| `literal` | `N'text'` and `0x00ff`. Booleans are `1` and `0`. |
| `placeholder` | `@p1` |
| `maxParameters` | The server allows 2100, and the driver needs a few of those. |
| `begin` | `BEGIN TRANSACTION`, because `BEGIN` alone opens a block. `txRE` in `transfer.go` skips a bare `BEGIN` in imported files, so it has to change too. |
| `page` | `OFFSET … ROWS FETCH NEXT … ROWS ONLY`, which needs an `ORDER BY`. Use `ORDER BY (SELECT NULL)` when `order` is empty. |
| `isBinary` | `BIT` is a boolean here. |
| `stream` | `SELECT @@ROWCOUNT` gives the affected rows. |
| `plan` | Renames go through `sp_rename`, and a default is a constraint that has to be dropped by name. |
| `syntax` | `brackets` and `nestedComments`. Scripts are split by lines that say `GO`, which needs a new field, and procedures need an `endsHere`. |
| `engines.ts` | `form: "server"`, `port: 1433`, `schemas: "schemas"`, `home: "dbo"`, `dialect: MSSQL` from `@codemirror/lang-sql`, `quotes: ["[", "]"]` |
| `suggest.ts` | `quoted` and `bare` only know double quotes and backticks. |
