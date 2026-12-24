/// <reference types="node" />
import assert from "node:assert/strict";
import { test } from "vitest";
import { type Names, isPlain, suggest } from "./suggest.ts";

const table = (name: string, ...columns: string[]) => ({ name, view: false, columns: columns.map((c) => ({ name: c, type: "text", pk: false })) });
const names: Names = {
  schemas: [
    { name: "audit", tables: [table("user_log", "at", "user_id")] },
    { name: "public", tables: [table("menus", "title"), table("orders", "id", "user_id", "from_date"), table("Users", "id", "email"), table("tags", "label")] },
  ],
  home: "public",
  keywords: ["SELF", "SELECT", "SET", "UNION", "UPDATE", "USING", "WHERE", "FROM", "ORDER", "ON", "OFFSET"],
  quote: (name) => (isPlain("postgres", name) ? name : `"${name}"`),
};
// "|" marks the cursor.
const labels = (sql: string, explicit = false) => {
  const [before, after] = sql.split("|");
  return suggest(before, after, names, explicit)?.options.map((o) => o.label) ?? [];
};

test("suggests by context", () => {
  assert.deepEqual(labels("select * from u|"), ["Users", "user_log", "menus", "public", "audit"]);
  assert.deepEqual(labels("sel|"), ["SELECT", "SELF"]);
  assert.deepEqual(labels("select 1; u|"), ["UPDATE", "UNION", "USING"]);
  assert.deepEqual(labels("select * from orders, ta|"), ["tags"]);
  assert.deepEqual(labels("select * from orders wh|"), ["WHERE"]);
  assert.deepEqual(labels("select * fr|"), ["FROM", "from_date"]);
  assert.deepEqual(labels("select e| from users"), ["email"]);
  assert.deepEqual(labels("select * from orders where us|"), ["user_id", "USING"]);
  assert.deepEqual(labels("select * from orders where id = 'a from' or|"), ["ORDER"]);
  assert.deepEqual(labels("select o.| from orders o join users on true"), ["id", "user_id", "from_date"]);
  assert.deepEqual(labels("select * from audit.|"), ["user_log"]);
  assert.deepEqual(labels("select * from [audit].|"), ["user_log"]);
  assert.deepEqual(labels("select [m n].| from [public].[menus] [m n]"), ["title"]);
  assert.deepEqual(labels("insert into users (e|"), ["email"]);
  assert.deepEqual(labels("update users s|"), ["SELECT", "SET", "SELF"]);
  assert.deepEqual(labels("select * from orders order by |"), []);
  assert.deepEqual(labels("select * from orders order by |", true).slice(0, 3), ["id", "user_id", "from_date"]);
  assert.equal(labels("select * from |").length, 7);
});

test("inserts names that work", () => {
  const applied = (sql: string) => suggest(sql, "", names)?.options.map((o) => o.apply);
  assert.deepEqual(applied("select * from user"), ['"Users"', "audit.user_log"]);
});
