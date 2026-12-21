import type * as preact from "preact";
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { when } from "./api";
import { Button, Scope } from "./mnemonic";
import { escape, type Tag } from "./tags";
import { Chat, tagsOf } from "./tagviews";

// An agent's HTML (kk:html) can carry text from anywhere, so it runs as an attacker's page would: in a frame with an
// opaque origin, without the page's cookie, storage or DOM, and without network. A frame can still navigate itself;
// only the kk app stops that, so a web browser shows the source instead.
const app = !!(window as { webkit?: { messageHandlers?: { kk?: unknown } } }).webkit?.messageHandlers?.kk;

const CSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'";

// The frame's script gets kk.answer, which hands values to kk's page, and tells the page how tall it is.
const HELPER = `window.kk = { answer: (values) => parent.postMessage({ kk: "answer", values }, "*") };
addEventListener("DOMContentLoaded", () => new ResizeObserver(() => parent.postMessage({ kk: "height", px: Math.ceil(document.body.getBoundingClientRect().height) }, "*")).observe(document.body));`;

function page(body: string) {
  const root = getComputedStyle(document.documentElement);
  const vars = [...root].filter((n) => n.startsWith("--")).map((n) => `${n}: ${root.getPropertyValue(n)};`).join(" ");
  return `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${CSP}">
<style>:root { ${vars} color-scheme: dark; } body { margin: 0; padding: 12px; background: var(--read-bg); color: var(--read-text); font: 14px/1.45 var(--font-ui); }</style>
<script>${HELPER}</script></head><body>${body}</body></html>`;
}

type Pairs = [string, string][];

// pairs takes the values a frame hands over when they are names with strings, numbers or yes and no, few and short.
function pairs(values: unknown): Pairs | undefined {
  if (!values || typeof values !== "object" || Array.isArray(values) || Object.keys(values).length > 20) return;
  const out: Pairs = [];
  for (const [name, v] of Object.entries(values)) {
    for (const one of Array.isArray(v) ? v : [v]) {
      if (!["string", "number", "boolean"].includes(typeof one)) return;
      out.push([name, String(one)]);
    }
  }
  return JSON.stringify(out).length <= 4096 ? out : undefined;
}

const answerText = (id: string, values: Pairs) =>
  [`<kk:answer form="${escape(id)}">`, ...values.filter(([, v]) => v.trim()).map(([k, v]) => `<kk:value name="${escape(k)}">${escape(v)}</kk:value>`), "</kk:answer>"].join("\n");

export function HtmlView({ tag }: { tag: Tag }) {
  const { send, events } = useContext(Chat);
  const id = tag.attrs.id ?? "";
  const title = tag.attrs.title ?? "";
  const fixed = Number(tag.attrs.height) || 0;
  const doc = useMemo(() => (app ? page(tag.inner) : ""), [tag.inner]);
  const box = useRef<HTMLElement>(null);
  const frame = useRef<HTMLIFrameElement>(null);
  const large = useRef<HTMLIFrameElement>(null);
  const [shown, setShown] = useState(false);
  const [height, setHeight] = useState(fixed || 160);
  const [staged, setStaged] = useState<Pairs>();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const answers = useMemo(() => (id ? tagsOf(events, "answer", "user").filter((a) => a.tag.attrs.form === id) : []), [events, id]);
  const sent = answers[answers.length - 1]?.time;

  useEffect(() => {
    if (!app) return;
    const seen = new IntersectionObserver(([e]) => e.isIntersecting && (setShown(true), seen.disconnect()), { rootMargin: "400px" });
    seen.observe(box.current!);
    const take = (e: MessageEvent) => {
      const own = e.source === frame.current?.contentWindow;
      if (!own && e.source !== large.current?.contentWindow) return;
      if (e.data?.kk === "height" && own && !fixed && typeof e.data.px === "number") setHeight(Math.max(40, Math.min(e.data.px, innerHeight * 0.7)));
      if (e.data?.kk === "answer") setStaged((s) => pairs(e.data.values) ?? s);
    };
    addEventListener("message", take);
    return () => (seen.disconnect(), removeEventListener("message", take));
  }, []);

  if (!app)
    return (
      <figure class="kk-html" ref={box}>
        <div class="kk-html-title">{title ? `${title} - ` : ""}HTML from the agent, drawn only in the kk app</div>
        <pre class="kk-html-source">{tag.inner.trim()}</pre>
      </figure>
    );

  const submit = async () => {
    setBusy(true);
    if (await send?.(answerText(id, staged!))) setStaged(undefined);
    setBusy(false);
  };
  const strip = (staged || sent) && (
    <span class="kk-html-answer">
      <span class={staged ? "kk-html-staged" : "muted"}>{staged ? staged.map(([k, v]) => `${k}: ${v}`).join(", ") : `Answered ${when(sent!)}`}</span>
      <Button
        label={sent && !staged ? "Send again" : "Send"}
        icon="send"
        class="small primary"
        disabled={!staged || busy || !send || !id}
        title={!send ? "This chat takes no answers" : !id ? "The agent gave this page no id" : staged ? "Send these values to the agent" : "The page has no new answer"}
        onClick={submit}
      />
    </span>
  );
  return (
    <figure class="kk-html" ref={box} data-scope={`html-${id}`}>
      <Scope>
        {title && <div class="kk-html-title">{title}</div>}
        {shown ? <iframe ref={frame} sandbox="allow-scripts" srcdoc={doc} title={title || "HTML from the agent"} style={{ height: `${height}px` }} /> : <div style={{ height: `${height}px` }} />}
        <figcaption class="diagram-bar">
          <Button label="Open" class="small" title="Open large" onClick={() => setOpen(true)} />
          {strip}
        </figcaption>
        {open && <Large title={title} doc={doc} frame={large} strip={strip} onClose={() => setOpen(false)} />}
      </Scope>
    </figure>
  );
}

// Large shows the page over the screen, started anew, with the answer under it.
function Large({ title, doc, frame, strip, onClose }: { title: string; doc: string; frame: preact.RefObject<HTMLIFrameElement | null>; strip: preact.ComponentChildren; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => dialog.current!.showModal(), []);
  return (
    <dialog ref={dialog} class="overlay viewer html-viewer" aria-label={title || "HTML from the agent"} onClose={onClose} onClick={(e) => e.target === e.currentTarget && e.currentTarget.close()}>
      <Scope>
        <div class="viewer-bar">
          <span class="kk-html-title">{title}</span>
          {strip}
          <Button label="Close" icon="close" autofocus onClick={() => dialog.current!.close()} />
        </div>
      </Scope>
      <iframe ref={frame} sandbox="allow-scripts" srcdoc={doc} title={title || "HTML from the agent"} />
    </dialog>
  );
}
