import { Check, Eye, EyeOff, LoaderCircle } from "lucide-react";
import { RadioGroup } from "radix-ui";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Backend, type Connection, colors, defaultName, errorText } from "@/lib/api";
import { engines } from "@/lib/engines";
import { cn } from "@/lib/utils";

const none = "No colour"; // radio buttons need a value

type Look = Pick<Connection, "color" | "emphasize">;

export function ColorPicker({ value, onChange }: { value: Look; onChange: (change: Partial<Look>) => void }) {
  return (
    <div className="grid gap-2">
      <RadioGroup.Root aria-label="Colour" orientation="horizontal" value={value.color || none} onValueChange={(name) => onChange({ color: name === none ? "" : name })} className="-ml-0.5 flex gap-0.5">
        {[none, ...Object.keys(colors)].map((name) => (
          <RadioGroup.Item key={name} value={name} aria-label={name} title={name} className="flex size-6 items-center justify-center rounded-full focus-visible:outline-offset-0">
            <span className="flex size-4.5 items-center justify-center rounded-full border border-input" style={{ background: colors[name], color: name === "yellow" ? "#1c1c1c" : colors[name] && "#fff" }}>
              <RadioGroup.Indicator>
                <Check className="size-3" strokeWidth={3} />
              </RadioGroup.Indicator>
            </span>
          </RadioGroup.Item>
        ))}
      </RadioGroup.Root>
      <Label className="font-normal">
        <Checkbox disabled={!value.color} checked={value.emphasize && !!value.color} onCheckedChange={(on) => onChange({ emphasize: on === true })} /> Emphasise with a frame and banner
      </Label>
    </div>
  );
}

export function Field({ label, className, children }: { label: string; className?: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <div className={cn("grid gap-1.5", className)}>
      <Label htmlFor={id}>{label}</Label>
      {children(id)}
    </div>
  );
}

const tls = { disable: "Off", prefer: "Use if available", require: "Required, any certificate", "verify-full": "Required, verified certificate" };

const blank: Connection = { id: "", name: "", engine: "postgres", color: "", emphasize: false, hidden: false, host: "localhost", port: 5432, user: "", database: "", tls: "prefer", file: "", profile: "", region: "", endpoint: "", created: 0, lastUsed: 0 };

interface Props {
  initial: Partial<Connection>;
  onClose: () => void;
  onSaved: (c: Connection) => void;
}

