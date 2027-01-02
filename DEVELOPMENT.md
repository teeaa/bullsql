# Developing BullSQL

[docs/architecture.md](docs/architecture.md) shows how the app is built, with diagrams.

## Run it

BullSQL is written in Go with [Wails 3](https://v3.wails.io). Its interface uses FluidUI, the experimental toolkit in Wails that draws on the GPU, so there is no web frontend. [WAILS3_2-MIGRATION.md](WAILS3_2-MIGRATION.md) explains how it works and what to watch out for.

You need Go 1.27, a C compiler (DuckDB is written in C++), [Task](https://taskfile.dev) 3.53.1 or newer, and the Wails command line tool:

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.3.0-nightly.20261231
```

```bash
task dev
```

```bash
task package
```

`task dev` runs the app and reloads it as you edit. `task package` writes `bin/bullsql.app`. Run `task` to list every command. Most of them come from [wails-shared](https://github.com/teeaa/wails-shared), which Task downloads the first time. Both show `dev` as the version in About BullSQL, unless you pass one, as in `task package VERSION=v0.0.1`.

## Sample databases

```bash
task db-up
```

`task db-stop` stops them and keeps their data. The user is `postgres`, `root` (MySQL, MariaDB and MongoDB) or `sa` (SQL Server), and the password is `test`. Each server has two databases, `shop` and `bookclub`.

| Engine | Address |
|---|---|
| PostgreSQL | `127.0.0.1:54329` |
| MySQL | `127.0.0.1:33069` |
| MariaDB | `127.0.0.1:33079` |
| SQL Server | `127.0.0.1:14339` |
| DynamoDB | `http://127.0.0.1:18000`, region `eu-west-1`, access key and secret `test` |
| MongoDB | `127.0.0.1:27019` |
| Redis | `127.0.0.1:63799`, password `test`, leave the user empty |

DynamoDB has no databases, so its tables start with `shop-` or `bookclub-` instead. Redis numbers its databases: `0` is the shop and `1` is the book club.

There are queries to try for [PostgreSQL](docs/example-queries/postgres.md), [MySQL and MariaDB](docs/example-queries/mysql.md), [SQL Server](docs/example-queries/sqlserver.md), [SQLite](docs/example-queries/sqlite.md), [DuckDB](docs/example-queries/duckdb.md), [MongoDB](docs/example-queries/mongodb.md), [DynamoDB](docs/example-queries/dynamodb.md) and [Redis](docs/example-queries/redis.md).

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

```bash
task check
```

`task check` updates `go.mod`, then runs `go vet`, the linter and the tests. `task test:db` also tests against real servers. It starts throwaway databases in Docker and removes them afterwards. They use the same ports as the sample databases, so run `task db-stop` first.

## See it without clicking

```bash
task shot -- --dark
```

This draws the first window to `bin/shot.png` without opening it. To click and type from a script or an AI agent, build with `task build DEV=true` and start the app with an address for its automation server:

```bash
BULLSQL_DATA_DIR=/tmp/bullsql WAILS_FLUIDUI_MCP=127.0.0.1:7799 ./bin/bullsql
```

## Release a version

1. Push a tag, such as `v0.3.0`. GitHub builds the Windows app and creates the release.
2. When that is done, build the macOS app on a Mac with Apple silicon and add it to the release:

```bash
task release:mac VERSION=v0.3.0
```

This builds the tag as it is on GitHub, not your working copy. It needs the GitHub command line tool: run `brew install gh`, then `gh auth login` once. It never replaces a file that is already published, so if one is wrong, release a new version. Both steps also publish a `.sha256` file with the checksum of the app.

Don't use `task release`: it also builds the Windows app, which works only on Windows.

For a test release, tag a commit on any branch with a hyphen in the version, such as `v0.3.0-test1`. GitHub marks it as a pre-release, so it does not become the latest version.

## Adding a new database type

See [docs/adding-a-database.md](docs/adding-a-database.md).
