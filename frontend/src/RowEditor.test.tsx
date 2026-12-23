import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Backend, type Field } from "@/lib/api";
import { RowEditor } from "@/RowEditor";

const fields: Field[] = [
  { name: "id", type: "INT", value: "7", key: true, locked: "" },
  { name: "name", type: "TEXT", value: "Ann", key: false, locked: "" },
  { name: "note", type: "TEXT", value: null, key: false, locked: "" },
  { name: "total", type: "INT", value: "3", key: false, locked: "Calculated" },
];
const setup = () => {
  const onSaved = vi.fn();
  render(<RowEditor resultId="r1" row={4} fields={fields} onClose={vi.fn()} onSaved={onSaved} onClosed={vi.fn()} />);
  return { onSaved, commit: () => screen.getByRole<HTMLButtonElement>("button", { name: /^Commit/ }) };
};
const type = (label: string, value: string) => fireEvent.change(screen.getByRole("textbox", { name: label }), { target: { value } });

test("commits only what changed, and keeps NULL and empty text apart", async () => {
  const { onSaved, commit } = setup();
  vi.mocked(Backend.UpdateRow).mockResolvedValue(["7", null, "", "3"]);
  expect(commit().disabled).toBe(true);

  fireEvent.click(screen.getByRole("checkbox", { name: "name is NULL" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "note is NULL" }));
  fireEvent.click(commit());
  await waitFor(() => expect(onSaved).toHaveBeenCalledWith(["7", null, "", "3"]));
  expect(Backend.UpdateRow).toHaveBeenCalledExactlyOnceWith("r1", 4, [{ column: 1, value: null }, { column: 2, value: "" }]);
});

test("typing the old value again is no change", () => {
  const { commit } = setup();
  type("name", "Bob");
  expect(commit().textContent).toContain("1 change");
  type("name", "Ann");
  expect(commit().disabled).toBe(true);
});

test("cannot edit locked columns", () => {
  setup();
  expect(screen.getByRole<HTMLTextAreaElement>("textbox", { name: "total" }).disabled).toBe(true);
});

test("a refused change stays in the form", async () => {
  const { onSaved, commit } = setup();
  vi.mocked(Backend.UpdateRow).mockRejectedValue(new Error("This row was changed"));
  type("name", "Bob");
  fireEvent.click(commit());
  expect((await screen.findByRole("alert")).textContent).toBe("This row was changed");
  expect(screen.getByRole<HTMLTextAreaElement>("textbox", { name: "name" }).value).toBe("Bob");
  expect(commit().disabled).toBe(false);
  expect(onSaved).not.toHaveBeenCalled();
});
