import type { CSSProperties } from "react";
import * as Backend from "../../bindings/bullsql/backend";
import type * as db from "../../bindings/bullsql/internal/db/models";
import type * as store from "../../bindings/bullsql/internal/store/models";
import { engines } from "@/lib/engines";

export { Backend };

// Go never sends null for these lists, but the generated types allow it.
type Full<T> = T extends (infer U)[] ? Full<NonNullable<U>>[] : T extends object ? { [K in keyof T]: Full<NonNullable<T[K]>> } : T;

export type Connection = db.Connection;
export type Schema = Full<db.Schema>;
export type Table = Full<db.Table>;
export type TableDef = Full<db.TableDef>;
export type ColumnDef = db.ColumnDef;
export type IndexDef = Full<db.IndexDef>;
export type ForeignKey = Full<db.ForeignKey>;
export type TransferRequest = db.TransferRequest;
export type Tab = store.Tab;
export type Settings = store.Settings;
export type Field = db.Field;
export type Result = Omit<db.ResultView, "columns" | "rows"> & { columns: db.Column[]; rows: (string | null)[][] };

export const asResult = (view: db.ResultView | null) => view as Result;
export const asTableDef = (def: db.TableDef | null) => def as TableDef;
export const asSchemas = (schemas: db.Schema[] | null) => schemas as Schema[];

export const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** Where a connection leads, such as `host:3306/database` or the name of a file. */
export function address(c: Connection, port = c.port) {
  const { form } = engines[c.engine];
  if (form === "server") return [c.host, port && `:${port}`, c.database && `/${c.database}`].filter(Boolean).join("");
  return form === "file" ? (c.file.split(/[\\/]/).pop() ?? "") : c.profile || c.region;
}

/** Names a connection by where it leads, such as `user@host:3307/database (mysql)`. */
export function defaultName(c: Connection) {
  const { short, form, port } = engines[c.engine];
  const user = form === "server" && c.user ? `${c.user}@` : "";
  const where = user + address(c, c.port === port ? 0 : c.port);
  return where ? `${where} (${short})` : "";
}

export const rowLimits = [100, 1000, 10000, 100000];

// Dark enough for white text, apart from yellow.
export const colors: Record<string, string> = {
  red: "#c62a2f",
  orange: "#bd4b00",
  yellow: "#ffc53d",
  green: "#18794e",
  teal: "#0c7792",
  blue: "#0b68cb",
  purple: "#793aaf",
  pink: "#b5267e",
};

export const colorOf = (c?: Connection) => (c && colors[c.color]) || "var(--muted-foreground)";

/** Fills an element with the connection's colour, in text that stays readable on it. */
export function colorFill(c?: Connection): CSSProperties {
  const color = c && colors[c.color];
  return color ? { background: color, color: c.color === "yellow" ? "#1c1c1c" : "#fff" } : {};
}

/** The fill of an emphasised connection, or nothing. */
export const emphasis = (c?: Connection) => (c?.emphasize && colors[c.color] ? colorFill(c) : undefined);

/** "Query 1", "Query 2" and so on: the first one that is free. */
export function nextName(prefix: string, taken: string[]) {
  let n = 1;
  while (taken.includes(`${prefix} ${n}`)) n++;
  return `${prefix} ${n}`;
}

export const count = (n: number, one: string, many = one + "s") => `${n.toLocaleString()} ${n === 1 ? one : many}`;

export function summary(r: Result) {
  const rows = r.columns.length > 0 ? `${count(r.rows.length, "row")} returned` : `${count(r.affected, "row")} affected`;
  return [`${rows} in ${r.durationMs.toLocaleString()} ms${r.truncated ? ", more available" : ""}`, r.notice].filter(Boolean).join(". ");
}
