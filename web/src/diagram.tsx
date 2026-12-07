import mermaid from "mermaid";
import DOMPurify from "dompurify";
import { render } from "preact";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { act, flash, when } from "./api";
import type { Drawing } from "./diagrams";
import { clipboard } from "./media";
import { Button, Scope } from "./mnemonic";

// Every diagram renders with the same id, which each copy on the page replaces with its own, so that its styles and
// arrow markers do not point into another copy that may be hidden.
const ID = "kk-diagram-id";
let copies = 0;

// The theme takes its colours from the app's variables, and a diagram's own directives cannot change it.
function setup() {
  const v = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(`--${name}`).trim();
  const [bg, surface, surface2, line, strong, text, dim, bright] = ["read-bg", "surface", "surface-2", "line", "line-strong", "read-text", "text-dim", "read-strong"].map(v);
  const font = v("font-ui");
  const pie = Object.fromEntries([...Array(12)].map((_, i) => [`pie${i + 1}`, v(`series-${i % 4}`)]));
  mermaid.initialize({
    startOnLoad: false,
    securityLevel: "strict",
    suppressErrorRendering: true,
    htmlLabels: false,
    theme: "base",
    look: "classic",
    fontFamily: font,
    gantt: { useWidth: 1000, axisFormat: "%b %d" },
    secure: ["secure", "securityLevel", "startOnLoad", "maxTextSize", "suppressErrorRendering", "maxEdges", "htmlLabels", "theme", "themeVariables", "themeCSS", "fontFamily", "look", "darkMode"],
    themeVariables: {
      darkMode: true,
      background: bg,
      fontFamily: font,
      fontSize: "14px",
      radius: 0,
      strokeWidth: 1,
      primaryColor: surface2,
      primaryBorderColor: strong,
      primaryTextColor: bright,
      secondaryColor: surface,
      secondaryBorderColor: line,
      secondaryTextColor: text,
      tertiaryColor: bg,
      tertiaryBorderColor: line,
      tertiaryTextColor: text,
      mainBkg: surface2,
      nodeBorder: strong,
      nodeTextColor: bright,
      textColor: text,
      titleColor: bright,
      lineColor: dim,
      arrowheadColor: dim,
      edgeLabelBackground: bg,
      clusterBkg: surface,
      clusterBorder: line,
      noteBkgColor: surface,
      noteBorderColor: strong,
      noteTextColor: text,
      actorBkg: surface2,
      actorBorder: strong,
      actorTextColor: bright,
      actorLineColor: dim,
      signalColor: dim,
      signalTextColor: text,
      labelBoxBkgColor: surface2,
      labelBoxBorderColor: strong,
      labelTextColor: bright,
      loopTextColor: text,
      activationBkgColor: surface,
      activationBorderColor: strong,
      sequenceNumberColor: bg,
      attributeBackgroundColorOdd: surface,
      attributeBackgroundColorEven: surface2,
      ...pie,
      pieStrokeColor: bg,
      pieOuterStrokeColor: strong,
      pieSectionTextColor: bright,
      pieTitleTextColor: bright,
      pieLegendTextColor: text,
      sectionBkgColor: surface,
      sectionBkgColor2: surface,
      altSectionBkgColor: bg,
      gridColor: line,
      taskBkgColor: surface2,
      taskBorderColor: strong,
      taskTextColor: bright,
      taskTextLightColor: bright,
      taskTextDarkColor: bright,
      taskTextOutsideColor: text,
      activeTaskBkgColor: strong,
      activeTaskBorderColor: bright,
      doneTaskBkgColor: line,
      doneTaskBorderColor: strong,
      critBkgColor: v("err-bg"),
      critBorderColor: v("err-line"),
      todayLineColor: v("warn-line"),
      excludeBkgColor: bg,
    },
  });
}

const svgs = new Map<string, Promise<string | undefined>>();

// svgOf renders a diagram once per source, or gives nothing when the source does not parse.
export function svgOf(source: string) {
  let svg = svgs.get(source);
  if (!svg) {
    if (!svgs.size) setup();
    svg = mermaid
      .parse(source, { suppressErrors: true })
      .then(async (ok) => (ok ? DOMPurify.sanitize((await mermaid.render(ID, source)).svg, { USE_PROFILES: { svg: true, svgFilters: true } }) : undefined))
      .catch(() => undefined);
    svgs.set(source, svg);
  }
  return svg;
}

function useSvg(source: string) {
  const [svg, setSvg] = useState<{ source: string; svg?: string }>();
  useEffect(() => {
    let on = true;
    svgOf(source).then((s) => on && setSvg({ source, svg: s }));
    return () => (on = false);
  }, [source]);
  return svg?.source === source ? svg : undefined;
}

