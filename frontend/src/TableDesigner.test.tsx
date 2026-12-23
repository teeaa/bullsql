import { fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Backend, type ColumnDef, type TableDef } from "@/lib/api";
import { TableDesigner } from "@/TableDesigner";
import { connection, renderInApp, tab } from "@/testing";

const column = (name: string): ColumnDef => ({ orig: name, name, type: "text", nullable: false, default: "", autoInc: false, locked: "" });
const def: TableDef = {
  schema: "public", orig: "users", name: "users", columns: [column("id"), column("team")], primaryKey: ["id"],
  indexes: [{ orig: "ix", name: "ix", unique: false, columns: ["team", "id"], definition: "", constraint: false }, { orig: "ix2", name: "ix2", unique: false, columns: ["team"], definition: "", constraint: false }],
  foreignKeys: [{ orig: "fk", name: "fk", columns: ["team"], refSchema: "public", refTable: "teams", refColumns: ["id"], onUpdate: "NO ACTION", onDelete: "NO ACTION" }],
};
const setup = async () => {
  vi.mocked(Backend.TableDef).mockResolvedValue(def);
  vi.mocked(Backend.PlanTable).mockResolvedValue(["ALTER 1", "ALTER 2"]);
  const onApplied = vi.fn();
  const { app } = renderInApp(<TableDesigner tab={{ ...tab, kind: "table", schema: "public", table: "users" }} connection={connection} onApplied={onApplied} />);
  await screen.findByRole("heading", { name: "Columns" });
  return { app, onApplied };
};
const review = async () => {
  fireEvent.click(screen.getByRole("button", { name: "Review SQL" }));
  await screen.findByRole("dialog");
  return vi.mocked(Backend.PlanTable).mock.lastCall![1] as TableDef;
};

test("keys and indexes follow a renamed column", async () => {
  await setup();
  fireEvent.change(screen.getAllByRole("textbox", { name: "Column name" })[1], { target: { value: "group" } });
  const planned = await review();
  expect(planned.columns[1]).toMatchObject({ orig: "team", name: "group" });
  expect(planned.indexes.map((x) => x.columns)).toEqual([["group", "id"], ["group"]]);
  expect(planned.foreignKeys[0].columns).toEqual(["group"]);
  expect(screen.queryByText(/permanently deletes/)).toBeNull();
});

test("removing a column cleans up after it and warns about its data", async () => {
  await setup();
  fireEvent.click(screen.getByRole("button", { name: "Remove team" }));
  const planned = await review();
  expect(planned.indexes.map((x) => x.columns)).toEqual([["id"]]);
  expect(planned.foreignKeys).toEqual([]);
  expect(screen.getByText(/permanently deletes/).textContent).toContain("column team");
});

test("runs exactly the SQL that was shown", async () => {
  const { app, onApplied } = await setup();
  fireEvent.click(screen.getByRole("button", { name: "Remove team" }));
  await review();
  expect(Backend.ApplyTable).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog").textContent).toContain("ALTER 1;\nALTER 2;");

  vi.mocked(Backend.ApplyTable).mockRejectedValueOnce(new Error("table is locked"));
  fireEvent.click(screen.getByRole("button", { name: "Change table" }));
  expect((await screen.findByRole("alert")).textContent).toBe("table is locked");
  expect(onApplied).not.toHaveBeenCalled();

  fireEvent.click(screen.getByRole("button", { name: "Change table" }));
  await waitFor(() => expect(onApplied).toHaveBeenCalledOnce());
  expect(Backend.ApplyTable).toHaveBeenLastCalledWith("c1", ["ALTER 1", "ALTER 2"]);
  expect(app.loadSchema).toHaveBeenCalledWith("c1");
});
