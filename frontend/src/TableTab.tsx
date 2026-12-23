import { ChevronLeft, ChevronRight, LoaderCircle, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useApp } from "@/context";
import { Backend, type Result, type Tab, asResult, errorText, summary } from "@/lib/api";
import { engines } from "@/lib/engines";
import { ResultGrid } from "@/ResultGrid";
import { StatusBar } from "@/StatusBar";
import { TableDesigner } from "@/TableDesigner";

export function TableTab({ tab }: { tab: Tab }) {
  const { connections, schemas } = useApp();
  const connection = connections.find((c) => c.id === tab.connectionId);
  const table = schemas[tab.connectionId]?.schemas?.find((s) => s.name === tab.schema)?.tables.find((t) => t.name === tab.table);
  const [version, setVersion] = useState(0); // reloads the rows after a change to the table
  const [view, setView] = useState(tab.table ? "data" : "structure");
  const [designed, setDesigned] = useState(!tab.table); // from then on the designer stays, with the changes not applied yet
  const engine = engines[connection?.engine ?? ""];
  const editable = engine?.designer && !table?.view;

  if (!connection) return <p className="p-4 text-muted-foreground">The connection of this tab was deleted.</p>;
  return (
    <Tabs value={view} onValueChange={(next) => (setView(next), next === "structure" && setDesigned(true))} className="h-full gap-0">
      {tab.table && editable && (
        <div className="flex h-10 shrink-0 items-center border-b px-2">
          <TabsList className="h-7!">
            <TabsTrigger value="data">Data</TabsTrigger>
            <TabsTrigger value="structure">Structure</TabsTrigger>
          </TabsList>
        </div>
      )}
      {tab.table && (
        <TabsContent value="data" forceMount className="min-h-0 data-[state=inactive]:hidden">
          <Data key={`${tab.schema}/${tab.table}/${version}`} tab={tab} paged={!engine.unpaged} />
        </TabsContent>
      )}
      {designed && editable && (
        <TabsContent value="structure" forceMount className="min-h-0 data-[state=inactive]:hidden">
          <TableDesigner key={`${tab.schema}/${tab.table}`} tab={tab} connection={connection} onApplied={() => setVersion((v) => v + 1)} />
        </TabsContent>
      )}
    </Tabs>
  );
}

function Data({ tab, paged }: { tab: Tab; paged: boolean }) {
  const { pageSize } = useApp().settings;
  const [query, setQuery] = useState({ page: 0, orderBy: "", desc: false });
  const [result, setResult] = useState<Result>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(true);
  const latest = useRef({ request: 0, id: "" });

  const load = useCallback(async () => {
    const request = ++latest.current.request;
    setBusy(true);
    const show = (id: string) => {
      if (latest.current.id) void Backend.ReleaseResults([latest.current.id]);
      latest.current.id = id;
    };
    try {
      const next = asResult(
        await Backend.Browse(tab.id, tab.connectionId, { schema: tab.schema, table: tab.table, orderBy: query.orderBy, desc: query.desc, limit: pageSize, offset: query.page * pageSize }),
      );
      if (request !== latest.current.request) return void Backend.ReleaseResults([next.id]);
      show(next.id);
      setResult(next);
      setError("");
    } catch (e) {
      if (request !== latest.current.request) return;
      setError(errorText(e));
    }
    setBusy(false);
  }, [tab.id, tab.connectionId, tab.schema, tab.table, query, pageSize]);

  useEffect(() => void load(), [load]);
  useEffect(
    () => () => {
      latest.current.request++;
      latest.current.id = "";
      void Backend.CloseTab(tab.id);
    },
    [tab.id],
  );

  const controls = (
    <>
      <Button variant="ghost" size="icon-sm" aria-label="Refresh" title="Refresh" onClick={load} disabled={busy}>
        {busy ? <LoaderCircle className="animate-spin" /> : <RefreshCw />}
      </Button>
      {paged && pageSize > 0 && (
        <>
          <Button variant="ghost" size="icon-sm" aria-label="Previous page" title="Previous page" disabled={busy || query.page === 0} onClick={() => setQuery((q) => ({ ...q, page: q.page - 1 }))}>
            <ChevronLeft />
          </Button>
          <span className="tabular-nums">Page {(query.page + 1).toLocaleString()}</span>
          <Button variant="ghost" size="icon-sm" aria-label="Next page" title="Next page" disabled={busy || !result?.truncated} onClick={() => setQuery((q) => ({ ...q, page: q.page + 1 }))}>
            <ChevronRight />
          </Button>
        </>
      )}
    </>
  );

  if (error)
    return (
      <div className="p-4">
        <p role="alert" className="mb-3 whitespace-pre-wrap text-destructive select-text">
          {error}
        </p>
        <Button variant="outline" size="sm" onClick={load} disabled={busy}>
          Try again
        </Button>
      </div>
    );
  if (!result)
    return (
      <p className="flex items-center gap-2 p-4 text-muted-foreground">
        <LoaderCircle className="size-4 animate-spin" /> Loading {tab.table}…
      </p>
    );
  return (
    <div className="flex h-full flex-col">
      <div className="min-h-0 flex-1">
        <ResultGrid
          key={result.id}
          result={result}
          title={tab.table}
          onEdit={setResult}
          firstRow={query.page * pageSize + 1}
          sort={query.orderBy ? { column: query.orderBy, desc: query.desc } : undefined}
          // First click sorts up, the second down, the third goes back to the default order.
          onSort={paged ? (column) => setQuery((q) => (q.orderBy !== column ? { page: 0, orderBy: column, desc: false } : q.desc ? { page: 0, orderBy: "", desc: false } : { page: 0, orderBy: column, desc: true })) : undefined}
        >
          {controls}
        </ResultGrid>
      </div>
      <StatusBar messages={[{ text: summary(result) }]} />
    </div>
  );
}
