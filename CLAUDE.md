# BullSQL

Desktop client for PostgreSQL, MySQL/MariaDB, SQL Server, SQLite, DynamoDB and Redis. Go and Wails 3 behind a React, TypeScript and Tailwind frontend. See README.md for what it does and its known limits.

## Commands

Run everything through the `Taskfile`. Do not call `go`, `npm`, `golangci-lint` or `docker compose` directly; if a command is missing, add a task. Extra arguments go after `--`.

| Command | What it does |
|---|---|
| `task dev` | Runs the app and reloads it on changes |
| `task build` | Regenerates the bindings, type-checks and builds into `bin/` |
| `task package` | Builds `bin/bullsql.app` |
| `task lint` | `lint-frontend` (oxlint) and `lint-backend` (golangci-lint) |
| `task test` | `test-frontend` (Vitest) and `test-backend` (go test, SQLite only) |
| `task test:db` | Backend tests against every engine, in containers it removes afterwards |
| `task db-up` | Creates and starts the test databases in `docker-compose.yml` |
| `task db-stop` | Stops them and keeps their data |
| `task db-clear` | Removes them **and all their data** |
| `task common:generate:bindings` | Regenerates `frontend/bindings` |

```bash
task test-backend -- -run TestSplit
task test-frontend -- suggest
```

- `test:db` uses the same ports as `db-up`, so run `task db-stop` first.
- Do not run `lint-backend -- --fix`: it "corrects" text inside test strings and does not add the imports its changes need.

## Layout

- `main.go`: window, menu and events. `backend.go`: every exported method of `Backend` can be called from the frontend.
- `internal/db`: everything about databases. `Conn` and `Session` in `db.go` are the interfaces, and `engines` there lists the database types. `sql.go` holds what the SQL engines share, and `dialect` in `dialect.go` what each one supplies, in `postgres.go`, `mysql.go`, `sqlserver.go` and `sqlite.go`. `dynamo.go` is DynamoDB and `redis.go` is Redis. `split.go` splits scripts and finds risky statements, `edit.go` changes rows, `tabledef.go` and `ddl.go` read and change tables, `transfer.go` and `dump.go` import and export.
- `internal/store`: connections, tabs and settings as JSON files; passwords in the system keychain.
- `frontend/src`: components. `lib/api.ts` wraps the bindings, `lib/engines.ts` describes the database types, `context.ts` holds shared state, `suggest.ts` is autocompletion, `format.ts` formats SQL, `components/ui` is shadcn/ui.
- `frontend/bindings`: generated. Never edit it; regenerate it after changing an exported method or type in Go.

## Rules that are easy to break

- Shared code never checks which engine it has. Differences go into `dialect` or `syntax` in Go and `engines.ts` in the frontend. See `docs/adding-a-database.md`.
- Passwords never go into `db.Connection` or the JSON files, only into the keychain.
- Rows stay in Go, so numbers keep their exact digits. The frontend gets text, where `null` is SQL NULL and `""` is empty text. Keep the two apart.
- A tab has one `Session`, which holds its open transaction. Results belong to a tab and are freed with it.
- Nothing destructive runs unseen: risky statements ask first, and the table designer shows its SQL and runs exactly that.
- Exports write to a temporary file and rename it. Imports run in one transaction, except on MySQL, which cannot undo table changes.
- Error messages are shown to the user as they are, so write them as plain sentences that say what to do.

## Tests

- Backend: use `eachEngine` and `fresh` in `internal/db/engines_test.go` for anything that touches SQL. Only SQLite runs without `test:db`. Tests that use the keychain call `keyring.MockInit()`.
- Frontend: `*.test.ts(x)` next to the source. `src/testing.tsx` mocks all Go calls and has the fixtures and `renderInApp`.
- Dialogs, the clipboard and progress events need a running Wails app, so the `Backend` methods that use them have no tests.
