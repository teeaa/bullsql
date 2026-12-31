# End-to-end testing

How to test BullSQL as a user would, against every kind of database. It covers what `task check` can't: real windows, menus, file panels, the clipboard, the keychain, notifications, and the server databases through the interface.

- [Setup](#setup)
- [A. Every database](#a-every-database)
- [B. The program](#b-the-program)
- [Cleanup](#cleanup)
- [Issues found](#issues-found)
- [Not covered](#not-covered)
- [Last run](#last-run)

When you repeat the tests, replace only **Last run** and update **Issues found**.

## Setup

**Close your own BullSQL first.** Only one instance can run. A second one only brings the first to the front.

1. Start the sample databases:

   ```bash
   task db-up
   ```

2. Build the app. `DEV=true` adds the automation server, and a packaged app is needed for file panels and notifications:

   ```bash
   task package DEV=true
   ```

3. Start it with a data folder of its own, so that your saved connections, tabs and settings are neither read nor changed:

   ```bash
   BULLSQL_DATA_DIR=/tmp/bullsql-e2e WAILS_FLUIDUI_MCP=127.0.0.1:7799 bin/bullsql.app/Contents/MacOS/bullsql
   ```

You can test by hand, or drive the app from a script through the automation server (MCP over HTTP at `http://127.0.0.1:7799/mcp`, with tools such as `inspect`, `input` and `screenshot`). The server can't reach the menu bar, file panels or notifications, and it fails while the window is hidden, minimised or covered.

### Connections

The password is `test` everywhere. Add one connection for each. It is stored in your real keychain until you delete the connection.

| Database | Host and port | User | Databases |
|---|---|---|---|
| PostgreSQL | `127.0.0.1:54329` | `postgres` | `shop`, `bookclub` |
| MySQL | `127.0.0.1:33069` | `root` | `shop`, `bookclub` |
| MariaDB | `127.0.0.1:33079` | `root` | `shop`, `bookclub` |
| SQL Server | `127.0.0.1:14339` | `sa` | `shop`, `bookclub` |
| MongoDB | `127.0.0.1:27019` | `root` | `shop`, `bookclub` |
| DynamoDB | `http://127.0.0.1:18000` | `test` | tables `shop-*`, `bookclub-*` |
| Redis | `127.0.0.1:63799` | | `0`, `1` |
| SQLite, DuckDB | a new file | | made from `docs/example-queries` |

### Test data

- Make a database `e2e` on each SQL server, and do everything that changes tables there. The other tests need the data in `shop`.
- Make an empty database `e2e_in` on each SQL server for imports, and empty SQLite and DuckDB files.
- In DynamoDB, make a table `e2e-edit` with the keys `pk` (text) and `sk` (number).
- The containers hold only sample data, so destructive statements may really run there. Do those last.

Check what reached the database from outside, for example:

```bash
docker exec bullsql-postgres-1 psql -U postgres -d e2e -c 'select * from ed'
```

## A. Every database

**SQL** means PostgreSQL, MySQL, MariaDB, SQL Server, SQLite and DuckDB. **All** adds MongoDB, DynamoDB and Redis.

### Connecting

| ID | For | Steps | Expected |
|---|---|---|---|
| A1 | All | Fill in the form and press **Test connection** | “The connection works.” It goes away when you change a field |
| A2 | Servers | Try an empty host, a port that is not a number, a wrong port, a wrong password and an unknown database | Each gives a message that names the problem, and the dialog stays open |
| A3 | SQLite, DuckDB | Enter a file that does not exist | A message says so, and no file is created |
| A4 | All | Save, connect, open `connections.json` in the data folder | The dot turns green. The file has no password |
| A5 | All | Run a query without connecting | “Connect to “…” first.” No connection is opened |
| A6 | All | Quit and start again | Connections are there, all disconnected |

### Browsing

| ID | For | Steps | Expected |
|---|---|---|---|
| A10 | All | Open the connection in the sidebar, down to columns | Tables with columns and types, keys marked, views with an eye, functions in their own folder. Redis groups keys as `user:*`. |
| A11 | PostgreSQL, MySQL, MariaDB, SQL Server, DuckDB, Redis | Right-click a function, **Call this …** | A new query with the right call and its parameters |
| A12 | All with views or functions | **Show definition**, then run the text | It runs. Engines that can't replace need a `DROP` first; SQL Server and DuckDB say that it already exists |
| A13 | SQL, MongoDB | Open `orders`, click the arrow of a column header three times | Sorted up, sorted down, back to the order of the table |
| A14 | SQL, MongoDB | Go to the next and previous page, then refresh | Pages of 1,000 rows. **Previous** is disabled on the first page |
| A15 | Redis | Open `user:*`, `cart:*`, `session:*` and `*` | 30 rows each and 94 in all, with type, time to live, size and value |

### Running queries

| ID | For | Steps | Expected |
|---|---|---|---|
| A20 | All | Run all of the engine's file in `docs/example-queries` | Every statement works |
| A21 | All | Put the cursor in one of several statements and press ⌘Enter | Only that one runs. With a selection, only the selection runs |
| A22 | All | Run a good statement, a wrong one and a good one with ⇧⌘Enter | The first runs, the second shows its error, and “1 later statement did not run.” |
| A23 | All but DynamoDB | Run something slow and press **Cancel** | “Cancelled.” within a second, and the next query works. On MySQL use a heavy join, because `SLEEP()` returns normally when it is stopped |
| A24 | All but DynamoDB, whose samples are too small | Run a query with more rows than the row limit | “1,000 rows returned, more available” |
| A25 | SQL | `BEGIN`, insert, `ROLLBACK`. Again with `COMMIT` | The first leaves nothing, the second stays |
| A26 | SQL, Redis (`MULTI`) | Close the tab, disconnect, or quit with an open transaction | “… has an open transaction. It will be rolled back.” Cancel keeps it. Confirming rolls back |

### Modify…

| ID | For | Steps | Expected |
|---|---|---|---|
| A30 | SQL, MongoDB, DynamoDB | Select a row, press Enter, change text (with quotes and `ö`), a number and a binary value | The button counts the changes, “Was: …” shows the old value, and the saved row shows in the grid |
| A31 | Same | Set one field to NULL and another to empty text | They stay two different things |
| A32 | Same | Enter text for a number and nonsense for a binary value | A message names the field, and nothing is saved. SQLite accepts text in a number column |
| A33 | Same, not DuckDB | Open the row, change it from outside, then commit | “This row was changed or deleted after the query ran.” Nothing is overwritten |
| A34 | SQL | Try results without the key, from a table without a key, and with joins, aggregates or renamed columns | A message says why it can't be modified |
| A35 | Redis | Modify a row of `session:*`, `user:*` and `cart:*` | A string opens with only its value editable, and keeps its time to live. A hash points to `HGETALL`. A list can't be modified here |

### Table designer (SQL)

| ID | Steps | Expected |
|---|---|---|
| A40 | **New table** with an auto-increment key, a default and a unique index | The review shows the SQL, and runs exactly that |
| A41 | Swap the names of two columns, one of which has an index. Change only the case of a name | It works, and the index follows its column |
| A42 | Add a foreign key that existing rows break, then one that fits | The first is refused and nothing changes. The second works |
| A43 | Change a type, a default, nullable and the name of the table | It works. MySQL, MariaDB, SQL Server and DuckDB refuse a type change while a foreign key uses the column |
| A44 | Remove an index, a key and a column | Removing a column warns that its data is deleted |
| A45 | Turn on auto-increment for a column with negative values | Works on PostgreSQL, MySQL, MariaDB and SQLite. SQL Server and DuckDB say that they can't |
| A46 | **Discard changes** | Everything is as it was |

### Import and export

| ID | For | Steps | Expected |
|---|---|---|---|
| A50 | SQL | Export all tables as SQL, then import into an empty database | The same rows, keys, defaults and sequences. Notes list what was left out, such as DuckDB macros |
| A51 | SQL | Import the same file again | It fails with “Nothing was imported.” MySQL and MariaDB say how much was applied. |
| A52 | SQL | Export and import one table as CSV, with and without **Store empty fields as NULL** | The rows are the same. Empty fields become NULL or empty text as chosen |
| A53 | SQL | Import a CSV with a bad row, and one with an unknown column | Refused, nothing kept |
| A54 | MongoDB, DynamoDB | Export and import a collection or table as JSON | The same documents |
| A55 | One SQL engine | Import three million rows and press **Cancel** | Fields are disabled and a counter runs. Escape does not close it. After cancelling nothing is kept |
| A56 | Any | Cancel the save panel | Back to the dialog without a message |

### Risky statements and the editor

| ID | For | Steps | Expected |
|---|---|---|---|
| A60 | SQL | `DELETE` and `UPDATE` without `WHERE`, `DROP`, `TRUNCATE`, `ALTER … DROP COLUMN` | Each asks and says why. Cancel changes nothing. Confirming runs it |
| A61 | MongoDB | `deleteMany({})`, `updateMany({}, …)`, `drop()`, `dropDatabase()` | Same |
| A62 | Redis | `FLUSHALL`, `FLUSHDB`, `SHUTDOWN` | Same |
| A63 | DynamoDB | `DROP TABLE "e2e-edit"` | It asks. DynamoDB then answers that it does not support it |
| A64 | All | Type the start of a table, of a column after an alias, and of a keyword | The right suggestions. Enter inserts them, quoted where needed (`"shop-orders"`). |
| A65 | SQL, DynamoDB | **Format Query** and **Format Case** in the menu of the editor | Laid out over lines; keywords in capitals. MongoDB and Redis say “Only SQL can be formatted.” **SQL Server, MySQL and MariaDB: see [E2E-11](#e2e-11-format-case-leaves-case-and-end-small-in-sql-server-and-mysql)** |

## B. The program

### Connections and sidebar

| ID | Steps | Expected |
|---|---|---|
| B1 | Choose a colour, then **Emphasise with a frame and banner** | Frame, banner, tab and footer take the colour |
| B2 | Move up and down; sort by date added, last used and manual order | The order follows |
| B3 | Hide and unhide a connection | It moves to **Hidden connections** at the end, and back to its place |
| B4 | Clone a connection and connect with the clone | It has the password, too |
| B5 | Change the database of a connection in use | It disconnects. An open transaction is asked about first |
| B6 | Delete a connection | It asks first. The connection and its keychain entry are gone |
| B7 | Filter by table name, turn on **Also match columns**, search for nonsense, press Escape | Only matches show, columns too when turned on. Nonsense says that nothing matches. Escape clears it |
| B8 | Hide and show the sidebar, drag its edge | It returns at the same width, and stops at a smallest and largest size |

### Tabs, results and editor

| ID | Steps | Expected |
|---|---|---|
| B10 | Rename a tab: Enter, Escape, an empty name | Saved, kept, kept |
| B11 | Close a tab with text, then **Undo** | It is back in its place with its name and text |
| B12 | Open 12 tabs | Arrows appear, and the active tab is in view |
| B13 | Quit with named tabs and a table tab open, then start again | The same tabs, names, text and active tab. Nothing connects by itself |
| B20 | Select rows by click, ⇧click, ⌘click, arrows, ⇧arrows, Home, End, Page Down and ⌘A; press ⌘C | JSON of exactly those rows |
| B21 | Click a column name, press ⌘C | JSON of that column |
| B22 | Drag the edge of a column, then run the query again | The width stays |
| B23 | Double-click a long value; **Copy value** | The whole value, not the shortened one |
| B24 | **Open in new window**, then File → **Close Tab** | A window named after the query. Only that window closes |
| B25 | Export a result as CSV | The file has the rows, named after the query |
| B30 | Enter after an indented line; Tab and ⇧Tab over lines; ⌘/ twice; ⌘Z and ⇧⌘Z | Indentation kept; lines move in and out; comments on and off; undone and redone |

### Settings

| ID | Steps | Expected |
|---|---|---|
| B40 | Theme: system, light, dark | Changes at once, in result windows as well |
| B41 | Each of the 7 editor colour schemes in the light and the dark theme | Same. Dracula, Monokai and Nord are always dark |
| B42 | Text size 11, 13 and 20 px; spacing compact and comfortable | Changes at once |
| B43 | Row limit: each value and **No limit**; the limit of one tab | The result stops there. The tab's own limit applies only to that tab |
| B44 | Rows per page: each value | An opened table loads that many |
| B45 | Turn off **Warn before risky queries**, run a `DELETE` on a test table, turn it on | No question, then a question again |
| B46 | Turn on **Notify when long queries finish**, run a query of 11 seconds with another app in front, then with BullSQL in front | A notification for the first, none for the second. |

### Native parts

| ID | Steps | Expected |
|---|---|---|
| B50 | About BullSQL, and Settings… twice, from the menu bar | Each opens once |
| B51 | File → **New Query** and **Close Tab** | They do what they say |
| B52 | **Choose file…** in a SQLite connection: cancel, then choose a file | Cancelling changes nothing. The chosen path is filled in and works |
| B53 | **Create a new database…** | An empty file that can be used at once |
| B54 | Quit with an open transaction, also while minimised | It asks. Cancel keeps everything. The minimised window comes back to ask |
| B55 | Start a second instance | It ends, and the first comes to the front |
| B56 | Close the main window | The app quits |
| B57 | Quit, write nonsense into `settings.json`, start | A dialog names the problem. The file is kept as `settings.json.damaged` |
| B58 | Quit, run `chmod 000 tabs.json`, start | A dialog says that it could not be read. The file is left as it is |

## Cleanup

1. Delete every test connection **in the app**. That also removes their passwords from the keychain.
2. Quit, and delete the data folder and the exported files.
3. Remove all test data and load the samples again. The first command **deletes everything in the sample databases**:

   ```bash
   task db-clear
   ```

   ```bash
   task test:db
   ```

   ```bash
   task db-up
   ```

4. Run `task package` to replace the build that has the automation server.

## Issues found

Still open: [E2E-10](#e2e-10-large-numbers-inside-mongodb-documents-still-have-an-exponent), [E2E-11](#e2e-11-format-case-leaves-case-and-end-small-in-sql-server-and-mysql) and [E2E-12](#e2e-12-more-messages-start-with-a-small-letter). They are what is left of E2E-03, E2E-06 and E2E-08.

All were seen at least twice. E2E-01 to E2E-09 were not introduced by the branch `fixes`: the lines at fault are older. The most important of them come first. Their texts describe the app before the fixes.

### E2E-01: MongoDB shows no fields

**Fixed** in `75d80ee`. Checked in the app on 31 December 2026.

The sidebar lists collections without fields, and the editor suggests no field names. The README promises both. Searching by column finds nothing in MongoDB for the same reason.

1. Connect to MongoDB, database `shop`.
2. Open `users` in the sidebar. It is empty.
3. Type `db.users.find({em` in a query. `email` is not suggested.

**Expected:** `_id`, `name`, `email` and so on, and `email` as a suggestion.

**Cause:** `sample` in `internal/db/mongo.go:283` sends `maxTimeMS` itself. `loadSchema` runs with a deadline (`schemaTimeout`, `backend.go:355`), for which the driver adds `maxTimeMS` as well. The server refuses the command, and `sample` drops the error. From the server's log: `BSON field 'FindCommandRequest.maxTimeMS' is a duplicate field`.

**Why no test finds it:** the tests call `Schema(t.Context())`, which has no deadline.

![The collection users is open in the sidebar and has no fields, while a query returns six](docs/e2e-issues/E2E-01-mongodb-no-fields.png)

### E2E-02: Notifications wait until the window is visible

**Fixed** in `98e1ca3`. Checked in the app on 31 December 2026.

“Notify when long queries finish” does nothing while BullSQL is hidden or minimised, which is when it is needed most.

1. Turn the setting on and run `select pg_sleep(14)`.
2. Press ⌘H, or minimise the window.
3. Wait 20 seconds, then show the window again.

**Expected:** a notification after 14 seconds.

**Actual:** none until the window is shown, and then at once. Hidden: the query had been over for more than half a minute when it came. Minimised: the query ended at 15:54:29, nothing had been sent by 15:54:33, and it was sent at 15:54:35 when the window returned. With the window visible behind another app it comes on time.

**Cause:** the end of a query goes through `post`, and FluidUI runs posted work only when it updates the window. `finished` (`querytab.go:507`), which sends the notification, therefore waits as well. Sending it from the goroutine that runs the query would avoid that. A window that is fully covered probably has the same problem, but that was not tested.

There is no screenshot, as there is nothing to see. The times are from the log of macOS.

### E2E-03: Large floating-point numbers are shown as 1.2345675e+06

**Partly fixed** in `9d5d2fe`. Checked in the app on 31 December 2026. Plain columns are right on every database named here. Numbers inside MongoDB documents are not, see [E2E-10](#e2e-10-large-numbers-inside-mongodb-documents-still-have-an-exponent).

From one million up, `1234567.5` shows as `1.2345675e+06` and `100000000` as `1e+08`. This hits ordinary amounts, for example in a `REAL` or `DECIMAL` column of SQLite. No digits are lost, and **Copy as JSON** is right.

1. Run `select 1234567.5e0 as f, 100000000e0 as g` on MySQL.

**Expected:** `1234567.5` and `100000000`, as in other clients.

**Where:** MySQL, MariaDB, SQL Server, SQLite, DuckDB, MongoDB, and `real` on PostgreSQL. `double precision` on PostgreSQL is right. The row editor shows the same. From the code, CSV files get it too.

**Cause:** `strconv.FormatFloat(v, 'g', -1, …)` in `internal/db/result.go:121` and `:146`, and `internal/db/sqlserver.go:124`. Go switches to an exponent from 1e+06 with `'g'`.

![A result with 1.2345675e+06 and 1e+08](docs/e2e-issues/E2E-03-large-numbers.png)

### E2E-04: A search without matches says “0 rows affected”

**Fixed** in `0e857d2`. Checked in the app on 31 December 2026.

1. Run `db.users.find({country: "nowhere"})` on MongoDB, or a `SELECT` without matches on DynamoDB.

**Expected:** “0 rows returned”, as on the SQL databases. “Affected” reads as if something was changed.

**Cause:** `summary` in `text.go:70` tells the two apart by whether there are columns. These databases have none without rows. A PostgreSQL table without columns also says “0 rows affected” when it has two rows.

![0 rows affected below a find](docs/e2e-issues/E2E-04-empty-find.png)

### E2E-05: Changes in DynamoDB say “0 rows affected”

**Fixed** in `0e857d2`. Checked in the app on 31 December 2026.

1. Run `INSERT INTO "e2e-edit" VALUE {'pk': 'z', 'sk': 1}`. The same goes for `UPDATE` and `DELETE`.

**Expected:** something that does not say that nothing happened, such as “Done”. DynamoDB does not report a number.

**Actual:** “0 rows affected”, although the item is there.

**Cause:** `Run` in `internal/db/dynamo.go:126` never sets `Affected`. A negative value would show “Done”.

![0 rows affected below an INSERT that worked](docs/e2e-issues/E2E-05-dynamodb-insert.png)

### E2E-06: Format Case leaves `where` small in DynamoDB

**Partly fixed** in `216c93b`. Checked in the app on 31 December 2026. DynamoDB is right. SQL Server, MySQL and MariaDB have the same problem, see [E2E-11](#e2e-11-format-case-leaves-case-and-end-small-in-sql-server-and-mysql).

1. Write `select email from "shop-users" where age > 3 and country = 'FI' or name is not null` in a DynamoDB query.
2. Choose **Format Case** in the menu of the editor.

**Expected:** all keywords in capitals, as on the other databases.

**Actual:** `SELECT email FROM "shop-users" where age > 3 and country = 'FI' or name IS NOT NULL`. `case`, `when`, `else` and `end` stay small, too.

**Cause:** `FormatCase` capitalises only reserved words. `standardReserved` in `internal/db/keywords.go:168` does not have these: they are in `standardWords`, which is only used for suggestions.

![where, and and or are still small](docs/e2e-issues/E2E-06-dynamodb-format-case.png)

### E2E-07: “The 0 statements before it were already applied”

**Fixed** in `c26984b`. Checked in the app on 31 December 2026.

1. On MySQL or MariaDB, import a file whose first statement fails.

**Expected:** “Nothing was imported.”

**Actual:** “The 0 statements before it were already applied, because this database cannot undo them.” With one statement before it, it would say “The 1 statements”.

**Cause:** `internal/db/transfer.go:124`.

![The message in the import dialog](docs/e2e-issues/E2E-07-zero-statements.png)

### E2E-08: Some messages start with a small letter

**Partly fixed** in `c26984b`. Checked in the app on 31 December 2026. The three messages below are right. Others are not, see [E2E-12](#e2e-12-more-messages-start-with-a-small-letter).

The project wants messages to be plain sentences. These are not:

- “the table has no column named …” (`internal/db/transfer.go:178`): import a CSV with an unknown column
- “rows 1 to 2: …” (`internal/db/transfer.go:216`): import a CSV with a bad value
- “the change would leave rows whose foreign key points to nothing” (`internal/db/tabledef.go:106`): add a foreign key on SQLite that existing rows break

![The message in the import dialog](docs/e2e-issues/E2E-08-lower-case-message.png)

### E2E-09: The box of an error message is too short in small dialogs

**Fixed** in `6bce829`. Checked in the app on 31 December 2026.

1. Do what [E2E-08](#e2e-08-some-messages-start-with-a-small-letter) describes for a CSV with an unknown column, on SQLite. The screenshot there shows it, and so does the one of E2E-07.

**Expected:** the whole message of two lines.

**Actual:** the second line is cut off, and you have to scroll to read it.

**Cause:** `readOnly` in `screen.go:594` counts 90 characters to a line. In a dialog 512 pixels wide, about 52 fit.

### E2E-10: Large numbers inside MongoDB documents still have an exponent

What is left of [E2E-03](#e2e-03-large-floating-point-numbers-are-shown-as-12345675e06). A number in a column of its own is right, but one in a list or a nested document is not.

1. Run `db.e2e_pay.insertOne({amount: 1234567.5, items: [{name: 'house', price: 2500000.5}], totals: {net: 100000000.5, tax: 12.5}})` on MongoDB.
2. Run `db.e2e_pay.find({})`.

**Expected:** `2500000.5` and `100000000.5`, like `1234567.5` in the column `amount`.

**Actual:** `2.5000005E+06` and `1.000000005E+08`. The row editor and **Copy as JSON** show the same. No digits are lost.

**Cause:** `mongoCell` in `internal/db/mongo.go:559` leaves nested values to `bson.MarshalExtJSON`, which writes the numbers itself, so `floatText` never sees them.

PostgreSQL also shows `{1.2345675e+06}` for a `real[]`. That is how the server writes it.

![Numbers with an exponent in the columns items and totals, and one without in amount](docs/e2e-issues/E2E-10-mongodb-nested-numbers.png)

### E2E-11: Format Case leaves `case` and `end` small in SQL Server and MySQL

What is left of [E2E-06](#e2e-06-format-case-leaves-where-small-in-dynamodb).

1. Write `select name, case when price > 100 then 'high' else 'low' end as level from products where stock > 0` in a SQL Server query.
2. Choose **Format Case** in the menu of the editor.
3. Do the same on MySQL or MariaDB.

**Expected:** all keywords in capitals, as on PostgreSQL, SQLite, DuckDB and DynamoDB.

**Actual:** on SQL Server, `case`, `when`, `else` and `end` stay small: `SELECT name, case when price > 100 THEN 'high' else 'low' end AS level …`. On MySQL and MariaDB only `end` does.

**Cause:** the same as E2E-06. In `internal/db/keywords.go`, these words are in `mssqlWords` (line 126) and `mysqlWords` (line 88), which are only used for suggestions, and not in `mssqlReserved` and `mysqlReserved`.

![case, when, else and end are still small](docs/e2e-issues/E2E-11-sqlserver-format-case.png)

### E2E-12: More messages start with a small letter

What is left of [E2E-08](#e2e-08-some-messages-start-with-a-small-letter). These were seen in the app, all on SQLite:

- “the file is empty” (`internal/db/transfer.go:174`): import an empty CSV file
- “the table needs a name” (`internal/db/ddl.go:37`): press **Review SQL** for a new table without a name
- “every column needs a name” (`internal/db/ddl.go:45`): the same with a column without a name

**Expected:** plain sentences, such as “The file is empty.”

More messages in the code start this way, for example in `backend.go`, `internal/db/ddl.go`, `internal/db/dynamo.go` and `internal/store/store.go`. They were not tried in the app.

![The message in the import dialog](docs/e2e-issues/E2E-12-lower-case-message.png)

## Not covered

| What | Why |
|---|---|
| A33 on DuckDB | Another program can't open the file meanwhile |
| The question of macOS about notifications, the look of a notification, clicking it | Checked only through the system log |
| The GitHub link in About | It opens your browser |
| Windows and Linux; screen readers; encrypted connections to a server with a certificate; DynamoDB on AWS | Not set up here |

## Last run

| | |
|---|---|
| Date | 31 December 2026 |
| Commit | `cbcf2af`, branch `fixes` |
| System | macOS 27.0.1, Apple M4 |
| Failed | A10 and A64 for MongoDB (E2E-01), B46 while hidden or minimised (E2E-02), A51 for a failing first statement on MySQL (E2E-07), A65 for DynamoDB (E2E-06). E2E-03, E2E-04, E2E-05, E2E-08 and E2E-09 were seen along the way |
| Partly done | A21: running a selection was checked on PostgreSQL only. A55: PostgreSQL only. |
| Passed | Everything else in A and B |
| `task test:db` | Passed on every engine |
| Fixes checked | 31 December 2026, commit `6bce829`, branch `known_issues`: only E2E-01 to E2E-09 and what is close to them. Six are fixed. E2E-03, E2E-06 and E2E-08 are partly fixed |

No test ended the app, and its log had no errors.
