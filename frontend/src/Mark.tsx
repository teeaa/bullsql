import { Database, type LucideIcon } from "lucide-react";
import { type Connection, colors } from "@/lib/api";
import { cn } from "@/lib/utils";

/** An icon filled with the colour of a connection, or hollow if it has none. The outline keeps every colour visible in light and dark. */
export function Mark({ connection, icon: Icon = Database, className }: { connection?: Connection; icon?: LucideIcon; className?: string }) {
  return <Icon aria-hidden className={cn("size-4 shrink-0", className)} fill={colors[connection?.color ?? ""] ?? "none"} strokeWidth={1.5} />;
}