const own = (svg: string) => svg.replaceAll(ID, `kk-diagram-${++copies}`);

const copySource = (source: string) =>
  act(async () => {
    await clipboard().writeText(source);
    flash("Source copied.");
  });

type View = { s: number; x: number; y: number };
const FIT: View = { s: 1, x: 0, y: 0 };

function useView() {
  const [view, setView] = useState(FIT);
  const stage = useRef<HTMLDivElement>(null);
  const zoom = (by: number, px?: number, py?: number) =>
    setView((v) => {
      const r = stage.current!.getBoundingClientRect();
      const [x, y] = [px ?? r.width / 2, py ?? r.height / 2];
      const s = Math.min(8, Math.max(0.25, v.s * by));
      return { s, x: x - ((x - v.x) * s) / v.s, y: y - ((y - v.y) * s) / v.s };
    });
  return { view, setView, zoom, stage };
}

type Zoom = ReturnType<typeof useView>;

function ZoomButtons({ z }: { z: Zoom }) {
  return (
    <>
      <Button label="Zoom out" class="small" onClick={() => z.zoom(1 / 1.25)} />
      <Button label="Zoom in" class="small" onClick={() => z.zoom(1.25)} />
      <Button label="Fit" class="small" disabled={z.view === FIT} onClick={() => z.setView(FIT)} />
    </>
  );
}

