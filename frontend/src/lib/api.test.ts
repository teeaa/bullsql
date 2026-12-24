import { expect, test } from "vitest";
import { colorFill, count, defaultName, emphasis, nextName, summary } from "@/lib/api";
import { homeSchema, quoteName } from "@/lib/engines";
import { connection, result } from "@/testing";

test("names a connection by where it leads", () => {
  expect(defaultName(connection)).toBe("ann@db/shop (psql)");
  expect(defaultName({ ...connection, engine: "mysql", port: 3307, user: "", database: "" })).toBe("db:3307 (mysql)");
  expect(defaultName({ ...connection, engine: "sqlite", file: "C:\\data\\shop.db" })).toBe("shop.db (sqlite)");
  expect(defaultName({ ...connection, engine: "dynamodb", region: "eu-west-1" })).toBe("eu-west-1 (dynamodb)");
  expect(defaultName({ ...connection, engine: "dynamodb" })).toBe("");
});

test("quotes names so that they cannot end early", () => {
  expect(quoteName("mysql", "a`b")).toBe("`a``b`");
  expect(quoteName("postgres", 'a"b')).toBe('"a""b"');
  expect(quoteName("sqlserver", "a]b[")).toBe("[a]]b[]");
});

test("knows where tables need no prefix", () => {
  expect(homeSchema(connection)).toBe("public");
  expect(homeSchema({ ...connection, engine: "mysql" })).toBe("shop");
  expect(homeSchema(undefined)).toBe("");
});

test("picks the first free name", () => {
  expect(nextName("Query", [])).toBe("Query 1");
  expect(nextName("Query", ["Query 1", "Query 3"])).toBe("Query 2");
});

test("says what a query did", () => {
  expect(count(1, "row")).toBe("1 row");
  expect(count(0, "row")).toBe("0 rows");
  expect(summary(result("r", [["1", "a"]], { truncated: true, notice: "Careful" }))).toBe("1 row returned in 1 ms, more available. Careful");
  expect(summary(result("r", [], { columns: [], affected: 2 }))).toBe("2 rows affected in 1 ms");
  expect(summary(result("r", [], { columns: [], affected: -1, notice: "OK" }))).toBe("Done in 1 ms. OK");
});

test("emphasises only connections with a known colour", () => {
  expect(emphasis({ ...connection, emphasize: true })).toBeUndefined();
  expect(emphasis({ ...connection, color: "red" })).toBeUndefined();
  expect(emphasis({ ...connection, color: "red", emphasize: true })).toEqual({ background: "#c62a2f", color: "#fff" });
  expect(colorFill({ ...connection, color: "yellow" }).color).toBe("#1c1c1c");
});
