# Example commands for Redis

Start the sample databases with `task db-up`, then connect to `127.0.0.1:63799` with the password `test` and no user. Leave **Database** empty for the shop, which is `0`.

Redis has no tables and no SQL. Each key has a type, and each type has its own commands. Write one command on each line. A line that starts with `--` is a comment.

| Database | Keys | Type |
|---|---|---|
| `0`, the shop | `user:1` to `user:30` | hash |
| | `cart:1` to `cart:30` | list |
| | `session:1` to `session:30` | string with JSON, expires after 10 days |
| | `bestsellers` | sorted set |
| | `orders` | stream |
| | `countries` | set |
| | `visitors` | string |
| `1`, the book club | `book:978-0001` to `book:978-0006` | hash |
| | `genres:978-0001` to `genres:978-0006` | set |

## Read

```redis
-- Keys that match a pattern. The first row is where the next SCAN continues, or 0 at the end
SCAN 0 MATCH "user:*" COUNT 1000

-- What a key holds, and how many seconds it has left (-1 is forever)
TYPE user:1
TTL session:1

-- A hash: everything, or some of its fields
HGETALL user:1
HMGET user:1 name email

-- Strings
GET visitors
GET session:1

-- A list, from the first item to the last
LRANGE cart:1 0 -1

-- A set, and whether it contains a value
SMEMBERS countries
SISMEMBER countries FI

-- A sorted set: the five highest, then those with a score from 100 to 150
ZRANGE bestsellers 0 4 REV WITHSCORES
ZRANGE bestsellers 100 150 BYSCORE WITHSCORES

-- A stream: the first three entries, then the newest three
XRANGE orders - + COUNT 3
XREVRANGE orders + - COUNT 3
```

Redis cannot add up values from several keys, but a Lua script can. This is the average age of the users:

```redis
EVAL "local sum = 0 for i = 1, 30 do sum = sum + redis.call('HGET', 'user:' .. i, 'age') end return tostring(sum / 30)" 0
```

## Functions

A function is a Lua script that stays on the server. The sidebar lists them under **Functions**. A click on one opens a call to fill in, and **Show definition** in its menu opens the command that loads its library.

The number after the name says how many of the values that follow are keys. The others are arguments:

```redis
-- The average age of two users
FCALL average_age 2 user:1 user:2

-- FCALL_RO only runs functions that promise not to write
FCALL_RO average_age 3 user:1 user:2 user:3

-- Add two products to a cart. The reply is how many it holds
FCALL add_to_cart 1 cart:100 mug lamp
DEL cart:100

-- Every library with its functions
FUNCTION LIST
```

Load a library with one function, replace it, and delete it. The code is one line, so write `\n` for a line break:

```redis
FUNCTION LOAD "#!lua name=example\nredis.register_function('greet', function(keys, args) return 'Hello ' .. args[1] end)"
FCALL greet 0 Ann
FUNCTION LOAD REPLACE "#!lua name=example\nredis.register_function('greet', function(keys, args) return 'Hi ' .. args[1] end)"
FCALL greet 0 Ann
FUNCTION DELETE example
```

Functions belong to the server, not to one of its databases, and need Redis 7 or later.

## Add, update and delete

These add a user `100`, change it and delete it again, so the sample data stays as it was. Each command is saved at once.

```redis
-- Add. HSET also creates the key
HSET user:100 name "Example User" email example@example.com age 30
RPUSH cart:100 mug lamp
SET session:100 '{"user": 100, "theme": "dark"}' EX 3600
ZADD bestsellers 10 product:100

-- Update. The reply of HSET is how many fields are new, so 0 is normal here
HSET user:100 name "New Name" age 31
HINCRBY user:100 age 1
HSET user:100 city Helsinki
LSET cart:100 0 poster
ZINCRBY bestsellers 5 product:100
EXPIRE session:100 7200
HGETALL user:100

-- Delete a part of a key
HDEL user:100 city
LREM cart:100 1 lamp
ZREM bestsellers product:100

-- Delete whole keys. Nothing links them, so name each one
DEL user:100 cart:100 session:100
EXISTS user:100
```

`MULTI` holds commands back until `EXEC` runs them together. `DISCARD` drops them instead:

```redis
MULTI
SET example:stock 10
DECRBY example:stock 3
EXEC
GET example:stock
DEL example:stock
```

## Book club

```redis
SELECT 1
HGETALL book:978-0001
SINTER genres:978-0001 genres:978-0002
HINCRBY book:978-0001 copies 1
HINCRBY book:978-0001 copies -1
SELECT 0
```

`SELECT` chooses a database here and reads nothing. The tab stays in it until the next `SELECT`.

## Not supported

By Redis:

- Views. A function that reads several keys comes closest.
- Joins, grouping, and finding keys by their value. Read by key, or keep a set or sorted set as an index.
- Undoing changes. If a command inside `MULTI` fails, the others still run.
- Changing an entry of a stream. `XADD` adds one, and `XDEL` deletes one by the ID that `XRANGE` shows.
- `JSON.GET` and `FT.SEARCH`. They need Redis modules that the sample server does not have.

By BullSQL:

- `SUBSCRIBE`, `PSUBSCRIBE` and `MONITOR`, which never stop replying. Use `redis-cli`.
- Warnings before `DEL`. BullSQL asks only before commands such as `FLUSHDB` and `FLUSHALL`.
- **Modify…** on anything but strings and the rows of an `HGETALL`.
- Importing and exporting keys.
