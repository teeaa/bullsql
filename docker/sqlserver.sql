-- Two sample databases: a shop and a book club.
CREATE DATABASE shop;
CREATE DATABASE bookclub;
GO

USE shop;
GO
CREATE TABLE users (
  id INT IDENTITY PRIMARY KEY,
  name NVARCHAR(100) NOT NULL,
  email NVARCHAR(200) NOT NULL UNIQUE,
  country CHAR(2) NOT NULL,
  newsletter BIT NOT NULL DEFAULT 0,
  created_at DATETIMEOFFSET(0) NOT NULL DEFAULT SYSDATETIMEOFFSET()
);
CREATE TABLE products (
  id INT IDENTITY PRIMARY KEY,
  name NVARCHAR(100) NOT NULL,
  price DECIMAL(10,2) NOT NULL,
  stock INT NOT NULL DEFAULT 0,
  attributes NVARCHAR(MAX) CHECK (ISJSON(attributes) = 1),
  description NVARCHAR(MAX)
);
CREATE TABLE orders (
  id INT IDENTITY PRIMARY KEY,
  user_id INT NOT NULL REFERENCES users,
  status VARCHAR(10) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid', 'shipped', 'cancelled')),
  ordered_at DATETIMEOFFSET(0) NOT NULL
);
CREATE TABLE order_items (
  order_id INT NOT NULL REFERENCES orders ON DELETE CASCADE,
  product_id INT NOT NULL REFERENCES products,
  quantity INT NOT NULL CHECK (quantity > 0),
  unit_price DECIMAL(10,2) NOT NULL,
  PRIMARY KEY (order_id, product_id)
);
INSERT INTO users (name, email, country, newsletter, created_at)
SELECT CHOOSE(1 + value % 10, N'Aino', N'Ben', N'Chloé', N'Dmitri', N'Elif', N'Farah', N'Goran', N'Hana', N'Ivo', N'Jaya') + N' ' + CHOOSE(1 + value % 7, N'Virtanen', N'Smith', N'Dubois', N'Ivanov', N'Yılmaz', N'Haddad', N'Horvat'),
  CONCAT('user', value, '@example.com'), CHOOSE(1 + value % 6, 'FI', 'GB', 'FR', 'DE', 'TR', 'SE'), IIF(value % 3 = 0, 1, 0), DATEADD(HOUR, value * 31, CAST('2025-01-01T08:00:00+00:00' AS DATETIMEOFFSET))
FROM GENERATE_SERIES(1, 200);
INSERT INTO products (name, price, stock, attributes, description)
SELECT CONCAT(CHOOSE(1 + value % 5, 'Small', 'Large', 'Red', 'Blue', 'Wooden'), ' ', CHOOSE(1 + value % 8, 'mug', 'lamp', 'chair', 'notebook', 'backpack', 'clock', 'plant pot', 'blanket')),
  4.95 + value * 3, value * 7 % 60, JSON_OBJECT('weight_g': 100 + value * 25, 'tags': JSON_ARRAY('home', CONCAT('item-', value))), IIF(value % 4 > 0, CONCAT('Sample product number ', value), NULL)
FROM GENERATE_SERIES(1, 40);
INSERT INTO orders (user_id, status, ordered_at)
SELECT 1 + value * 13 % 200, CHOOSE(1 + value % 5, 'pending', 'paid', 'shipped', 'shipped', 'cancelled'), DATEADD(MINUTE, value * 67, CAST('2025-10-01T09:00:00+00:00' AS DATETIMEOFFSET))
FROM GENERATE_SERIES(1, 1500);
INSERT INTO order_items
SELECT o.id, p.id, 1 + (o.id + n.value) % 4, p.price
FROM orders o CROSS JOIN GENERATE_SERIES(0, 2) n JOIN products p ON p.id = 1 + (o.id * 7 + n.value * 11) % 40;
GO
CREATE VIEW order_totals AS
SELECT o.id AS order_id, u.name AS customer, o.status, SUM(i.quantity * i.unit_price) AS total
FROM orders o JOIN users u ON u.id = o.user_id JOIN order_items i ON i.order_id = o.id GROUP BY o.id, u.name, o.status;
GO
CREATE FUNCTION order_total(@order_id INT) RETURNS DECIMAL(12,2) AS
BEGIN
  RETURN (SELECT SUM(quantity * unit_price) FROM order_items WHERE order_id = @order_id);
