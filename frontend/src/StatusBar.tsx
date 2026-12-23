import { cn } from "@/lib/utils";

export interface Message {
  statement?: string; // shown when there are several messages
  text: string;
  failed?: boolean;
}

/** Tells below a result what the queries behind it did. */
export function StatusBar({ messages }: { messages: Message[] }) {
  return (
    <ol role="status" aria-label="Messages" className="max-h-32 shrink-0 overflow-auto border-t bg-sidebar px-3 py-1 text-xs select-text empty:hidden">
      {messages.map((m, i) => (
        <li key={i} className="flex min-w-0 gap-3 py-0.5">
          {messages.length > 1 && (
            <code className="w-2/5 shrink-0 truncate text-muted-foreground" title={m.statement}>
              {m.statement?.replace(/\s+/g, " ")}
            </code>
          )}
          <span className={cn("min-w-0 break-words whitespace-pre-wrap", m.failed && "text-destructive")}>{m.text}</span>
        </li>
      ))}
    </ol>
  );
}