// Stage shows a diagram that a drag moves and a pinch zooms. The wheel zooms everywhere when free, and in the chat
// only with Ctrl or Cmd, which a trackpad pinch also sends, so that the wheel keeps scrolling the conversation.
function Stage({ svg, z, free, onOpen }: { svg: string; z: Zoom; free?: boolean; onOpen?: () => void }) {
  const html = useMemo(() => own(svg), [svg]);
  const points = useRef(new Map<number, { x: number; y: number }>());
  const dragged = useRef(false);
  const { view, setView, zoom, stage } = z;
  const at = (x: number, y: number): [number, number] => {
    const r = stage.current!.getBoundingClientRect();
    return [x - r.left, y - r.top];
  };
  const up = (e: PointerEvent) => points.current.delete(e.pointerId);
  return (
    <div
      ref={stage}
      class={view === FIT ? "diagram-stage" : "diagram-stage moved"}
      onWheel={(e) => {
        if (!free && !e.ctrlKey && !e.metaKey) return;
        e.preventDefault();
        zoom(Math.exp(-Math.max(-50, Math.min(50, e.deltaY)) * 0.008), ...at(e.clientX, e.clientY));
      }}
      onPointerDown={(e) => {
        if (e.button) return;
        e.currentTarget.setPointerCapture(e.pointerId);
        points.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
        dragged.current = false;
      }}
      onPointerMove={(e) => {
        const p = points.current;
        const last = p.get(e.pointerId);
        if (!last) return;
        const [dx, dy] = [e.clientX - last.x, e.clientY - last.y];
        if (p.size === 1) {
          if (!dragged.current && Math.hypot(dx, dy) < 3) return;
          setView((v) => ({ ...v, x: v.x + dx, y: v.y + dy }));
        } else {
          const other = [...p].find(([id]) => id !== e.pointerId)![1];
          zoom(Math.hypot(e.clientX - other.x, e.clientY - other.y) / Math.hypot(last.x - other.x, last.y - other.y), ...at((e.clientX + other.x) / 2, (e.clientY + other.y) / 2));
        }
        dragged.current = true;
        p.set(e.pointerId, { x: e.clientX, y: e.clientY });
      }}
      onPointerUp={up}
      onPointerCancel={up}
      onClick={() => !dragged.current && onOpen?.()}
    >
      <div class="diagram-canvas" style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.s})` }} dangerouslySetInnerHTML={{ __html: html }} />
    </div>
  );
}

// Diagram takes the place of a diagram's code block in a message. The source stays one button away.
function Diagram({ source, svg, onOpen }: { source: string; svg: string; onOpen: () => void }) {
  const z = useView();
  const [code, setCode] = useState(false);
  return (
    <Scope>
      <figure class="diagram" data-scope="diagram">
        {code ? (
          <pre>
            <code>{source}</code>
          </pre>
        ) : (
          <Stage svg={svg} z={z} onOpen={onOpen} />
        )}
        <figcaption class="diagram-bar">
          {!code && <ZoomButtons z={z} />}
          {!code && <Button label="Open" class="small" title="Open large; Ctrl or Cmd with the wheel zooms here" onClick={onOpen} />}
          <Button label="Source" class={code ? "small on" : "small"} onClick={() => setCode(!code)} />
          {code && <Button label="Copy source" class="small" onClick={() => copySource(source)} />}
        </figcaption>
      </figure>
    </Scope>
  );
}

// mount replaces the diagram code blocks of a message with diagrams once they have rendered. A block that does not
// parse stays code.
export async function mount(box: HTMLElement) {
  const blocks = [...box.querySelectorAll("pre > code.language-mermaid")].map(async (code) => {
    const source = code.textContent!.trim();
    return { pre: code.parentElement!, source, svg: await svgOf(source) };
  });
  const shown = (await Promise.all(blocks)).filter((b) => b.svg && b.pre.isConnected);
  const list = shown.map((b) => b.source);
  shown.forEach(({ pre, source, svg }, i) => {
    const host = document.createElement("div");
    host.className = "diagram-host";
    pre.replaceWith(host);
    render(<Diagram source={source} svg={svg!} onOpen={() => openViewer(list, i)} />, host);
  });
}

export function openViewer(list: string[], at: number) {
  const host = document.body.appendChild(document.createElement("div"));
  render(<Viewer list={list} first={at} onClose={() => (render(null, host), host.remove())} />, host);
}

// Viewer opens a diagram over the page like the image viewer, zooms with the wheel and steps through the others.
function Viewer({ list, first, onClose }: { list: string[]; first: number; onClose: () => void }) {
  const [at, setAt] = useState(first);
  const dialog = useRef<HTMLDialogElement>(null);
  const z = useView();
  const shown = useSvg(list[at]);
  useLayoutEffect(() => dialog.current!.showModal(), []);
  const step = (by: number) => {
    setAt((at + by + list.length) % list.length);
    z.setView(FIT);
  };
  const keys: Record<string, () => void> = { "+": () => z.zoom(1.25), "=": () => z.zoom(1.25), "-": () => z.zoom(1 / 1.25), "0": () => z.setView(FIT) };
  if (list.length > 1) Object.assign(keys, { ArrowLeft: () => step(-1), ArrowRight: () => step(1) });
  return (
    <dialog
      ref={dialog}
      class="overlay viewer diagram-viewer"
      aria-label="Diagram"
      onClose={onClose}
      onClick={(e) => e.target === e.currentTarget && e.currentTarget.close()}
      onKeyDown={(e) => keys[e.key]?.()}
    >
      <Scope>
        <div class="viewer-bar">
          {list.length > 1 && (
            <span class="viewer-steps">
              <Button label="Previous" class="small" onClick={() => step(-1)} />
              <span>
                {at + 1} / {list.length}
              </span>
              <Button label="Next" class="small" onClick={() => step(1)} />
            </span>
          )}
          <span class="viewer-tools">
            {shown?.svg && <ZoomButtons z={z} />}
            <Button label="Copy source" class="small" onClick={() => copySource(list[at])} />
          </span>
          <Button label="Close" icon="close" autofocus onClick={() => dialog.current!.close()} />
        </div>
        {shown?.svg ? (
          <Stage key={at} svg={shown.svg} z={z} free />
        ) : (
          shown && (
            <pre class="diagram-source">
              <code>{list[at]}</code>
            </pre>
          )
        )}
      </Scope>
    </dialog>
  );
}

const name = (source: string) => source.match(/^\s*(?:pie\s+)?title:?\s+(.+)$/m)?.[1] ?? source.split("\n").find((l) => l.trim() && !l.trim().startsWith("%%"))!.trim();

function Thumb({ source }: { source: string }) {
  const shown = useSvg(source);
  const html = useMemo(() => shown?.svg && own(shown.svg), [shown]);
  if (!shown) return null;
  return html ? <span class="thumb-svg" dangerouslySetInnerHTML={{ __html: html }} /> : <pre>{source}</pre>;
}

// DiagramList shows every diagram of a conversation as a thumbnail that opens in the viewer.
export function DiagramList({ items }: { items: Drawing[] }) {
  const list = items.map((d) => d.source);
  return (
    <div class="media diagrams">
      {items.map((d, i) => (
        <figure key={d.source} data-scope="media">
          <button type="button" class="thumb" aria-label="Open diagram" onClick={() => openViewer(list, i)}>
            <Thumb source={d.source} />
          </button>
          <figcaption>
            <span class="name" title={name(d.source)}>
              {name(d.source)}
            </span>
            <time dateTime={d.time}>{when(d.time)}</time>
          </figcaption>
          <Scope>
            <div class="row">
              <Button label="Open" class="small" onClick={() => openViewer(list, i)} />
              <Button label="Copy source" class="small" onClick={() => copySource(d.source)} />
            </div>
          </Scope>
        </figure>
      ))}
    </div>
  );
}
