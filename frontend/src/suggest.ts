import type { Schema } from "@/lib/api";
import { engines } from "@/lib/engines";

export interface Suggestion {
  label: string;
  type: "keyword" | "class" | "property" | "namespace"; // class is a table, property a column
  detail?: string;
  apply?: string;
}

export interface Names {
  schemas: Schema[];
  home: string; // the schema whose tables need no prefix
  keywords: string[]; // upper case
  quote: (name: string) => string; // quotes only where needed
}

const list = (words: string) => new Set(words.split(" "));
const common = "SELECT FROM WHERE INSERT INTO VALUES UPDATE SET DELETE JOIN LEFT INNER ON GROUP ORDER BY HAVING LIMIT OFFSET AND OR NOT NULL IN IS LIKE AS DISTINCT CREATE TABLE ALTER DROP UNION WITH".split(" ");
const beforeTable = list("FROM JOIN INTO UPDATE TABLE TRUNCATE");
const clauses = list("SELECT FROM JOIN INTO UPDATE TABLE TRUNCATE WHERE ON SET BY HAVING VALUES LIMIT OFFSET USING AND OR NOT IN IS LIKE BETWEEN CASE WHEN THEN ELSE DISTINCT RETURNING UNION ALL");
const afterTables = /[()]|\b(?:select|from|join|where|on|set|values|left|right|inner|outer|full|cross|natural|group|order|having|limit|offset|union|using|returning|default)\b/i;
const reserved = list("user order group table select from where limit default check references column constraint primary index key values set to");
const quoted = `(?:"[^"]+"|\`[^\`]+\`|\\[(?:[^\\]]|\\]\\])+\\]|[\\p{L}\\d_$]+)`;

/** Whether a name means the same with and without quotes. */
export const isPlain = (engine: string, name: string) => /^[\p{L}_][\p{L}\d_$]*$/u.test(name) && !reserved.has(name.toLowerCase()) && !(engines[engine]?.lowersNames && name !== name.toLowerCase());

const bare = (name: string) => (name.startsWith("[") ? name.slice(1, -1).replaceAll("]]", "]") : name.replace(/^["`]|["`]$/g, ""));
const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/** The tables a statement uses, with the names it uses for them. */
function mentioned(statement: string, { schemas, home }: Names) {
  const out: { name: string; table: Schema["tables"][number] }[] = [];
  const reference = new RegExp(`^\\s*(?:(${quoted})\\s*\\.\\s*)?(${quoted})(?:\\s+(?:as\\s+)?(${quoted}))?`, "iu");
  for (const at of statement.matchAll(/\b(?:from|join|update|into)\s+/gi)) {
    for (const part of statement.slice(at.index + at[0].length).split(afterTables)[0].split(",")) {
      const [, schema, name, alias] = reference.exec(part) ?? [];
      if (!name) continue;
      const found = schemas
        .filter((s) => !schema || same(s.name, bare(schema)))
        .sort((a, b) => Number(b.name === home) - Number(a.name === home))
        .flatMap((s) => s.tables)
        .find((t) => same(t.name, bare(name)));
      if (found) out.push({ name: bare(alias ?? name), table: found });
    }
  }
  return out;
}

/**
 * Suggests what fits at the cursor: tables where a table is expected, columns
 * of the tables in use where a value is, and keywords elsewhere.
 */
export function suggest(before: string, after: string, names: Names, explicit = false): { from: number; options: Suggestion[] } | null {
  const word = /[\p{L}\d_$]*$/u.exec(before)![0];
  const start = before.lastIndexOf(";") + 1;
  const clean = (sql: string) => sql.replace(/'[^']*'/g, "''").replace(/--.*|\/\*[^]*?\*\//g, " ");
  const head = clean(before.slice(start, before.length - word.length));
  const last = [...head.matchAll(/[\w$]+/g)].findLast((m) => clauses.has(m[0].toUpperCase()));
  const clause = last?.[0].toUpperCase() ?? "";
  const rest = last ? head.slice(last.index + last[0].length).trim() : head.trim();
  const used = mentioned(clean(before.slice(start) + after.split(";")[0]), names);

  const needle = word.toLowerCase();
  const matches = (o: Suggestion) => o.label.toLowerCase().includes(needle);
  const startsFirst = (options: Suggestion[]) => {
    const starts = (o: Suggestion) => o.label.toLowerCase().startsWith(needle);
    return [...options.filter(starts), ...options.filter((o) => matches(o) && !starts(o))];
  };
  const tables = (s: Schema, prefix: boolean) =>
    s.tables.map((t): Suggestion => ({ label: t.name, type: "class", detail: s.name, apply: (prefix ? names.quote(s.name) + "." : "") + names.quote(t.name) }));
  const columns = (from: Schema["tables"]) => {
    const unique = new Map(from.flatMap((t) => t.columns.map((c): [string, Suggestion] => [c.name, { label: c.name, type: "property", detail: c.type, apply: names.quote(c.name) }])));
    return startsFirst([...unique.values()]);
  };
  const result = (options: Suggestion[]) => (options.length > 0 ? { from: before.length - word.length, options: options.slice(0, 100) } : null);

  const qualifier = new RegExp(`(${quoted})\\.$`, "u").exec(head);
  if (qualifier) {
    const name = bare(qualifier[1]);
    const tablesInUse = used.filter((u) => same(u.name, name) || same(u.table.name, name)).map((u) => u.table);
    if (tablesInUse.length > 0) return result(columns(tablesInUse.slice(0, 1)));
    const schema = names.schemas.find((s) => same(s.name, name));
    return schema ? result(startsFirst(tables(schema, false))) : null;
  }

  const wantsTable = beforeTable.has(clause) && (rest === "" || (clause === "FROM" && rest.endsWith(","))) && !/\b(create\s+table|(key|do|for)\s+update)\s*$/i.test(head);
  if (!word && !explicit && !(wantsTable && names.schemas.length > 0)) return null;
  if (wantsTable) {
    const schemas = names.schemas.toSorted((a, b) => Number(b.name === names.home) - Number(a.name === names.home));
    const others: Suggestion[] = schemas.length > 1 ? schemas.map((s) => ({ label: s.name, type: "namespace", detail: "schema", apply: names.quote(s.name) })) : [];
    return result(startsFirst([...schemas.flatMap((s) => tables(s, s.name !== names.home)), ...others]));
  }

  const rank = (k: string) => (common.includes(k) ? common.indexOf(k) : common.length);
  const keywords = names.keywords
    .filter((k) => k.startsWith(word.toUpperCase()))
    .sort((a, b) => rank(a) - rank(b) || a.length - b.length || a.localeCompare(b))
    .map((label): Suggestion => ({ label, type: "keyword" }));
  // Right after the name of a table comes a keyword, unless this lists the columns of an INSERT.
  if (!clause || (beforeTable.has(clause) && !(clause === "INTO" && rest.includes("(")) && !/\b(key|do)\s+update$/i.test(head.trim()))) return result(keywords);
  const found = columns(used.length > 0 ? used.map((u) => u.table) : names.schemas.flatMap((s) => s.tables));
  const wantsValue = rest === "" || /[,(=<>+\-/|%]$/.test(rest);
  return result(wantsValue ? [...found, ...keywords] : [...keywords, ...found]);
}
