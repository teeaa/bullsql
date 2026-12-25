# Example queries for MongoDB

Start the sample databases with `task db-up`, then connect to `127.0.0.1:27019` with the user `root` and the password `test`. The databases are `shop` and `bookclub`.

`db` is the database of the connection. If the connection has none, it is `test`, so fill in `shop` for the examples below, or write `db.getSiblingDB("shop")` instead of `db`.

BullSQL reads the same statements as `mongosh`, but it does not run JavaScript. End each statement with a semicolon, so that it can span several lines.

## Find

Filter, sort, and choose the fields:

```js
db.users.find({country: "FI", newsletter: true}, {name: 1, email: 1}).sort({createdAt: -1}).limit(10);
```

Compare, combine and search text. `i` after a pattern ignores case:

```js
db.products.find({price: {$lt: 50}, stock: {$gt: 0}}).sort({price: 1});

db.products.find({$or: [{name: /lamp/i}, {stock: {$in: [0, 1]}}]}, {name: 1, stock: 1});
```

Fields that are missing, lists, and fields inside a document:

```js
db.products.find({description: {$exists: false}}, {name: 1});

db.products.find({"attributes.tags": "item-5"});

db.orders.find({items: {$elemMatch: {name: /chair/, quantity: {$gte: 4}}}}).limit(20);
```

Dates and IDs. A date without a time zone is UTC:

```js
db.orders.find({orderedAt: {$gte: ISODate("2025-10-10"), $lt: ISODate("2025-10-11")}}).sort({orderedAt: 1});

db.users.findOne({_id: ObjectId("000000000000000000000001")});
```

Count, and list the different values:

```js
db.orders.countDocuments({status: "pending"});

db.users.distinct("country");
```

## Aggregate

Group documents, and filter the groups:

```js
db.orders.aggregate([
  {$match: {status: {$ne: "cancelled"}}},
  {$unwind: "$items"},
  {$group: {_id: "$items.name", sold: {$sum: "$items.quantity"}, revenue: {$sum: {$multiply: ["$items.quantity", "$items.unitPrice"]}}}},
  {$match: {sold: {$gt: 50}}},
  {$sort: {revenue: -1}}
]);
```

Join another collection:

```js
db.orders.aggregate([
  {$match: {status: "pending"}},
  {$lookup: {from: "users", localField: "userId", foreignField: "_id", as: "user"}},
  {$project: {orderedAt: 1, customer: {$first: "$user.name"}, products: "$items.name"}},
  {$limit: 20}
]);
```

A running total over the months:

```js
db.orders.aggregate([
  {$group: {_id: {$dateToString: {date: "$orderedAt", format: "%Y-%m"}}, orders: {$sum: 1}}},
  {$setWindowFields: {sortBy: {_id: 1}, output: {total: {$sum: "$orders", window: {documents: ["unbounded", "current"]}}}}}
]);
```

The books that are out on loan, from the other database:

```js
db.getSiblingDB("bookclub").loans.aggregate([
  {$match: {returnedOn: null}},
  {$lookup: {from: "books", localField: "bookId", foreignField: "_id", as: "book"}},
  {$group: {_id: {$first: "$book.title"}, loans: {$sum: 1}}},
  {$sort: {loans: -1}}
]);
```

## Views

The sidebar lists views with an eye among the collections. **Show definition** in the menu of a view opens the command that made it.

Read a view like a collection:

```js
db.orderTotals.find({status: "paid"}).sort({total: -1}).limit(10);

db.orderTotals.aggregate([{$group: {_id: "$status", revenue: {$sum: "$total"}}}]);

db.getSiblingDB("bookclub").booksOnLoan.find().sort({loanedOn: 1});
```

Create a view, change it, and drop it again:

```js
db.createView("finnishUsers", "users", [{$match: {country: "FI"}}, {$project: {name: 1}}]);
db.runCommand({collMod: "finnishUsers", viewOn: "users", pipeline: [{$match: {country: "FI"}}, {$project: {name: 1, email: 1}}]});
db.finnishUsers.find();
db.finnishUsers.drop();
```

## Insert, update and delete

These add an example user, change it and delete it again, so the sample data stays as it was. There is no `ROLLBACK`: each statement is saved at once.

```js
db.users.insertOne({name: "Example User", email: "example@example.com", country: "FI", tags: ["new"], address: {city: "Helsinki"}});

db.users.updateOne({email: "example@example.com"}, {$set: {name: "New Name", "address.city": "Turku"}, $push: {tags: "vip"}, $inc: {visits: 1}});

-- Insert the document if there is none
db.users.updateOne({email: "example@example.com"}, {$set: {country: "SE"}}, {upsert: true});

-- Remove a field
db.users.updateMany({email: "example@example.com"}, {$unset: {tags: ""}});

-- Replace everything but the _id
db.users.replaceOne({email: "example@example.com"}, {name: "Other Name", email: "example@example.com"});

db.users.find({email: "example@example.com"});

db.users.deleteOne({email: "example@example.com"});
```

An empty filter means every document. BullSQL asks before it runs `deleteMany({})` or `updateMany({}, …)`.

## Collections and indexes

This makes an example collection and removes it again:

```js
db.createCollection("notes");
db.notes.insertMany([{title: "First", at: new Date()}, {title: "Second", at: new Date()}]);
db.notes.createIndex({title: 1}, {unique: true});
db.notes.getIndexes();
db.createView("noteTitles", "notes", [{$project: {_id: 0, title: 1}}]);
db.noteTitles.find();
db.noteTitles.drop();
db.notes.drop();
```

## Other commands

`runCommand` reaches everything that has no method here:

```js
db.runCommand({explain: {find: "users", filter: {email: "user1@example.com"}}, verbosity: "executionStats"});

db.runCommand({collStats: "orders"});

db.adminCommand({listDatabases: 1, nameOnly: true});
```

## Not supported

- Functions. MongoDB has none that a client can call, apart from JavaScript that it advises against.
- JavaScript: variables, functions, loops, `forEach` and `$where` with a function.
- Commands of `mongosh`, such as `use shop` and `show collections`. Use `db.getSiblingDB("shop")` and `db.getCollectionNames()`.
- Transactions.
- The table designer. Use `createCollection`, with a `validator` if you want one, and `createIndex`.
