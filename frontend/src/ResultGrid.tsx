import { useVirtualizer } from "@tanstack/react-virtual";
import { ArrowDown, ArrowUp, ArrowUpDown, Braces, Copy, ExternalLink, FileDown } from "lucide-react";
import { type KeyboardEvent, type MouseEvent, type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { useApp } from "@/context";
import { cn } from "@/lib/utils";
import { Backend, type Field, type Result, count, errorText } from "@/lib/api";
import { RowEditor } from "@/RowEditor";

const numeric = /^-?\d+(\.\d+)?(e[+-]?\d+)?$/i;

interface Props {
  result: Result;
  title: string; // names the CSV file and the new window
  onEdit: (result: Result) => void; // a row was modified
  firstRow?: number;
  sort?: { column: string; desc: boolean };
  onSort?: (column: string) => void;
  children?: ReactNode; // extra controls, shown on the left
}

/** A click picks one, Shift extends from the last one clicked, and Cmd or Ctrl adds or removes one. */
function useSelection() {
  const [selected, setSelected] = useState<ReadonlySet<number>>(new Set());
  const range = useRef({ anchor: 0, head: 0 });
  const select = (at: number, { extend = false, toggle = false }) => {
    if (toggle) {
      const next = new Set(selected);
      if (!next.delete(at)) next.add(at);
      range.current = { anchor: at, head: at };
      return setSelected(next);
    }
    range.current = { anchor: extend ? range.current.anchor : at, head: at };
    const [from, to] = [Math.min(range.current.anchor, at), Math.max(range.current.anchor, at)];
    setSelected(new Set(Array.from({ length: to - from + 1 }, (_, i) => from + i)));
  };
  return { selected, setSelected, select, range };
}

const keys = (e: MouseEvent) => ({ extend: e.shiftKey, toggle: e.metaKey || e.ctrlKey });
const sorted = (set: ReadonlySet<number>) => [...set].sort((a, b) => a - b);

/** A result with its toolbar. Rows are drawn only while they are on screen. */
export function ResultGrid({ result, title, onEdit, firstRow = 1, sort, onSort, children }: Props) {
  const { columns, rows } = result;
  const comfortable = useApp().settings.density === "comfortable";
  const rowHeight = comfortable ? 34 : 26;
  const cellPadding = comfortable ? 24 : 20;
  const id = useId();
  const scroller = useRef<HTMLDivElement>(null);
  const { selected, setSelected, select, range } = useSelection();
  const picked = useSelection(); // columns
  const [menu, setMenu] = useState<{ row: number; text: string | null; x: number; y: number } | null>(null);
  const toModify = useRef(-1); // the row chosen in the menu
  const [editing, setEditing] = useState<{ row: number; fields: Field[] } | null>(null);
  const [cell, setCell] = useState<{ name: string; text: string | null } | null>(null);
  const [resized, setResized] = useState<Record<number, number>>({});

  const sortable = onSort !== undefined;
  const measured = useMemo(() => {
    const sample = rows.slice(0, 100);
    return columns.map((c, i) => {
      const values = sample.map((r) => r[i]).filter((v) => v !== null);
      const longest = Math.max(c.name.length + (sortable ? 5 : 2), 4, ...values.map((v) => v.length));
      return { width: Math.min(Math.max(longest * 8 + cellPadding, 60), 420), number: values.length > 0 && values.every((v) => numeric.test(v)) };
    });
  }, [columns, rows, sortable, cellPadding]);
  const width = (i: number) => resized[i] ?? measured[i].width;
  const gutter = String(firstRow + rows.length).length * 8 + cellPadding;
  const template = `${gutter}px ${columns.map((_, i) => `${width(i)}px`).join(" ")}`;
  const total = columns.reduce((sum, _, i) => sum + width(i), gutter);

  const virtual = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    estimateSize: () => rowHeight,
    overscan: 12,
    scrollPaddingStart: rowHeight,
  });
  useEffect(() => virtual.measure(), [virtual, rowHeight]); // it remembers the old height

  const pickColumn = (i: number, e: MouseEvent) => {
    const { extend, toggle } = keys(e);
    if (!extend && !toggle && picked.selected.size === 1 && picked.selected.has(i)) picked.setSelected(new Set());
    else picked.select(i, { extend, toggle });
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const command = e.metaKey || e.ctrlKey;
    if (command && e.key === "a") {
      setSelected(new Set(rows.keys()));
    } else if (e.key === "Escape") {
      setSelected(new Set());
      picked.setSelected(new Set());
    } else if (e.key === "Enter" && e.target === e.currentTarget && selected.size === 1) {
      void modify([...selected][0]);
    } else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && rows.length > 0) {
      const step = e.key === "ArrowDown" ? 1 : -1;
      const row = selected.size === 0 ? 0 : Math.min(Math.max(range.current.head + step, 0), rows.length - 1);
      select(row, { extend: e.shiftKey && selected.size > 0 });
      virtual.scrollToIndex(row);
    } else return;
    e.preventDefault();
  };

  const modify = async (row: number) => {
    try {
      setEditing({ row, fields: (await Backend.EditRow(result.id, row)) ?? [] });
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  // Exports take the chosen rows and columns, or all of them where none are chosen.
  const chosen = [selected.size > 0 && count(selected.size, "row"), picked.selected.size > 0 && count(picked.selected.size, "column")].filter(Boolean).join(", ");
  const copy = async () => {
    try {
      await Backend.CopyJSON(result.id, sorted(selected), sorted(picked.selected));
      toast.success(`Copied ${count(selected.size || rows.length, "row")} as JSON`);
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const save = async () => {
    try {
      const path = await Backend.SaveCSV(result.id, title, sorted(selected), sorted(picked.selected));
      if (path) toast.success(`Saved ${count(selected.size || rows.length, "row")} to ${path}`);
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const copyValue = (text: string | null) => navigator.clipboard.writeText(text ?? "").then(() => toast.success("Copied the value"), (e) => toast.error(errorText(e)));
  const openWindow = () => Backend.OpenResultWindow(result.id, title).catch((e) => toast.error(errorText(e)));

  const resize = (i: number, e: MouseEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const [startX, startWidth] = [e.clientX, width(i)];
    const move = (m: globalThis.MouseEvent) => setResized((r) => ({ ...r, [i]: Math.max(40, startWidth + m.clientX - startX) }));
    const up = () => {
      removeEventListener("mousemove", move);
      removeEventListener("mouseup", up);
    };
    addEventListener("mousemove", move);
    addEventListener("mouseup", up);
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="@container flex h-9 shrink-0 items-center gap-1 border-b px-2">
        {children}
        <span className="flex-1" />
        {/* Where there is no room, only the icons show. */}
        <Button variant="ghost" size="sm" title="Copy as JSON" onClick={copy} disabled={rows.length === 0}>
          <Braces /> <span className="sr-only @xl:not-sr-only">Copy {chosen} as JSON</span>
        </Button>
        <Button variant="ghost" size="sm" title="Export as CSV" onClick={save}>
          <FileDown /> <span className="sr-only @xl:not-sr-only">Export {chosen || count(rows.length, "row")} as CSV</span>
        </Button>
        <Button variant="ghost" size="sm" title="Open in new window" onClick={openWindow}>
          <ExternalLink /> <span className="sr-only @3xl:not-sr-only">Open in new window</span>
        </Button>
      </div>
      <div
        ref={scroller}
        role="grid"
        aria-label={title}
        aria-rowcount={rows.length + 1}
        aria-multiselectable
        aria-activedescendant={selected.size > 0 ? `${id}-${range.current.head}` : undefined}
        tabIndex={0}
        className="min-h-0 flex-1 overflow-auto font-mono text-[13px] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
        onKeyDown={onKeyDown}
        onCopy={(e) => {
          if (chosen) {
            e.preventDefault();
            void copy();
          }
        }}
      >
        <div style={{ width: total, minWidth: "100%", height: virtual.getTotalSize() + rowHeight, position: "relative" }}>
          <div role="row" className="sticky top-0 z-10 grid border-b bg-muted font-sans font-medium" style={{ gridTemplateColumns: template, height: rowHeight }}>
            <span role="columnheader" aria-label="Row number" />
            {columns.map((c, i) => {
              const isSorted = sort?.column === c.name;
              const Arrow = !isSorted ? ArrowUpDown : sort.desc ? ArrowDown : ArrowUp;
              return (
                <div
                  key={i}
                  role="columnheader"
                  aria-sort={isSorted ? (sort.desc ? "descending" : "ascending") : undefined}
                  aria-selected={picked.selected.has(i)}
                  title={c.type ? `${c.name} (${c.type.toLowerCase()})` : c.name}
                  className={cn("group/column relative flex items-center border-l", measured[i].number && "flex-row-reverse", picked.selected.has(i) && "bg-ring/30")}
                >
                  <button type="button" className={cn("h-full min-w-0 flex-1 truncate px-2 hover:bg-accent", measured[i].number ? "text-right" : "text-left")} onClick={(e) => pickColumn(i, e)}>
                    {c.name}
                  </button>
                  {onSort && (
                    <button
                      type="button"
                      aria-label={`Sort by ${c.name}`}
                      title="Sort"
                      className={cn("mx-0.5 flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-accent focus-visible:opacity-100", !isSorted && "opacity-0 group-hover/column:opacity-100")}
                      onClick={() => onSort(c.name)}
                    >
                      <Arrow className="size-3.5" />
                    </button>
                  )}
                  <span className="absolute inset-y-0 -right-1 z-10 w-2 cursor-col-resize" onMouseDown={(e) => resize(i, e)} />
                </div>
              );
            })}
          </div>
          {virtual.getVirtualItems().map(({ index, start }) => (
            <div
              key={index}
              id={`${id}-${index}`}
              role="row"
              aria-rowindex={index + 2}
              aria-selected={selected.has(index)}
              className={cn("absolute left-0 grid items-center border-b border-border/60 hover:bg-muted/50", selected.has(index) && "bg-ring/20 hover:bg-ring/25")}
              style={{ gridTemplateColumns: template, height: rowHeight, lineHeight: `${rowHeight}px`, top: start + rowHeight, width: total, minWidth: "100%" }}
              onClick={(e) => select(index, keys(e))}
              onContextMenu={(e) => {
                e.preventDefault();
                select(index, {});
                const column = [...e.currentTarget.children].indexOf(e.target as Element) - 1; // the row number comes first
                setMenu({ row: index, text: rows[index][column] ?? null, x: e.clientX, y: e.clientY });
              }}
            >
              <span role="rowheader" className="px-2 text-right text-muted-foreground tabular-nums">{firstRow + index}</span>
              {rows[index].map((value, i) => (
                <span
                  key={i}
                  role="gridcell"
                  className={cn("truncate border-l border-border/60 px-2", measured[i].number && "text-right", value === null && "text-muted-foreground italic", picked.selected.has(i) && "bg-ring/20")}
                  onDoubleClick={() => setCell({ name: columns[i].name, text: value })}
                >
                  {value ?? "NULL"}
                </span>
              ))}
            </div>
          ))}
        </div>
      </div>
      <DropdownMenu open={menu !== null} onOpenChange={(open) => !open && setMenu(null)}>
        <DropdownMenuTrigger asChild>
          <span aria-hidden className="fixed" style={{ left: menu?.x, top: menu?.y }} />
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            scroller.current?.focus();
            // Only now, or the closing menu would take the focus from the dialog.
            if (toModify.current >= 0) void modify(toModify.current);
            toModify.current = -1;
          }}
        >
          <DropdownMenuItem disabled={menu?.text == null} onSelect={() => copyValue(menu!.text)}>Copy value</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => menu && (toModify.current = menu.row)}>Modify…</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {editing && (
        <RowEditor
          resultId={result.id}
          row={editing.row}
          fields={editing.fields}
          onClose={() => setEditing(null)}
          onClosed={() => scroller.current?.focus()}
          onSaved={(cells) => {
            onEdit({ ...result, rows: rows.with(editing.row, cells) });
            setEditing(null);
            toast.success("Committed the change");
          }}
        />
      )}
      <Dialog open={cell !== null} onOpenChange={() => setCell(null)}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{cell?.name}</DialogTitle>
            <DialogDescription className="sr-only">The full value of this cell</DialogDescription>
          </DialogHeader>
          <pre className="max-h-[60vh] overflow-auto rounded-md bg-muted p-3 text-[13px] break-words whitespace-pre-wrap select-text">{cell?.text ?? "NULL"}</pre>
          <div>
            <Button variant="outline" size="sm" onClick={() => copyValue(cell!.text)}>
              <Copy /> Copy value
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
