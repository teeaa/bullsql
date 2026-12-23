import { createContext, useCallback, useContext, useEffect, useState } from "react";
import { toast } from "sonner";
import { Backend, type Connection, type Schema, type Settings, type Tab, asSchemas, errorText } from "@/lib/api";

export type SchemaState = { status: "loading"; schemas?: Schema[] } | { status: "ready"; schemas: Schema[] } | { status: "error"; error: string; schemas?: undefined };

interface AppContext {
  connections: Connection[];
  settings: Settings;
  changeSettings: (change: Partial<Settings>) => void;
  schemas: Record<string, SchemaState | undefined>;
  loadSchema: (connectionId: string) => void;
  openQuery: (connectionId: string, sql?: string) => void;
  openTable: (connectionId: string, schema: string, table: string) => void; // an empty table name starts a new one
  updateTab: (id: string, change: Partial<Tab>) => void;
}

export const AppContext = createContext<AppContext>(null!);
export const useApp = () => useContext(AppContext);

/** What every window needs. Call `load` once, and show nothing that uses the settings before it is done. */
export function useDatabases() {
  const [connections, setConnections] = useState<Connection[]>([]);
  const [schemas, setSchemas] = useState<Record<string, SchemaState | undefined>>({});
  const [settings, setSettings] = useState<Settings>(null!);

  const reloadConnections = useCallback(async () => setConnections((await Backend.Connections()) ?? []), []);
  const load = useCallback(async () => {
    await Promise.all([reloadConnections(), Backend.Settings().then(setSettings)]);
  }, [reloadConnections]);
  const loadSchema = useCallback(async (id: string) => {
    setSchemas((s) => ({ ...s, [id]: { status: "loading", schemas: s[id]?.schemas } }));
    try {
      const list = asSchemas(await Backend.Schema(id));
      setSchemas((s) => ({ ...s, [id]: { status: "ready", schemas: list } }));
    } catch (e) {
      setSchemas((s) => ({ ...s, [id]: { status: "error", error: errorText(e) } }));
    }
  }, []);
  const changeSettings = useCallback(
    async (change: Partial<Settings>) => {
      const next = { ...settings, ...change };
      setSettings(next);
      try {
        await Backend.SaveSettings(next);
      } catch (e) {
        setSettings(settings);
        toast.error(`Could not save the settings: ${errorText(e)}`);
      }
    },
    [settings],
  );
  const forgetSchema = useCallback((id: string) => setSchemas((s) => ({ ...s, [id]: undefined })), []);

  const theme = settings?.theme;
  useEffect(() => {
    const system = matchMedia("(prefers-color-scheme: dark)");
    const apply = () => document.documentElement.classList.toggle("dark", theme === "dark" || (theme !== "light" && system.matches));
    apply();
    system.addEventListener("change", apply);
    return () => system.removeEventListener("change", apply);
  }, [theme]);
  const comfortable = settings?.density === "comfortable";
  useEffect(() => void document.documentElement.classList.toggle("comfortable", comfortable), [comfortable]);

  return { connections, reloadConnections, schemas, loadSchema, forgetSchema, settings, changeSettings, load };
}
