# Example queries for SQL Server

Start the sample databases with `task db-up`, then connect to `127.0.0.1:14339` with the user `sa` and the password `test`. Set **Database** to `shop`, or to `bookclub` for the last section.

## Select

Filter and sort:

```sql
SELECT TOP 10 id, name, email, country
FROM users
WHERE country = 'FI' AND newsletter = 1
ORDER BY created_at DESC;
```

Skip the first 20 rows and read the next 10:

```sql
SELECT id, name, price FROM products ORDER BY id OFFSET 20 ROWS FETCH NEXT 10 ROWS ONLY;
```

Search text, and look for `NULL`. `LIKE` ignores case here:

```sql
SELECT id, name, price FROM products WHERE name LIKE '%LAMP%';

SELECT id, name FROM products WHERE description IS NULL;
```

Join tables:

```sql
SELECT TOP 20 o.id, u.name AS customer, p.name AS product, i.quantity, i.unit_price
FROM orders o
JOIN users u ON u.id = o.user_id
JOIN order_items i ON i.order_id = o.id
JOIN products p ON p.id = i.product_id
WHERE o.status = 'pending'
ORDER BY o.id, p.name;
```

Group rows, and filter the groups:

```sql
SELECT u.country, COUNT(DISTINCT o.id) AS orders, SUM(i.quantity * i.unit_price) AS revenue
FROM users u
JOIN orders o ON o.user_id = u.id
JOIN order_items i ON i.order_id = o.id
WHERE o.status <> 'cancelled'
GROUP BY u.country
HAVING COUNT(DISTINCT o.id) > 200
ORDER BY revenue DESC;
```

The newest order of each user, and a running total over the months:

```sql
SELECT u.id, u.name, o.id AS order_id, o.status, o.ordered_at
FROM users u
CROSS APPLY (SELECT TOP 1 * FROM orders WHERE user_id = u.id ORDER BY ordered_at DESC) o
ORDER BY u.id;

WITH months AS (
  SELECT DATEFROMPARTS(YEAR(ordered_at), MONTH(ordered_at), 1) AS month, COUNT(*) AS orders
  FROM orders
  GROUP BY YEAR(ordered_at), MONTH(ordered_at)
)
SELECT month, orders, SUM(orders) OVER (ORDER BY month) AS running_total
FROM months
ORDER BY month;
```

Read JSON:

```sql
SELECT p.name, JSON_VALUE(p.attributes, '$.weight_g') AS weight_g, JSON_QUERY(p.attributes, '$.tags') AS tags
FROM products p
CROSS APPLY OPENJSON(p.attributes, '$.tags') tag
WHERE tag.value = 'item-5';
```

Use both databases in one query:

```sql
SELECT 'users' AS kind, COUNT(*) AS total FROM shop.dbo.users
UNION ALL
SELECT 'members', COUNT(*) FROM bookclub.dbo.members;
```

## Views and functions

The sidebar lists views with an eye among the tables, and the rest under **Functions**. A click on a function opens a call to fill in, and **Show definition** in its menu opens the statement that made it.

Read a view like a table:

```sql
SELECT TOP 10 * FROM order_totals ORDER BY total DESC;
```

Call a function that returns one value, by itself or for each row. It always needs its schema, here `dbo`:

```sql
SELECT dbo.order_total(1) AS total;

SELECT id, status, dbo.order_total(id) AS total FROM orders WHERE user_id = 2;
```

Read a function that returns rows, also for each row of a table:

```sql
SELECT * FROM user_orders(N'user1@example.com') WHERE status = 'pending';

SELECT TOP 20 u.name, o.* FROM users u CROSS APPLY user_orders(u.email) o ORDER BY o.total DESC;
```

Run a procedure. `ROLLBACK` undoes what it changed:

```sql
BEGIN TRANSACTION;
EXEC restock @product_id = 1, @amount = 5;
ROLLBACK;
```

