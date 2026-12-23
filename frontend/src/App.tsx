import { Events } from "@wailsio/runtime";
import { Plus, Settings as SettingsIcon, SquareChevronRight, TableIcon, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { Toaster } from "@/components/ui/sonner";
import { AppContext, useDatabases } from "@/context";
import { Emphasis } from "@/Emphasis";
import { Backend, type Tab, colorFill, colors, defaultName, emphasis, errorText, nextName } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Mark } from "@/Mark";
import { QueryTab } from "@/QueryTab";
import { RenameInput } from "@/RenameInput";
import { SettingsDialog } from "@/SettingsDialog";
import { Sidebar } from "@/Sidebar";
import { tabKeys } from "@/tabKeys";
import { TableTab } from "@/TableTab";

interface Tabs {
  active: string;
  tabs: Tab[];
}

type Action =
  | { type: "load"; state: Tabs }
  | { type: "open"; tab: Tab; at?: number }
  | { type: "close"; id: string }
  | { type: "select"; id: string }
  | { type: "update"; id: string; change: Partial<Tab> };

/** Gives a query without a name the next free one. */
function named(tab: Tab, others: Tab[]) {
  return tab.kind === "query" && !tab.title ? { ...tab, title: nextName("Query", others.map((t) => t.title)) } : tab;
}

function reduce(state: Tabs, action: Action): Tabs {
  switch (action.type) {
    case "load":
      // Tabs saved by older versions have no names.
      return { ...action.state, tabs: action.state.tabs.reduce<Tab[]>((done, tab, i) => [...done, named(tab, [...done, ...action.state.tabs.slice(i)])], []) };
    case "open":
      return { active: action.tab.id, tabs: state.tabs.toSpliced(action.at ?? state.tabs.length, 0, named(action.tab, state.tabs)) };
    case "close": {
      const at = state.tabs.findIndex((t) => t.id === action.id);
      const tabs = state.tabs.filter((t) => t.id !== action.id);
      return { tabs, active: state.active === action.id ? (tabs[Math.min(at, tabs.length - 1)]?.id ?? "") : state.active };
    }
    case "select":
      return { ...state, active: action.id };
    case "update":
      return { ...state, tabs: state.tabs.map((t) => (t.id === action.id ? { ...t, ...action.change } : t)) };
  }
}

// Sends the newest tabs to Go, one call at a time, so edits cannot arrive out of order.
let waiting: Tabs | null = null;
let sending = false;
async function saveTabs(state: Tabs) {
  waiting = state;
  if (sending) return;
  sending = true;
  while (waiting) {
    const next: Tabs = waiting;
    waiting = null;
    await Backend.SaveTabs(next).catch((e) => toast.error(`Could not save your open queries: ${errorText(e)}`, { id: "save" }));
  }
  sending = false;
}

function tabTitle(tab: Tab) {
  if (tab.kind === "table") return tab.table || "New table";
  return tab.title;
}

