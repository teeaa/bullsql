<p align="center">
  <img width="128" alt="" src="build/appicon.png" />
</p>

<h1 align="center">BullSQL</h1>

<p align="center">
  A database desktop app for people who have forgotten the <code>WHERE</code> exactly once.
</p>

![BullSQL with a script of two queries, a result tab for each, and connections to four kinds of database in the sidebar](assets/queries.png)

PostgreSQL, MySQL, MariaDB, SQL Server, SQLite, DuckDB, MongoDB, DynamoDB and Redis, side by side in one window. Every tab carries the colour of its connection, so you always know whose tables you are about to trample.

## Safety

### You can tell when you are in production

Give each connection a colour, and emphasise the ones that matter. An emphasised connection puts a banner and a frame around everything you do on it.

![Red banner and frame around a query on the production database](assets/production.png)

### A second chance

BullSQL asks before it runs an `UPDATE` or `DELETE` without `WHERE`, a `DROP`, a `TRUNCATE`, a Redis `FLUSHALL` or a MongoDB `deleteMany({})`. It shows the statement and says what is wrong with it. It also asks before it imports an SQL file, and names the connection.

<p align="center">
  <img width="384" alt="Warning that an UPDATE on production changes every row because there is no WHERE" src="assets/risky-query.png" />
</p>

### Nothing connects by itself

Press a connection in the sidebar to connect or disconnect. A green dot marks the open ones, and nothing runs on the others. If closing a tab, disconnecting or quitting would roll back a transaction, stop a query or lose changes to a table, BullSQL asks first.

## Queries

### Run one, some or all

Run the query under the cursor, the selected ones or the whole script. A faint tint marks the query under the cursor, so you see what will run. Each query gets its own result tab. Open tabs and their queries are still there the next time you start the app.

### Suggestions that know your tables

BullSQL suggests tables where a table belongs, and columns and functions where a value belongs. It understands aliases too.

<p align="center">
  <img width="600" alt="List of the columns of the loans table, opened by typing its alias" src="assets/suggestions.png" />
</p>

### SQL for DynamoDB

Query DynamoDB with PartiQL, in the same editor and with the same results. Lists and maps show up as JSON.

![Query on a DynamoDB table, with the items of each order shown as JSON](assets/dynamodb.png)

### MongoDB as in its shell

Write `db.users.find({age: 5})` as you would in `mongosh`. Nested documents and lists show up as JSON, and BullSQL suggests collections, methods and fields. It does not run JavaScript, so there are no variables or JavaScript functions.

### Files with DuckDB

Open a DuckDB database, and query CSV, Parquet and JSON files next to its tables.

### Commands for Redis

Write Redis commands in the same editor, one on each line. The sidebar groups keys by the part before the first colon, and opening a group shows each key with its type, time to live and value.

## Tables

### Edit a row

Right-click a row and choose **Modify…**. The dialog names the connection it changes. Nothing reaches the database until you commit, and if someone else changed the same value in the meantime, BullSQL tells you instead of overwriting it.

<p align="center">
  <img width="600" alt="Dialog for changing a row, with one edited field highlighted" src="assets/edit-row.png" />
</p>

### Design a table

Create and change columns, indexes and foreign keys without looking up the `ALTER TABLE` syntax again. This works in every database except MongoDB, DynamoDB and Redis, which have no tables with a fixed structure.

![Table designer with the columns, indexes and foreign keys of a table](assets/structure.png)

You see the SQL first, and exactly that SQL runs. You can also open it in a query tab and take it from there.

<p align="center">
  <img width="600" alt="The SQL that adds a column and an index, shown before it runs" src="assets/review-sql.png" />
</p>

### Views and functions

The sidebar lists views next to the tables, and functions, procedures and macros in a folder of their own. Click a view to read it, or a function to get a call to fill in. **Show definition** opens the statement that made either one, ready to change. Where the database cannot replace one that exists, drop the old one first.

SQLite and MongoDB have views but no functions, Redis has functions but no views, and DynamoDB has neither.

## Everyday work

- **Results:** copy rows as JSON, export them as CSV, or move a result to its own window. Numbers keep their exact digits.
- **Import and export:** save all tables or a chosen few as SQL, or a single table as CSV, and load them back. DynamoDB tables and MongoDB collections use JSON.
- **Search:** filter the tables of all connected databases at once, by table name or also by column.
- **Formatting:** right-click a query to tidy up its layout or put its keywords in capitals.
- **Notifications:** turn them on in Settings to hear when a long query finishes while you are in another app, and choose how many seconds make it long.
- **Passwords:** they stay in the system keychain, never in a file.

