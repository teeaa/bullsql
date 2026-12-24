import { type FormatOptionsWithDialect, formatDialect, sql } from "sql-formatter";
import { engines } from "@/lib/engines";

function format(engine: string, text: string, options: Partial<FormatOptionsWithDialect> = {}) {
  const { label, formatter = sql } = engines[engine] ?? {};
  if (!formatter) throw new Error(`${label} commands cannot be formatted.`);
  try {
    return formatDialect(text, { dialect: formatter, ...options });
  } catch {
    throw new Error("This SQL could not be read, so it was not changed. Check it for mistakes such as a missing bracket.");
  }
}

/** Puts each part of a query on lines of its own. */
export function formatQuery(engine: string, text: string) {
  // The formatter takes these for SQL and would join them with their neighbours.
  const line = /^\s*(delimiter(?=\s)|go(?=\s*(?:--.*)?$))/im.exec(text)?.[1].toUpperCase();
  if (line) throw new Error(`SQL with ${line} lines cannot be formatted. Select only the queries between them.`);
  return format(engine, text);
}

/** Turns reserved words into capital letters, and changes nothing else. */
export function formatCase(engine: string, text: string) {
  // The formatter knows the reserved words but also moves them, so only their case is taken from it.
  const words = format(engine, text, { keywordCase: "upper" }).match(/\w+/g) ?? [];
  let i = 0;
  return text.replace(/\w+/g, (word) => {
    const next = words[i++];
    if (next?.toLowerCase() !== word.toLowerCase()) throw new Error("This SQL could not be read, so it was not changed.");
    return next;
  });
}
