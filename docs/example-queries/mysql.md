# Example queries for MySQL and MariaDB

Start the sample databases with `task db-up`, then connect to `127.0.0.1:33069` for MySQL or `127.0.0.1:33079` for MariaDB. The user is `root` and the password is `test`. Set **Database** to `shop`. If you leave it empty, run `USE shop` first or write `shop.users`.

The examples work in both, except where they say otherwise.

## Select

Filter and sort:

```sql
SELECT id, name, email, country
FROM users
WHERE country = 'FI' AND newsletter
ORDER BY created_at DESC
LIMIT 10;
```

Search text, and look for `NULL`. `LIKE` ignores case here:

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
SELECT u.country, COUNT(DISTINCT o.id) AS orders, SUM(i.quantity * i.unit_price) AS revenue
FROM users u
JOIN orders o ON o.user_id = u.id
JOIN order_items i ON i.order_id = o.id
WHERE o.status <> 'cancelled'
GROUP BY u.country
HAVING COUNT(DISTINCT o.id) > 120
ORDER BY revenue DESC;
```

The newest order of each user, and a running total over the months:

```sql
SELECT user_id, id, status, ordered_at
FROM (
  SELECT o.*, ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY ordered_at DESC) AS n
  FROM orders o
) ranked
WHERE n = 1
ORDER BY user_id;

WITH months AS (
  SELECT DATE_FORMAT(ordered_at, '%Y-%m') AS month, COUNT(*) AS orders
  FROM orders
  GROUP BY month
)
SELECT month, orders, SUM(orders) OVER (ORDER BY month) AS running_total
FROM months
ORDER BY month;
```

Read JSON:

```sql
SELECT name, JSON_VALUE(attributes, '$.weight_g') AS weight_g, JSON_EXTRACT(attributes, '$.tags') AS tags
FROM products
WHERE JSON_CONTAINS(attributes, '"item-5"', '$.tags');
```

Use both databases in one query:

```sql
SELECT 'users' AS kind, COUNT(*) AS total FROM shop.users
UNION ALL
SELECT 'members', COUNT(*) FROM bookclub.members;
```

## Views and functions

The sidebar lists views with an eye among the tables, and the rest under **Functions**. A click on a function opens a call to fill in, and **Show definition** in its menu opens the statement that made it.

Read a view like a table:

```sql
SELECT * FROM order_totals ORDER BY total DESC LIMIT 10;
```

Call a function, by itself or for each row:

```sql
SELECT order_total(1);

SELECT id, status, order_total(id) AS total FROM orders WHERE user_id = 2;
```

Functions cannot return rows, but procedures can:

```sql
CALL user_orders('user1@example.com');
```

An `OUT` argument needs a variable. `ROLLBACK` undoes what the procedure changed:

```sql
START TRANSACTION;
CALL restock(1, 5, @new_stock);
SELECT @new_stock;
ROLLBACK;
```

Create a view, a function and a procedure, change the view, and drop them again. `DELIMITER` keeps the semicolons inside the procedure from ending it:

```sql
CREATE VIEW finnish_users AS SELECT id, name FROM users WHERE country = 'FI';
CREATE OR REPLACE VIEW finnish_users AS SELECT id, name, email FROM users WHERE country = 'FI';
SELECT * FROM finnish_users;

CREATE FUNCTION price_with_tax(price DECIMAL(10,2), percent DECIMAL(5,2)) RETURNS DECIMAL(10,2) DETERMINISTIC
RETURN price * (1 + percent / 100);
SELECT name, price, price_with_tax(price, 25.5) FROM products LIMIT 10;

DELIMITER $$
CREATE PROCEDURE rename_product(IN product_id INT, IN new_name VARCHAR(100))
BEGIN
  UPDATE products SET name = new_name WHERE id = product_id;
  SELECT * FROM products WHERE id = product_id;
END$$
DELIMITER ;

DROP PROCEDURE rename_product;
DROP FUNCTION price_with_tax;
DROP VIEW finnish_users;
```

## Insert, update and delete

These run in a transaction, and `ROLLBACK` undoes them at the end. Write `COMMIT` instead to keep the changes. The transaction belongs to the tab, so you can also run the statements one at a time.

```sql
START TRANSACTION;

INSERT INTO users (name, email, country)
VALUES ('Example User', 'example@example.com', 'FI');

-- Insert the row, or change the one that has the same email
INSERT INTO users (name, email, country)
VALUES ('Example User', 'example@example.com', 'SE')
ON DUPLICATE KEY UPDATE country = 'SE';

SELECT * FROM users WHERE email = 'example@example.com';

UPDATE products SET price = price * 1.1, stock = stock + 5 WHERE id = 1;

-- Change one value inside the JSON
UPDATE products SET attributes = JSON_SET(attributes, '$.weight_g', 500) WHERE id = 2;

SELECT * FROM products WHERE id IN (1, 2);

-- Choose the rows with another table
UPDATE orders o
JOIN users u ON u.id = o.user_id
SET o.status = 'cancelled'
WHERE u.country = 'TR' AND o.status = 'pending';

-- Also deletes the order_items, because of ON DELETE CASCADE
DELETE FROM orders WHERE id = 1;

-- A user with orders cannot be deleted, so the orders go first
DELETE FROM orders WHERE user_id = 2;
DELETE FROM users WHERE id = 2;

ROLLBACK;
```

## Book club

Set **Database** to `bookclub`, or keep the connection and switch in the tab:

```sql
USE bookclub;

-- Books that are on loan
SELECT b.title, a.name AS author, COUNT(*) AS on_loan
FROM loans l
JOIN books b ON b.id = l.book_id
JOIN authors a ON a.id = b.author_id
WHERE l.returned_on IS NULL
GROUP BY b.id, b.title, a.name
ORDER BY on_loan DESC;

-- Members who never borrowed anything by Homer
SELECT m.name
FROM members m
WHERE NOT EXISTS (
  SELECT 1 FROM loans l JOIN books b ON b.id = l.book_id JOIN authors a ON a.id = b.author_id
  WHERE l.member_id = m.id AND a.name = 'Homer'
);

-- A view and a function
SELECT * FROM books_on_loan ORDER BY loaned_on;
SELECT title, times_loaned(id) FROM books ORDER BY 2 DESC;
```

## Not supported

- MySQL has no `RETURNING`, so read the row again to see what changed. MariaDB has it for `INSERT` and `DELETE`, as in `DELETE FROM orders WHERE id = 1 RETURNING *`.
- MariaDB has no `->` and `->>` for JSON. `JSON_VALUE` and `JSON_EXTRACT` work in both.
- MySQL has no `CREATE OR REPLACE` for functions and procedures, so drop the old one first. MariaDB has it.
- If a procedure returns several results, BullSQL shows only the first.
- Neither has `FULL OUTER JOIN`. Combine a `LEFT JOIN` and a `RIGHT JOIN` with `UNION`.
- `ROLLBACK` cannot undo `CREATE`, `ALTER`, `DROP` or `TRUNCATE`. They also commit whatever was open before them.