export function App() {
  const [state, dispatch] = useReducer(reduce, { active: "", tabs: [] });
  const [loaded, setLoaded] = useState(false);
  const [renaming, setRenaming] = useState("");
  const [showSettings, setShowSettings] = useState(false);
  const { connections, reloadConnections, schemas, loadSchema, forgetSchema, settings, changeSettings, load } = useDatabases();
  const current = useRef({ state, connections, schemas });
  current.current = { state, connections, schemas };

  useEffect(() => {
    Promise.all([Backend.Tabs(), load()]).then(
      ([saved]) => {
        dispatch({ type: "load", state: { active: saved.active, tabs: saved.tabs ?? [] } });
        setLoaded(true);
      },
      (e) => toast.error(errorText(e), { duration: Infinity }),
    );
  }, [load]);
  useEffect(() => {
    if (loaded) void saveTabs(state);
  }, [state, loaded]);

  const open = useCallback((tab: Partial<Tab>) => {
    dispatch({ type: "open", tab: { id: crypto.randomUUID(), kind: "query", connectionId: "", title: "", sql: "", schema: "", table: "", ...tab } });
  }, []);
  const openQuery = useCallback((connectionId: string, sql = "") => open({ connectionId, sql }), [open]);
  const openTable = useCallback(
    (connectionId: string, schema: string, table: string) => {
      const same = current.current.state.tabs.find((t) => t.kind === "table" && table && t.connectionId === connectionId && t.schema === schema && t.table === table);
      if (same) dispatch({ type: "select", id: same.id });
      else open({ kind: "table", connectionId, schema, table });
    },
    [open],
  );
  const updateTab = useCallback((id: string, change: Partial<Tab>) => dispatch({ type: "update", id, change }), []);

  const close = useCallback((id: string) => {
    const { tabs } = current.current.state;
    const at = tabs.findIndex((t) => t.id === id);
    if (at < 0) return;
    const tab = tabs[at];
    dispatch({ type: "close", id });
    if (tab.kind === "query" && tab.sql.trim())
      toast(`Closed “${tabTitle(tab)}”`, { duration: 8000, action: { label: "Undo", onClick: () => dispatch({ type: "open", tab, at }) } });
  }, []);

  const newQuery = useCallback(() => {
    const { state, connections } = current.current;
    openQuery(state.tabs.find((t) => t.id === state.active)?.connectionId || connections.find((c) => !c.hidden)?.id || "");
  }, [openQuery]);

  useEffect(() => {
    const off = [
      Events.On("menu", ({ data }) => (data === "new-query" ? newQuery() : data === "settings" ? setShowSettings(true) : close(current.current.state.active))),
      Events.On("connection-used", () => void reloadConnections()),
      Events.On("error", ({ data }) => toast.error(data, { duration: Infinity, id: "save" })),
    ];
    return () => off.forEach((stop) => stop());
  }, [close, newQuery, reloadConnections]);

  // A tab starts working when it is first shown, so restoring many does not open many connections.
  const shown = useRef(new Set<string>());
  if (state.active) shown.current.add(state.active);

  // A new tab can open past the edge of the tab bar.
  useEffect(() => void document.getElementById(`tab-${state.active}`)?.scrollIntoView({ block: "nearest", inline: "nearest" }), [state.active]);

  const active = state.tabs.find((t) => t.id === state.active);
  const connection = connections.find((c) => c.id === active?.connectionId);
  const schema = connection && schemas[connection.id];
  const context = useMemo(
    () => ({ connections, settings, changeSettings, schemas, loadSchema, openQuery, openTable, updateTab }),
    [connections, settings, changeSettings, schemas, loadSchema, openQuery, openTable, updateTab],
  );

  return (
    <AppContext value={context}>
      <div className="flex h-full flex-col">
        <ResizablePanelGroup orientation="horizontal" className="min-h-0 flex-1">
          <ResizablePanel defaultSize={270} minSize={230} maxSize="50%">
            <Sidebar active={active} onChange={reloadConnections} onDisconnected={forgetSchema} />
          </ResizablePanel>
          <ResizableHandle aria-label="Resize the sidebar" />
          <ResizablePanel minSize={400}>
            <main className="flex h-full flex-col">
              <div className="flex h-9 shrink-0 items-stretch border-b bg-sidebar">
                <div role="tablist" aria-label="Open tabs" onKeyDown={tabKeys} className="flex min-w-0 overflow-x-auto [scrollbar-width:none]">
                  {state.tabs.map((tab) => {
                    const selected = tab.id === state.active;
                    const owner = connections.find((c) => c.id === tab.connectionId);
                    return (
                      <div
                        key={tab.id}
                        role="presentation"
                        className={cn("group flex max-w-56 min-w-28 shrink-0 items-center border-r", selected ? "bg-background font-medium" : "text-muted-foreground hover:bg-sidebar-accent hover:text-foreground")}
                        // The tabs of an emphasised connection stand out even when another one is open.
                        style={emphasis(owner) && (selected ? emphasis(owner) : { background: `color-mix(in oklab, ${colors[owner!.color]} 25%, var(--sidebar))`, color: "var(--foreground)" })}
                        onAuxClick={(e) => e.button === 1 && close(tab.id)}
                      >
                        {renaming === tab.id ? (
                          <RenameInput name={tab.title} className="mx-1.5" onDone={(title) => (updateTab(tab.id, { title }), setRenaming(""))} />
                        ) : (
                          <button
                            type="button"
                            role="tab"
                            id={`tab-${tab.id}`}
                            aria-selected={selected}
                            aria-controls={shown.current.has(tab.id) ? `panel-${tab.id}` : undefined}
                            tabIndex={selected ? 0 : -1}
                            title={[tabTitle(tab), owner?.name, tab.kind === "query" && "Double-click to rename"].filter(Boolean).join("\n")}
                            className="flex h-full min-w-0 flex-1 items-center gap-1.5 pr-1 pl-2.5 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                            onClick={() => dispatch({ type: "select", id: tab.id })}
                            onDoubleClick={() => tab.kind === "query" && setRenaming(tab.id)}
                            onKeyDown={(e) => e.key === "F2" && tab.kind === "query" && setRenaming(tab.id)}
                          >
                            <Mark connection={owner} icon={tab.kind === "table" ? TableIcon : SquareChevronRight} className={selected ? undefined : "text-foreground"} />
                            <span className="truncate">{tabTitle(tab)}</span>
                          </button>
                        )}
                        <button
                          type="button"
                          aria-label={`Close ${tabTitle(tab)}`}
                          tabIndex={selected ? 0 : -1}
                          className={cn("mr-1 flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-current/15", !selected && "opacity-0 group-hover:opacity-100")}
                          onClick={() => close(tab.id)}
                        >
                          <X className="size-3.5" />
                        </button>
                      </div>
                    );
                  })}
                </div>
                <Button variant="ghost" size="icon-sm" className="m-1" aria-label="New query" title="New query" onClick={newQuery}>
                  <Plus />
                </Button>
                <span className="flex-1" />
                <Button variant="ghost" size="icon-sm" className="m-1" aria-label="Settings" title="Settings" disabled={!loaded} onClick={() => setShowSettings(true)}>
                  <SettingsIcon />
                </Button>
              </div>
              <Emphasis connection={connection}>
                {state.tabs.map(
                  (tab) =>
                    shown.current.has(tab.id) && (
                      <div key={tab.id} role="tabpanel" id={`panel-${tab.id}`} aria-labelledby={`tab-${tab.id}`} className={cn("absolute inset-0", tab.id !== state.active && "invisible")}>
                        {tab.kind === "table" ? <TableTab tab={tab} /> : <QueryTab tab={tab} />}
                      </div>
                    ),
                )}
                {loaded && state.tabs.length === 0 && (
                  <div className="flex h-full flex-col items-center justify-center gap-3 text-muted-foreground">
                    {connections.length === 0 ? (
                      <p>Add a connection in the sidebar to start.</p>
                    ) : (
                      <>
                        <p>Open a table from the sidebar, or write a query.</p>
                        <Button variant="outline" onClick={newQuery}>
                          <Plus /> New query
                        </Button>
                      </>
                    )}
                  </div>
                )}
              </Emphasis>
            </main>
          </ResizablePanel>
        </ResizablePanelGroup>
        <footer className="flex h-6 shrink-0 items-center gap-3 border-t bg-sidebar px-3 text-xs" style={colorFill(connection)}>
          {connection ? (
            <>
              <span className="font-semibold">{connection.name}</span>
              {connection.name !== defaultName(connection) && <span className="truncate">{defaultName(connection)}</span>}
              <span className="flex-1" />
              <span role="status">{schema?.status === "loading" ? "Connecting…" : schema?.status === "error" ? "Connection failed" : schema ? "Connected" : ""}</span>
            </>
          ) : (
            <span className="text-muted-foreground">No connection</span>
          )}
        </footer>
      </div>
      {showSettings && loaded && <SettingsDialog settings={settings} onChange={changeSettings} onClose={() => setShowSettings(false)} />}
      <Toaster position="bottom-center" />
    </AppContext>
  );
}
