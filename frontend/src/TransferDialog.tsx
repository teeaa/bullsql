import { Events } from "@wailsio/runtime";
import { LoaderCircle } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Field } from "@/ConnectionDialog";
import { useApp } from "@/context";
import { Backend, type Connection, count, errorText } from "@/lib/api";
import { engines } from "@/lib/engines";
import { Mark } from "@/Mark";

export interface Transfer {
  kind: "export" | "import";
  connection: Connection;
  schema?: string;
  table?: string;
}

const everything = "*"; // Select items cannot have an empty value

export function TransferDialog({ kind, connection, schema: startSchema, table: startTable, onClose }: Transfer & { onClose: () => void }) {
  const { schemas, loadSchema } = useApp();
  const { label, json, schemas: grouping, exportHint, importHint } = engines[connection.engine];
  const state = schemas[connection.id];
  const list = state?.schemas ?? [];
  const importing = kind === "import";

  const [path, setPath] = useState("");
  const [chosenSchema, setSchema] = useState(startSchema ?? "");
  const [exportFormat, setFormat] = useState("sql");
  const [table, setTable] = useState(startTable ?? "");
  const [tables, setTables] = useState<ReadonlySet<string>>(new Set(startTable ? [startTable] : []));
  const [emptyAsNull, setEmptyAsNull] = useState(true);
  const [running, setRunning] = useState(false);
  const [done, setDone] = useState(0);
  const [outcome, setOutcome] = useState<{ error?: string; text?: string; notes?: string[] } | null>(null);
  const tableList = useId();
  const nullId = useId();
  const tablesLabel = useId();

  const opened = useRef(false);
  useEffect(() => {
    if (opened.current) return; // only once, or a server that is down would be asked forever
    opened.current = true;
    if (!state || state.status === "error") loadSchema(connection.id);
  }, [state, loadSchema, connection.id]);
  useEffect(() => Events.On("transfer", ({ data }) => setDone(data)), []);

  const format = json ? "json" : importing ? (/\.csv$/i.test(path) ? "csv" : "sql") : exportFormat;
  const single = format !== "sql"; // CSV and JSON hold one table
  const allowAll = grouping === "schemas" && !single && !importing;
  const schema = chosenSchema || (allowAll ? everything : (list.find((s) => s.name === "public" || s.name === connection.database) ?? list[0])?.name) || "";
  const options = (list.find((s) => s.name === schema)?.tables ?? []).filter((t) => !t.view);
  const pickSchema = grouping !== "none" && !(importing && format === "sql" && grouping === "schemas");
  const ready = (!importing || path !== "") && (!single || options.some((t) => t.name === table));

  const start = async () => {
    setRunning(true);
    setDone(0);
    setOutcome(null);
    const request = { schema: schema === everything ? "" : schema, tables: single ? [table] : [...tables], format, emptyAsNull };
    try {
      if (importing) {
        await Backend.Import(connection.id, path, request);
        setOutcome({ text: "The import is complete." });
        loadSchema(connection.id);
      } else {
        const { path: saved, notes } = await Backend.Export(connection.id, single ? table : tables.size === 1 ? [...tables][0] : connection.name, request);
        if (saved) setOutcome({ text: `Saved to ${saved}`, notes: notes ?? [] });
      }
    } catch (e) {
      setOutcome({ error: errorText(e) });
      if (importing) loadSchema(connection.id);
    }
    setRunning(false);
  };

  return (
    <Dialog open onOpenChange={(open) => !open && !running && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Mark connection={connection} className="size-5" />
            {importing ? `Import into ${connection.name}` : `Export from ${connection.name}`}
          </DialogTitle>
          <DialogDescription>
            {importing
              ? json
                ? `Reads a JSON file exported from ${label}, with one item per line.`
                : "Runs an SQL file, or adds the rows of a CSV file to an existing table."
              : json
                ? `Saves every item of a table as JSON. ${exportHint ?? ""}`
                : "SQL files hold the structure and rows of tables. CSV holds the rows of one table."}
          </DialogDescription>
        </DialogHeader>
        <fieldset disabled={running} className="grid gap-3">
          {importing && (
            <Field label="File">
              {(id) => (
                <div className="flex gap-2">
                  <Input id={id} value={path} onChange={(e) => setPath(e.target.value)} autoCorrect="off" spellCheck={false} />
                  <Button variant="outline" onClick={() => Backend.ChooseFile().then((p) => p && setPath(p), (e) => setOutcome({ error: errorText(e) }))}>
                    Choose file…
                  </Button>
                </div>
              )}
            </Field>
          )}
          {!importing && !json && (
            <Field label="Format">
              {(id) => (
                <Select value={exportFormat} onValueChange={setFormat} disabled={running}>
                  <SelectTrigger id={id} className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="sql">SQL</SelectItem>
                    <SelectItem value="csv">CSV</SelectItem>
                  </SelectContent>
                </Select>
              )}
            </Field>
          )}
          {pickSchema && (
            <Field label={grouping === "databases" ? "Database" : "Schema"}>
              {(id) => (
                <Select
                  value={schema}
                  disabled={running}
                  onValueChange={(value) => {
                    setSchema(value);
                    setTables(new Set());
                    setTable("");
                  }}
                >
                  <SelectTrigger id={id} className="w-full">
                    <SelectValue placeholder={state?.status === "loading" ? "Loading…" : ""} />
                  </SelectTrigger>
                  <SelectContent>
                    {allowAll && <SelectItem value={everything}>All schemas</SelectItem>}
                    {list.map((s) => (
                      <SelectItem key={s.name} value={s.name}>
                        {s.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </Field>
          )}
          {single && (
            <Field label="Table">
              {(id) => (
                <>
                  <Input id={id} list={tableList} value={table} autoCorrect="off" spellCheck={false} onChange={(e) => setTable(e.target.value)} />
                  <datalist id={tableList}>{options.map((t) => <option key={t.name} value={t.name} />)}</datalist>
                </>
              )}
            </Field>
          )}
          {!importing && !single && schema !== everything && options.length > 0 && (
            <div role="group" aria-labelledby={tablesLabel} className="grid gap-1.5">
              <span id={tablesLabel} className="font-medium">{tables.size === 0 ? "All tables" : `${tables.size} of ${count(options.length, "table")}`}</span>
              <div className="grid max-h-44 gap-1 overflow-auto rounded-md border p-2">
                {options.map((t) => (
                  <Label key={t.name} className="font-normal">
                    <Checkbox
                      checked={tables.has(t.name)}
                      onCheckedChange={(on) =>
                        setTables((old) => {
                          const next = new Set(old);
                          if (on === true) next.add(t.name);
                          else next.delete(t.name);
                          return next;
                        })
                      }
                    />
                    {t.name}
                  </Label>
                ))}
              </div>
              <p className="text-xs text-muted-foreground">Tick tables to export only those.</p>
            </div>
          )}
          {importing && format === "csv" && (
            <Label htmlFor={nullId} className="font-normal">
              <Checkbox id={nullId} checked={emptyAsNull} onCheckedChange={(on) => setEmptyAsNull(on === true)} />
              Store empty fields as NULL
            </Label>
          )}
          {importing && format !== "csv" && importHint && <p>{importHint}</p>}
        </fieldset>
        {state?.status === "error" && <p role="alert" className="whitespace-pre-wrap text-destructive select-text">{state.error}</p>}
        {outcome && (
          <div role="status" className="max-h-52 overflow-auto rounded-md bg-muted p-2.5 break-words whitespace-pre-wrap select-text">
            {outcome.error ? <p className="text-destructive">{outcome.error}</p> : <p>{outcome.text}</p>}
            {outcome.notes?.map((note) => (
              <p key={note} className="mt-1.5">
                Not included: {note}
              </p>
            ))}
          </div>
        )}
        <DialogFooter className="items-center">
          {running && (
            <span role="status" className="mr-auto flex items-center gap-2 text-muted-foreground tabular-nums">
              <LoaderCircle className="size-4 animate-spin" /> {done > 0 && count(done, importing && format === "sql" ? "statement" : "row")}
            </span>
          )}
          {running ? (
            <Button variant="outline" onClick={() => Backend.Cancel("transfer")}>
              Cancel
            </Button>
          ) : (
            <>
              <Button variant="outline" onClick={onClose}>
                Close
              </Button>
              <Button disabled={!ready} onClick={start}>
                {importing ? "Import" : "Export…"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
