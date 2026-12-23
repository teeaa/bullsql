import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";
import { App } from "@/App";
import { Backend } from "@/lib/api";
import { connection, schemas, settings, tab } from "@/testing";

const tabs = () => within(screen.getByRole("tablist", { name: "Open tabs" })).queryAllByRole("tab").map((t) => t.textContent + (t.ariaSelected === "true" ? "*" : ""));
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const lastSaved = () => vi.mocked(Backend.SaveTabs).mock.lastCall![0];

beforeEach(() => {
  vi.mocked(Backend.Connections).mockResolvedValue([connection]);
  vi.mocked(Backend.Settings).mockResolvedValue(settings);
  vi.mocked(Backend.SaveTabs).mockResolvedValue(undefined);
  vi.mocked(Backend.Schema).mockResolvedValue(schemas);
  vi.mocked(Backend.Tabs).mockResolvedValue({ active: "b", tabs: [{ ...tab, id: "a", sql: "select 1" }, { ...tab, id: "b", title: "" }, { ...tab, id: "c", title: "Mine" }] });
});

test("restores the tabs without connecting to anything", async () => {
  render(<App />);
  await waitFor(() => expect(tabs()).toEqual(["Query 1", "Query 2*", "Mine"])); // the unnamed one got a name
  expect(Backend.Schema).not.toHaveBeenCalled();
});

test("does not overwrite the saved tabs when they cannot be read", async () => {
  vi.mocked(Backend.Tabs).mockRejectedValue(new Error("tabs.json is damaged"));
  render(<App />);
  await screen.findByText("tabs.json is damaged");
  expect(Backend.SaveTabs).not.toHaveBeenCalled();
});

test("closing a tab selects its neighbour and can be undone", async () => {
  render(<App />);
  await waitFor(() => expect(tabs()).toHaveLength(3));
  click("Close Query 1");
  expect(tabs()).toEqual(["Query 2*", "Mine"]);
  fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
  expect(tabs()).toEqual(["Query 1*", "Query 2", "Mine"]);
  await waitFor(() => expect(lastSaved().tabs![0]).toMatchObject({ id: "a", sql: "select 1" }));

  click("Close Mine");
  click("Close Query 1");
  expect(tabs()).toEqual(["Query 2*"]);
  click("New query");
  expect(tabs()).toEqual(["Query 2", "Query 1*"]);
});

test("opening the same table twice shows its tab again", async () => {
  vi.mocked(Backend.Browse).mockResolvedValue({ id: "r", statement: "", columns: [], rows: [], truncated: false, affected: 0, durationMs: 0, notice: "" });
  render(<App />);
  await waitFor(() => expect(tabs()).toHaveLength(3));
  click("prod");
  fireEvent.click(await screen.findByTitle("users"));
  fireEvent.click(screen.getByTitle("orders"));
  fireEvent.click(screen.getByTitle("users"));
  expect(tabs()).toEqual(["Query 1", "Query 2", "Mine", "users*", "orders"]);
});

test("arrows move between tabs without opening them, and Delete closes one", async () => {
  render(<App />);
  await waitFor(() => expect(tabs()).toHaveLength(3));
  const tab = (name: string) => screen.getByRole("tab", { name });
  const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key });
  expect([tab("Query 1").tabIndex, tab("Query 2").tabIndex]).toEqual([-1, 0]);
  tab("Query 2").focus();
  press("ArrowRight");
  press("ArrowRight"); // around the end
  expect(document.activeElement).toBe(tab("Query 1"));
  press("ArrowLeft");
  expect(document.activeElement).toBe(tab("Mine"));
  expect(tabs()).toEqual(["Query 1", "Query 2*", "Mine"]);
  press("Delete");
  expect(tabs()).toEqual(["Query 1", "Query 2*"]);
  expect(document.activeElement).toBe(tab("Query 2"));
});