Create a view, a function and a procedure, and drop them again. Each needs a batch of its own, so a line with `GO` comes after it. `CREATE OR ALTER` replaces one that exists:

```sql
CREATE OR ALTER VIEW finnish_users AS SELECT id, name, email FROM users WHERE country = 'FI';
GO
SELECT * FROM finnish_users;
GO

CREATE OR ALTER FUNCTION price_with_tax(@price DECIMAL(10,2), @percent DECIMAL(5,2)) RETURNS DECIMAL(10,2) AS
BEGIN
  RETURN @price * (1 + @percent / 100);
END
GO
SELECT TOP 10 name, price, dbo.price_with_tax(price, 25.5) AS with_tax FROM products;
GO

CREATE OR ALTER PROCEDURE rename_product @product_id INT, @new_name NVARCHAR(100) AS
BEGIN
  UPDATE products SET name = @new_name WHERE id = @product_id;
END
GO

DROP PROCEDURE rename_product;
DROP FUNCTION price_with_tax;
DROP VIEW finnish_users;
```

An `OUTPUT` argument needs a variable:

```sql
CREATE OR ALTER PROCEDURE count_users @country CHAR(2), @users INT OUTPUT AS
SELECT @users = COUNT(*) FROM users WHERE country = @country;
GO
DECLARE @n INT;
EXEC count_users @country = 'FI', @users = @n OUTPUT;
SELECT @n AS users;
GO
DROP PROCEDURE count_users;
```

## Insert, update and delete

These run in a transaction, and `ROLLBACK` undoes them at the end. Write `COMMIT` instead to keep the changes. The transaction belongs to the tab, so you can also run the statements one at a time. Until it ends, other tabs may have to wait to read the same rows.

`OUTPUT` shows the rows that changed: `inserted` holds the new values and `deleted` the old ones.

```sql
BEGIN TRANSACTION;

INSERT INTO users (name, email, country)
OUTPUT inserted.*
VALUES (N'Example User', N'example@example.com', 'FI');

-- Insert the row, or change the one that has the same email
MERGE users WITH (HOLDLOCK) AS t
USING (VALUES (N'Example User', N'example@example.com', 'SE')) AS s (name, email, country)
ON t.email = s.email
WHEN MATCHED THEN UPDATE SET country = s.country
WHEN NOT MATCHED THEN INSERT (name, email, country) VALUES (s.name, s.email, s.country)
OUTPUT $action AS action, inserted.*;

UPDATE products SET price = price * 1.1, stock = stock + 5
OUTPUT deleted.price AS old_price, inserted.price AS new_price
WHERE id = 1;

-- Change one value inside the JSON
UPDATE products SET attributes = JSON_MODIFY(attributes, '$.weight_g', 500)
OUTPUT inserted.*
WHERE id = 2;

-- Choose the rows with another table
UPDATE o SET status = 'cancelled'
FROM orders o
JOIN users u ON u.id = o.user_id
WHERE u.country = 'TR' AND o.status = 'pending';

-- Also deletes the order_items, because of ON DELETE CASCADE
DELETE FROM orders OUTPUT deleted.* WHERE id = 1;

-- A user with orders cannot be deleted, so the orders go first
DELETE FROM orders WHERE user_id = 2;
DELETE FROM users WHERE id = 2;

ROLLBACK;
```

## Variables

A `DECLARE` and everything after it run as one batch, up to a line that says `GO`:

```sql
DECLARE @country CHAR(2) = 'FI';
SELECT COUNT(*) AS users FROM users WHERE country = @country;
GO

SELECT COUNT(*) AS products FROM products;
```

## Book club

Connect with **Database** set to `bookclub`.

```sql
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
SELECT title, dbo.times_loaned(id) AS times_loaned FROM books ORDER BY times_loaned DESC;
```

## Not supported

- If a batch returns several results, BullSQL shows only the first.
- `GO` with a number, which repeats a batch, does not work.
- There is no `LIMIT`. Use `TOP`, or `OFFSET … FETCH`.
