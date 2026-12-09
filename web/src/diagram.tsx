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
  const roots = [...document.styleSheets].flatMap((s) => [...s.cssRules]).filter((r) => r instanceof CSSStyleRule && r.selectorText === ":root");
  const names = roots.flatMap((r) => [...(r as CSSStyleRule).style]).filter((n) => n.startsWith("--"));
  colors = new Set(names.map((n) => rgba(v(n.slice(2)))?.hex).filter((c) => c !== undefined));
  const read = (names: string[]) => names.map((n) => rgba(v(n))!);
  greys = { paper: read(PAPER), ink: read(INK), any: read([...PAPER, ...INK]) };
  const series = CHARTS.map(v);
  const tints = CHARTS.map((n) => v(`${n}-fill`));
  charts = read(CHARTS).map((color, i) => ({ color, tint: tints[i] }));
  // cycle gives count numbered colours of a theme the colours of the list in turn.
  const cycle = (name: string, from: number, count: number, list: string[]) => Object.fromEntries([...Array(count)].map((_, i) => [`${name}${i + from}`, list[i % list.length]]));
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
      ...cycle("pie", 1, 12, series),
      ...cycle("venn", 1, 8, series),
      ...cycle("git", 0, 8, series),
      ...cycle("gitBranchLabel", 0, 8, [v("invert-text")]),
      ...cycle("gitInv", 0, 8, [bg]),
      ...cycle("cScale", 0, 12, tints),
      ...cycle("cScalePeer", 0, 12, series),
      ...cycle("cScaleInv", 0, 12, [bright]),
      ...cycle("cScaleLabel", 0, 12, [bright]),
      ...cycle("surface", 0, 5, [surface, surface2]),
      ...cycle("surfacePeer", 0, 5, [strong]),
      ...cycle("fillType", 0, 8, [surface2, surface]),
      quadrant1Fill: surface2,
      quadrant2Fill: surface,
      quadrant3Fill: surface2,
      quadrant4Fill: surface,
      quadrant1TextFill: bright,
      quadrant2TextFill: bright,
      quadrant3TextFill: bright,
      quadrant4TextFill: bright,
      quadrantPointFill: bright,
      quadrantPointTextFill: text,
      quadrantXAxisTextFill: text,
      quadrantYAxisTextFill: text,
      quadrantTitleFill: bright,
      quadrantInternalBorderStrokeFill: line,
      quadrantExternalBorderStrokeFill: strong,
      commitLabelColor: text,
      commitLabelBackground: surface,
      tagLabelColor: bright,
      tagLabelBackground: surface2,
      tagBorder: strong,
      relationLabelBackground: surface,
      archEdgeColor: dim,
      archEdgeArrowColor: dim,
      archGroupBorderColor: line,
      wardleyEvolutionColor: dim,
      faceColor: series[0],
      xyChart: { backgroundColor: bg, plotColorPalette: series.join(",") },
      radar: { graticuleColor: line },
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
      todayLineColor: bright,
      excludeBkgColor: bg,
    },
  });
}

const paint = document.createElement("canvas").getContext("2d")!;

// rgba reads any CSS colour, or gives nothing for a word that is no colour.
function rgba(color: string) {
  const read = (base: string) => ((paint.fillStyle = base), (paint.fillStyle = color), paint.fillStyle);
  const got = read("#000");
  if (got !== read("#fff")) return;
  const [r, g, b, a = 1] = got.startsWith("#") ? [1, 3, 5].map((i) => parseInt(got.slice(i, i + 2), 16)) : got.match(/[\d.]+/g)!.map(Number);
  const [max, min] = [Math.max(r, g, b), Math.min(r, g, b)];
  const d = max - min || 1;
  const hue = 60 * (max === r ? ((g - b) / d + 6) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4);
  return { hex: `#${[r, g, b].map((n) => n.toString(16).padStart(2, "0")).join("")}`, r, g, b, a, light: 0.299 * r + 0.587 * g + 0.114 * b, chroma: max - min, hue };
}

// A foreign grey that fills a shape becomes the app's dark grey of the nearest lightness, so a diagram's own colours
// keep their weight under the theme's light text, and one that paints text becomes the theme's text colour. A foreign
// colour becomes the chart colour of the nearest hue, as a dark tint where it fills a shape under text.
const PAPER = ["bg", "read-bg", "surface", "surface-2", "line", "line-strong"];
const CHARTS = [1, 2, 3, 4, 5, 6, 7, 8].map((i) => `chart-${i}`);
let charts: { color: Color; tint: string }[] = [];
const INK = ["read-strong"];
type Role = "paper" | "ink" | "any";
type Color = NonNullable<ReturnType<typeof rgba>>;
let colors = new Set<string>();
let greys: Record<Role, Color[]> = { paper: [], ink: [], any: [] };

