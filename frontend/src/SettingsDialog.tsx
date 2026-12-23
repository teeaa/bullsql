import { type ReactNode, useId } from "react";
import { toast } from "sonner";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Backend, type Settings, count, errorText, rowLimits } from "@/lib/api";

function Row({ label, hint, children }: { label: string; hint?: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <div className="flex min-h-8 items-center justify-between gap-6">
      <div className="grid gap-0.5">
        <Label htmlFor={id}>{label}</Label>
        {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      </div>
      {children(id)}
    </div>
  );
}

function Choice({ id, value, options, onChange }: { id: string; value: string; options: Record<string, string>; onChange: (value: string) => void }) {
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger id={id} size="sm" className="w-36 shrink-0">
        <SelectValue>{options[value] ?? value}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        {Object.entries(options).map(([key, label]) => (
          <SelectItem key={key} value={key}>
            {label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

const rows = (values: number[]) => ({ 0: "No limit", ...Object.fromEntries(values.map((n) => [n, count(n, "row")])) });
const syntaxThemes = { default: "Default", github: "GitHub", one: "One", solarized: "Solarized", dracula: "Dracula", monokai: "Monokai", nord: "Nord" }; // colours in index.css
const fonts = ["Cascadia Code", "Consolas", "Courier New", "Fira Code", "Hack", "IBM Plex Mono", "JetBrains Mono", "Menlo", "Monaco", "SF Mono", "Source Code Pro", "Ubuntu Mono"];

interface Props {
  settings: Settings;
  onChange: (change: Partial<Settings>) => void;
  onClose: () => void;
}

export function SettingsDialog({ settings, onChange: set, onClose }: Props) {
  const fontList = useId();
  const setNotify = async (notify: boolean) => {
    try {
      if (notify) await Backend.AllowNotifications();
      set({ notify });
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100vh-2rem)] overflow-y-auto sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Settings</DialogTitle>
          <DialogDescription>Changes are saved right away.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-3">
          <Row label="Theme">{(id) => <Choice id={id} value={settings.theme} options={{ system: "System", light: "Light", dark: "Dark" }} onChange={(theme) => set({ theme })} />}</Row>
          <Row label="Spacing">{(id) => <Choice id={id} value={settings.density} options={{ compact: "Compact", comfortable: "Comfortable" }} onChange={(density) => set({ density })} />}</Row>
          <Row label="Editor colours">{(id) => <Choice id={id} value={settings.syntaxTheme} options={syntaxThemes} onChange={(syntaxTheme) => set({ syntaxTheme })} />}</Row>
          <Row label="Editor font" hint="Any font on this computer">
            {(id) => (
              <>
                <Input id={id} list={fontList} className="h-7 w-36 shrink-0" placeholder="System default" autoCorrect="off" spellCheck={false} value={settings.font} onChange={(e) => set({ font: e.target.value })} />
                <datalist id={fontList}>{fonts.map((f) => <option key={f} value={f} />)}</datalist>
              </>
            )}
          </Row>
          <Row label="Editor text size">
            {(id) => <Choice id={id} value={String(settings.fontSize)} options={Object.fromEntries([11, 12, 13, 14, 16, 18, 20].map((n) => [n, `${n} px`]))} onChange={(n) => set({ fontSize: Number(n) })} />}
          </Row>
          <Row label="Wrap long lines in the editor">{(id) => <Checkbox id={id} checked={settings.wrapLines} onCheckedChange={(on) => set({ wrapLines: on === true })} />}</Row>
          <Row label="Row limit" hint="For the results of queries">
            {(id) => <Choice id={id} value={String(settings.rowLimit)} options={rows(rowLimits)} onChange={(n) => set({ rowLimit: Number(n) })} />}
          </Row>
          <Row label="Rows per page" hint="When you open a table">
            {(id) => <Choice id={id} value={String(settings.pageSize)} options={rows([100, 500, 1000, 5000])} onChange={(n) => set({ pageSize: Number(n) })} />}
          </Row>
          <Row label="Warn before risky queries" hint="UPDATE or DELETE without WHERE, DROP, and TRUNCATE">
            {(id) => <Checkbox id={id} checked={settings.confirmRisky} onCheckedChange={(on) => set({ confirmRisky: on === true })} />}
          </Row>
          <Row label="Notify when long queries finish" hint="After 10 seconds or more, while BullSQL is in the background">
            {(id) => <Checkbox id={id} checked={settings.notify} onCheckedChange={(on) => void setNotify(on === true)} />}
          </Row>
        </div>
      </DialogContent>
    </Dialog>
  );
}
