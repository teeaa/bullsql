import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { EditorView } from "codemirror";
import { beforeEach, expect, test, vi } from "vitest";
import { Backend } from "@/lib/api";
import { QueryTab } from "@/QueryTab";
import { connection, renderInApp, result, settings, tab } from "@/testing";

const statement = (text: string, risk = "") => ({ text, risk, from: 0, start: 0, to: 0 });
const run = () => fireEvent.click(screen.getByRole("button", { name: "Run" }));
const ran = () => vi.mocked(Backend.Run).mock.calls.map((call) => call[2]);
const messages = () => screen.getByRole("status", { name: "Messages" }).textContent;

beforeEach(() => {
  vi.mocked(Backend.Run).mockImplementation((async (_tab: string, _connection: string, sql: string) => result(sql, [["1", sql]])) as never);
});

test("asks before a risky query, and runs nothing without a yes", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("select 1"), statement("delete from t", "Deletes every row")]);
  renderInApp(<QueryTab tab={tab} />);

  run();
  const dialog = await screen.findByRole("alertdialog");
  expect(dialog.textContent).toContain(connection.name);
  expect(dialog.textContent).toContain("Deletes every row");
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(ran()).toEqual([]);

  run();
  fireEvent.click(await screen.findByRole("button", { name: "Run anyway" }));
  await waitFor(() => expect(ran()).toEqual(["select 1", "delete from t"]));
});

test("does not ask when the warning is off", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("delete from t", "Deletes every row")]);
  renderInApp(<QueryTab tab={tab} />, { settings: { ...settings, confirmRisky: false } });
  run();
  await waitFor(() => expect(ran()).toEqual(["delete from t"]));
  expect(screen.queryByRole("alertdialog")).toBeNull();
});

test("stops at the first error", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("one"), statement("two"), statement("three")]);
  vi.mocked(Backend.Run).mockResolvedValueOnce(result("r1", [["1", "a"]])).mockRejectedValueOnce(new Error("no such table"));
  renderInApp(<QueryTab tab={tab} />);
  run();
  await waitFor(() => expect(messages()).toContain("no such table"));
  expect(messages()).toContain("1 later statement did not run.");
  expect(ran()).toEqual(["one", "two"]);
});

test("cancel stops the running query and the ones after it", async () => {
  let fail: (e: Error) => void = () => {};
  vi.mocked(Backend.Statements).mockResolvedValue([statement("slow"), statement("later")]);
  vi.mocked(Backend.Run).mockReturnValueOnce(new Promise((_, reject) => (fail = reject)) as never);
  renderInApp(<QueryTab tab={tab} />);
  run();
  fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
  expect(Backend.Cancel).toHaveBeenCalledWith(tab.id);
  await act(async () => fail(new Error("Cancelled.")));
  expect(ran()).toEqual(["slow"]);
});

test("gives every result a tab, and replaces them on the next run", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("one"), statement("two")]);
  renderInApp(<QueryTab tab={tab} />);
  const panes = () => screen.getAllByRole("tab").map((t) => t.textContent);
  run();
  await waitFor(() => expect(panes()).toEqual(["Result 1", "Result 2"]));
  await screen.findByRole("button", { name: "Run" });

  vi.mocked(Backend.Statements).mockResolvedValue([statement("three")]);
  run();
  await waitFor(() => expect(panes()).toEqual(["Result 1"]));
  expect(Backend.ReleaseResults).toHaveBeenCalledWith(["one", "two"]);
});

test("needs a connection", () => {
  renderInApp(<QueryTab tab={{ ...tab, connectionId: "" }} />);
  run();
  expect(Backend.Statements).not.toHaveBeenCalled();
});

test("reloads the schema after a statement that changes it", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("select 1")]);
  const { app } = renderInApp(<QueryTab tab={tab} />);
  run();
  await waitFor(() => expect(ran()).toHaveLength(1));
  await screen.findByRole("button", { name: "Run" });
  expect(app.loadSchema).not.toHaveBeenCalled();
  vi.mocked(Backend.Statements).mockResolvedValue([statement("create table t (id int)")]);
  run();
  await waitFor(() => expect(app.loadSchema).toHaveBeenCalledWith("c1"));
});

test("hides the row limit when the settings have none", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("select 1")]);
  const limits = () => vi.mocked(Backend.Run).mock.calls.map((call) => call[3]);
  const { unmount } = renderInApp(<QueryTab tab={tab} />);
  expect(screen.getByRole("combobox", { name: "Row limit" }).textContent).toContain("1,000");
  run();
  await waitFor(() => expect(limits()).toEqual([1000]));
  unmount();
  renderInApp(<QueryTab tab={tab} />, { settings: { ...settings, rowLimit: 0 } });
  expect(screen.queryByRole("combobox", { name: "Row limit" })).toBeNull();
  run();
  await waitFor(() => expect(limits()).toEqual([1000, 0]));
});

test.each([
  ["the query under the cursor", 3, 3, "select\n  1;\n\nselect 2\n\n"],
  ["the last query, which has no semicolon", 19, 19, "select 1;\n\nselect\n  2\n\n"],
  ["everything when the cursor is on no query", 10, 10, "select\n  1;\n\nselect\n  2\n\n"],
  ["everything when the cursor is below the last query", 21, 21, "select\n  1;\n\nselect\n  2\n\n"],
  ["the selection", 11, 19, "select 1;\n\nselect\n  2\n\n"],
])("formats %s", async (_, anchor, head, sql) => {
  // As Go splits it: the last statement reaches to the end of the text.
  vi.mocked(Backend.Statements).mockResolvedValue([{ text: "select 1", risk: "", from: 0, start: 0, to: 9 }, { text: "select 2", risk: "", from: 11, start: 11, to: 21 }]);
  const { app } = renderInApp(<QueryTab tab={{ ...tab, sql: "select 1;\n\nselect 2\n\n" }} />);
  EditorView.findFromDOM(screen.getByRole("textbox", { name: "SQL" }))!.dispatch({ selection: { anchor, head } });
  const choose = (id: string) => act(async () => (window as any)._wails.dispatchWailsEvent({ name: "format-query", data: JSON.stringify(id) }));
  await choose("another tab");
  expect(app.updateTab).not.toHaveBeenCalled();
  await choose(tab.id);
  expect(app.updateTab).toHaveBeenLastCalledWith(tab.id, { sql });
});

test("reports the end of a long run only", async () => {
  vi.mocked(Backend.Statements).mockResolvedValue([statement("select 1")]);
  vi.mocked(Backend.NotifyFinished).mockResolvedValue(undefined);
  const now = vi.spyOn(Date, "now").mockReturnValue(1);
  renderInApp(<QueryTab tab={tab} />);
  run();
  await waitFor(() => expect(ran()).toHaveLength(1));
  await screen.findByRole("button", { name: "Run" });
  expect(Backend.NotifyFinished).not.toHaveBeenCalled();

  vi.mocked(Backend.Run).mockImplementationOnce((async () => (now.mockReturnValue(10_001), result("r", [["1", "a"]]))) as never);
  run();
  await waitFor(() => expect(Backend.NotifyFinished).toHaveBeenCalledExactlyOnceWith("Query 1 finished", "1 row returned in 1 ms"));
  now.mockRestore();
});

test("frees the session when the tab closes", () => {
  renderInApp(<QueryTab tab={tab} />).unmount();
  expect(Backend.CloseTab).toHaveBeenCalledWith(tab.id);
});
