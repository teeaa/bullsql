# BullSQL

Desktop client for PostgreSQL, MySQL/MariaDB, SQL Server, SQLite, DuckDB, MongoDB, DynamoDB and Redis. Go and Wails 3, with an interface in FluidUI, the toolkit in Wails that draws on the GPU. There is no web frontend. See README.md for what it does and its known limits.

## Commands

Run everything through the `Taskfile`. Do not call `go`, `golangci-lint` or `docker compose` directly; if a command is missing, add a task. Extra arguments go after `--`.

| Command | What it does |
|---|---|
| `task dev` | Runs the app and reloads it on changes |
| `task build` | Builds into `bin/` |
| `task shot` | Draws the first window to `bin/shot.png` without opening it |
| `task package` | Builds `bin/bullsql.app` |
| `task release:mac VERSION=v0.3.0` | Builds the macOS app of a pushed tag and **publishes it** to that GitHub release |
| `task check` | `tidy`, `vet`, `lint` and `test`. Stops at the first that fails |
| `task vet` | go vet |
| `task lint` | golangci-lint |
| `task test` | go test, SQLite and DuckDB only |
| `task test:db` | The tests against every engine, in containers it removes afterwards |
| `task db-up` | Creates and starts the test databases in `docker-compose.yml` |
| `task db-stop` | Stops them and keeps their data |
| `task db-clear` | Removes them **and all their data** |
| `task tidy` | Updates `go.mod` and `go.sum` |

```bash
task test -- -run TestSplit
```

- `test:db` uses the same ports as `db-up`, so run `task db-stop` first.
- Do not run `lint -- --fix`: it "corrects" text inside test strings and does not add the imports its changes need.

## Shared code

Building, testing and releasing come from wails-shared, and so do the Go packages `files`, `dialogs`, `menus`, `about`, `draw` and `uitest`. Before you change any of them, or add something another Wails app could use, read https://raw.githubusercontent.com/teeaa/wails-shared/v0.0.1/README.md

- **Ask the user before you replace or change shared code.** Without their approval of that specific change, do not override, copy or reimplement a task, workflow or Go package of wails-shared in this repository, and do not edit wails-shared itself. If the shared version does not fit, stop and say what is missing and whether you would solve it there or only here.
- Run everything through `task`; `task --list` shows the commands. Do not use `wails3 build`, `wails3 package` or `wails3 task`.
- `Taskfile.yml` has only what this app needs for itself. Do not copy shared tasks into it.
- Never run `task release`, `task release:mac` or `task release:win`. They publish the app.
- Do not change the version of wails-shared unless asked.

## Layout

- `main.go`: the main window and the menus. `backend.go`: `Backend`, which the interface calls for everything about data.
- The interface: `screen.go` holds what every window has (state, threads, dialogs, small widgets), `app.go` the main window and its tabs, `tabstrip.go` the rows of tabs (scrolling, renaming, closing) for both queries and results, then `sidebar.go`, `querytab.go`, `tabletab.go`, `designer.go` (table designer), `grid.go` (results and the row editor), `editor.go`, `menu.go` and `dialogs.go`.
- `engines.go` describes the database types, `suggest.go` is autocompletion, `text.go` has small helpers, `theme.json` has the colours.
- `internal/db`: everything about databases. `Conn` and `Session` in `db.go` are the interfaces, and `engines` there lists the database types. `sql.go` holds what the SQL engines share, and `dialect` in `dialect.go` what each one supplies, in `postgres.go`, `mysql.go`, `sqlserver.go`, `sqlite.go` and `duckdb.go`. `dynamo.go` is DynamoDB, `redis.go` is Redis, and `mongo.go` is MongoDB, whose statements `mongo_parse.go` reads. `split.go` splits scripts and finds risky statements, `edit.go` changes rows, `format.go` formats SQL, `tabledef.go` and `ddl.go` read and change tables, `functions.go` lists functions and shows definitions, `transfer.go` and `dump.go` import and export.
- `internal/store`: connections, tabs and settings as JSON files; passwords in the system keychain.

## Rules that are easy to break

- Shared code never checks which engine it has. Differences go into `dialect` or `syntax` in `internal/db`, and `engineInfo` in `engines.go`. See `docs/adding-a-database.md`.
- Passwords never go into `db.Connection` or the JSON files, only into the keychain.
- Rows become text through `ResultView.Text`, one at a time as they are drawn, so numbers keep their exact digits. A nil `*string` is SQL NULL and `""` is empty text. Keep the two apart.
- Only `Backend.Connect` opens a connection, and only when the user asks. Everything else fails without one.
- A query tab has one `Session`, which holds its open transaction. A table tab has one only while it loads. Results belong to a tab and are freed with it. Ask through `ending` before anything that closes sessions.
- Widgets belong to the UI thread. Do slow work in a goroutine and come back with `post`. Menus and other callbacks have to post as well. Pass the errors of `UI` methods to `must`.
- Nothing destructive runs unseen: risky statements ask first, and the table designer shows its SQL and runs exactly that.
- Exports write to a temporary file and rename it. Imports run in one transaction, except on MySQL, which cannot undo table changes.
- Error messages are shown to the user as they are, so write them as plain sentences that say what to do.

## Tests

- Databases: use `eachEngine` and `fresh` in `internal/db/engines_test.go` for anything that touches SQL. Only SQLite and DuckDB run without `test:db`. Tests that use the keychain call `keyring.MockInit()`.
- Interface: `openApp` in `ui_test.go` lays out the real main window without showing it, and `click`, `wait` and `shows` drive it. `WAILS3_2-MIGRATION.md` lists the pitfalls of FluidUI and how to click through the running app.
- Native file dialogs, notifications and the clipboard need a running Wails app, so the `Backend` methods that use them have no tests.
