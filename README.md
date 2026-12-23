# BullSQL

A desktop app for browsing PostgreSQL, MySQL/MariaDB, SQLite and DynamoDB databases, running queries and working with the results.

Built with Go, [Wails 3](https://v3.wails.io), React, TypeScript, Tailwind CSS and shadcn/ui.

## Run it

You need Go 1.27, Node, [Task](https://taskfile.dev), and the Wails command line tool:

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
```

```bash
task dev
```

```bash
task package
```

`task dev` runs the app and reloads it as you edit. `task package` writes `bin/bullsql.app`. Run `task` to list every command. Both show `dev` as the version in About BullSQL, unless you pass one, as in `task package VERSION=v0.0.1`. The app is not signed or notarised. Only macOS has been tested.

## Shortcuts

| Keys | Action |
|---|---|
| ⌘↵ | Run the query under the cursor, or the selected queries |
| ⌘⇧↵ | Run every query in the tab |
| ⌘T | New query tab |
| ⌘W | Close the tab |
| ⌘, | Settings |

## Where things are kept

- Connections, open tabs and settings: `~/Library/Application Support/BullSQL` on macOS. Set `BULLSQL_DATA_DIR` to use another folder.
- Passwords and AWS secret keys: the system keychain, never the files above.

## Sample databases

```bash
task db-up
```

`task db-stop` stops them and keeps their data. The user is `postgres` or `root` and the password is `test`. Each server has two databases, `shop` and `bookclub`.

| Engine | Address |
|---|---|
| PostgreSQL | `127.0.0.1:54329` |
| MySQL | `127.0.0.1:33069` |
| MariaDB | `127.0.0.1:33079` |
| DynamoDB | `http://127.0.0.1:18000`, region `eu-west-1`, access key and secret `test` |

DynamoDB has no databases, so its tables start with `shop-` or `bookclub-` instead.

The samples load only into empty servers. To load them again, run `task db-clear` first. That deletes everything in these databases.

## Tests and linters

```bash
task test
```

```bash
task test:db
```

```bash
task lint
```

`task test:db` also tests against real servers. It starts throwaway databases in Docker and removes them afterwards. They use the same ports as the sample databases, so run `task db-stop` first.

`task test` and `task lint` cover both halves of the app. For one half, use `test-frontend`, `test-backend`, `lint-frontend` or `lint-backend`.

## Releasing

Push a tag such as `v0.0.1`. The release workflow tests and lints the code, builds the macOS and Windows apps with that version, and adds them to a GitHub release.

## Adding a database type

See [docs/adding-a-database.md](docs/adding-a-database.md).

## Known limits

- SQL exports from Postgres and MySQL leave out views, functions and triggers. The app lists what it skipped.
- `.sql` files made by `pg_dump` need `--inserts`, because `COPY … FROM stdin` is not supported.
- MySQL cannot undo table changes, so an import that fails partway leaves the earlier statements applied.
- A DynamoDB `SELECT` without a key condition reads the table and uses read capacity. So does opening a table, which reads all of it unless you set "Rows per page" in Settings.
- Settings have no row limit by default, so a query or table with millions of rows is loaded into memory in full.