export function ConnectionDialog({ initial, onClose, onSaved }: Props) {
  const [c, setC] = useState<Connection>(() => {
    const saved = { ...blank, ...initial };
    // A name nobody chose keeps following the address.
    return saved.name === defaultName(saved) ? { ...saved, name: "" } : saved;
  });
  const [password, setPassword] = useState<string | null>(initial.id ? null : ""); // null keeps the saved one
  const [savedPassword, setSavedPassword] = useState(""); // only read to show it
  const [showPassword, setShowPassword] = useState(false);
  const [busy, setBusy] = useState<"" | "test" | "save">("");
  const [message, setMessage] = useState({ ok: false, text: "" });
  const set = (change: Partial<Connection>) => {
    setC((old) => ({ ...old, ...change }));
    setMessage({ ok: false, text: "" });
  };
  const { form, schemas } = engines[c.engine];
  const text = (key: "name" | "host" | "user" | "database" | "file" | "profile" | "region" | "endpoint", label: string, props: React.ComponentProps<"input"> = {}, className = "") => (
    <Field label={label} className={className}>
      {(id) => <Input id={id} autoComplete="off" autoCorrect="off" spellCheck={false} value={c[key]} onChange={(e) => set({ [key]: e.target.value })} {...props} />}
    </Field>
  );
  const togglePassword = async () => {
    try {
      if (!showPassword && password === null) setSavedPassword(await Backend.Password(c.id));
      setShowPassword(!showPassword);
    } catch (e) {
      setMessage({ ok: false, text: errorText(e) });
    }
  };
  const secret = (label: string) => (
    <Field label={label}>
      {(id) => (
        <div className="relative">
          <Input
            id={id}
            type={showPassword ? "text" : "password"}
            autoComplete="off"
            autoCorrect="off"
            spellCheck={false}
            className="pr-8"
            placeholder={password !== null ? "" : showPassword ? "None saved" : "Leave as saved"}
            value={password ?? (showPassword ? savedPassword : "")}
            onChange={(e) => setPassword(e.target.value)}
          />
          <Button type="button" variant="ghost" size="icon-xs" className="absolute inset-y-0 right-1 my-auto" aria-label={`${showPassword ? "Hide" : "Show"} ${label.toLowerCase()}`} onClick={togglePassword}>
            {showPassword ? <EyeOff /> : <Eye />}
          </Button>
        </div>
      )}
    </Field>
  );

  const attempt = async (kind: "test" | "save", work: () => Promise<void>) => {
    setBusy(kind);
    setMessage({ ok: false, text: "" });
    try {
      await work();
    } catch (e) {
      setMessage({ ok: false, text: errorText(e) });
    }
    setBusy("");
  };
  const save = (e: FormEvent) => {
    e.preventDefault();
    void attempt("save", async () => onSaved(await Backend.SaveConnection({ ...c, name: c.name.trim() || defaultName(c) || engines[c.engine].label }, password)));
  };
  const choose = (work: Promise<string>) =>
    work.then(
      (file) => file && set({ file }),
      (e) => setMessage({ ok: false, text: errorText(e) }),
    );

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={save} className="grid gap-4">
          <DialogHeader>
            <DialogTitle>{c.id ? "Edit connection" : "Add connection"}</DialogTitle>
            <DialogDescription>{form === "file" ? "Opens a database file on this computer." : "Passwords and keys stay in your system keychain."}</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Database type" className="col-span-2">
              {(id) => (
                <Select value={c.engine} onValueChange={(engine) => set({ engine, port: engines[engine].port, host: engines[engine].port ? c.host || "localhost" : "", tls: c.tls || "prefer" })}>
                  <SelectTrigger id={id} className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {Object.entries(engines).map(([key, { label }]) => (
                      <SelectItem key={key} value={key}>
                        {label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </Field>
            {text("name", "Name", { placeholder: defaultName(c), autoFocus: true }, "col-span-2")}
            <div className="col-span-2 grid gap-1.5">
              <span aria-hidden className="leading-none font-medium">Colour</span>
              <ColorPicker value={c} onChange={set} />
            </div>
            {form === "server" && (
              <>
                {text("host", "Host", { required: true })}
                <Field label="Port">{(id) => <Input id={id} type="number" min={1} max={65535} required value={c.port || ""} onChange={(e) => set({ port: Number(e.target.value) })} />}</Field>
                {text("user", "User")}
                {secret("Password")}
                {text("database", "Database", schemas === "databases" ? { placeholder: "All databases" } : {})}
                <Field label="Encryption (TLS)">
                  {(id) => (
                    <Select value={c.tls} onValueChange={(value) => set({ tls: value })}>
                      <SelectTrigger id={id} className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {Object.entries(tls).map(([key, label]) => (
                          <SelectItem key={key} value={key}>
                            {label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  )}
                </Field>
              </>
            )}
            {form === "file" && (
              <div className="col-span-2 grid gap-2">
                {text("file", "File", { required: true, placeholder: "/path/to/database.sqlite" })}
                <div className="flex gap-2">
                  <Button type="button" variant="outline" size="sm" onClick={() => choose(Backend.ChooseFile())}>
                    Choose file…
                  </Button>
                  <Button type="button" variant="outline" size="sm" onClick={() => choose(Backend.CreateSQLiteFile())}>
                    Create a new database…
                  </Button>
                </div>
              </div>
            )}
            {form === "aws" && (
              <>
                {text("region", "Region", { placeholder: "eu-west-1", required: !c.profile })}
                {text("profile", "AWS profile", { placeholder: "default" })}
                {text("user", "Access key ID", { placeholder: "Not needed with a profile" })}
                {secret("Secret access key")}
                {text("endpoint", "Endpoint", { placeholder: "Only for DynamoDB Local, e.g. http://localhost:8000" }, "col-span-2")}
              </>
            )}
          </div>
          {message.text && (
            <p role="status" className={cn("max-h-32 overflow-auto text-sm break-words whitespace-pre-wrap select-text", message.ok ? "text-success" : "text-destructive")}>
              {message.text}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy !== ""} onClick={() => attempt("test", async () => { await Backend.TestConnection(c, password); setMessage({ ok: true, text: "The connection works." }); })}>
              {busy === "test" && <LoaderCircle className="animate-spin" />} Test connection
            </Button>
            <Button type="submit" disabled={busy !== ""}>
              {busy === "save" && <LoaderCircle className="animate-spin" />} Save connection
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
