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
| A21 | All | Put the cursor in one of several statements and press ⌘Enter | Only that one runs, and it has a faint tint before. With a selection, only the selection runs, and nothing is tinted |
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
| A36 | Same as A30 | Run a query on one connection, choose another in the dropdown, then modify a row of the old result | The title names the connection that the result came from, and only that database changes |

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
| A65 | SQL, DynamoDB | **Format Query** and **Format Case** in the menu of the editor | Laid out over lines; keywords in capitals. MongoDB and Redis say “Only SQL can be formatted.” **PostgreSQL and MariaDB: see [E2E-16](#e2e-16-format-case-leaves-array-small-in-postgresql)** |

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
| B46 | Turn on **Notify when long queries finish**, run a query of 11 seconds with another app in front, then with BullSQL in front. Set **Notify after** to 3 seconds and run one of 5 seconds with another app in front | A notification for the first and the last, none for the second. |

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

These are minor and left as they are for now. Issues that are fixed are removed from this list, and the others keep their numbers, so some numbers are missing. The next new one is E2E-17.

All were seen at least twice, except E2E-16, which was seen once.

### E2E-08: Some messages start with a small letter

**Partly fixed** in `c26984b`. Checked in the app on 31 December 2026. The three messages below are right. Others are not, see [E2E-12](#e2e-12-more-messages-start-with-a-small-letter) and [E2E-13](#e2e-13-messages-about-files-are-not-plain-sentences).

The project wants messages to be plain sentences. These are not:

- “the table has no column named …” (`internal/db/transfer.go:178`): import a CSV with an unknown column
- “rows 1 to 2: …” (`internal/db/transfer.go:216`): import a CSV with a bad value
- “the change would leave rows whose foreign key points to nothing” (`internal/db/tabledef.go:106`): add a foreign key on SQLite that existing rows break

![The message in the import dialog](docs/e2e-issues/E2E-08-lower-case-message.png)

### E2E-12: More messages start with a small letter

**Partly fixed** in `beda306`. Checked in the app on 31 December 2026. The three messages below are right, and so are those of the table designer and the MongoDB values. Messages about files are not, see [E2E-13](#e2e-13-messages-about-files-are-not-plain-sentences).

What is left of [E2E-08](#e2e-08-some-messages-start-with-a-small-letter). These were seen in the app, all on SQLite:

- “the file is empty” (`internal/db/transfer.go:174`): import an empty CSV file
- “the table needs a name” (`internal/db/ddl.go:37`): press **Review SQL** for a new table without a name
- “every column needs a name” (`internal/db/ddl.go:45`): the same with a column without a name

**Expected:** plain sentences, such as “The file is empty.”

More messages in the code start this way, for example in `backend.go`, `internal/db/ddl.go`, `internal/db/dynamo.go` and `internal/store/store.go`. They were not tried in the app.

![The message in the import dialog](docs/e2e-issues/E2E-12-lower-case-message.png)

### E2E-13: Messages about files are not plain sentences

What is left of [E2E-12](#e2e-12-more-messages-start-with-a-small-letter).

- “stat /tmp/missing.sqlite: no such file or directory” (`internal/db/sqlite.go:36`): press **Test connection** for a SQLite file that does not exist
- “/tmp is a folder”, without a full stop (`internal/db/sqlite.go:38`): the same with a folder, on SQLite and DuckDB
- “open /tmp/missing.sql: no such file or directory” (`internal/db/transfer.go:67`): type the path of a file that does not exist in the import dialog

**Expected:** plain sentences that say what to do, such as “The file /tmp/missing.sqlite does not exist. Check the path.”

**Cause:** the errors of `os.Stat` and `os.Open` are shown as they are. From the code, imports on MongoDB (`internal/db/mongo.go:611`) and DynamoDB (`internal/db/dynamo.go:309`) do the same.

![stat and a path in the connection dialog](docs/e2e-issues/E2E-13-missing-file.png)

### E2E-14: “The first 0 documents were imported”

Imports on MongoDB and DynamoDB. MySQL and MariaDB had the same problem, which `appliedBefore` in `internal/db/transfer.go` solved.

1. Import a file whose first line is not JSON into a collection on MongoDB, or into a table on DynamoDB.

**Expected:** “Nothing was imported.”

**Actual:** “The first 0 documents were imported.” On DynamoDB “The first 0 items were imported.”, also for a first line without `Item`.

**Cause:** `internal/db/mongo.go:636` and `internal/db/dynamo.go:326` and `:329` put the number in without looking at it. From the code, `mongo.go:633` and `:654` and `dynamo.go:333` and `:344` do so as well, and one document or item would read “1 documents” or “1 items”.

![The message in the import dialog](docs/e2e-issues/E2E-14-zero-documents.png)

### E2E-15: The message about an index has a gap where its name should be

1. Choose **New table** on SQLite and give the table a name.
2. Press **Add index**. Leave the name empty, as the field says “Named automatically”, and choose no columns.
3. Press **Review SQL**.

**Expected:** a sentence that also works without a name, such as “The index needs at least one column.”

**Actual:** “Index  needs at least one column.”, with two spaces.

**Cause:** `internal/db/ddl.go:72` always adds the name.

A CSV whose only row has a bad value reads oddly as well: “Rows 1 to 1: …” (`internal/db/transfer.go:227`).

![Index, two spaces, needs at least one column](docs/e2e-issues/E2E-15-index-without-name.png)

### E2E-16: Format Case leaves `array` small in PostgreSQL

1. Write `select array[1, 2] as list, name from products where id = any(array[1, 2])` in a PostgreSQL query.
2. Choose **Format Case** in the menu of the editor.

**Expected:** `ARRAY` in capitals, as PostgreSQL reserves the word.

**Actual:** `SELECT array[1, 2] AS list, name FROM products WHERE id = ANY(array[1, 2])`. On MariaDB, `current_role` stays small next to `CURRENT_USER`.

**Cause:** `ARRAY` is in `postgresWords` and `CURRENT_ROLE` in `mysqlWords` in `internal/db/keywords.go`, which are only used for suggestions. The servers refuse both as the name of a column, and also `system_user` on PostgreSQL and `current_path` on MariaDB. Apart from names of types, no other word of these lists is reserved on PostgreSQL, MySQL or MariaDB. SQL Server also refuses `double`, `file`, `national` and `varying`.

![array is still small](docs/e2e-issues/E2E-16-postgres-format-case.png)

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
| Fixes checked again | 31 December 2026, commit `beda306`, branch `known_issues`: only E2E-10 to E2E-12, and the steps of E2E-03, E2E-06 and E2E-08. All are fixed but E2E-08 and E2E-12, which are partly fixed. E2E-13 to E2E-16 are new |

No test ended the app, and its log had no errors.
