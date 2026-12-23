import { cn } from "@/lib/utils";

export interface Message {
  statement?: string; // shown when there are several messages
  text: string;
  failed?: boolean;
}

/** Tells below a result what the queries behind it did, or in its place if there is none. */
export function StatusBar({ messages, fill }: { messages: Message[]; fill?: boolean }) {
  return (
    <div role="status" aria-label="Messages" className={cn("overflow-auto select-text empty:hidden", fill ? "min-h-0 flex-1 px-3 py-2" : "max-h-32 shrink-0 border-t bg-sidebar px-3 py-1 text-xs")}>
      {messages.map((m, i) => (
        <div key={i} className="flex min-w-0 gap-3 py-0.5">
          {messages.length > 1 && (
            <code className="w-2/5 shrink-0 truncate text-muted-foreground" title={m.statement}>
              {m.statement?.replace(/\s+/g, " ")}
            </code>
          )}
          <span className={cn("min-w-0 break-words whitespace-pre-wrap", m.failed && "text-destructive")}>{m.text}</span>
        </div>
      ))}
    </div>
  );
}
