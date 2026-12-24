import { expect, test } from "vitest";
import { formatCase, formatQuery } from "@/format";

test("puts each part of a query on its own line", () => {
  expect(formatQuery("postgres", "select * from foo;")).toBe("select\n  *\nfrom\n  foo;");
  expect(formatQuery("mysql", "select `a b` from t; select 2")).toBe("select\n  `a b`\nfrom\n  t;\n\nselect\n  2");
});

test("reads the lists and maps of DynamoDB", () => {
  const insert = `insert into "Music" value {'Tags':<<'a','b'>>,'L':[1,{'x':true}]}`;
  expect(formatQuery("dynamodb", insert).replace(/\s/g, "")).toBe(insert.replace(/\s/g, ""));
  expect(formatQuery("dynamodb", `select * from "T" where begins_with(a,'b')`)).toContain("begins_with(a, 'b')");
});

test("changes the case of reserved words only", () => {
  expect(formatCase("postgres", `select a -- from here\n, 'select', "order",  t.order\n\nfrom t   order  by Name;`)).toBe(
    `SELECT a -- from here\n, 'select', "order",  t.order\n\nFROM t   ORDER  BY Name;`,
  );
  expect(formatCase("mysql", "delimiter ;;\nselect 1;;")).toBe("delimiter ;;\nSELECT 1;;");
});

test("never touches Redis commands, whose lines and case matter", () => {
  expect(() => formatQuery("redis", "get user")).toThrow("Redis commands cannot be formatted.");
  expect(() => formatCase("redis", "get user")).toThrow("Redis commands cannot be formatted.");
});

test("leaves SQL it cannot read alone", () => {
  expect(() => formatQuery("postgres", "select (((")).toThrow("was not changed");
  expect(() => formatCase("postgres", "select (((")).toThrow("was not changed");
  expect(() => formatQuery("mysql", "select 1;\nDELIMITER ;;\nselect 2;;")).toThrow("DELIMITER");
  expect(() => formatQuery("sqlserver", "exec p 1\ngo -- next\nexec p 2")).toThrow("SQL with GO lines");
  expect(formatQuery("sqlserver", "select [go] from t")).toBe("select\n  [go]\nfrom\n  t");
});