END
GO
CREATE FUNCTION user_orders(@email NVARCHAR(200)) RETURNS TABLE AS
RETURN SELECT o.id AS order_id, o.status, dbo.order_total(o.id) AS total FROM orders o JOIN users u ON u.id = o.user_id WHERE u.email = @email;
GO
CREATE PROCEDURE restock @product_id INT, @amount INT AS
BEGIN
  IF @amount <= 0 THROW 50000, 'The amount has to be more than 0', 1;
  UPDATE products SET stock = stock + @amount WHERE id = @product_id;
  SELECT id, name, stock FROM products WHERE id = @product_id;
END
GO

USE bookclub;
GO
CREATE TABLE authors (id INT IDENTITY PRIMARY KEY, name NVARCHAR(100) NOT NULL, born INT);
CREATE TABLE books (
  id INT IDENTITY PRIMARY KEY,
  author_id INT NOT NULL REFERENCES authors,
  title NVARCHAR(200) NOT NULL,
  published INT,
  copies INT NOT NULL DEFAULT 1
);
CREATE TABLE members (id INT IDENTITY PRIMARY KEY, name NVARCHAR(100) NOT NULL, joined DATE NOT NULL);
CREATE TABLE loans (
  id INT IDENTITY PRIMARY KEY,
  book_id INT NOT NULL REFERENCES books,
  member_id INT NOT NULL REFERENCES members,
  loaned_on DATE NOT NULL,
  returned_on DATE
);
INSERT INTO authors (name, born) VALUES
  ('Jane Austen', 1775), ('Fyodor Dostoevsky', 1821), ('Tove Jansson', 1914), ('Chinua Achebe', 1930), ('Ursula K. Le Guin', 1929), ('Homer', NULL);
INSERT INTO books (author_id, title, published, copies) VALUES
  (1, 'Pride and Prejudice', 1813, 4), (1, 'Emma', 1815, 2), (2, 'Crime and Punishment', 1866, 3), (2, 'The Idiot', 1869, 1),
  (3, 'The Summer Book', 1972, 5), (3, 'Moominland Midwinter', 1957, 3), (4, 'Things Fall Apart', 1958, 4),
  (5, 'The Dispossessed', 1974, 2), (5, 'A Wizard of Earthsea', 1968, 3), (6, 'The Odyssey', NULL, 6);
INSERT INTO members (name, joined)
SELECT CONCAT('Member ', value), DATEADD(DAY, value * 5, '2024-01-01') FROM GENERATE_SERIES(1, 60);
INSERT INTO loans (book_id, member_id, loaned_on, returned_on)
SELECT 1 + value * 3 % 10, 1 + value * 7 % 60, DATEADD(DAY, value, '2025-01-01'), IIF(value % 5 > 0, DATEADD(DAY, value + 14, '2025-01-01'), NULL)
FROM GENERATE_SERIES(1, 300);
GO
CREATE VIEW books_on_loan AS
SELECT b.title, m.name AS member, l.loaned_on
FROM loans l JOIN books b ON b.id = l.book_id JOIN members m ON m.id = l.member_id WHERE l.returned_on IS NULL;
GO
CREATE FUNCTION times_loaned(@book_id INT) RETURNS INT AS
BEGIN
  RETURN (SELECT COUNT(*) FROM loans WHERE book_id = @book_id);
END
GO

-- Setup insists on a strong password. The health check waits for this one, so it comes last.
ALTER LOGIN sa WITH PASSWORD = 'test', CHECK_POLICY = OFF;
GO
