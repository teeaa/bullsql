import { cleanup, render } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, vi } from "vitest";
import { AppContext } from "@/context";
import type { Connection, Result, Schema, Settings, Tab } from "@/lib/api";

// Loaded before every test file. No test reaches Go: each one says what the calls it needs return.
vi.mock("../bindings/bullsql/backend");
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

// What jsdom lacks. It has no layout, so everything is 600 px high for the virtual rows.
vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
Object.defineProperty(HTMLElement.prototype, "clientHeight", { value: 600 });
Object.defineProperty(HTMLElement.prototype, "clientWidth", { value: 800 });
Element.prototype.scrollTo = () => {};
Element.prototype.scrollIntoView = (() => Promise.resolve()) as never; // as in newer browsers, so an effect must not return it
Range.prototype.getClientRects = () => [] as unknown as DOMRectList;

export const connection: Connection = { id: "c1", name: "prod", engine: "postgres", color: "", emphasize: false, hidden: false, host: "db", port: 5432, user: "ann", database: "shop", tls: "prefer", file: "", profile: "", region: "", endpoint: "", created: 1, lastUsed: 0 };
export const settings: Settings = { theme: "light", density: "compact", fontSize: 13, wrapLines: false, syntaxTheme: "default", font: "", notify: false, rowLimit: 1000, pageSize: 2, confirmRisky: true, connectionSort: "user" };
export const tab: Tab = { id: "t1", kind: "query", connectionId: "c1", title: "Query 1", sql: "", schema: "", table: "" };
export const result = (id: string, rows: (string | null)[][], more: Partial<Result> = {}): Result => ({
  id, rows, statement: "", columns: [{ name: "id", type: "INT" }, { name: "name", type: "TEXT" }], truncated: false, affected: 0, durationMs: 1, notice: "", ...more,
});
export const schemas: Schema[] = [
  { name: "public", tables: [
    { name: "users", view: false, columns: [{ name: "id", type: "int", pk: true }, { name: "name", type: "text", pk: false }] },
    { name: "orders", view: false, columns: [{ name: "id", type: "int", pk: true }] },
    { name: "recent", view: true, columns: [] },
  ] },
];

export function renderInApp(ui: ReactNode, more: Partial<Parameters<typeof AppContext>[0]["value"]> = {}) {
  const app = { connections: [connection], settings, changeSettings: vi.fn(), schemas: { c1: { status: "ready" as const, schemas } }, loadSchema: vi.fn(), openQuery: vi.fn(), openTable: vi.fn(), updateTab: vi.fn(), ...more };
  return { app, ...render(<AppContext value={app}>{ui}</AppContext>) };
}
