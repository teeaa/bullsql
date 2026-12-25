# Example queries for DynamoDB

Start the sample databases with `task db-up`, then connect with the region `eu-west-1`, the access key ID and secret `test`, and the endpoint `http://127.0.0.1:18000`.

DynamoDB uses PartiQL, which looks like SQL but does much less. There are no databases, so the tables start with `shop-` or `bookclub-`. A name with a dash needs double quotes, and text needs single quotes.

| Table | Partition key | Sort key |
|---|---|---|
| `shop-users` | `email` | |
| `shop-orders` | `email` | `orderedAt` |
| `bookclub-books` | `isbn` | |
| `bookclub-loans` | `isbn` | `loanedOn` |

## Select

By partition key, which reads only the items it returns:

```sql
SELECT * FROM "shop-users" WHERE email = 'user1@example.com';

SELECT orderedAt, status, total FROM "shop-orders" WHERE email = 'user1@example.com';
```

A range of the sort key, newest first:

```sql
SELECT * FROM "shop-orders"
WHERE email = 'user1@example.com' AND orderedAt BETWEEN '2025-10-10' AND '2025-10-31'
ORDER BY orderedAt DESC;

SELECT * FROM "bookclub-loans" WHERE isbn = '978-0001' AND begins_with(loanedOn, '2025-02');
```

Several items at once:

```sql
SELECT * FROM "shop-users" WHERE email IN ['user1@example.com', 'user2@example.com'];
```

By other attributes. This works, but it reads the whole table and uses capacity for all of it:

```sql
SELECT email, name, age FROM "shop-users" WHERE country = 'GB' AND age > 30 AND newsletter = true;

SELECT title, copies FROM "bookclub-books" WHERE contains(title, 'The') AND contains(genres, 'classic');

SELECT email FROM "shop-users" WHERE nickname IS MISSING;
```

Inside lists and maps:

```sql
SELECT orderedAt, items[0].product, items[0].quantity FROM "shop-orders" WHERE email = 'user1@example.com' AND items[0].quantity > 1;
```

## Insert, update and delete

These add an example user, change it and delete it again, so the sample data stays as it was. There is no `ROLLBACK`: each statement is saved at once.

```sql
INSERT INTO "shop-users" VALUE {'email': 'example@example.com', 'name': 'Example User', 'age': 30, 'address': {'city': 'Helsinki'}, 'tags': ['new']};

UPDATE "shop-users" SET name = 'New Name' SET age = age + 1 WHERE email = 'example@example.com' RETURNING ALL NEW *;

-- Inside a map, and at the end of a list
UPDATE "shop-users" SET address.city = 'Turku' SET tags = list_append(tags, ['vip']) WHERE email = 'example@example.com' RETURNING ALL NEW *;

-- Remove an attribute
UPDATE "shop-users" REMOVE tags WHERE email = 'example@example.com' RETURNING ALL NEW *;

-- Only if the item still has this value
UPDATE "shop-users" SET country = 'FI' WHERE email = 'example@example.com' AND age = 31 RETURNING ALL NEW *;

DELETE FROM "shop-users" WHERE email = 'example@example.com' RETURNING ALL OLD *;
```

If a table has a sort key, `UPDATE` and `DELETE` need both keys:

```sql
INSERT INTO "shop-orders" VALUE {'email': 'example@example.com', 'orderedAt': '2025-11-01T09:00:00Z', 'status': 'pending', 'total': 12.50};

UPDATE "shop-orders" SET status = 'paid' WHERE email = 'example@example.com' AND orderedAt = '2025-11-01T09:00:00Z' RETURNING ALL NEW *;

DELETE FROM "shop-orders" WHERE email = 'example@example.com' AND orderedAt = '2025-11-01T09:00:00Z';
```

## Not supported

By DynamoDB:

- Views and functions.
- `JOIN`, `GROUP BY`, `COUNT` and `SUM`, `DISTINCT`, subqueries and `LIMIT`. To read fewer items, set **Row limit** in Settings.
- `ORDER BY` anything but a key, or without the partition key in `WHERE`.
- `LIKE`. Use `begins_with` and `contains`, which care about case.
- `UPDATE` or `DELETE` of several items. Each statement changes the one item whose full key is in `WHERE`, and `INSERT` fails if the key exists.
- Changing a key. Insert a new item and delete the old one.

By BullSQL:

- Transactions. DynamoDB has them, but not as `BEGIN` and `COMMIT`, and BullSQL sends each statement by itself.
- Creating or changing tables. PartiQL has no statement for it, and the table designer does not cover DynamoDB.