function ownColor(color: string, role: Role) {
  const c = rgba(color);
  if (!c || !c.a || colors.has(c.hex)) return color;
  const alpha = (hex: string) => (c.a < 1 ? `${hex}${Math.round(c.a * 255).toString(16).padStart(2, "0")}` : hex);
  if (c.chroma >= 60 && role !== "ink") {
    const near = charts.reduce((a, b) => (Math.min(Math.abs(b.color.hue - c.hue), 360 - Math.abs(b.color.hue - c.hue)) < Math.min(Math.abs(a.color.hue - c.hue), 360 - Math.abs(a.color.hue - c.hue)) ? b : a));
    return alpha(role === "paper" ? near.tint : near.color.hex);
  }
  const grey = greys[role].reduce((a, b) => (Math.abs(b.light - c.light) < Math.abs(a.light - c.light) ? b : a)).hex;
  return alpha(grey);
}

const COLOR_PROPS = "fill|stroke|color|stop-color|flood-color|lighting-color|background|background-color|border|border-color|outline-color";
const TEXT = /text|label|tspan|title/i;
const roleOf = (prop: string, text: boolean): Role => (prop === "color" ? "ink" : /^(fill|background)/.test(prop) ? (text ? "ink" : "paper") : "any");
const declarations = new RegExp(`(^|[;{\\s])(${COLOR_PROPS})(\\s*:)([^;}]+)`, "gi");
const ownColors = (css: string, text: boolean) =>
  css.replace(declarations, (_, before, prop: string, colon, value: string) =>
    before + prop + colon + value.replace(/#[0-9a-f]{3,8}\b|(?:rgb|hsl)a?\([^)]*\)|\b[a-z]+\b/gi, (c) => ownColor(c, roleOf(prop.toLowerCase(), text))),
  );

// finish keeps only the app's colours in a rendered diagram, from the theme or from the diagram's own styles, and
// drops the ticks of a time axis that repeat the label before them.
function finish(svg: string) {
  const box = document.createElement("div");
  box.append(DOMPurify.sanitize(svg, { USE_PROFILES: { svg: true, svgFilters: true }, RETURN_DOM_FRAGMENT: true }));
  for (const style of box.querySelectorAll("style")) style.textContent = style.textContent!.replace(/([^{}]+)\{([^{}]*)\}/g, (_, rule, body) => `${rule}{${ownColors(body, TEXT.test(rule))}}`);
  for (const el of box.querySelectorAll("*")) {
    const text = /^(text|tspan)$/i.test(el.tagName);
    for (const attr of [...el.attributes])
      if (attr.name === "style") attr.value = ownColors(attr.value, text);
      else if (new RegExp(`^(${COLOR_PROPS})$`).test(attr.name)) attr.value = ownColor(attr.value, roleOf(attr.name, text));
  }
  for (const axis of box.querySelectorAll(".grid")) {
    let last: string | null = null;
    for (const tick of axis.querySelectorAll(":scope > .tick"))
      if (tick.textContent === last) tick.remove();
      else last = tick.textContent;
  }
  return box.innerHTML;
}

const svgs = new Map<string, Promise<string | undefined>>();

// svgOf renders a diagram once per source, or gives nothing when the source does not parse.
export function svgOf(source: string) {
  let svg = svgs.get(source);
  if (!svg) {
    if (!svgs.size) setup();
    svg = mermaid
      .parse(source, { suppressErrors: true })
      .then(async (ok) => (ok ? finish((await mermaid.render(ID, source)).svg) : undefined))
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
  // Zoom resizes the drawing instead of scaling it with a transform, which WebKit stretches as a blurred bitmap. fit is
  // where the drawing sits in the canvas at fit, and every view places it from there.
  const canvas = useRef<HTMLDivElement>(null);
  const fit = useRef<{ x: number; y: number; w: number; h: number; ch: number } | null>(null);
  useLayoutEffect(() => {
    if (view !== FIT) return;
    const c = canvas.current!.getBoundingClientRect();
    const d = canvas.current!.querySelector("svg")!.getBoundingClientRect();
    fit.current = { x: d.left - c.left, y: d.top - c.top, w: d.width, h: d.height, ch: c.height };
  }, [view, html]);
  const f = fit.current;
  const placed =
    view !== FIT && f
      ? {
          height: `${f.ch}px`,
          "--x": `${view.x + f.x * view.s}px`,
          "--y": `${view.y + f.y * view.s}px`,
          "--w": `${f.w * view.s}px`,
          "--h": `${f.h * view.s}px`,
        }
      : undefined;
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
      <div ref={canvas} class={placed ? "diagram-canvas placed" : "diagram-canvas"} style={placed} dangerouslySetInnerHTML={{ __html: html }} />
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
        {shown?.svg && <Stage key={at} svg={shown.svg} z={z} free />}
      </Scope>
    </dialog>
  );
}

const name = (source: string) => source.match(/^\s*(?:pie\s+)?title:?\s+(.+)$/m)?.[1] ?? source.split("\n").find((l) => l.trim() && !l.trim().startsWith("%%"))!.trim();

function Thumb({ source }: { source: string }) {
  const shown = useSvg(source);
  const html = useMemo(() => shown?.svg && own(shown.svg), [shown]);
  return html ? <span class="thumb-svg" dangerouslySetInnerHTML={{ __html: html }} /> : null;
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
