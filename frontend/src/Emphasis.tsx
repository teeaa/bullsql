import type { ReactNode } from "react";
import { type Connection, emphasis } from "@/lib/api";

/** Puts a frame and a banner around work on an emphasised connection. */
export function Emphasis({ connection, children }: { connection?: Connection; children: ReactNode }) {
  const fill = emphasis(connection);
  return (
    <div className="flex min-h-0 flex-1 flex-col" style={fill && { border: `4px solid ${fill.background}` }}>
      {fill && (
        <p className="shrink-0 truncate px-3 pt-0.5 pb-1 text-center font-semibold" style={fill}>
          {connection!.name}
        </p>
      )}
      <div className="relative min-h-0 flex-1">{children}</div>
    </div>
  );
}
