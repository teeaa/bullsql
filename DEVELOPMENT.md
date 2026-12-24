# Developing BullSQL

## Run it

BullSQL is built with Go, [Wails 3](https://v3.wails.io), React, TypeScript, Tailwind CSS and shadcn/ui.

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

`task dev` runs the app and reloads it as you edit. `task package` writes `bin/bullsql.app`. Run `task` to list every command. Both show `dev` as the version in About BullSQL, unless you pass one, as in `task package VERSION=v0.0.1`.

## Sample databases

```bash
task db-up
```

`task db-stop` stops them and keeps their data. The user is `postgres`, `root` or `sa` (SQL Server), and the password is `test`. Each server has two databases, `shop` and `bookclub`.

| Engine | Address |
|---|---|
| PostgreSQL | `127.0.0.1:54329` |
| MySQL | `127.0.0.1:33069` |
| MariaDB | `127.0.0.1:33079` |
| SQL Server | `127.0.0.1:14339` |
| DynamoDB | `http://127.0.0.1:18000`, region `eu-west-1`, access key and secret `test` |
| Redis | `127.0.0.1:63799`, password `test`, leave the user empty |

DynamoDB has no databases, so its tables start with `shop-` or `bookclub-` instead. Redis numbers its databases: `0` is the shop and `1` is the book club.

There are queries to try for [PostgreSQL](docs/example-queries/postgres.md), [MySQL and MariaDB](docs/example-queries/mysql.md), [SQL Server](docs/example-queries/sqlserver.md), [SQLite](docs/example-queries/sqlite.md), [DynamoDB](docs/example-queries/dynamodb.md) and [Redis](docs/example-queries/redis.md).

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

## Adding a new database type

See [docs/adding-a-database.md](docs/adding-a-database.md).
