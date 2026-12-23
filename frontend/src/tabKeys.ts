import type { KeyboardEvent } from "react";

/**
 * Arrows, Home and End move between the tabs of a tablist, and Delete closes one. Only Enter, Space or a click shows a tab,
 * because showing one can open a connection.
 */
export function tabKeys(e: KeyboardEvent<HTMLElement>) {
  const tabs = [...e.currentTarget.querySelectorAll<HTMLElement>('[role="tab"]')];
  const at = tabs.indexOf(e.target as HTMLElement);
  if (at < 0) return;
  const to = { ArrowLeft: at - 1, ArrowRight: (at + 1) % tabs.length, Home: 0, End: -1 }[e.key];
  if (to !== undefined) {
    e.preventDefault();
    tabs.at(to)!.focus();
  } else if (e.key === "Delete") {
    const close = tabs[at].nextElementSibling as HTMLButtonElement | null;
    if (!close || close.disabled) return;
    (tabs[at + 1] ?? tabs[at - 1])?.focus();
    close.click();
  }
}
