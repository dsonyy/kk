import { marked, type Tokens } from "marked";
import { useEffect, useMemo, useState } from "preact/hooks";
import type { Event } from "./api";

export type Drawing = { source: string; time: string };

// The Mermaid library is large, so it loads only when a message has a diagram or the diagrams are listed.
export const loadDiagram = () => import("./diagram");

// drawings lists the Mermaid blocks of a conversation's messages newest first, each source once.
function drawings(events: Event[]): Drawing[] {
  const out = new Map<string, Drawing>();
  for (const e of [...events].reverse()) {
    if ((e.kind !== "user" && e.kind !== "assistant") || !e.text?.includes("mermaid")) continue;
    marked.walkTokens(marked.lexer(e.text, { gfm: true }), (t) => {
      const { lang, text } = t as Tokens.Code;
      const source = text?.trim();
      if (t.type === "code" && lang?.split(/\s/)[0] === "mermaid" && source && !out.has(source)) out.set(source, { source, time: e.time });
    });
  }
  return [...out.values()];
}

// useDrawings gives the diagrams of a conversation that render, which takes the Mermaid library.
export function useDrawings(events: Event[]) {
  const all = useMemo(() => drawings(events), [events]);
  const [shown, setShown] = useState<Drawing[]>([]);
  useEffect(() => {
    let on = true;
    if (!all.length) setShown([]);
    else loadDiagram().then(async (m) => {
      const svgs = await Promise.all(all.map((d) => m.svgOf(d.source)));
      if (on) setShown(all.filter((_, i) => svgs[i]));
    });
    return () => (on = false);
  }, [all]);
  return shown;
}

export function Diagrams({ items }: { items: Drawing[] }) {
  const [m, setM] = useState<Awaited<ReturnType<typeof loadDiagram>>>();
  useEffect(() => void loadDiagram().then(setM), []);
  return m ? <m.DiagramList items={items} /> : <div class="media" />;
}
