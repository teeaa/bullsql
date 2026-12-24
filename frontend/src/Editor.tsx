import { indentWithTab } from "@codemirror/commands";
import { StandardSQL, keywordCompletionSource } from "@codemirror/lang-sql";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { Compartment, Prec } from "@codemirror/state";
import { keymap } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { EditorView, basicSetup } from "codemirror";
import { type CSSProperties, type RefObject, useEffect, useRef } from "react";
import type { Schema } from "@/lib/api";
import { engines, quoteName } from "@/lib/engines";
import { isPlain, suggest } from "@/suggest";

const notHere = ["String", "LineComment", "BlockComment", "QuotedIdentifier"];

/** `names` is asked on every key press, because the schema loads later than the editor. */
function language(engine: string, wrap: boolean, names: () => { schemas: Schema[]; home: string }) {
  const dialect = engines[engine]?.dialect ?? StandardSQL;
  const keywords: string[] = [];
  keywordCompletionSource(dialect, true, (label, type) => (keywords.push(label), { label, type })); // the only way to list them
  const complete: ReturnType<typeof keywordCompletionSource> = (context) => {
    if (context.tokenBefore(notHere) || (engines[engine]?.lines && !context.matchBefore(/^\s*\w*/))) return null;
    const { doc } = context.state;
    const found = suggest(doc.sliceString(0, context.pos), doc.sliceString(context.pos), { ...names(), keywords, quote: (name) => (isPlain(engine, name) ? name : quoteName(engine, name)) }, context.explicit);
    return found && { ...found, filter: false }; // already filtered and in order
  };
  return [dialect, wrap ? EditorView.lineWrapping : [], dialect.language.data.of({ autocomplete: complete })];
}

const highlight = HighlightStyle.define([
  { tag: tags.keyword, color: "var(--sql-keyword)", fontWeight: "600" },
  { tag: [tags.string, tags.special(tags.string)], color: "var(--sql-string)" },
  { tag: [tags.number, tags.bool, tags.null], color: "var(--sql-number)" },
  { tag: tags.comment, color: "var(--sql-comment)", fontStyle: "italic" },
  { tag: [tags.typeName, tags.standard(tags.name)], color: "var(--sql-name)" },
]);

const theme = EditorView.theme({
  "&": { color: "var(--foreground)", backgroundColor: "var(--background)" },
  ".cm-gutters": { backgroundColor: "var(--background)", color: "var(--muted-foreground)", border: "none" },
  ".cm-content": { caretColor: "var(--foreground)" },
  ".cm-cursor": { borderLeftColor: "var(--foreground)" },
  ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "color-mix(in oklab, var(--foreground) 4%, transparent)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": {
    backgroundColor: "color-mix(in oklab, var(--sql-number) 28%, transparent)",
  },
  ".cm-tooltip, .cm-panels": { backgroundColor: "var(--popover)", color: "var(--popover-foreground)", borderColor: "var(--border)" },
  ".cm-tooltip-autocomplete ul li[aria-selected]": { backgroundColor: "var(--primary)", color: "var(--primary-foreground)" },
});

interface Props {
  engine: string;
  schemas: Schema[]; // for suggestions
  home: string; // the schema whose tables need no prefix
  font: string; // empty for the default
  fontSize: number;
  syntaxTheme: string; // see index.css
  wrap: boolean;
  initial: string;
  viewRef: RefObject<EditorView | null>;
  onChange: (text: string) => void;
  onRun: (all: boolean) => void;
}

export function Editor({ engine, schemas, home, font, fontSize, syntaxTheme, wrap, initial, viewRef, onChange, onRun }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const languageSlot = useRef(new Compartment());
  const latest = useRef({ onChange, onRun, schemas, home });
  latest.current = { onChange, onRun, schemas, home };
  const start = useRef(initial); // later values are what was typed here

  useEffect(() => {
    const run = (all: boolean) => () => {
      latest.current.onRun(all);
      return true;
    };
    const editor = new EditorView({
      parent: host.current!,
      doc: start.current,
      extensions: [
        Prec.highest(
          keymap.of([
            { key: "Mod-Shift-Enter", run: run(true) },
            { key: "Mod-Enter", run: run(false) },
          ]),
        ),
        basicSetup,
        keymap.of([indentWithTab]),
        languageSlot.current.of([]), // filled in by the next effect
        syntaxHighlighting(highlight),
        theme,
        EditorView.contentAttributes.of({ "aria-label": "SQL", "aria-description": "Press Escape, then Tab, to leave the editor.", spellcheck: "false", autocorrect: "off", autocapitalize: "off" }),
        EditorView.domEventHandlers({
          // A right-click moves the cursor to the mouse, unless it is on the selection.
          contextmenu: (e, view) => {
            const at = view.posAtCoords(e);
            if (at === null) return;
            const { main } = view.state.selection;
            if (main.empty || at < main.from || at > main.to) view.dispatch({ selection: { anchor: at } });
            // On macOS, WebKit has just selected the word under the mouse, and the editor would take that over.
            const { anchor, head } = view.state.selection.main;
            const [start, end] = [view.domAtPos(anchor), view.domAtPos(head)];
            getSelection()?.setBaseAndExtent(start.node, start.offset, end.node, end.offset);
          },
        }),
        EditorView.updateListener.of((u) => u.docChanged && latest.current.onChange(u.state.doc.toString())),
      ],
    });
    viewRef.current = editor;
    return () => editor.destroy();
  }, [viewRef]);

  useEffect(() => {
    viewRef.current?.dispatch({ effects: languageSlot.current.reconfigure(language(engine, wrap, () => latest.current)) });
  }, [viewRef, engine, wrap]);

  useEffect(() => viewRef.current?.requestMeasure(), [viewRef, font, fontSize]); // or clicks land on the wrong line

  return <div ref={host} data-syntax={syntaxTheme} className="h-full overflow-hidden" style={{ fontSize, "--editor-font": font && `"${font}"` } as CSSProperties} />;
}
