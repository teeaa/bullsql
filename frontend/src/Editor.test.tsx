import { CompletionContext, type CompletionSource } from "@codemirror/autocomplete";
import { act, fireEvent, render } from "@testing-library/react";
import type { EditorView } from "codemirror";
import { createRef } from "react";
import { expect, test, vi } from "vitest";
import { Editor } from "@/Editor";

test("keeps the same editor while typing and when the connection changes", () => {
  const view = createRef<EditorView>();
  const onChange = vi.fn();
  const editor = (engine: string, initial: string) => <Editor engine={engine} schemas={[]} home="" font="" fontSize={13} syntaxTheme="default" wrap={false} initial={initial} viewRef={view} onChange={onChange} onRun={vi.fn()} />;
  const { rerender } = render(editor("postgres", "select 1"));
  const first = view.current!;
  const suggestions = () => first.state.languageDataAt("autocomplete", 0).length;
  expect(suggestions()).toBeGreaterThan(0); // the language is set from the start

  act(() => first.dispatch({ changes: { from: 8, insert: "2" } }));
  expect(onChange).toHaveBeenLastCalledWith("select 12");
  rerender(editor("postgres", "select 12")); // the tab hands back what was typed
  rerender(editor("mysql", "select 12"));
  expect(view.current).toBe(first);
  expect(first.state.doc.toString()).toBe("select 12");
  expect(suggestions()).toBeGreaterThan(0);
});

test("a right-click moves the cursor, but keeps a selection it is on", () => {
  const view = createRef<EditorView>();
  render(<Editor engine="postgres" schemas={[]} home="" font="" fontSize={13} syntaxTheme="default" wrap={false} initial="select 1; select 2" viewRef={view} onChange={vi.fn()} onRun={vi.fn()} />);
  const rightClick = (at: number) => {
    vi.spyOn(view.current!, "posAtCoords").mockReturnValue(at);
    fireEvent.contextMenu(view.current!.contentDOM);
    const { from, to } = view.current!.state.selection.main;
    return [from, to];
  };
  expect(rightClick(12)).toEqual([12, 12]);
  act(() => view.current!.dispatch({ selection: { anchor: 0, head: 9 } }));
  expect(rightClick(4)).toEqual([0, 9]);
  expect(rightClick(12)).toEqual([12, 12]);
});

test("suggests Redis commands at the start of a line only, or Enter would change what was typed", async () => {
  const view = createRef<EditorView>();
  render(<Editor engine="redis" schemas={[]} home="Keys" font="" fontSize={13} syntaxTheme="default" wrap={false} initial={"SET a ex\nex"} viewRef={view} onChange={vi.fn()} onRun={vi.fn()} />);
  const { state } = view.current!;
  const suggest = async (at: number) => {
    const found = await Promise.all(state.languageDataAt<CompletionSource>("autocomplete", at).map((source) => source(new CompletionContext(state, at, false))));
    return found.flatMap((f) => f?.options.map((o) => o.label) ?? []);
  };
  expect(await suggest(8)).toEqual([]);
  expect(await suggest(11)).toContain("EXISTS");
  expect(await suggest(11)).not.toContain("EXCEPT");
});
