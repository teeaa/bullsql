-- Two sample databases, a shop and a book club, for both MySQL and MariaDB.
SET NAMES utf8mb4;
CREATE DATABASE shop CHARACTER SET utf8mb4;
CREATE DATABASE bookclub CHARACTER SET utf8mb4;

USE shop;
CREATE TABLE users (
  id INT AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(100) NOT NULL,
  email VARCHAR(200) NOT NULL UNIQUE,
  country CHAR(2) NOT NULL,
  newsletter BOOLEAN NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE products (
  id INT AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(100) NOT NULL,
  price DECIMAL(10,2) NOT NULL,
  stock INT NOT NULL DEFAULT 0,
  attributes JSON,
  description TEXT
);
CREATE TABLE orders (
  id INT AUTO_INCREMENT PRIMARY KEY,
  user_id INT NOT NULL,
  status ENUM('pending','paid','shipped','cancelled') NOT NULL DEFAULT 'pending',
  ordered_at DATETIME NOT NULL,
  FOREIGN KEY (user_id) REFERENCES users (id)
);
CREATE TABLE order_items (
  order_id INT NOT NULL,
  product_id INT NOT NULL,
  quantity INT NOT NULL,
  unit_price DECIMAL(10,2) NOT NULL,
  PRIMARY KEY (order_id, product_id),
  FOREIGN KEY (order_id) REFERENCES orders (id) ON DELETE CASCADE,
  FOREIGN KEY (product_id) REFERENCES products (id)
);
INSERT INTO users (name, email, country, newsletter, created_at)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200)
SELECT CONCAT(ELT(1 + i % 10, 'Aino','Ben','Chloé','Dmitri','Elif','Farah','Goran','Hana','Ivo','Jaya'), ' ', ELT(1 + i % 7, 'Virtanen','Smith','Dubois','Ivanov','Yılmaz','Haddad','Horvat')),
  CONCAT('user', i, '@example.com'), ELT(1 + i % 6, 'FI','GB','FR','DE','TR','SE'), i % 3 = 0, '2025-01-01 08:00:00' + INTERVAL i * 31 HOUR FROM n;
INSERT INTO products (name, price, stock, attributes, description)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 40)
SELECT CONCAT(ELT(1 + i % 5, 'Small','Large','Red','Blue','Wooden'), ' ', ELT(1 + i % 8, 'mug','lamp','chair','notebook','backpack','clock','plant pot','blanket')),
  4.95 + i * 3, i * 7 % 60, JSON_OBJECT('weight_g', 100 + i * 25, 'tags', JSON_ARRAY('home', CONCAT('item-', i))), IF(i % 4 > 0, CONCAT('Sample product number ', i), NULL) FROM n;
INSERT INTO orders (user_id, status, ordered_at)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 900)
SELECT 1 + i * 13 % 200, ELT(1 + i % 5, 'pending','paid','shipped','shipped','cancelled'), '2025-10-01 09:00:00' + INTERVAL i * 67 MINUTE FROM n;
INSERT INTO order_items
SELECT o.id, p.id, 1 + (o.id + n.i) % 4, p.price
FROM orders o CROSS JOIN (SELECT 0 AS i UNION ALL SELECT 1 UNION ALL SELECT 2) n JOIN products p ON p.id = 1 + (o.id * 7 + n.i * 11) % 40;
CREATE VIEW order_totals AS
SELECT o.id AS order_id, u.name AS customer, o.status, SUM(i.quantity * i.unit_price) AS total
FROM orders o JOIN users u ON u.id = o.user_id JOIN order_items i ON i.order_id = o.id GROUP BY o.id, u.name, o.status;
CREATE FUNCTION order_total(wanted INT) RETURNS DECIMAL(12,2) READS SQL DATA
RETURN (SELECT SUM(quantity * unit_price) FROM order_items WHERE order_id = wanted);
CREATE PROCEDURE user_orders(IN wanted VARCHAR(200))
SELECT o.id AS order_id, o.status, order_total(o.id) AS total FROM orders o JOIN users u ON u.id = o.user_id WHERE u.email = wanted ORDER BY o.id;
DELIMITER $$
CREATE PROCEDURE restock(IN wanted INT, IN amount INT, OUT new_stock INT)
BEGIN
  IF amount <= 0 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'The amount has to be more than 0';
  END IF;
  UPDATE products SET stock = stock + amount WHERE id = wanted;
  SELECT stock INTO new_stock FROM products WHERE id = wanted;
END$$
DELIMITER ;

USE bookclub;
CREATE TABLE authors (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(100) NOT NULL, born INT);
CREATE TABLE books (
  id INT AUTO_INCREMENT PRIMARY KEY,
  author_id INT NOT NULL,
  title VARCHAR(200) NOT NULL,
  published INT,
  copies INT NOT NULL DEFAULT 1,
  FOREIGN KEY (author_id) REFERENCES authors (id)
);
CREATE TABLE members (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(100) NOT NULL, joined DATE NOT NULL);
CREATE TABLE loans (
  id INT AUTO_INCREMENT PRIMARY KEY,
  book_id INT NOT NULL,
  member_id INT NOT NULL,
  loaned_on DATE NOT NULL,
  returned_on DATE,
  FOREIGN KEY (book_id) REFERENCES books (id),
  FOREIGN KEY (member_id) REFERENCES members (id)
);
INSERT INTO authors (name, born) VALUES
  ('Jane Austen', 1775), ('Fyodor Dostoevsky', 1821), ('Tove Jansson', 1914), ('Chinua Achebe', 1930), ('Ursula K. Le Guin', 1929), ('Homer', NULL);
INSERT INTO books (author_id, title, published, copies) VALUES
  (1, 'Pride and Prejudice', 1813, 4), (1, 'Emma', 1815, 2), (2, 'Crime and Punishment', 1866, 3), (2, 'The Idiot', 1869, 1),
  (3, 'The Summer Book', 1972, 5), (3, 'Moominland Midwinter', 1957, 3), (4, 'Things Fall Apart', 1958, 4),
  (5, 'The Dispossessed', 1974, 2), (5, 'A Wizard of Earthsea', 1968, 3), (6, 'The Odyssey', NULL, 6);
INSERT INTO members (name, joined)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 60)
SELECT CONCAT('Member ', i), '2024-01-01' + INTERVAL i * 5 DAY FROM n;
INSERT INTO loans (book_id, member_id, loaned_on, returned_on)
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300)
SELECT 1 + i * 3 % 10, 1 + i * 7 % 60, '2025-01-01' + INTERVAL i DAY, IF(i % 5 > 0, '2025-01-01' + INTERVAL i + 14 DAY, NULL) FROM n;
CREATE VIEW books_on_loan AS
SELECT b.title, m.name AS member, l.loaned_on
FROM loans l JOIN books b ON b.id = l.book_id JOIN members m ON m.id = l.member_id WHERE l.returned_on IS NULL;
CREATE FUNCTION times_loaned(wanted INT) RETURNS INT READS SQL DATA
RETURN (SELECT COUNT(*) FROM loans WHERE book_id = wanted);
