import { fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Backend } from "@/lib/api";
import { ResultGrid } from "@/ResultGrid";
import { renderInApp, result } from "@/testing";

const setup = (rows: (string | null)[][] = [["1", "a"], ["2", null], ["3", ""], ["4", "d"]]) => {
  const onEdit = vi.fn();
  renderInApp(<ResultGrid result={result("r1", rows)} title="users" onEdit={onEdit} />);
  return { onEdit, grid: screen.getByRole("grid"), row: (i: number) => screen.getAllByRole("row")[i + 1] };
};
const copied = async () => {
  vi.mocked(Backend.CopyJSON).mockClear();
  fireEvent.click(screen.getByRole("button", { name: /^Copy/ }));
  await waitFor(() => expect(Backend.CopyJSON).toHaveBeenCalledOnce());
  return vi.mocked(Backend.CopyJSON).mock.calls[0].slice(1);
};

test("exports the chosen rows and columns, or everything", async () => {
  const { row } = setup();
  expect(await copied()).toEqual([[], []]);

  fireEvent.click(row(3));
  fireEvent.click(row(1), { shiftKey: true });
  expect(await copied()).toEqual([[1, 2, 3], []]);

  fireEvent.click(row(2), { metaKey: true });
  fireEvent.click(screen.getByRole("button", { name: "name" }));
  expect(await copied()).toEqual([[1, 3], [1]]);

  fireEvent.click(screen.getByRole("button", { name: /^Export/ }));
  await waitFor(() => expect(Backend.SaveCSV).toHaveBeenCalledWith("r1", "users", [1, 3], [1]));
});

test("selects with the keyboard", async () => {
  const { grid } = setup();
  fireEvent.keyDown(grid, { key: "ArrowDown" });
  fireEvent.keyDown(grid, { key: "ArrowDown" });
  fireEvent.keyDown(grid, { key: "ArrowDown", shiftKey: true });
  expect(await copied()).toEqual([[1, 2], []]);
  fireEvent.keyDown(grid, { key: "a", metaKey: true });
  expect(await copied()).toEqual([[0, 1, 2, 3], []]);
  fireEvent.keyDown(grid, { key: "Escape" });
  expect(await copied()).toEqual([[], []]);
});

test("shows NULL and empty text differently", () => {
  const { row } = setup();
  expect(row(1).textContent).toBe("22NULL"); // row number, id, name
  expect(row(2).textContent).toBe("33");
});

test("draws only the rows on screen", () => {
  setup(Array.from({ length: 5000 }, (_, i) => [String(i), "x"]));
  const drawn = screen.getAllByRole("row").length;
  expect(drawn).toBeGreaterThan(20);
  expect(drawn).toBeLessThan(100);
});

test("puts an edited row back in its place", async () => {
  const { grid, onEdit, row } = setup();
  vi.mocked(Backend.EditRow).mockResolvedValue([{ name: "id", type: "", value: "2", key: true, locked: "" }, { name: "name", type: "", value: null, key: false, locked: "" }]);
  vi.mocked(Backend.UpdateRow).mockResolvedValue(["2", "new"]);
  fireEvent.click(row(1));
  fireEvent.keyDown(grid, { key: "Enter" });
  fireEvent.change(await screen.findByRole("textbox", { name: "name" }), { target: { value: "new" } });
  fireEvent.click(screen.getByRole("button", { name: /^Commit/ }));
  await waitFor(() => expect(onEdit).toHaveBeenCalledOnce());
  expect(onEdit.mock.calls[0][0].rows).toEqual([["1", "a"], ["2", "new"], ["3", ""], ["4", "d"]]);
});
