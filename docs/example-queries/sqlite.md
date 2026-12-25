# Example queries for SQLite

SQLite is a file, not a server, so `task db-up` has no sample for it. Add a connection of the type SQLite, choose **Create a new database…**, and run the script below in it with ⌘⇧↵. It makes a smaller version of the shop that the other databases have.

```sql
CREATE TABLE users (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  email TEXT NOT NULL UNIQUE,
  country TEXT NOT NULL,
  newsletter BOOLEAN NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE products (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  price NUMERIC NOT NULL,
  stock INTEGER NOT NULL DEFAULT 0,
  attributes TEXT,
  description TEXT
);
CREATE TABLE orders (
  id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid', 'shipped', 'cancelled')),
  ordered_at DATETIME NOT NULL
);
CREATE TABLE order_items (
  order_id INTEGER NOT NULL REFERENCES orders ON DELETE CASCADE,
  product_id INTEGER NOT NULL REFERENCES products,
  quantity INTEGER NOT NULL CHECK (quantity > 0),
  unit_price NUMERIC NOT NULL,
  PRIMARY KEY (order_id, product_id)
);

INSERT INTO users (name, email, country, newsletter, created_at)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 30)
SELECT 'User ' || i, 'user' || i || '@example.com', json_extract('["FI","GB","FR","DE","TR","SE"]', '$[' || (i % 6) || ']'),
  i % 3 = 0, datetime('2025-01-01 08:00:00', (i * 31) || ' hours')
FROM n;

INSERT INTO products (name, price, stock, attributes, description)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 16)
SELECT json_extract('["Small","Large","Red","Blue","Wooden"]', '$[' || (i % 5) || ']') || ' ' || json_extract('["mug","lamp","chair","notebook"]', '$[' || (i % 4) || ']'),
  4.95 + i * 3, i * 7 % 60, json_object('weight_g', 100 + i * 25, 'tags', json_array('home', 'item-' || i)), iif(i % 4 > 0, 'Sample product number ' || i, NULL)
FROM n;

INSERT INTO orders (user_id, status, ordered_at)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200)
SELECT 1 + i * 13 % 30, json_extract('["pending","paid","shipped","shipped","cancelled"]', '$[' || (i % 5) || ']'), datetime('2025-10-01 09:00:00', (i * 11) || ' hours')
FROM n;

INSERT INTO order_items
SELECT o.id, p.id, 1 + o.id % 4, p.price
FROM orders o
JOIN products p ON p.id IN (1 + o.id % 16, 1 + (o.id + 5) % 16);

CREATE VIEW order_totals AS
SELECT o.id AS order_id, u.name AS customer, o.status, round(sum(i.quantity * i.unit_price), 2) AS total
FROM orders o JOIN users u ON u.id = o.user_id JOIN order_items i ON i.order_id = o.id
GROUP BY o.id;
```

## Select

Filter and sort:

```sql
SELECT id, name, email, country
FROM users
WHERE country = 'FI' AND newsletter
ORDER BY created_at DESC
LIMIT 10;
```

Search text, and look for `NULL`. `LIKE` ignores case, but only for the letters A to Z:

```sql
SELECT id, name, price FROM products WHERE name LIKE '%LAMP%';

SELECT id, name FROM products WHERE description IS NULL;
```

Join tables:

```sql
SELECT o.id, u.name AS customer, p.name AS product, i.quantity, i.unit_price
FROM orders o
JOIN users u ON u.id = o.user_id
JOIN order_items i ON i.order_id = o.id
JOIN products p ON p.id = i.product_id
WHERE o.status = 'pending'
ORDER BY o.id, p.name
LIMIT 20;
```

Group rows, and filter the groups:

```sql
SELECT u.country, count(DISTINCT o.id) AS orders, round(sum(i.quantity * i.unit_price), 2) AS revenue
FROM users u
JOIN orders o ON o.user_id = u.id
JOIN order_items i ON i.order_id = o.id
WHERE o.status <> 'cancelled'
GROUP BY u.country
HAVING count(DISTINCT o.id) > 26
ORDER BY revenue DESC;
```

The newest order of each user, and a running total over the months:

```sql
SELECT user_id, id, status, ordered_at
FROM (
  SELECT *, row_number() OVER (PARTITION BY user_id ORDER BY ordered_at DESC) AS n
  FROM orders
)
WHERE n = 1
ORDER BY user_id;

WITH months AS (
  SELECT strftime('%Y-%m', ordered_at) AS month, count(*) AS orders
  FROM orders
  GROUP BY month
)
SELECT month, orders, sum(orders) OVER (ORDER BY month) AS running_total
FROM months
ORDER BY month;
```

Read JSON:

```sql
SELECT p.name, p.attributes ->> '$.weight_g' AS weight_g, p.attributes -> '$.tags' AS tags
FROM products p, json_each(p.attributes, '$.tags') tag
WHERE tag.value = 'item-5';
```

## Views

The sidebar lists views with an eye among the tables. **Show definition** in the menu of a view opens the statement that made it.

Read a view like a table:

```sql
SELECT * FROM order_totals ORDER BY total DESC LIMIT 10;
```

SQLite cannot replace a view, so drop the old one first:

```sql
CREATE VIEW finnish_users AS SELECT id, name FROM users WHERE country = 'FI';
DROP VIEW finnish_users;
CREATE VIEW finnish_users AS SELECT id, name, email FROM users WHERE country = 'FI';
SELECT * FROM finnish_users;
DROP VIEW finnish_users;
```

## Insert, update and delete

These run in a transaction, and `ROLLBACK` undoes them at the end. Write `COMMIT` instead to keep the changes. The transaction belongs to the tab, so you can also run the statements one at a time. Until it ends, nothing else can write to the file.

```sql
BEGIN;

INSERT INTO users (name, email, country)
VALUES ('Example User', 'example@example.com', 'FI')
RETURNING *;

-- Insert the row, or change the one that has the same email
INSERT INTO users (name, email, country)
VALUES ('Example User', 'example@example.com', 'SE')
ON CONFLICT (email) DO UPDATE SET country = excluded.country
RETURNING *;

UPDATE products SET price = round(price * 1.1, 2), stock = stock + 5 WHERE id = 1 RETURNING *;

-- Change one value inside the JSON
UPDATE products SET attributes = json_set(attributes, '$.weight_g', 500) WHERE id = 2 RETURNING *;

-- Choose the rows with another table
UPDATE orders SET status = 'cancelled'
FROM users u
WHERE u.id = orders.user_id AND u.country = 'TR' AND orders.status = 'pending';

-- Also deletes the order_items, because of ON DELETE CASCADE
DELETE FROM orders WHERE id = 1 RETURNING *;

-- A user with orders cannot be deleted, so the orders go first
DELETE FROM orders WHERE user_id = 2;
DELETE FROM users WHERE id = 2;

ROLLBACK;
```

## Not supported

- There is no `CREATE FUNCTION`. The functions of SQLite come from the program that opens the file.
- There is no type for dates. They are text here, so compare them in the form `2025-10-01 09:00:00`, and use `date`, `datetime` and `strftime` to work with them.
- `NUMERIC` stores fractions as floating point, so sums need `round`.
- There is no `TRUNCATE`. Use `DELETE` without a `WHERE`, which BullSQL asks about first.
- Commands of the `sqlite3` program, such as `.tables`, do not work.
