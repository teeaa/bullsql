# Example queries for DuckDB

DuckDB is a file, not a server, so `task db-up` has no sample for it. Add a connection of the type DuckDB, choose **Create a new database…**, and run the script below in it with ⌘⇧↵. It makes the same shop that PostgreSQL has.

```sql
CREATE TYPE order_status AS ENUM ('pending', 'paid', 'shipped', 'cancelled');
CREATE TABLE users (
  id INTEGER PRIMARY KEY,
  name VARCHAR NOT NULL,
  email VARCHAR NOT NULL UNIQUE,
  country VARCHAR NOT NULL,
  newsletter BOOLEAN NOT NULL DEFAULT false,
  created_at TIMESTAMP NOT NULL DEFAULT current_timestamp
);
CREATE TABLE products (
  id INTEGER PRIMARY KEY,
  name VARCHAR NOT NULL,
  price DECIMAL(10,2) NOT NULL,
  stock INTEGER NOT NULL DEFAULT 0,
  attributes STRUCT(weight_g INTEGER, tags VARCHAR[]),
  description VARCHAR
);
CREATE TABLE orders (
  id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users,
  status order_status NOT NULL DEFAULT 'pending',
  ordered_at TIMESTAMP NOT NULL
);
CREATE TABLE order_items (
  order_id INTEGER NOT NULL REFERENCES orders,
  product_id INTEGER NOT NULL, -- no REFERENCES, because of the lists in products: see "Not supported"
  quantity INTEGER NOT NULL CHECK (quantity > 0),
  unit_price DECIMAL(10,2) NOT NULL,
  PRIMARY KEY (order_id, product_id)
);

INSERT INTO users
SELECT i, ['Aino', 'Ben', 'Chloé', 'Dmitri', 'Elif', 'Farah', 'Goran', 'Hana', 'Ivo', 'Jaya'][1 + i % 10] || ' ' || ['Virtanen', 'Smith', 'Dubois', 'Ivanov', 'Yılmaz', 'Haddad', 'Horvat'][1 + i % 7],
  'user' || i || '@example.com', ['FI', 'GB', 'FR', 'DE', 'TR', 'SE'][1 + i % 6], i % 3 = 0, TIMESTAMP '2025-01-01 08:00' + to_hours(i * 31)
FROM range(1, 201) t(i);

INSERT INTO products
SELECT i, ['Small', 'Large', 'Red', 'Blue', 'Wooden'][1 + i % 5] || ' ' || ['mug', 'lamp', 'chair', 'notebook', 'backpack', 'clock', 'plant pot', 'blanket'][1 + i % 8],
  4.95 + i * 3, i * 7 % 60, {'weight_g': 100 + i * 25, 'tags': ['home', 'item-' || i]}, CASE WHEN i % 4 > 0 THEN 'Sample product number ' || i END
FROM range(1, 41) t(i);

INSERT INTO orders
SELECT i, 1 + i * 13 % 200, ['pending', 'paid', 'shipped', 'shipped', 'cancelled'][1 + i % 5], TIMESTAMP '2025-10-01 09:00' + to_minutes(i * 67)
FROM range(1, 1501) t(i);

INSERT INTO order_items
SELECT o.id, p.id, 1 + (o.id + n) % 4, p.price
FROM orders o, range(3) t(n), products p
WHERE p.id = 1 + (o.id * 7 + n * 11) % 40;

CREATE VIEW order_totals AS
SELECT o.id AS order_id, u.name AS customer, o.status, sum(i.quantity * i.unit_price) AS total
FROM orders o JOIN users u ON u.id = o.user_id JOIN order_items i ON i.order_id = o.id
GROUP BY ALL;

CREATE MACRO order_total(wanted) AS (SELECT sum(quantity * unit_price) FROM order_items WHERE order_id = wanted);

CREATE MACRO user_orders(wanted) AS TABLE
SELECT o.id AS order_id, o.status, order_total(o.id) AS total
FROM orders o JOIN users u ON u.id = o.user_id
WHERE u.email = wanted;
```

## Select

`FROM` can come first, and `SELECT *` can be left out:

```sql
FROM users WHERE country = 'FI' AND newsletter ORDER BY created_at DESC LIMIT 10;

SELECT * EXCLUDE (description, attributes) FROM products WHERE name ILIKE '%lamp%';
```

Join and group. `GROUP BY ALL` groups by every column that is not a sum or count:

```sql
SELECT u.country, count(DISTINCT o.id) AS orders, sum(i.quantity * i.unit_price) AS revenue
FROM users u
JOIN orders o ON o.user_id = u.id
JOIN order_items i ON i.order_id = o.id
WHERE o.status <> 'cancelled'
GROUP BY ALL
HAVING orders > 100
ORDER BY revenue DESC;
```

