import { useEffect, useMemo, useState } from "react";
import { Toaster } from "@/components/ui/sonner";
import { AppContext, useDatabases } from "@/context";
import { Emphasis } from "@/Emphasis";
import { QueryTab } from "@/QueryTab";
import { Backend, type Result, type Tab, asResult, errorText } from "@/lib/api";

const nothing = () => {};

/** The whole page of a window opened from a result: one query tab that starts with that result. */
export function ResultWindow({ params }: { params: URLSearchParams }) {
  const { connections, schemas, loadSchema, settings, changeSettings, load } = useDatabases();
  const [tab, setTab] = useState<Tab>({ id: params.get("tab")!, kind: "query", connectionId: params.get("connection")!, title: params.get("title")!, sql: "", schema: "", table: "" });
  const [result, setResult] = useState<Result>();
  const [error, setError] = useState("");
  useEffect(() => {
    Promise.all([Backend.Result(params.get("result")!), load()]).then(
      ([view]) => {
        const first = asResult(view);
        setTab((t) => ({ ...t, sql: first.statement }));
        setResult(first);
      },
      (e) => setError(errorText(e)),
    );
  }, [load, params]);
  const context = useMemo(
    () => ({ connections, schemas, loadSchema, settings, changeSettings, openQuery: nothing, openTable: nothing, updateTab: (_: string, change: Partial<Tab>) => setTab((t) => ({ ...t, ...change })) }),
    [connections, schemas, loadSchema, settings, changeSettings],
  );
  return (
    <AppContext value={context}>
      <main className="flex h-full flex-col">
        {result && (
          <Emphasis connection={connections.find((c) => c.id === tab.connectionId)}>
            <QueryTab tab={tab} initial={result} />
          </Emphasis>
        )}
        {error && <p role="alert" className="p-4 text-destructive">{error}</p>}
      </main>
      <Toaster position="bottom-center" />
    </AppContext>
  );
}
