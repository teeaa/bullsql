import { useRef } from "react";
import { cn } from "@/lib/utils";

/** Replaces a label while it is renamed. Enter or leaving it saves, Escape does not. */
export function RenameInput({ name, className, onDone }: { name: string; className?: string; onDone: (name: string) => void }) {
  const done = useRef(false); // removing the input can also fire blur
  const finish = (next: string) => {
    if (done.current) return;
    done.current = true;
    onDone(next.trim() || name);
  };
  return (
    <input
      autoFocus
      aria-label={`New name for ${name}`}
      defaultValue={name}
      spellCheck={false}
      className={cn("h-6 w-32 min-w-0 rounded-sm border border-ring bg-background px-1 text-foreground outline-none select-text", className)}
      onFocus={(e) => e.target.select()}
      onBlur={(e) => finish(e.target.value)}
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing) return;
        if (e.key === "Enter") finish(e.currentTarget.value);
        if (e.key === "Escape") finish(name);
      }}
    />
  );
}
