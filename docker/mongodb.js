// Two sample databases: a shop and a book club.
const range = n => Array.from({ length: n }, (_, i) => i + 1);
const hours = 3600 * 1000;

const shop = db.getSiblingDB("shop");
const firstNames = ["Aino", "Ben", "Chloé", "Dmitri", "Elif", "Farah", "Goran", "Hana", "Ivo", "Jaya"];
const lastNames = ["Virtanen", "Smith", "Dubois", "Ivanov", "Yılmaz", "Haddad", "Horvat"];
const users = range(200).map(i => ({
  _id: new ObjectId(i.toString(16).padStart(24, "0")),
  name: `${firstNames[i % 10]} ${lastNames[i % 7]}`,
  email: `user${i}@example.com`,
  country: ["FI", "GB", "FR", "DE", "TR", "SE"][i % 6],
  newsletter: i % 3 === 0,
  createdAt: new Date(Date.UTC(2025, 0, 1, 8) + i * 31 * hours),
}));
shop.users.insertMany(users);
shop.users.createIndex({ email: 1 }, { unique: true });

const products = range(40).map(i => ({
  _id: i,
  name: `${["Small", "Large", "Red", "Blue", "Wooden"][i % 5]} ${["mug", "lamp", "chair", "notebook", "backpack", "clock", "plant pot", "blanket"][i % 8]}`,
  price: NumberDecimal(((495 + i * 300) / 100).toFixed(2)),
  stock: (i * 7) % 60,
  attributes: { weightG: 100 + i * 25, tags: ["home", `item-${i}`] },
  ...(i % 4 > 0 && { description: `Sample product number ${i}` }),
}));
shop.products.insertMany(products);

shop.orders.insertMany(range(1500).map(i => ({
  _id: i,
  userId: users[(i * 13) % 200]._id,
  status: ["pending", "paid", "shipped", "shipped", "cancelled"][i % 5],
  orderedAt: new Date(Date.UTC(2025, 9, 1, 9) + (i * 67 * hours) / 60),
  items: [0, 1, 2].map(n => {
    const product = products[(i * 7 + n * 11) % 40];
    return { productId: product._id, name: product.name, quantity: 1 + ((i + n) % 4), unitPrice: product.price };
  }),
})));
shop.orders.createIndex({ userId: 1, orderedAt: -1 });
shop.createView("orderTotals", "orders", [
  { $project: { status: 1, total: { $sum: { $map: { input: "$items", in: { $multiply: ["$$this.quantity", "$$this.unitPrice"] } } } } } },
]);

const bookclub = db.getSiblingDB("bookclub");
bookclub.books.insertMany([
  ["Jane Austen", 1775, "Pride and Prejudice", 1813, 4], ["Jane Austen", 1775, "Emma", 1815, 2],
  ["Fyodor Dostoevsky", 1821, "Crime and Punishment", 1866, 3], ["Fyodor Dostoevsky", 1821, "The Idiot", 1869, 1],
  ["Tove Jansson", 1914, "The Summer Book", 1972, 5], ["Tove Jansson", 1914, "Moominland Midwinter", 1957, 3],
  ["Chinua Achebe", 1930, "Things Fall Apart", 1958, 4], ["Ursula K. Le Guin", 1929, "The Dispossessed", 1974, 2],
  ["Ursula K. Le Guin", 1929, "A Wizard of Earthsea", 1968, 3], ["Homer", null, "The Odyssey", null, 6],
].map(([name, born, title, published, copies], i) => ({ _id: i + 1, title, author: { name, born }, published, copies })));
bookclub.members.insertMany(range(60).map(i => ({ _id: i, name: `Member ${i}`, joined: new Date(Date.UTC(2024, 0, 1 + i * 5)) })));
bookclub.loans.insertMany(range(300).map(i => ({
  _id: i,
  bookId: 1 + ((i * 3) % 10),
  memberId: 1 + ((i * 7) % 60),
  loanedOn: new Date(Date.UTC(2025, 0, 1 + i)),
  returnedOn: i % 5 > 0 ? new Date(Date.UTC(2025, 0, 15 + i)) : null,
})));
bookclub.createView("booksOnLoan", "loans", [
  { $match: { returnedOn: null } },
  { $lookup: { from: "books", localField: "bookId", foreignField: "_id", as: "book" } },
  { $lookup: { from: "members", localField: "memberId", foreignField: "_id", as: "member" } },
  { $project: { title: { $first: "$book.title" }, member: { $first: "$member.name" }, loanedOn: 1 } },
]);
