import { Events } from "@wailsio/runtime";
import type { EditorView } from "codemirror";
import { ChevronDown, LoaderCircle, Play, Plus, Square, X } from "lucide-react";
import { type CSSProperties, useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuShortcut, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useApp } from "@/context";
import { Editor } from "@/Editor";
import { formatCase, formatQuery } from "@/format";
import { Backend, type Result, type Tab, asResult, colorFill, count, errorText, nextName, rowLimits, summary } from "@/lib/api";
import { engines, homeSchema } from "@/lib/engines";
import { cn } from "@/lib/utils";
import { Mark } from "@/Mark";
import { RenameInput } from "@/RenameInput";
import { ResultGrid } from "@/ResultGrid";
import { type Message, StatusBar } from "@/StatusBar";
import { tabKeys } from "@/tabKeys";

interface Pane {
  key: string;
  label: string;
  result?: Result;
  messages: Message[];
  // The pane whose run opened this one. Running there again replaces both.
  openedBy?: string;
}
interface Question {
  risky: { text: string; risk: string }[];
  answer: (run: boolean) => void;
}

const mac = navigator.userAgent.includes("Mac");
const runKeys = mac ? "⌘↩" : "Ctrl+Enter";
const longRun = 10_000; // ms; the settings dialog mentions it
const changesSchema = /^\s*(create|alter|drop|rename)\b/i;
const newPane = (panes: Pane[], more: Partial<Pane> = {}): Pane => ({ key: crypto.randomUUID(), label: nextName("Result", panes.map((p) => p.label)), messages: [], ...more });