The newest order of each user, and a running total over the months:

```sql
SELECT * FROM orders
QUALIFY row_number() OVER (PARTITION BY user_id ORDER BY ordered_at DESC) = 1
ORDER BY user_id;

SELECT date_trunc('month', ordered_at) AS month, count(*) AS n, sum(n) OVER (ORDER BY month) AS running_total
FROM orders
GROUP BY month
ORDER BY month;
```

Turn rows into columns:

```sql
PIVOT orders ON status USING count(*) GROUP BY user_id ORDER BY user_id LIMIT 20;
```

Read structs and lists:

```sql
SELECT name, attributes.weight_g, attributes.tags[2] AS second_tag, unnest(attributes.tags) AS tag
FROM products
WHERE list_contains(attributes.tags, 'item-5');
```

What a table holds, column by column:

```sql
SUMMARIZE products;
```

## Views and macros

DuckDB calls its functions macros. The sidebar lists views with an eye among the tables, and the rest under **Functions**. A click on a function opens a call to fill in, and **Show definition** in its menu opens the statement that made it.

Read a view like a table:

```sql
FROM order_totals ORDER BY total DESC LIMIT 10;
```

Call a macro that returns one value, by itself or for each row, and one that returns rows:

```sql
SELECT order_total(1);

SELECT id, status, order_total(id) AS total FROM orders WHERE user_id = 2;

FROM user_orders('user1@example.com') WHERE status = 'pending';
```

Create a view and two macros, and drop them again. `CREATE OR REPLACE` replaces one that exists:

```sql
CREATE OR REPLACE VIEW finnish_users AS SELECT id, name, email FROM users WHERE country = 'FI';
FROM finnish_users;

CREATE OR REPLACE MACRO price_with_tax(price, percent := 25.5) AS round(price * (1 + percent / 100), 2);
SELECT name, price, price_with_tax(price), price_with_tax(price, percent := 10) AS lower_tax FROM products LIMIT 10;

CREATE OR REPLACE MACRO cheaper_than(most) AS TABLE FROM products WHERE price < most;
FROM cheaper_than(20);

DROP MACRO TABLE cheaper_than;
DROP MACRO price_with_tax;
DROP VIEW finnish_users;
```

## Files

DuckDB can query CSV, Parquet and JSON files without importing them. Write the whole path:

```sql
COPY (SELECT * FROM order_totals) TO '/tmp/bullsql-totals.parquet' (FORMAT parquet);

SELECT status, count(*), avg(total) FROM '/tmp/bullsql-totals.parquet' GROUP BY status;

CREATE TABLE totals AS FROM '/tmp/bullsql-totals.parquet';
DROP TABLE totals;
```

`COPY … TO` replaces a file that is already there, and BullSQL does not ask first.

## Insert, update and delete

These run in a transaction, and `ROLLBACK` undoes them at the end. Write `COMMIT` instead to keep the changes. The transaction belongs to the tab, so you can also run the statements one at a time. After an error, only `ROLLBACK` works.

```sql
BEGIN;

INSERT INTO users (id, name, email, country)
VALUES (1000, 'Example User', 'example@example.com', 'FI')
RETURNING *;

-- Insert the row, or change the one that has the same email
INSERT INTO users (id, name, email, country)
VALUES (1001, 'Example User', 'example@example.com', 'SE')
ON CONFLICT (email) DO UPDATE SET country = excluded.country
RETURNING *;

UPDATE products SET stock = stock + 5 WHERE id = 1 RETURNING *;

-- Change one value inside a struct
UPDATE products SET attributes = struct_update(attributes, weight_g := 500) WHERE id = 2 RETURNING *;

-- Choose the rows with another table
UPDATE orders SET status = 'cancelled'
FROM users u
WHERE u.id = orders.user_id AND u.country = 'TR' AND orders.status = 'pending';

DELETE FROM order_items WHERE order_id = 1 RETURNING *;

ROLLBACK;
```

## Not supported

- `ON DELETE CASCADE`. Delete the rows that refer to a row first. DuckDB may only notice that they are gone after a `COMMIT`.
- Changing a row that a foreign key refers to, if its table has a list, or if the change is to an indexed column. DuckDB deletes the row and inserts it again, which the foreign key forbids.
- Default values of macros in **Show definition**, because DuckDB does not say what they are. Add them before you replace the macro.
- Two programs that write to one file. While BullSQL is connected, other programs cannot open it, and the other way round. Choose **Disconnect** in the menu of the connection to let go of it.
- Commands of the `duckdb` program, such as `.tables`. Use `SHOW TABLES` and `DESCRIBE products`.
