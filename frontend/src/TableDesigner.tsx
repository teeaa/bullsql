import { LoaderCircle, Lock, Plus, Trash2 } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useId, useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Field } from "@/ConnectionDialog";
import { useApp } from "@/context";
import { Backend, type ColumnDef, type Connection, type ForeignKey, type IndexDef, type Tab, type TableDef, asTableDef, errorText } from "@/lib/api";
import { engines } from "@/lib/engines";

const actions = ["NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"];

function newTable(schema: string, engine: string): TableDef {
  const id: ColumnDef = { orig: "", name: "id", type: engines[engine].designer!.id, nullable: false, default: "", autoInc: true, locked: "" };
  return { schema, orig: "", name: "", columns: [id], primaryKey: ["id"], indexes: [], foreignKeys: [] };
}

/** Picks columns in the order they are clicked, which is their order in the key. */
function ColumnPicker({ label, options, value, onChange }: { label: string; options: string[]; value: string[]; onChange: (cols: string[]) => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" size="sm" className="w-full justify-start overflow-hidden font-normal" aria-label={`${label}: ${value.join(", ") || "none"}`}>
          <span className="truncate">{value.join(", ") || <span className="text-muted-foreground">Choose columns</span>}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-56">
        {options.map((name) => (
          <DropdownMenuCheckboxItem
            key={name}
            checked={value.includes(name)}
            onSelect={(e) => e.preventDefault()}
            onCheckedChange={(on) => onChange(on ? [...value, name] : value.filter((c) => c !== name))}
          >
            {name}
          </DropdownMenuCheckboxItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function Section({ title, onAdd, add, children }: { title: string; onAdd: () => void; add: string; children: ReactNode }) {
  return (
    <section className="mt-8">
      <h2 className="mb-2 text-base font-semibold">{title}</h2>
      {children}
      <Button variant="outline" size="sm" className="mt-2" onClick={onAdd}>
        <Plus /> {add}
      </Button>
    </section>
  );
}

const th = "pr-2 pb-1 text-left text-xs font-medium text-muted-foreground";
const td = "py-0.5 pr-2";

export function TableDesigner({ tab, connection, onApplied }: { tab: Tab; connection: Connection; onApplied: () => void }) {
  const { schemas, loadSchema, openQuery, updateTab } = useApp();
  const { engine } = connection;
  const { schemas: grouping, designer } = engines[engine];
  const [saved, setSaved] = useState<TableDef>();
  const [def, setDef] = useState<TableDef>();
  const [error, setError] = useState("");
  const [plan, setPlan] = useState<{ sql: string[]; dropped: string[]; error?: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const ids = { types: useId(), tables: useId() };

  const load = useCallback(async () => {
    try {
      const fresh = tab.table ? asTableDef(await Backend.TableDef(tab.connectionId, tab.schema, tab.table)) : newTable(tab.schema, engine);
      setSaved(fresh);
      setDef(fresh);
      setError("");
    } catch (e) {
      setError(errorText(e));
    }
  }, [tab.connectionId, tab.schema, tab.table, engine]);
  useEffect(() => void load(), [load]);

  if (!def || !saved)
    return error ? (
      <div className="p-4">
        <p role="alert" className="mb-3 whitespace-pre-wrap text-destructive select-text">
          {error}
        </p>
        <Button variant="outline" size="sm" onClick={load}>
          Try again
        </Button>
      </div>
    ) : (
      <p className="flex items-center gap-2 p-4 text-muted-foreground">
        <LoaderCircle className="size-4 animate-spin" /> Loading the structure…
      </p>
    );

  const names = def.columns.map((c) => c.name).filter(Boolean);
  const allTables = schemas[connection.id]?.schemas ?? [];
  const change = (part: Partial<TableDef>) => setDef({ ...def, ...part });
  const replace = <T,>(list: T[], i: number, part: Partial<T>) => list.with(i, { ...list[i], ...part });

  // Keys and indexes refer to columns by name, so they follow a rename or removal.
  const renameEverywhere = (from: string, to: string | null) => {
    const follow = (cols: string[]) => (to === null ? cols.filter((c) => c !== from) : cols.map((c) => (c === from ? to : c)));
    return {
      primaryKey: follow(def.primaryKey),
      indexes: def.indexes.map((x) => ({ ...x, columns: follow(x.columns) })).filter((x) => x.definition || x.columns.length > 0 || to !== null),
      foreignKeys: def.foreignKeys.filter((k) => to !== null || !k.columns.includes(from)).map((k) => ({ ...k, columns: follow(k.columns) })),
    };
  };
  const setColumn = (i: number, part: Partial<ColumnDef>) => {
    const before = def.columns[i].name;
    const unique = before !== "" && def.columns.filter((c) => c.name === before).length === 1;
    change({ ...(part.name !== undefined && unique ? renameEverywhere(before, part.name) : {}), columns: replace(def.columns, i, part) });
  };
  const setIndex = (i: number, part: Partial<IndexDef>) => change({ indexes: replace(def.indexes, i, part) });
  const setKey = (i: number, part: Partial<ForeignKey>) => change({ foreignKeys: replace(def.foreignKeys, i, part) });

  const review = async () => {
    setBusy(true);
    try {
      const sql = (await Backend.PlanTable(connection.id, def)) ?? [];
      if (sql.length === 0) toast("There is nothing to change.");
      else setPlan({ sql, dropped: saved.columns.filter((c) => c.orig && !def.columns.some((d) => d.orig === c.orig)).map((c) => c.orig) });
    } catch (e) {
      toast.error(errorText(e));
    }
    setBusy(false);
  };
  const apply = async () => {
    setBusy(true);
    try {
      await Backend.ApplyTable(connection.id, plan!.sql);
      toast.success(def.orig ? `Changed ${def.name}` : `Created ${def.name}`);
      setPlan(null);
      onApplied();
      loadSchema(connection.id);
      if (tab.table === def.name) await load();
      else updateTab(tab.id, { table: def.name }); // shows the new or renamed table
    } catch (e) {
      setPlan({ ...plan!, error: errorText(e) });
    }
    setBusy(false);
  };
  const script = plan ? plan.sql.join(";\n") + ";" : "";

  return (
    <div className="flex h-full flex-col">
      <div className="min-h-0 flex-1 overflow-auto p-4">
        <datalist id={ids.types}>{designer?.types.map((t) => <option key={t} value={t} />)}</datalist>
        <datalist id={ids.tables}>{(allTables.find((s) => s.name === tab.schema)?.tables ?? []).filter((t) => !t.view).map((t) => <option key={t.name} value={t.name} />)}</datalist>
        <Field label="Table name" className="max-w-80">
          {(id) => <Input id={id} autoFocus={!def.orig} autoCorrect="off" spellCheck={false} value={def.name} onChange={(e) => change({ name: e.target.value })} />}
        </Field>

        <Section title="Columns" add="Add column" onAdd={() => change({ columns: [...def.columns, { orig: "", name: "", type: designer!.text, nullable: true, default: "", autoInc: false, locked: "" }] })}>
          <table className="w-full max-w-5xl">
            <thead>
              <tr>
                <th className={th}>Name</th>
                <th className={th}>Type</th>
                <th className={th}>Default (SQL)</th>
                <th className={th}>Nullable</th>
                <th className={th}>Primary key</th>
                <th className={th}>Auto-increment</th>
                <td />
              </tr>
            </thead>
            <tbody>
              {def.columns.map((c, i) => {
                const label = c.name || `column ${i + 1}`;
                const locked = c.locked !== "";
                return (
                  <tr key={i} title={c.locked}>
                    <td className={td}>
                      <Input aria-label="Column name" className="h-7" autoCorrect="off" spellCheck={false} value={c.name} onChange={(e) => setColumn(i, { name: e.target.value })} />
                    </td>
                    <td className={td}>
                      <Input aria-label={`Type of ${label}`} className="h-7 font-mono text-[13px] md:text-[13px]" list={ids.types} autoCorrect="off" spellCheck={false} disabled={locked} value={c.type} onChange={(e) => setColumn(i, { type: e.target.value })} />
                    </td>
                    <td className={td}>
                      <Input aria-label={`Default of ${label}`} className="h-7 font-mono text-[13px] md:text-[13px]" autoCorrect="off" spellCheck={false} disabled={locked} value={c.default} onChange={(e) => setColumn(i, { default: e.target.value })} />
                    </td>
                    <td className={td}>
                      <Checkbox aria-label={`${label} is nullable`} disabled={locked || c.autoInc} checked={c.nullable && !c.autoInc} onCheckedChange={(on) => setColumn(i, { nullable: on === true })} />
                    </td>
                    <td className={td}>
                      <Checkbox
                        aria-label={`${label} is in the primary key`}
                        disabled={!c.name}
                        checked={def.primaryKey.includes(c.name)}
                        onCheckedChange={(on) =>
                          change({
                            primaryKey: on === true ? [...def.primaryKey, c.name] : def.primaryKey.filter((n) => n !== c.name),
                            columns: on === true && c.nullable ? replace(def.columns, i, { nullable: false }) : def.columns,
                          })
                        }
                      />
                    </td>
                    <td className={td}>
                      <Checkbox aria-label={`${label} is auto-increment`} disabled={locked} checked={c.autoInc} onCheckedChange={(on) => setColumn(i, { autoInc: on === true, ...(on === true && { default: "" }) })} />
                    </td>
                    <td className={`${td} flex items-center`}>
                      <Button variant="ghost" size="icon-sm" aria-label={`Remove ${label}`} title="Remove column" onClick={() => change({ ...(c.name ? renameEverywhere(c.name, null) : {}), columns: def.columns.toSpliced(i, 1) })}>
                        <Trash2 />
                      </Button>
                      {locked && <Lock aria-label={c.locked} className="size-3.5 text-muted-foreground" />}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </Section>

        <Section title="Indexes" add="Add index" onAdd={() => change({ indexes: [...def.indexes, { orig: "", name: "", unique: false, columns: [], definition: "", constraint: false }] })}>
          {def.indexes.length > 0 && (
            <table className="w-full max-w-3xl table-fixed">
              <thead>
                <tr>
                  <th className={th}>Name</th>
                  <th className={th}>Columns</th>
                  <th className={`${th} w-20`}>Unique</th>
                  <td className="w-10" />
                </tr>
              </thead>
              <tbody>
                {def.indexes.map((x, i) => (
                  <tr key={i}>
                    <td className={td}>
                      <Input aria-label="Index name" className="h-7" placeholder="Named automatically" disabled={!!x.definition || (x.constraint && designer?.unnamedConstraints)} value={x.name} onChange={(e) => setIndex(i, { name: e.target.value })} />
                    </td>
                    <td className={td}>
                      {x.definition ? (
                        <span className="block truncate font-mono text-xs text-muted-foreground" title={x.definition}>
                          {x.definition}
                        </span>
                      ) : (
                        <ColumnPicker label="Index columns" options={names} value={x.columns} onChange={(columns) => setIndex(i, { columns })} />
                      )}
                    </td>
                    <td className={td}>
                      <Checkbox aria-label="Unique" disabled={!!x.definition || x.constraint} checked={x.unique} onCheckedChange={(on) => setIndex(i, { unique: on === true })} />
                    </td>
                    <td className={td}>
                      <Button variant="ghost" size="icon-sm" aria-label={`Remove index ${x.name}`} title="Remove index" onClick={() => change({ indexes: def.indexes.toSpliced(i, 1) })}>
                        <Trash2 />
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Section>

        <Section
          title="Foreign keys"
          add="Add foreign key"
          onAdd={() => change({ foreignKeys: [...def.foreignKeys, { orig: "", name: "", columns: [], refSchema: grouping === "none" ? "" : tab.schema, refTable: "", refColumns: [], onUpdate: "NO ACTION", onDelete: "NO ACTION" }] })}
        >
          {def.foreignKeys.length > 0 && (
            <table className="w-full max-w-5xl table-fixed">
              <thead>
                <tr>
                  <th className={th}>Columns</th>
                  <th className={th}>Refers to table</th>
                  <th className={th}>Referenced columns</th>
                  <th className={th}>When deleted</th>
                  <th className={th}>When updated</th>
                  <td className="w-10" />
                </tr>
              </thead>
              <tbody>
                {def.foreignKeys.map((k, i) => {
                  const target = allTables.find((s) => s.name === (k.refSchema || tab.schema))?.tables.find((t) => t.name === k.refTable);
                  return (
                    <tr key={i} title={k.name}>
                      <td className={td}>
                        <ColumnPicker label="Foreign key columns" options={names} value={k.columns} onChange={(columns) => setKey(i, { columns })} />
                      </td>
                      <td className={td}>
                        <Input
                          aria-label="Referenced table"
                          className="h-7"
                          list={ids.tables}
                          value={k.refTable}
                          onChange={(e) => {
                            const table = allTables.find((s) => s.name === (k.refSchema || tab.schema))?.tables.find((t) => t.name === e.target.value);
                            setKey(i, { refTable: e.target.value, refColumns: table?.columns.filter((c) => c.pk).map((c) => c.name) ?? [] });
                          }}
                        />
                      </td>
                      <td className={td}>
                        <ColumnPicker label="Referenced columns" options={target?.columns.map((c) => c.name) ?? k.refColumns} value={k.refColumns} onChange={(refColumns) => setKey(i, { refColumns })} />
                      </td>
                      {(["onDelete", "onUpdate"] as const).map((when) => (
                        <td key={when} className={td}>
                          <Select value={k[when]} onValueChange={(value) => setKey(i, { [when]: value })}>
                            <SelectTrigger size="sm" className="w-full" aria-label={when === "onDelete" ? "When deleted" : "When updated"}>
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {actions.map((a) => (
                                <SelectItem key={a} value={a}>
                                  {a}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </td>
                      ))}
                      <td className={td}>
                        <Button variant="ghost" size="icon-sm" aria-label="Remove foreign key" title="Remove foreign key" onClick={() => change({ foreignKeys: def.foreignKeys.toSpliced(i, 1) })}>
                          <Trash2 />
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </Section>
      </div>

      <div className="flex shrink-0 justify-end gap-2 border-t p-2">
        <Button variant="outline" size="sm" disabled={def === saved || busy} onClick={() => setDef(saved)}>
          Discard changes
        </Button>
        <Button size="sm" disabled={busy || (!!def.orig && def === saved)} onClick={review}>
          Review SQL
        </Button>
      </div>

      <Dialog open={plan !== null} onOpenChange={(open) => !open && !busy && setPlan(null)}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{def.orig ? `Change ${def.orig}` : `Create ${def.name}`}</DialogTitle>
            <DialogDescription>This SQL will run on {connection.name}.</DialogDescription>
          </DialogHeader>
          {plan && plan.dropped.length > 0 && (
            <p className="rounded-md bg-destructive/10 p-2.5 text-destructive">
              This permanently deletes the data in {plan.dropped.length === 1 ? "column" : "columns"} {plan.dropped.join(", ")}.
            </p>
          )}
          <pre className="max-h-[45vh] overflow-auto rounded-md bg-muted p-3 text-[13px] whitespace-pre-wrap select-text">{script}</pre>
          {plan?.error && (
            <p role="alert" className="whitespace-pre-wrap text-destructive select-text">
              {plan.error}
            </p>
          )}
          <DialogFooter>
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => {
                openQuery(connection.id, script);
                setPlan(null);
              }}
            >
              Open in a query tab
            </Button>
            <Button variant={plan?.dropped.length ? "destructive" : "default"} disabled={busy} onClick={apply}>
              {def.orig ? "Change table" : "Create table"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