## Themes

Light, dark, or whatever your system uses, with seven colour schemes for the editor: Default, GitHub, One, Solarized, Dracula, Monokai and Nord. You can also change the text size and the spacing.

![The same query in light and dark versions of the editor colours](assets/themes.png)

## Install

Download the latest version from [Releases](https://github.com/teeaa/bullsql/releases):

| System | File |
|---|---|
| macOS (Apple silicon) | `bullsql-darwin-arm64.zip` |
| Windows (x64) | `bullsql.exe` |

Only macOS has been tested.

BullSQL is free and comes without any warranty. Keep backups of data you care about, and try risky changes on a test database first. See [License](#license).

Next to each file is its SHA-256 checksum, in a file that ends in `.sha256`. To check a download, put both in the same folder and run this there:

```bash
shasum -a 256 -c bullsql-darwin-arm64.zip.sha256
```

On Windows, compare the output of this with the text in `bullsql.exe.sha256`:

```powershell
Get-FileHash bullsql.exe
```

### First start on macOS

The app is not signed with an Apple developer certificate, so macOS blocks it the first time:

1. Click **Done** in the warning.
2. Open **System Settings → Privacy & Security**.
3. Scroll down to the message about BullSQL and click **Open Anyway**.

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

## Known limits

- SQL exports from Postgres, MySQL and SQL Server leave out views, functions and triggers. The app lists what it skipped.
- `.sql` files made by `pg_dump` need `--inserts`, because `COPY … FROM stdin` is not supported.
- MySQL cannot undo table changes, so an import that fails partway leaves the earlier statements applied.
- Only one program at a time can open a DuckDB file. BullSQL holds it until you choose **Disconnect**.
- DuckDB has no `ON DELETE CASCADE`, and it cannot change some rows that a foreign key refers to, such as those of a table with lists.
- The table designer cannot turn auto-increment on or off for a DuckDB column that already exists. In a new table, it makes a sequence.
- An SQL export from DuckDB leaves out macros, comments and types other than `ENUM`. The app lists what it skipped.
- MongoDB statements are read as `mongosh` would, but without JavaScript, `use` or transactions. `db.runCommand` reaches what has no method of its own.
- In MongoDB, **Modify…** works for the documents that `find` returns, but not for their lists and nested documents.
- The fields of a MongoDB collection in the sidebar come from its first 20 documents, because nothing declares them. A field that is missing looks like one that is `null`.
- A MongoDB import that fails partway keeps the documents before the error.
- SQL Server has to be version 2017 or later.
- SQL Server runs statements that belong together, such as a `DECLARE` and what follows it, as one batch. If a batch returns several results, only the first is shown.
- If a MySQL procedure returns several results, only the first is shown.
- The sidebar leaves out PostgreSQL aggregates and the functions of extensions.
- DuckDB does not say which default values the parameters of a macro have, so **Show definition** leaves them out.
- `GO` with a number, which repeats a batch, is not supported.
- The table designer cannot turn auto-increment on or off for a SQL Server column that already exists.
- An SQL export from SQL Server can mix old and new rows if the data changes meanwhile, unless the database has `ALLOW_SNAPSHOT_ISOLATION` turned on.
- Imported `.sql` files have to be UTF-8. SQL Server Management Studio saves scripts as UTF-16 unless you choose otherwise.
- A DynamoDB `SELECT` without a key condition reads the table and uses read capacity. So does opening a table, which reads up to "Rows per page" in Settings. There are no further pages, so a higher number is the way to see more. The same goes for Redis.
- In Redis, **Modify…** works for strings and for the rows of an `HGETALL`. Other values need a command, and keys cannot be imported or exported.
- The Redis sidebar is made from the first 100,000 keys and holds about 1,000 groups. Every key can still be found under `*` or with a command.
- A Redis connection opens one database, and does not follow a cluster to its other nodes. `SUBSCRIBE` and `MONITOR` are not supported.
- **Format Query** leaves queries with Postgres `$$` strings alone, as well as scripts with `DELIMITER` or `GO`.
- Long lines in the editor always wrap, and the editor has no search.
- Queries and tables load 1,000 rows at a time unless you change that in Settings. Without a limit, all rows are loaded into memory. Settings saved by an older version keep having no limit.

## Development

To build BullSQL yourself or change it, see [DEVELOPMENT.md](DEVELOPMENT.md).

## License

[MIT](LICENSE). In short: you may use, change and share BullSQL freely, but it is provided as it is, and its author is not liable for lost data or any other damage.
