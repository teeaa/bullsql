# Example queries for PostgreSQL

Start the sample databases with `task db-up`, then connect to `127.0.0.1:54329` with the user `postgres` and the password `test`. Set **Database** to `shop`, or to `bookclub` for the last section.

## Select

Filter and sort:

```sql
SELECT id, name, email, country
FROM users
WHERE country = 'FI' AND newsletter
ORDER BY created_at DESC
LIMIT 10;
```

Search text without caring about case, and look for `NULL`:

```sql
SELECT id, name, price FROM products WHERE name ILIKE '%lamp%';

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
SELECT u.country, count(DISTINCT o.id) AS orders, sum(i.quantity * i.unit_price) AS revenue
FROM users u
JOIN orders o ON o.user_id = u.id
JOIN order_items i ON i.order_id = o.id
WHERE o.status <> 'cancelled'
GROUP BY u.country
HAVING count(DISTINCT o.id) > 200
ORDER BY revenue DESC;
```

The newest order of each user, and a running total over the months:

```sql
SELECT DISTINCT ON (user_id) user_id, id, status, ordered_at
FROM orders
ORDER BY user_id, ordered_at DESC;

WITH months AS (
  SELECT date_trunc('month', ordered_at) AS month, count(*) AS orders
  FROM orders
  GROUP BY 1
)
SELECT month, orders, sum(orders) OVER (ORDER BY month) AS running_total
FROM months
ORDER BY month;
```

Read JSON:

```sql
SELECT name, (attributes ->> 'weight_g')::int AS weight_g, attributes -> 'tags' AS tags
FROM products
WHERE attributes @> '{"tags": ["item-5"]}';
```

Read a view:

```sql
SELECT * FROM order_totals ORDER BY total DESC LIMIT 10;
```

## Insert, update and delete

These run in a transaction, and `ROLLBACK` undoes them at the end. Write `COMMIT` instead to keep the changes. The transaction belongs to the tab, so you can also run the statements one at a time.

```sql
BEGIN;

INSERT INTO users (name, email, country)
VALUES ('Example User', 'example@example.com', 'FI')
RETURNING *;

-- Insert the row, or change the one that has the same email
INSERT INTO users (name, email, country)
VALUES ('Example User', 'example@example.com', 'SE')
ON CONFLICT (email) DO UPDATE SET country = EXCLUDED.country
RETURNING *;

UPDATE products SET price = price * 1.1, stock = stock + 5 WHERE id = 1 RETURNING *;

-- Change one value inside the JSON
UPDATE products SET attributes = jsonb_set(attributes, '{weight_g}', '500') WHERE id = 2 RETURNING *;

-- Choose the rows with another table
UPDATE orders o SET status = 'cancelled'
FROM users u
WHERE u.id = o.user_id AND u.country = 'TR' AND o.status = 'pending';

-- Also deletes the order_items, because of ON DELETE CASCADE
DELETE FROM orders WHERE id = 1 RETURNING *;

-- A user with orders cannot be deleted, so the orders go first
DELETE FROM orders WHERE user_id = 2;
DELETE FROM users WHERE id = 2;

ROLLBACK;
```

## Book club

Connect with **Database** set to `bookclub`.

```sql
-- Books that are on loan
SELECT b.title, a.name AS author, count(*) AS on_loan
FROM loans l
JOIN books b ON b.id = l.book_id
JOIN authors a ON a.id = b.author_id
WHERE l.returned_on IS NULL
GROUP BY b.id, a.id
ORDER BY on_loan DESC;

-- Members who never borrowed anything by Homer
SELECT m.name
FROM members m
WHERE NOT EXISTS (
  SELECT FROM loans l JOIN books b ON b.id = l.book_id JOIN authors a ON a.id = b.author_id
  WHERE l.member_id = m.id AND a.name = 'Homer'
);
```

## Not supported

- One query cannot use both `shop` and `bookclub`. PostgreSQL opens one database per connection, so add a connection for each.
- `COPY … FROM stdin` needs data that only `psql` can send. Import a file instead.
- `psql` commands such as `\d` do not work. The sidebar and the table designer show the same.
- After an error in a transaction, PostgreSQL refuses every statement until you run `ROLLBACK`.
