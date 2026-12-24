import { createEvent, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Backend } from "@/lib/api";
import { Sidebar } from "@/Sidebar";
import { connection, renderInApp, schemas, settings } from "@/testing";

const connections = [
  { ...connection, id: "c1", name: "one", created: 3, lastUsed: 0 },
  { ...connection, id: "c2", name: "two", created: 1, lastUsed: 5 },
  { ...connection, id: "c3", name: "three", created: 2, lastUsed: 9 },
];
const mails = [{ name: "public", tables: [{ name: "contacts", view: false, columns: [{ name: "email", type: "text", pk: false }] }] }];
const setup = (more: Parameters<typeof renderInApp>[1] = {}) => {
  const onChange = vi.fn().mockResolvedValue(undefined);
  vi.mocked(Backend.OrderConnections).mockResolvedValue(undefined);
  return { onChange, ...renderInApp(<Sidebar onChange={onChange} onDisconnected={vi.fn()} />, { connections, ...more }) };
};
const listed = () => within(screen.getByRole("navigation")).queryAllByRole("region").map((s) => s.ariaLabel ?? s.getAttribute("aria-label"));
const type = (value: string) => fireEvent.change(screen.getByRole("textbox"), { target: { value } });

test.each([
  ["user", ["one", "two", "three"]],
  ["created", ["two", "three", "one"]],
  ["used", ["three", "two", "one"]],
])("sorts by %s", (connectionSort, names) => {
  setup({ settings: { ...settings, connectionSort } });
  expect(listed()).toEqual(names);
  expect(screen.getByRole("button", { name: "one" }).parentElement!.draggable).toBe(connectionSort === "user");
});

test("dragging a connection saves the new order", async () => {
  const { onChange } = setup();
  const header = (name: string) => screen.getByRole("button", { name }).parentElement!;
  const over = (name: string, clientY: number) => {
    const event = createEvent.dragOver(header(name));
    Object.defineProperty(event, "clientY", { value: clientY }); // jsdom has no layout: every box is at 0
    fireEvent(header(name), event);
  };
  const dataTransfer = { setData: vi.fn() };

  fireEvent.dragStart(header("one"), { dataTransfer });
  over("three", 1);
  fireEvent.drop(header("three"));
  await waitFor(() => expect(onChange).toHaveBeenCalledOnce());
  expect(Backend.OrderConnections).toHaveBeenLastCalledWith(["c2", "c3", "c1"]);
  fireEvent.dragEnd(header("one"));

  fireEvent.dragStart(header("three"), { dataTransfer });
  over("one", 0);
  fireEvent.drop(header("one"));
  expect(Backend.OrderConnections).toHaveBeenLastCalledWith(["c3", "c1", "c2"]);
  fireEvent.dragEnd(header("three"));

  fireEvent.drop(header("two")); // something else, such as a file
  expect(Backend.OrderConnections).toHaveBeenCalledTimes(2);
});

test("filters the tables and columns of every connection", () => {
  const { app } = setup({
    schemas: { c1: { status: "ready", schemas }, c2: { status: "ready", schemas: mails } },
  });
  type("em");
  expect(app.loadSchema).toHaveBeenCalledExactlyOnceWith("c3"); // the others are loaded
  expect(listed()).toEqual(["three"]); // which may still match

  fireEvent.click(screen.getByRole("button", { name: "Also match columns" }));
  expect(listed()).toEqual(["two", "three"]);
  expect(screen.getByTitle("email text")).toBeTruthy(); // without opening anything
  type("");
  expect(listed()).toEqual(["one", "two", "three"]);
  expect(screen.queryByTitle("email text")).toBeNull();
});

test("comfortable spacing shows where a connection leads", () => {
  setup({ settings: { ...settings, density: "comfortable" } });
  const [one] = within(screen.getByRole("navigation")).getAllByRole("region");
  expect(within(one).getByText("db:5432/shop")).toBeTruthy();
  expect(within(one).getByText("psql")).toBeTruthy();
});

const choose = async (name: string, item: string) => {
  fireEvent.keyDown(screen.getByRole("button", { name: `Actions for ${name}` }), { key: "Enter" });
  fireEvent.click(await screen.findByRole("menuitem", { name: item }));
};

test("hidden connections show on request only", async () => {
  vi.mocked(Backend.SaveConnection).mockResolvedValue(connection);
  const [one, two, three] = connections;
  const { app, unmount } = setup();
  expect(screen.queryByRole("button", { name: "Hidden connections" })).toBeNull();
  await choose("two", "Hide connection");
  expect(Backend.SaveConnection).toHaveBeenLastCalledWith({ ...two, hidden: true }, null);
  type("em");
  expect(app.loadSchema).toHaveBeenCalledWith("c2");
  unmount();

  const second = setup({ connections: [one, { ...two, hidden: true }, three], schemas: {} });
  expect(listed()).toEqual(["one", "three"]);
  type("em");
  expect(second.app.loadSchema).not.toHaveBeenCalledWith("c2"); // filtering must not connect to it
  type("");
  fireEvent.click(screen.getByRole("button", { name: "Hidden connections" }));
  expect(listed()).toEqual(["one", "three", "two"]);
  await choose("two", "Unhide connection");
  expect(Backend.SaveConnection).toHaveBeenLastCalledWith({ ...two, hidden: false }, null);
});

test("a clone gets the password too", async () => {
  vi.mocked(Backend.Password).mockResolvedValue("hunter2");
  vi.mocked(Backend.SaveConnection).mockResolvedValue(connection);
  const { onChange } = setup();
  await choose("two", "Clone connection");
  await waitFor(() => expect(onChange).toHaveBeenCalledOnce());
  expect(Backend.Password).toHaveBeenCalledWith("c2");
  expect(Backend.SaveConnection).toHaveBeenCalledWith({ ...connections[1], id: "", name: "two copy", lastUsed: 0 }, "hunter2");
});

test("a Redis connection offers what Redis can do", async () => {
  const keys = [{ name: "Keys", tables: [{ name: "a\\*:*", view: false, columns: [] }] }];
  const { app } = setup({ connections: [{ ...connection, engine: "redis", name: "cache" }], schemas: { c1: { status: "ready", schemas: keys } } });
  fireEvent.click(screen.getByRole("button", { name: "cache" }));
  await choose("a\\*:*", "Query this table");
  expect(app.openQuery).toHaveBeenCalledWith("c1", 'SCAN 0 MATCH "a\\\\*:*" COUNT 1000');
  fireEvent.keyDown(screen.getByRole("button", { name: "Actions for cache" }), { key: "Enter" });
  await screen.findByRole("menuitem", { name: "New query" });
  expect(screen.queryByRole("menuitem", { name: "Export…" })).toBeNull();
});
