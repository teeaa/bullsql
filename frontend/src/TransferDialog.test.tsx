import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { expect, test, vi } from "vitest";
import { AppContext, type SchemaState } from "@/context";
import { Backend } from "@/lib/api";
import { connection, renderInApp, settings } from "@/testing";
import { TransferDialog } from "@/TransferDialog";

const button = (name: string) => screen.getByRole<HTMLButtonElement>("button", { name });

test("exports every table, or only the ticked ones", async () => {
  vi.mocked(Backend.Export).mockResolvedValue({ path: "/tmp/x.sql", notes: ["views: recent"] });
  renderInApp(<TransferDialog kind="export" connection={connection} schema="public" onClose={vi.fn()} />);
  expect(screen.queryByRole("checkbox", { name: "recent" })).toBeNull(); // a view
  fireEvent.click(button("Export…"));
  await screen.findByText("Saved to /tmp/x.sql");
  expect(screen.getByRole("status").textContent).toContain("Not included: views: recent");
  expect(Backend.Export).toHaveBeenLastCalledWith("c1", "prod", { schema: "public", tables: [], format: "sql", emptyAsNull: true });

  fireEvent.click(screen.getByRole("checkbox", { name: "users" }));
  fireEvent.click(button("Export…"));
  await waitFor(() => expect(Backend.Export).toHaveBeenLastCalledWith("c1", "users", { schema: "public", tables: ["users"], format: "sql", emptyAsNull: true }));
});

test("a CSV import needs a table that exists", async () => {
  const { app } = renderInApp(<TransferDialog kind="import" connection={connection} onClose={vi.fn()} />);
  expect(button("Import").disabled).toBe(true);
  fireEvent.change(screen.getByLabelText("File"), { target: { value: "/tmp/people.CSV" } });
  fireEvent.change(screen.getByLabelText("Table"), { target: { value: "nope" } });
  expect(button("Import").disabled).toBe(true);
  fireEvent.change(screen.getByLabelText("Table"), { target: { value: "users" } });
  fireEvent.click(screen.getByRole("checkbox", { name: "Store empty fields as NULL" }));

  vi.mocked(Backend.Import).mockRejectedValue(new Error("Nothing was imported."));
  fireEvent.click(button("Import"));
  await screen.findByText("Nothing was imported.");
  expect(Backend.Import).toHaveBeenCalledWith("c1", "/tmp/people.CSV", { schema: "public", tables: ["users"], format: "csv", emptyAsNull: false });
  expect(app.loadSchema).toHaveBeenCalledWith("c1"); // some engines keep what ran before the error
});

test("asks a server that is down only once", async () => {
  const loadSchema = vi.fn();
  let fail = () => {};
  const Page = () => {
    const [state, setState] = useState<SchemaState>();
    fail = () => setState({ status: "error", error: "connection refused" });
    const app = { connections: [connection], settings, changeSettings: vi.fn(), schemas: { c1: state }, loadSchema, openQuery: vi.fn(), openTable: vi.fn(), updateTab: vi.fn() };
    return (
      <AppContext value={app}>
        <TransferDialog kind="export" connection={connection} onClose={vi.fn()} />
      </AppContext>
    );
  };
  render(<Page />);
  act(() => fail());
  await screen.findByText("connection refused");
  act(() => fail());
  expect(loadSchema).toHaveBeenCalledExactlyOnceWith("c1");
});
