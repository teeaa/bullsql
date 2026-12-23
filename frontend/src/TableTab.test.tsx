import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Backend, type Result } from "@/lib/api";
import { TableTab } from "@/TableTab";
import { renderInApp, result, settings, tab } from "@/testing";

const users = { ...tab, kind: "table", schema: "public", table: "users" };
const request = () => vi.mocked(Backend.Browse).mock.lastCall![2];
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));

test("pages and sorts", async () => {
  let n = 0;
  vi.mocked(Backend.Browse).mockImplementation((async () => result(`r${++n}`, [["1", "a"], ["2", "b"]], { truncated: true })) as never);
  renderInApp(<TableTab tab={users} />);
  await screen.findByText("Page 1");
  expect(request()).toEqual({ schema: "public", table: "users", orderBy: "", desc: false, limit: 2, offset: 0 });

  click("Next page");
  await waitFor(() => expect(request().offset).toBe(2));
  await waitFor(() => expect(Backend.ReleaseResults).toHaveBeenCalledWith(["r1"]));

  // Sorting goes back to the first page: up, down, then the default order.
  for (const [orderBy, desc] of [["name", false], ["name", true], ["", false]]) {
    click("Sort by name");
    await waitFor(() => expect(request()).toMatchObject({ orderBy, desc, offset: 0 }));
    await waitFor(() => expect(screen.getByRole<HTMLButtonElement>("button", { name: "Refresh" }).disabled).toBe(false));
  }
});

test("without a limit there are no pages", async () => {
  vi.mocked(Backend.Browse).mockResolvedValue(result("r1", [["1", "a"]]));
  renderInApp(<TableTab tab={users} />, { settings: { ...settings, pageSize: 0 } });
  await screen.findByRole("button", { name: "Sort by name" });
  expect(request()).toMatchObject({ limit: 0, offset: 0 });
  expect(screen.queryByText("Page 1")).toBeNull();
});

test("an answer that arrives late does not replace a newer one", async () => {
  const answers: ((r: Result) => void)[] = [];
  vi.mocked(Backend.Browse).mockImplementation((() => new Promise((resolve) => answers.push(resolve as never))) as never);
  renderInApp(<TableTab tab={users} />);
  await act(async () => answers[0](result("first", [["1", "first"]], { truncated: true })));
  click("Sort by name");
  click("Sort by name");
  await act(async () => answers[2](result("newest", [["3", "newest"]])));
  await act(async () => answers[1](result("late", [["2", "late"]])));
  expect(screen.queryByText("newest")).not.toBeNull();
  expect(screen.queryByText("late")).toBeNull();
  expect(Backend.ReleaseResults).toHaveBeenCalledWith(["late"]);
});

test("a view has no structure to edit", async () => {
  vi.mocked(Backend.Browse).mockResolvedValue(result("r1", []));
  renderInApp(<TableTab tab={{ ...users, table: "recent" }} />);
  await screen.findByText("Page 1");
  expect(screen.queryByRole("tab", { name: "Structure" })).toBeNull();
});

test("a look at the data keeps unsaved changes to the structure", async () => {
  vi.mocked(Backend.Browse).mockResolvedValue(result("r1", []));
  vi.mocked(Backend.TableDef).mockResolvedValue({ schema: "public", orig: "users", name: "users", columns: [], primaryKey: [], indexes: [], foreignKeys: [] });
  renderInApp(<TableTab tab={users} />);
  const show = (name: string) => fireEvent.mouseDown(screen.getByRole("tab", { name }));
  expect(Backend.TableDef).not.toHaveBeenCalled();
  show("Structure");
  fireEvent.change(await screen.findByLabelText("Table name"), { target: { value: "people" } });
  show("Data");
  show("Structure");
  expect(screen.getByLabelText<HTMLInputElement>("Table name").value).toBe("people");
});
