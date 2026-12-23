import { KeyRound, LoaderCircle } from "lucide-react";
import { type SyntheticEvent, useId, useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Backend, type Field, count, errorText } from "@/lib/api";
import { cn } from "@/lib/utils";

interface Props {
  resultId: string;
  row: number;
  fields: Field[];
  onClose: () => void;
  onSaved: (cells: (string | null)[]) => void;
  onClosed: () => void; // the place to put the focus back
}

/** Edits one row. Nothing reaches the database before the commit button is pressed. */
export function RowEditor({ resultId, row, fields, onClose, onSaved, onClosed }: Props) {
  const id = useId();
  const [edits, setEdits] = useState<Record<number, string | null>>({}); // only what differs from the database
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const changes = Object.entries(edits).map(([column, value]) => ({ column: Number(column), value }));

  const edit = (i: number, value: string | null) =>
    setEdits((old) => {
      const next = { ...old, [i]: value };
      if (value === fields[i].value) delete next[i];
      return next;
    });

  const commit = async (e: SyntheticEvent) => {
    e.preventDefault();
    if (busy || changes.length === 0) return;
    setBusy(true);
    setError("");
    try {
      onSaved((await Backend.UpdateRow(resultId, row, changes)) ?? []);
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className="sm:max-w-2xl" onCloseAutoFocus={onClosed} onInteractOutside={(e) => changes.length > 0 && e.preventDefault()}>
        <form onSubmit={commit} className="grid min-w-0 gap-4">
          <DialogHeader>
            <DialogTitle>Modify row</DialogTitle>
            <DialogDescription>Nothing changes in the database until you press Commit.</DialogDescription>
          </DialogHeader>
          <div className="-mx-1 grid max-h-[55vh] gap-2 overflow-auto p-1">
            {fields.map((f, i) => {
              const value = i in edits ? edits[i] : f.value;
              return (
                <div key={i} className="grid grid-cols-[minmax(0,1fr)_minmax(0,2.5fr)_auto] items-start gap-3">
                  <Label htmlFor={`${id}-${i}`} className="min-w-0 gap-1 pt-1.5" title={f.type ? `${f.name} (${f.type.toLowerCase()})` : f.name}>
                    <span className="truncate">{f.name}</span>
                    {f.key && <KeyRound aria-label="Primary key" className="size-3 shrink-0 text-muted-foreground" />}
                  </Label>
                  <div className="grid gap-0.5">
                    <textarea
                      id={`${id}-${i}`}
                      rows={1}
                      autoFocus={i === fields.findIndex((f) => !f.key && !f.locked)}
                      disabled={!!f.locked || busy}
                      aria-describedby={f.locked ? `${id}-${i}-locked` : undefined}
                      spellCheck={false}
                      autoCorrect="off"
                      autoCapitalize="off"
                      className={cn(
                        "field-sizing-content max-h-48 min-h-7 w-full rounded-md border border-input bg-transparent px-2 py-1 font-mono text-[13px] outline-none select-text placeholder:italic focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:opacity-60",
                        i in edits && "border-ring bg-ring/10",
                      )}
                      placeholder={value === null ? "NULL" : "Empty text"}
                      value={value ?? ""}
                      onChange={(e) => edit(i, e.target.value)}
                      onKeyDown={(e) => e.key === "Enter" && (e.metaKey || e.ctrlKey) && commit(e)}
                    />
                    {i in edits && <p className="truncate text-xs text-muted-foreground">Was: {f.value === null ? "NULL" : f.value || "empty text"}</p>}
                    {f.locked && (
                      <p id={`${id}-${i}-locked`} className="text-xs text-muted-foreground">
                        {f.locked}
                      </p>
                    )}
                  </div>
                  <Label className="pt-1.5 text-xs font-normal">
                    <Checkbox aria-label={`${f.name} is NULL`} disabled={!!f.locked || busy} checked={value === null} onCheckedChange={(on) => edit(i, on === true ? null : (f.value ?? ""))} /> NULL
                  </Label>
                </div>
              );
            })}
          </div>
          {error && (
            <p role="alert" className="max-h-32 overflow-auto break-words whitespace-pre-wrap text-destructive select-text">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || changes.length === 0}>
              {busy && <LoaderCircle className="animate-spin" />} Commit{changes.length > 0 && ` ${count(changes.length, "change")}`}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
