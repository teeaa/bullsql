import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { ConnectionDialog } from "@/ConnectionDialog";
import { Backend, type Connection } from "@/lib/api";
import { connection } from "@/testing";

const setup = (initial: Partial<Connection>) => {
  const onSaved = vi.fn();
  render(<ConnectionDialog initial={initial} onClose={vi.fn()} onSaved={onSaved} />);
  return { onSaved, save: () => fireEvent.click(screen.getByRole("button", { name: "Save connection" })) };
};
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const saved = () => vi.mocked(Backend.SaveConnection).mock.lastCall!;

test("an untouched password stays as it is saved", async () => {
  vi.mocked(Backend.SaveConnection).mockResolvedValue(connection);
  const { onSaved, save } = setup(connection);
  save();
  await waitFor(() => expect(onSaved).toHaveBeenCalledWith(connection));
  expect(saved()).toEqual([connection, null]);

  type("Password", "secret");
  type("Password", "");
  save();
  await waitFor(() => expect(saved()[1]).toBe("")); // cleared on purpose
});

test("a name nobody chose follows the address", async () => {
  vi.mocked(Backend.SaveConnection).mockResolvedValue(connection);
  const { save } = setup({ ...connection, name: "ann@db/shop (psql)" });
  type("Host", "other");
  save();
  await waitFor(() => expect(saved()[0].name).toBe("ann@other/shop (psql)"));
});

test("shows why a connection fails", async () => {
  setup(connection);
  vi.mocked(Backend.TestConnection).mockRejectedValueOnce(new Error("connection refused"));
  fireEvent.click(screen.getByRole("button", { name: "Test connection" }));
  expect((await screen.findByRole("status")).textContent).toBe("connection refused");
  expect(Backend.SaveConnection).not.toHaveBeenCalled();
});

test("showing the saved password does not change it", async () => {
  vi.mocked(Backend.Password).mockResolvedValue("hunter2");
  vi.mocked(Backend.SaveConnection).mockResolvedValue(connection);
  const { save } = setup(connection);
  const input = screen.getByLabelText<HTMLInputElement>("Password");
  expect([input.type, input.value]).toEqual(["password", ""]);
  fireEvent.click(screen.getByRole("button", { name: "Show password" }));
  await waitFor(() => expect([input.type, input.value]).toEqual(["text", "hunter2"]));
  expect(Backend.Password).toHaveBeenCalledWith("c1");
  save();
  await waitFor(() => expect(saved()).toEqual([connection, null]));

  type("Password", "other");
  fireEvent.click(screen.getByRole("button", { name: "Hide password" }));
  await waitFor(() => expect([input.type, input.value]).toEqual(["password", "other"]));
});