/** `initial` is the result a window of its own starts with. */
export function QueryTab({ tab, initial }: { tab: Tab; initial?: Result }) {
  const { connections, loadSchema, updateTab, schemas, settings } = useApp();
  const connection = connections.find((c) => c.id === tab.connectionId);
  const engine = connection?.engine ?? "";
  const queryHint = engines[engine]?.queryHint;
  const editor = useRef<EditorView>(null);
  const [chosenLimit, setLimit] = useState(0);
  const limit = settings.rowLimit && (chosenLimit || settings.rowLimit); // 0 means no limit
  const [panes, setPanes] = useState<Pane[]>(() => [newPane([], initial && { result: initial, messages: [{ text: summary(initial) }] })]);
  const [active, setActive] = useState(panes[0].key); // results go to this pane
  const [renaming, setRenaming] = useState("");
  const [progress, setProgress] = useState<{ at: number; of: number } | null>(null);
  const [question, setQuestion] = useState<Question | null>(null);
  const latest = useRef({ panes, active, open: true, running: false, cancelled: false });
  latest.current.panes = panes;
  latest.current.active = active;

  useEffect(() => {
    const now = latest.current;
    now.open = true;
    return () => {
      now.open = false;
      if (!initial) void Backend.CloseTab(tab.id); // Go does this when a window closes
    };
  }, [initial, tab.id]);

  // Every window gets these events, so the menu passes on which editor it was opened in.
  const menuData = JSON.stringify(tab.id); // quoted, or CSS could read an ID as a number
  useEffect(() => {
    /** Rewrites the selection, or the query under the cursor, or everything if there is none. */
    const rewrite = async (how: typeof formatQuery) => {
      const view = editor.current!;
      const { doc, selection } = view.state;
      let { from, to } = selection.main;
      const { empty } = selection.main;
      try {
        if (empty) {
          // Go needs some engine to split with, and there may be no connection yet.
          const statements = (await Backend.Statements(engine || "postgres", doc.toString(), 0, 0, true)) ?? [];
          if (view.state.doc !== doc) return; // changed in the meantime
          // The last statement may reach over empty lines to the end of the text.
          const here = statements.find((s) => from >= s.from && from <= s.from + doc.sliceString(s.from, s.to).trimEnd().length);
          [from, to] = here ? [here.from, here.from + here.text.length] : [0, doc.length];
        }
        const all = doc.sliceString(from, to);
        const text = all.trim(); // the space around it stays, as it separates it from other queries
        const insert = how(engine, text);
        const start = from + all.indexOf(text);
        view.dispatch({ changes: { from: start, to: start + text.length, insert }, selection: empty ? undefined : { anchor: start, head: start + insert.length }, scrollIntoView: true });
      } catch (e) {
        toast.error(errorText(e));
      }
    };
    const off = [
      Events.On("format-query", ({ data }) => void (data === menuData && rewrite(formatQuery))),
      Events.On("format-case", ({ data }) => void (data === menuData && rewrite(formatCase))),
    ];
    return () => off.forEach((stop) => stop());
  }, [engine, menuData]);

  const release = (closed: Pane[]) => void Backend.ReleaseResults(closed.flatMap((p) => p.result?.id ?? []));
  const change = (key: string, change: (p: Pane) => Partial<Pane>) => setPanes((all) => all.map((p) => (p.key === key ? { ...p, ...change(p) } : p)));

  const run = async (all: boolean) => {
    const now = latest.current;
    if (now.running || !editor.current) return;
    if (!connection) return void toast.error("Choose a connection for this query first.");
    const { doc, selection } = editor.current.state;
    const { from, to } = selection.main;
    const target = now.active;
    now.running = true;
    now.cancelled = false;
    let started = 0;
    let last = "";
    try {
      const statements = (await Backend.Statements(connection.engine, doc.toString(), from, to, all)) ?? [];
      if (statements.length === 0) return void toast("There is no statement to run here.");
      const risky = statements.filter((s) => s.risk);
      if (settings.confirmRisky && risky.length > 0) {
        const confirmed = await new Promise<boolean>((answer) => setQuestion({ risky, answer }));
        setQuestion(null);
        if (!confirmed) return;
      }
      release(now.panes.filter((p) => p.key === target || p.openedBy === target));
      setPanes((p) => p.filter((pane) => pane.openedBy !== target));
      change(target, () => ({ result: undefined, messages: [], openedBy: undefined }));
      const say = (message: Message) => {
        last = message.text;
        change(target, (p) => ({ messages: [...p.messages, message] }));
      };
      let grids = 0;
      started = Date.now();
      for (const [i, { text: statement }] of statements.entries()) {
        if (now.cancelled) {
          say({ statement, text: "Not run.", failed: true });
          break;
        }
        setProgress({ at: i + 1, of: statements.length });
        try {
          const result = asResult(await Backend.Run(tab.id, connection.id, statement, limit));
          if (!now.open || result.columns.length === 0) void Backend.ReleaseResults([result.id]);
          if (!now.open) return;
          const message = { statement, text: summary(result) };
          say(message);
          if (result.columns.length > 0) {
            if (grids++ === 0) change(target, () => ({ result }));
            else setPanes((p) => [...p, newPane(p, { result, messages: [message], openedBy: target })]);
          }
        } catch (e) {
          const rest = statements.length - i - 1;
          say({ statement, failed: true, text: errorText(e) + (rest > 0 ? `\n${count(rest, "later statement")} did not run.` : "") });
          break;
        }
      }
      if (statements.some((s) => changesSchema.test(s.text)) || !schemas[connection.id]) loadSchema(connection.id);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      now.running = false;
      setProgress(null);
      // Go checks the setting, and whether any window has the focus.
      if (started && now.open && !now.cancelled && Date.now() - started >= longRun) Backend.NotifyFinished(`${tab.title} finished`, last).catch((e) => toast.error(errorText(e)));
    }
  };

  const cancel = () => {
    latest.current.cancelled = true;
    void Backend.Cancel(tab.id);
  };

  const addPane = () => {
    const pane = newPane(panes);
    setPanes([...panes, pane]);
    setActive(pane.key);
  };
  const closePane = (pane: Pane) => {
    release([pane]);
    const at = panes.indexOf(pane);
    const rest = panes.filter((p) => p !== pane);
    setPanes(rest);
    if (active === pane.key) setActive(rest[Math.min(at, rest.length - 1)].key);
  };

  const shown = panes.find((p) => p.key === active) ?? panes[0];
  const paneId = `result-${tab.id}`;
  const { background, color } = colorFill(connection);

  return (
    <div className="flex h-full flex-col" style={{ "--custom-contextmenu-data": menuData } as CSSProperties}>
      <div className="flex h-10 shrink-0 items-center gap-2 border-b px-2">
        {progress ? (
          <Button size="sm" variant="outline" onClick={cancel}>
            <Square /> Cancel
          </Button>
        ) : (
          // The button has the colour of the database it is about to touch.
          <div className="flex" style={{ "--primary": background, "--primary-foreground": color } as CSSProperties}>
            <Button size="sm" className="rounded-r-none" onClick={() => run(false)} title={runKeys}>
              <Play /> Run
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button size="sm" className="rounded-l-none border-l-primary-foreground/25 px-1" aria-label="More ways to run">
                  <ChevronDown />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="w-72">
                <DropdownMenuItem onSelect={() => run(false)}>
                  Run selection or current query <DropdownMenuShortcut>{runKeys}</DropdownMenuShortcut>
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => run(true)}>
                  Run all queries <DropdownMenuShortcut>{mac ? "⇧⌘↩" : "Ctrl+Shift+Enter"}</DropdownMenuShortcut>
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        )}
        <Select value={tab.connectionId} onValueChange={(connectionId) => updateTab(tab.id, { connectionId })} disabled={progress !== null}>
          <SelectTrigger size="sm" aria-label="Connection" className="max-w-56">
            <Mark connection={connection} />
            <SelectValue placeholder="Choose a connection" />
          </SelectTrigger>
          <SelectContent>
            {connections.map((c) => (
              <SelectItem key={c.id} value={c.id}>
                {c.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {limit > 0 && (
          <Select value={String(limit)} onValueChange={(n) => setLimit(Number(n))}>
            <SelectTrigger size="sm" aria-label="Row limit">
              <SelectValue>{limit.toLocaleString()} rows at most</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {rowLimits.map((n) => (
                <SelectItem key={n} value={String(n)}>
                  {n.toLocaleString()} rows at most
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
        {progress && (
          <span role="status" className="flex items-center gap-1.5 text-muted-foreground">
            <LoaderCircle className="size-3.5 animate-spin" /> {progress.of > 1 ? `Running ${progress.at} of ${progress.of}` : "Running"}
          </span>
        )}
        {queryHint && !progress && <span className="truncate text-xs text-muted-foreground">{queryHint}</span>}
      </div>
      <ResizablePanelGroup orientation="vertical" className="min-h-0 flex-1">
        <ResizablePanel defaultSize={initial ? "25%" : "45%"} minSize={80}>
          <Editor
            engine={engine}
            schemas={schemas[tab.connectionId]?.schemas ?? []}
            home={homeSchema(connection)}
            font={settings.font}
            fontSize={settings.fontSize}
            syntaxTheme={settings.syntaxTheme}
            wrap={settings.wrapLines}
            initial={tab.sql}
            viewRef={editor}
            onChange={(sql) => {
              updateTab(tab.id, { sql });
              if (connection && !schemas[connection.id]) loadSchema(connection.id); // for suggestions
            }}
            onRun={run}
          />
        </ResizablePanel>
        <ResizableHandle aria-label="Resize the results" />
        <ResizablePanel minSize={80}>
          <div className="flex h-full flex-col">
            <div className="flex h-9 shrink-0 items-center border-b bg-sidebar">
              <div role="tablist" aria-label="Results" onKeyDown={tabKeys} className="flex h-full min-w-0 items-center overflow-x-auto [scrollbar-width:none]">
                {panes.map((pane) => (
                  <div key={pane.key} role="presentation" className="flex h-full shrink-0 items-center">
                    {renaming === pane.key ? (
                      <RenameInput
                        name={pane.label}
                        className="mx-1"
                        onDone={(label) => {
                          // A pane someone named is there to stay.
                          if (label !== pane.label) change(pane.key, () => ({ label, openedBy: undefined }));
                          setRenaming("");
                        }}
                      />
                    ) : (
                      <button
                        type="button"
                        role="tab"
                        aria-selected={shown === pane}
                        aria-controls={shown === pane ? paneId : undefined}
                        tabIndex={shown === pane ? 0 : -1}
                        title={[pane.result?.statement, "Double-click to rename"].filter(Boolean).join("\n\n")}
                        className={cn(
                          "flex h-full max-w-56 items-center px-2.5 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
                          shown === pane ? "font-medium shadow-[inset_0_-2px_0] shadow-foreground" : "text-muted-foreground hover:text-foreground",
                        )}
                        onClick={() => setActive(pane.key)}
                        onDoubleClick={() => setRenaming(pane.key)}
                        onKeyDown={(e) => e.key === "F2" && setRenaming(pane.key)}
                      >
                        <span className="truncate">{pane.label}</span>
                      </button>
                    )}
                    {panes.length > 1 && (
                      <button type="button" aria-label={`Close ${pane.label}`} disabled={progress !== null} tabIndex={shown === pane ? 0 : -1} className="mr-1 flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50" onClick={() => closePane(pane)}>
                        <X className="size-3.5" />
                      </button>
                    )}
                  </div>
                ))}
              </div>
              <Button variant="ghost" size="icon-xs" className="mx-1" aria-label="New result tab" title="New result tab. Queries put their result in the selected tab." onClick={addPane}>
                <Plus />
              </Button>
            </div>
            <div role="tabpanel" id={paneId} aria-label={shown.label} className="flex min-h-0 flex-1 flex-col">
              {shown.result && (
                <div className="min-h-0 flex-1">
                  <ResultGrid key={shown.result.id} result={shown.result} title={`${tab.title} ${shown.label}`} onEdit={(result) => change(shown.key, () => ({ result }))} />
                </div>
              )}
              {!shown.result && !progress && shown.messages.length === 0 && <p className="m-auto text-muted-foreground">Press {runKeys} to run the query under the cursor.</p>}
              <StatusBar messages={shown.messages} fill={!shown.result} />
            </div>
          </div>
        </ResizablePanel>
      </ResizablePanelGroup>
      {question && (
        <AlertDialog open onOpenChange={(open) => !open && question.answer(false)}>
          <AlertDialogContent className="data-[size=default]:sm:max-w-md" onCloseAutoFocus={() => editor.current?.focus()}>
            <AlertDialogHeader>
              <AlertDialogTitle>Run this on “{connection?.name}”?</AlertDialogTitle>
            </AlertDialogHeader>
            <AlertDialogDescription asChild>
              <ul className="grid max-h-64 gap-3 overflow-auto">
                {question.risky.map(({ text, risk }, i) => (
                  <li key={i} className="grid gap-1">
                    <p className="font-medium text-destructive">{risk}</p>
                    <pre className="max-h-32 overflow-auto rounded-md bg-muted p-2 text-[13px] whitespace-pre-wrap text-foreground select-text">{text}</pre>
                  </li>
                ))}
              </ul>
            </AlertDialogDescription>
            <p className="text-xs text-muted-foreground">You can turn this warning off in Settings.</p>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction variant="destructive" onClick={() => question.answer(true)}>
                Run anyway
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </div>
  );
}
