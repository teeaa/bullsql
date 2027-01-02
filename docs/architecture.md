# Architecture

BullSQL is one Go program. The interface asks `Backend` for everything about data, and `Backend` uses two packages: `internal/db` for databases and `internal/store` for what is kept between starts.

![Overview of BullSQL: main.go, the interface, Backend, the packages for databases and storage, and what each of them uses](architecture/overview.excalidraw.svg)

The boxes with a thick border have a diagram of their own:

- [Interface](#interface)
- [Running a query](#running-a-query), which shows what `Backend` does
- [Databases](#databases)
- [Storage](#storage)

Blue is the interface, purple `Backend`, green databases, yellow storage, orange [wails-shared](https://github.com/teeaa/wails-shared), and grey what is outside this repository.

The interface also uses types and a few functions of `internal/db` directly, such as the ones that format a query. None of those need a connection.

## Interface

![The main window and the result windows, the parts they consist of, and the screen that each window has](architecture/interface.excalidraw.svg)

- Each window has a `screen` ([screen.go](../screen.go)). The main window adds the sidebar and the tabs to it, in `app` ([app.go](../app.go)).
- A query tab needs only a `screen`, so it also works in a result window. The sidebar, table tabs and the table designer need the whole `app`.
- Widgets belong to the UI thread. Slow work runs in a goroutine and comes back with `post`.
- `Backend` tells every window when a connection opens, closes or is edited, or when the settings change.

## Running a query

![The steps of a run, from the UI thread through a goroutine and Backend to the session and back, and what cancelling and closing a tab do](architecture/running-a-query.excalidraw.svg)

The code is in [querytab.go](../querytab.go) and [backend.go](../backend.go).

- Only `Backend.Connect` opens a connection, and only when the user asks. Everything else fails without one.
- A query tab keeps its session, and with it an open transaction, until the tab closes or changes its connection. A table tab has a session only while it loads.
- Results stay in `Backend`. The interface gets a `ResultView`, and turns rows into text as it draws them.

## Databases

![Open returns a Conn, which opens sessions. SQL databases share one implementation and supply a dialect, and the others implement the interfaces themselves](architecture/databases.excalidraw.svg)

- `Conn` and `Session` in [db.go](../internal/db/db.go) are what the rest of the app sees. Shared code never checks which engine it has.
- PostgreSQL, MySQL, SQL Server, SQLite and DuckDB share one implementation, and each supplies a `dialect`. MariaDB uses the one of MySQL.
- MongoDB, DynamoDB and Redis implement the interfaces themselves.

To add a database type, see [Adding a new database type](adding-a-database.md).

## Storage

![The store writes three JSON files through wails-shared, and passwords to the system keychain](architecture/storage.excalidraw.svg)

The code is in [store.go](../internal/store/store.go). Passwords are only in the system keychain, never in the JSON files.

## Changing a diagram

Each diagram is an SVG image that also contains its Excalidraw drawing.

1. Open the file from [docs/architecture](architecture) in [Excalidraw](https://excalidraw.com), or in VS Code with the Excalidraw extension.
2. In Excalidraw, choose **Export image**, turn on **Embed scene** and export as SVG over the old file. Keep the ending `.excalidraw.svg`. The extension does this when you save.

Without **Embed scene**, the file is only an image and can no longer be edited.
