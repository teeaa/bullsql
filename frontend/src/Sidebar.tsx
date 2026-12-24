import { ArrowUpDown, ChevronRight, Columns3, Ellipsis, Eye, EyeOff, Folder, KeyRound, LoaderCircle, Plus, Search, TableIcon } from "lucide-react";
import { type ComponentProps, type ReactNode, useDeferredValue, useState } from "react";
import { toast } from "sonner";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { ColorPicker, ConnectionDialog } from "@/ConnectionDialog";
import { useApp } from "@/context";
import { Backend, type Connection, type Schema, type Tab, type Table, address, emphasis, errorText } from "@/lib/api";
import { engines, homeSchema, quoteName } from "@/lib/engines";
import { cn } from "@/lib/utils";
import { Mark } from "@/Mark";
import { type Transfer, TransferDialog } from "@/TransferDialog";

const row = "flex h-6 w-full items-center gap-1 rounded-sm pr-1 text-left outline-none hover:bg-sidebar-accent focus-visible:ring-2 focus-visible:ring-ring";

const sorts = { user: "Manual order", created: "Date added", used: "Last used" };

/** Pixels that grow with the spacing setting. */
const px = (n: number) => `calc(var(--spacing) * ${n / 4})`;

/** A row that opens to show its children. */
function Branch({ label, icon, className, depth, open, onToggle, menu, children, ...header }: { label: ReactNode; icon: ReactNode; depth: number; open: boolean; onToggle: () => void; menu?: ReactNode; children: ReactNode } & Omit<ComponentProps<"div">, "onToggle">) {
  return (
    <>
      <div className="group relative flex items-center" {...header}>
        <button type="button" aria-expanded={open} className={cn(row, className)} style={{ paddingLeft: px(depth * 16 + 4) }} onClick={onToggle}>
          <ChevronRight className={cn("size-3.5 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
          {icon}
          <span className="min-w-0 flex-1 truncate">{label}</span>
        </button>
        {menu}
      </div>
      {open && children}
    </>
  );
}

function RowMenu({ label, children }: { label: string; children: ReactNode }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button type="button" data-menu aria-label={`Actions for ${label}`} className="absolute right-0 flex size-6 items-center justify-center rounded-md bg-sidebar-accent opacity-0 group-hover:opacity-100 hover:bg-muted focus-visible:opacity-100 data-[state=open]:opacity-100">
          <Ellipsis className="size-4" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-64">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

interface Props {
  active?: Tab; // the open tab, whose table is highlighted
  onChange: () => Promise<void>;
  onDisconnected: (id: string) => void;
}

export function Sidebar({ active, onChange, onDisconnected }: Props) {
  const { connections, settings, changeSettings, schemas, loadSchema, openQuery, openTable } = useApp();
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const [search, setSearch] = useState("");
  const filter = useDeferredValue(search.trim().toLowerCase());
  const [byColumn, setByColumn] = useState(false);
  const matches = ({ name }: { name: string }) => name.toLowerCase().includes(filter);
  const matchingColumns = (t: Table) => (byColumn && filter ? t.columns.filter(matches) : []);
  const [editing, setEditing] = useState<Partial<Connection> | null>(null);
  const [deleting, setDeleting] = useState<Connection | null>(null);
  const [transfer, setTransfer] = useState<Transfer | null>(null);

  const toggle = (key: string) =>
    setOpen((o) => {
      const next = new Set(o);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  const showHidden = open.has("hidden");
  const toggleConnection = (c: Connection) => {
    if (!open.has(c.id) && schemas[c.id]?.status !== "ready") loadSchema(c.id);
    toggle(c.id);
  };
  const filterBy = (text: string) => {
    setSearch(text);
    // Finding a table in every connection takes the tables of every connection in view.
    if (text.trim()) for (const c of connections) if ((!c.hidden || showHidden) && !schemas[c.id]) loadSchema(c.id);
  };
  const attempt = (work: Promise<unknown>) => work.catch((e) => toast.error(errorText(e)));
  const setLook = (c: Connection, change: Partial<Connection>) => attempt(Backend.SaveConnection({ ...c, ...change }, null).then(onChange));
  const clone = (c: Connection) =>
    attempt(Backend.Password(c.id).then((password) => Backend.SaveConnection({ ...c, id: "", name: `${c.name} copy`, lastUsed: 0 }, password)).then(onChange));

  const sort = settings?.connectionSort; // the settings load after the first render
  const comfortable = settings?.density === "comfortable";
  const ordered =
    sort === "created" ? connections.toSorted((a, b) => a.created - b.created) : sort === "used" ? connections.toSorted((a, b) => b.lastUsed - a.lastUsed) : connections;
  // While filtering, a connection stays only if something in it matches, or if that is not known yet.
  const listed = ordered
    .map((c) => ({
      c,
      found: schemas[c.id]?.schemas?.map((s) => ({ ...s, tables: filter ? s.tables.filter((t) => matches(t) || matchingColumns(t).length > 0) : s.tables })),
    }))
    .filter(({ found }) => !filter || !found || found.some((s) => s.tables.length > 0));
  const visible = listed.filter(({ c }) => !c.hidden);
  const hidden = listed.filter(({ c }) => c.hidden);
  const [drag, setDrag] = useState<{ id: string; over: string; after: boolean } | null>(null);
  const move = (id: string, target: string, after: boolean) => {
    if (id === target) return;
    const ids = connections.map((c) => c.id).filter((other) => other !== id);
    ids.splice(ids.indexOf(target) + (after ? 1 : 0), 0, id);
    attempt(Backend.OrderConnections(ids).then(onChange));
  };

  const disconnect = (id: string) => {
    setOpen((o) => new Set([...o].filter((key) => key !== id)));
    onDisconnected(id);
  };

  const tableRow = (c: Connection, schema: string, t: Table, depth: number) => {
    const key = `${c.id}/${schema}/${t.name}`;
    const columns = open.has(key) ? t.columns : matchingColumns(t);
    const current = active?.kind === "table" && active.connectionId === c.id && active.schema === schema && active.table === t.name;
    return (
      <div key={key} className="[contain-intrinsic-size:auto_calc(var(--spacing)*6)] [content-visibility:auto]">
        <div className="group relative flex items-center">
          <button type="button" aria-label={`Columns of ${t.name}`} aria-expanded={open.has(key)} className="absolute z-10 flex h-6 w-5 items-center justify-center rounded-sm hover:bg-muted" style={{ left: px(depth * 16 + 1) }} onClick={() => toggle(key)}>
            <ChevronRight className={cn("size-3.5 text-muted-foreground transition-transform", open.has(key) && "rotate-90")} />
          </button>
          <button type="button" aria-current={current || undefined} className={cn(row, current && "bg-sidebar-accent font-medium")} style={{ paddingLeft: px(depth * 16 + 22) }} title={t.name} onClick={() => openTable(c.id, schema, t.name)}>
            {t.view ? <Eye aria-label="View" className="size-4 shrink-0 text-muted-foreground" /> : <TableIcon className="size-4 shrink-0 text-muted-foreground" />}
            <span className="truncate">{t.name}</span>
          </button>
          <RowMenu label={t.name}>
            <DropdownMenuItem onSelect={() => openTable(c.id, schema, t.name)}>Open</DropdownMenuItem>
            <DropdownMenuItem
              onSelect={() => openQuery(c.id, engines[c.engine].query?.(t.name) ?? `SELECT * FROM ${engines[c.engine].schemas === "none" ? "" : quoteName(c.engine, schema) + "."}${quoteName(c.engine, t.name)};`)}
            >
              Query this table
            </DropdownMenuItem>
            {!t.view && !engines[c.engine].noTransfer && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={() => setTransfer({ kind: "export", connection: c, schema, table: t.name })}>Export…</DropdownMenuItem>
                <DropdownMenuItem onSelect={() => setTransfer({ kind: "import", connection: c, schema, table: t.name })}>Import into this table…</DropdownMenuItem>
              </>
            )}
          </RowMenu>
        </div>
        {columns.map((col) => (
          <div key={col.name} className="flex h-6 items-center gap-1.5 truncate pr-2 text-xs" style={{ paddingLeft: px(depth * 16 + 42) }} title={`${col.name} ${col.type}`}>
            <span className="truncate select-text">{col.name}</span>
            {col.pk && <KeyRound aria-label="Primary key" className="size-3 shrink-0 text-muted-foreground" />}
            <span className="truncate text-muted-foreground">{col.type}</span>
          </div>
        ))}
      </div>
    );
  };

  const contents = (c: Connection, found?: Schema[]) => {
    const state = schemas[c.id];
    if (state?.status === "error")
      return (
        <div className="py-1 pr-2 pl-6 text-xs">
          <p role="alert" className="break-words text-destructive select-text">{state.error}</p>
          <Button variant="link" size="xs" className="px-0" onClick={() => loadSchema(c.id)}>
            Try again
          </Button>
        </div>
      );
    if (!found) return <p className="flex items-center gap-1.5 py-1 pl-6 text-xs text-muted-foreground"><LoaderCircle className="size-3 animate-spin" /> Connecting…</p>;
    if (engines[c.engine].schemas === "none") {
      const [only] = found;
      return only.tables.length > 0 ? only.tables.map((t) => tableRow(c, only.name, t, 1)) : <p className="py-1 pl-6 text-xs text-muted-foreground">No tables yet</p>;
    }
    return found
      .filter((s) => !filter || s.tables.length > 0)
      .map((s) => {
        const key = `${c.id}/${s.name}`;
        // A single schema is open from the start, so its key means "closed".
        const isOpen = !!filter || open.has(key) !== (found.length === 1);
        return (
          <Branch key={key} depth={1} open={isOpen} onToggle={() => toggle(key)} label={s.name} icon={<Folder className="size-4 shrink-0 text-muted-foreground" />}>
            {s.tables.length > 0 ? s.tables.map((t) => tableRow(c, s.name, t, 2)) : <p className="py-1 pl-14 text-xs text-muted-foreground">No tables yet</p>}
          </Branch>
        );
      });
  };

  const rows = (group: typeof listed) =>
    group.map(({ c, found }, i) => (
      <section
        key={c.id}
        aria-label={c.name}
        className={cn("mb-0.5", drag?.id === c.id && "opacity-50", drag?.over === c.id && drag.id !== c.id && (drag.after ? "shadow-[0_2px_var(--ring)]" : "shadow-[0_-2px_var(--ring)]"))}
        onDragOver={(e) => {
          if (!drag || !group.some((other) => other.c.id === drag.id)) return;
          const box = e.currentTarget.getBoundingClientRect();
          const after = e.clientY > box.top + box.height / 2;
          if (drag.over !== c.id || drag.after !== after) setDrag({ ...drag, over: c.id, after });
        }}
        onContextMenu={(e) => {
          // Right-click opens the same menu as the button in the row.
          const button = (e.target as Element).closest(".group")?.querySelector("[data-menu]");
          if (!button) return;
          e.preventDefault();
          button.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
        }}
      >
        <Branch
          depth={0}
          open={open.has(c.id) || (!!filter && !!schemas[c.id])}
          draggable={sort === "user"}
          onDragStart={(e) => {
            e.dataTransfer.effectAllowed = "move";
            e.dataTransfer.setData("application/x-bullsql-connection", c.id); // not text, or the editor would take it
            setDrag({ id: c.id, over: c.id, after: false });
          }}
          onDragEnd={() => setDrag(null)}
          onToggle={() => toggleConnection(c)}
          icon={<Mark connection={c} />}
          className={cn(comfortable && "h-auto py-1")}
          label={
            comfortable ? (
              <span className="flex items-center gap-2">
                <span className="grid min-w-0 flex-1 justify-items-start">
                  <span className={cn("max-w-full truncate font-medium", emphasis(c) && "rounded-sm px-1.5")} style={emphasis(c)}>{c.name}</span>
                  <span className="max-w-full truncate text-xs text-muted-foreground">{address(c)}</span>
                </span>
                {/* Makes room for the menu button, which shows in the same place. */}
                <span className="pr-1 text-xs text-muted-foreground group-hover:invisible group-has-[[data-menu]:focus-visible]:invisible group-has-[[data-menu][data-state=open]]:invisible" title={engines[c.engine]?.label}>
                  {engines[c.engine]?.short}
                </span>
              </span>
            ) : (
              <span className={cn("font-medium", emphasis(c) && "rounded-sm px-1.5 py-0.5")} style={emphasis(c)} title={engines[c.engine]?.label}>{c.name}</span>
            )
          }
          menu={
            <RowMenu label={c.name}>
              <div className="px-1.5 py-1">
                <ColorPicker value={c} onChange={(change) => setLook(c, change)} />
              </div>
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={() => openQuery(c.id)}>New query</DropdownMenuItem>
              {engines[c.engine].designer && (
                <DropdownMenuItem
                  onSelect={() => {
                    const names = schemas[c.id]?.schemas?.map((s) => s.name) ?? [];
                    const home = homeSchema(c);
                    openTable(c.id, names.includes(home) ? home : (names[0] ?? home), "");
                  }}
                >
                  New table
                </DropdownMenuItem>
              )}
              {!engines[c.engine].noTransfer && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem onSelect={() => setTransfer({ kind: "export", connection: c })}>Export…</DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => setTransfer({ kind: "import", connection: c })}>Import…</DropdownMenuItem>
                </>
              )}
              {sort === "user" && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem disabled={i === 0} onSelect={() => move(c.id, group[i - 1].c.id, false)}>Move up</DropdownMenuItem>
                  <DropdownMenuItem disabled={i === group.length - 1} onSelect={() => move(c.id, group[i + 1].c.id, true)}>Move down</DropdownMenuItem>
                </>
              )}
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={() => loadSchema(c.id)}>Refresh</DropdownMenuItem>
              <DropdownMenuItem disabled={!schemas[c.id]} onSelect={() => attempt(Backend.Disconnect(c.id).then(() => disconnect(c.id)))}>
                Disconnect
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setEditing(c)}>Edit connection…</DropdownMenuItem>
              <DropdownMenuItem onSelect={() => clone(c)}>Clone connection</DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setLook(c, { hidden: !c.hidden })}>{c.hidden ? "Unhide" : "Hide"} connection</DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => setDeleting(c)}>
                Delete connection…
              </DropdownMenuItem>
            </RowMenu>
          }
        >
          <div className="pb-1">{contents(c, found)}</div>
        </Branch>
      </section>
    ));

  return (
    <aside className="flex h-full flex-col bg-sidebar">
      <div className="flex h-9 shrink-0 items-center gap-1 border-b pr-1 pl-2">
        <div className="relative mr-1 min-w-0 flex-1">
          <Search aria-hidden className="absolute inset-y-0 left-2 my-auto size-3.5 text-muted-foreground" />
          <Input aria-label={byColumn ? "Filter tables and columns" : "Filter tables"} placeholder={byColumn ? "Filter tables and columns" : "Filter tables"} className="h-7 bg-background pl-7 text-ellipsis" value={search} onChange={(e) => filterBy(e.target.value)} onKeyDown={(e) => e.key === "Escape" && filterBy("")} />
        </div>
        <Button variant={byColumn ? "secondary" : "ghost"} size="icon-sm" aria-label="Also match columns" title="Also match columns" aria-pressed={byColumn} onClick={() => setByColumn(!byColumn)}>
          <Columns3 />
        </Button>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label="Sort connections" title="Sort connections">
              <ArrowUpDown />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-40">
            <DropdownMenuRadioGroup value={sort} onValueChange={(connectionSort) => changeSettings({ connectionSort })}>
              {Object.entries(sorts).map(([key, label]) => (
                <DropdownMenuRadioItem key={key} value={key}>
                  {label}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
        <Button variant="ghost" size="icon-sm" aria-label="Add connection" title="Add connection" onClick={() => setEditing({})}>
          <Plus />
        </Button>
      </div>
      <nav
        aria-label="Connections"
        className="min-h-0 flex-1 overflow-auto p-1.5"
        onDragOver={(e) => drag && e.preventDefault()} // allows the drop
        onDrop={(e) => {
          if (!drag) return;
          e.preventDefault();
          move(drag.id, drag.over, drag.after);
        }}
      >
        {rows(visible)}
        {connections.some((c) => c.hidden) && (
          <Branch depth={0} open={showHidden} onToggle={() => toggle("hidden")} label="Hidden connections" icon={<EyeOff className="size-4 shrink-0 text-muted-foreground" />} className="text-muted-foreground">
            {rows(hidden)}
          </Branch>
        )}
        {filter && connections.length > 0 && visible.length === 0 && !(showHidden && hidden.length > 0) && <p role="status" className="p-3 text-center text-muted-foreground">{byColumn ? "No matching tables or columns" : "No matching tables"}</p>}
        {connections.length === 0 && (
          <div className="p-3 text-center">
            <p className="mb-3 text-muted-foreground">Your databases appear here.</p>
            <Button variant="outline" size="sm" onClick={() => setEditing({})}>
              <Plus /> Add connection
            </Button>
          </div>
        )}
      </nav>
      {editing && (
        <ConnectionDialog
          initial={editing}
          onClose={() => setEditing(null)}
          onSaved={async (c) => {
            setEditing(null);
            await onChange();
            loadSchema(c.id);
            setOpen((o) => new Set(o).add(c.id));
          }}
        />
      )}
      {transfer && <TransferDialog {...transfer} onClose={() => setTransfer(null)} />}
      <AlertDialog open={deleting !== null} onOpenChange={() => setDeleting(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete the connection “{deleting?.name}”?</AlertDialogTitle>
            <AlertDialogDescription>This removes the saved connection and its password. The database itself is not touched, and open queries stay in their tabs.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                const { id } = deleting!;
                attempt(Backend.DeleteConnection(id).then(() => (disconnect(id), onChange())));
              }}
            >
              Delete connection
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </aside>
  );
}
