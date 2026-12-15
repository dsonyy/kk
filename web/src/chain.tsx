import type { ComponentChildren, JSX } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import type { Conversation, Subagent } from "./api";

// An edge leads from a session to its review agent, or from a session or subagent to a subagent it started.
type Edge = { from: string; to: string; agent?: boolean; review?: boolean };

// A talk joins two sessions whose agents sent each other messages with kk send, a above b in the list, with a head at
// each end that got a message.
type Talk = { a: string; b: string; toA: boolean; toB: boolean; lane: number };

// A row is a session's card, or with a set the card of one of its subagents, depth levels below the session's agent.
export type Row = { id: string; c: Conversation; a?: Subagent; depth: number };

export type Chains = {
  // The list with each review agent right below its session, and each session's subagents right below it.
  order: Row[];
  edges: Edge[];
  talks: Talk[];
  // The lane of each line that leaves a card, by trunk, counted outwards from the cards. Talks lie outside them all.
  lane: Map<string, number>;
  lanes: number;
  // The neighbours of a session that are not in the list, such as filtered out, folded or in another group.
  reviews: Map<string, Conversation>;
  reviewedBy: Map<string, Conversation[]>;
  talksWith: Map<string, Conversation[]>;
  // The subagents of a session that fold away, whether they are folded or not.
  folded: Map<string, Subagent[]>;
};

// The trunk of an edge: the lines to a card's subagents leave it apart from the one to its review agent.
const trunk = (e: Edge) => (e.agent ? `${e.from}>` : e.from);

// shownAgents lists the subagents of a session as a tree, each below the one that started it. Folded, it keeps the
// running ones, the failed ones while the session is open, and those that started one of these.
function shownAgents(c: Conversation, all: boolean): Map<string, Subagent[]> {
  const list = c.subagents ?? [];
  const ids = new Set(list.map((a) => a.id));
  const kids = new Map<string, Subagent[]>();
  for (const a of list) {
    const p = a.parent && ids.has(a.parent) ? a.parent : c.id;
    kids.set(p, [...(kids.get(p) ?? []), a]);
  }
  const shown = (a: Subagent): boolean => all || a.state === "running" || (a.state === "failed" && !c.closed) || (kids.get(a.id) ?? []).some(shown);
  for (const [p, k] of kids) kids.set(p, k.filter(shown));
  return kids;
}

// arrange puts each review agent below its session and each session's subagents below it, and finds the sessions that
// talk to each other.
export function arrange(list: Conversation[], all: Conversation[], unfolded: (c: Conversation) => boolean = () => false): Chains {
  const byId = new Map(all.map((c) => [c.id, c]));
  const listed = new Set(list.map((c) => c.id));
  const kids = new Map<string, Conversation[]>();
  const reviews = new Map<string, Conversation>();
  const reviewedBy = new Map<string, Conversation[]>();
  for (const c of all) {
    const r = c.reviews && byId.get(c.reviews);
    if (!r) continue;
    if (listed.has(c.id) && listed.has(r.id)) kids.set(r.id, [...(kids.get(r.id) ?? []), c]);
    else if (listed.has(c.id)) reviews.set(c.id, r);
    else if (listed.has(r.id)) reviewedBy.set(r.id, [...(reviewedBy.get(r.id) ?? []), c]);
  }

  const order: Row[] = [];
  const edges: Edge[] = [];
  const lane = new Map<string, number>();
  const folded = new Map<string, Subagent[]>();
  const placed = new Set<string>();
  // A line keeps clear of the lines of the cards below it, which lie inside its span.
  const branch = (c: Conversation, agents: Map<string, Subagent[]>, from: string, depth: number): number => {
    const out = agents.get(from) ?? [];
    let outer = -1;
    for (const a of out) {
      edges.push({ from, to: a.id, agent: true });
      order.push({ id: a.id, c, a, depth });
      outer = Math.max(outer, branch(c, agents, a.id, depth + 1));
    }
    if (!out.length) return -1;
    lane.set(`${from}>`, outer + 1);
    return outer + 1;
  };
  const walk = (c: Conversation): number => {
    placed.add(c.id);
    order.push({ id: c.id, c, depth: 0 });
    const kept = shownAgents(c, false);
    const shown = new Set([...kept.values()].flat().map((a) => a.id));
    const hidden = (c.subagents ?? []).filter((a) => !shown.has(a.id));
    if (hidden.length) folded.set(c.id, hidden);
    const agents = hidden.length && unfolded(c) ? shownAgents(c, true) : kept;
    let outer = branch(c, agents, c.id, 0);
    for (const k of kids.get(c.id) ?? []) {
      edges.push({ from: c.id, to: k.id, review: true });
      outer = Math.max(outer, walk(k));
    }
    if (!kids.has(c.id)) return outer;
    lane.set(c.id, outer + 1);
    return outer + 1;
  };
  for (const c of list) {
    if (placed.has(c.id)) continue;
    const r = c.reviews && listed.has(c.reviews) ? byId.get(c.reviews)! : c;
    if (!placed.has(r.id)) walk(r);
  }
  const base = lane.size ? Math.max(...lane.values()) + 1 : 0;

  // Two sessions talk until one of them is closed.
  const row = new Map(order.map((r, i) => [r.id, i] as const));
  const pairs = new Map<string, Talk>();
  const talksWith = new Map<string, Conversation[]>();
  const partner = (id: string, c: Conversation) => {
    const now = talksWith.get(id) ?? [];
    if (!now.includes(c)) talksWith.set(id, [...now, c]);
  };
  for (const from of all) {
    for (const id of from.talks ?? []) {
      const to = byId.get(id);
      if (!to || from.closed || to.closed) continue;
      if (listed.has(from.id) && listed.has(to.id)) {
        const [a, b] = row.get(from.id)! < row.get(to.id)! ? [from.id, to.id] : [to.id, from.id];
        const t = pairs.get(`${a} ${b}`) ?? { a, b, toA: false, toB: false, lane: 0 };
        if (to.id === a) t.toA = true;
        else t.toB = true;
        pairs.set(`${a} ${b}`, t);
      } else if (listed.has(from.id)) partner(from.id, to);
      else if (listed.has(to.id)) partner(to.id, from);
    }
  }
  // A shorter talk lies closer to the cards, and talks that overlap take lanes of their own.
  const talks = [...pairs.values()].sort((x, y) => row.get(x.b)! - row.get(x.a)! - (row.get(y.b)! - row.get(y.a)!));
  const taken: Talk[] = [];
  for (const t of talks) {
    const overlaps = (u: Talk) => row.get(u.a)! <= row.get(t.b)! && row.get(t.a)! <= row.get(u.b)!;
    for (t.lane = base; taken.some((u) => u.lane === t.lane && overlaps(u)); t.lane++);
    taken.push(t);
  }
  const lanes = Math.max(base, ...talks.map((t) => t.lane + 1));
  return { order, edges, talks, lane, lanes, reviews, reviewedBy, talksWith, folded };
}

const PORT = 7;
const STEP = 7;
// Where a line enters a card, level with its title, and where it leaves it, near the bottom. A talk meets each card level
// with its title.
const IN = 17;
const OUT = 13;

export const gutter = (lanes: number) => (lanes ? PORT + lanes * STEP + 3 : 0);

type Box = { top: number; bottom: number; right: number };

// ChainLinks draws the lines in the gutter on the right of the cards: one leaves the right side of a card and enters the
// right side of each subagent or review agent it started, and a talk joins the right sides of two sessions.
export function ChainLinks({ chains, hot, children }: { chains: Chains; hot?: (id: string) => boolean; children: ComponentChildren }) {
  const ref = useRef<HTMLDivElement>(null);
  const [boxes, setBoxes] = useState<Map<string, Box>>(new Map());
  // Cards that trade places keep their sizes, so a new order has to measure again.
  const key = [...chains.edges.map((e) => `${e.from}>${e.to}`), ...chains.talks.map((t) => `${t.a}-${t.b}`)].join() + "|" + chains.order.map((r) => r.id).join();
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !chains.edges.length && !chains.talks.length) return;
    const measure = () => {
      const base = el.getBoundingClientRect();
      const next = new Map<string, Box>();
      el.querySelectorAll<HTMLElement>("[data-chain]").forEach((t) => {
        const r = t.getBoundingClientRect();
        if (r.height) next.set(t.dataset.chain!, { top: r.top - base.top, bottom: r.bottom - base.top, right: r.right - base.left });
      });
      setBoxes((cur) => (same(cur, next) ? cur : next));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    el.querySelectorAll("[data-chain]").forEach((t) => observer.observe(t));
    return () => observer.disconnect();
  }, [key]);

  const paths: JSX.Element[] = [];
  const from = new Map<string, Edge[]>();
  for (const e of chains.edges) from.set(trunk(e), [...(from.get(trunk(e)) ?? []), e]);
  for (const [key, out] of from) {
    const id = out[0].from;
    const agent = !!out[0].agent;
    const a = boxes.get(id);
    const ends = out.map((e) => [e, boxes.get(e.to)] as const).filter((x): x is readonly [Edge, Box] => !!x[1]);
    if (!a || !ends.length) continue;
    const x = a.right + PORT + chains.lane.get(key)! * STEP + 0.5;
    // The line to a card's subagents runs inside the line to its review agent, so it leaves below it and they never cross.
    const y0 = Math.round(a.bottom - (!agent && chains.lane.has(`${id}>`) ? OUT + STEP : OUT)) + 0.5;
    const yEnd = Math.round(ends[ends.length - 1][1].top + IN) + 0.5;
    const on = hot?.(id);
    const kind = agent ? " agent" : out.every((e) => e.review) ? " review" : "";
    paths.push(<path key={`t${key}`} class={`trunk${kind}${on ? " on" : ""}`} d={`M${a.right} ${y0}H${x}V${yEnd}`} />);
    paths.push(<rect key={`p${key}`} class={`port${kind}${on ? " on" : ""}`} x={a.right} y={y0 - 1.5} width={3} height={3} />);
    for (const [e, b] of ends) {
      const y = Math.round(b.top + IN) + 0.5;
      const lit = on || hot?.(e.to);
      const cls = [lit && "on", agent && "agent", e.review && "review"].filter(Boolean).join(" ");
      // A lit card lights its whole way from the one that started it.
      if (lit && !on) paths.push(<path key={`w${e.to}`} class="leg on" d={`M${a.right} ${y0}H${x}V${y}`} />);
      paths.push(<path key={`l${e.to}`} class={`leg ${cls}`} d={`M${x} ${y}H${b.right + 5}`} />);
      paths.push(head(`h${e.to}`, cls, b, y));
    }
  }
  for (const t of chains.talks) {
    const a = boxes.get(t.a);
    const b = boxes.get(t.b);
    if (!a || !b) continue;
    const x = Math.max(a.right, b.right) + PORT + t.lane * STEP + 0.5;
    const ya = Math.round(a.top + IN) + 0.5;
    const yb = Math.round(b.top + IN) + 0.5;
    const cls = `talk${hot?.(t.a) || hot?.(t.b) ? " on" : ""}`;
    paths.push(<path key={`k${t.a}-${t.b}`} class={`leg ${cls}`} d={`M${a.right + (t.toA ? 5 : 0)} ${ya}H${x}V${yb}H${b.right + (t.toB ? 5 : 0)}`} />);
    for (const [end, box, y, to] of [["a", a, ya, t.toA], ["b", b, yb, t.toB]] as const) {
      paths.push(to ? head(`k${t.a}-${t.b}${end}`, cls, box, y) : <rect key={`k${t.a}-${t.b}${end}`} class={`port ${cls}`} x={box.right} y={y - 1.5} width={3} height={3} />);
    }
  }
  return (
    <div class="chained" ref={ref} style={{ "--gutter": `${gutter(chains.lanes)}px` }}>
      {children}
      {paths.length > 0 && (
        <svg class="chain-links" aria-hidden="true">
          {paths}
        </svg>
      )}
    </div>
  );
}

const head = (key: string, cls: string, b: Box, y: number) => (
  <path key={key} class={`head ${cls}`} d={`M${b.right + 5} ${y - 3.5}L${b.right + 1} ${y}L${b.right + 5} ${y + 3.5}Z`} />
);

function same(a: Map<string, Box>, b: Map<string, Box>) {
  if (a.size !== b.size) return false;
  for (const [k, v] of a) {
    const w = b.get(k);
    if (!w || w.top !== v.top || w.bottom !== v.bottom || w.right !== v.right) return false;
  }
  return true;
}

// ChainRefs names the neighbours a card has outside the drawn lines, each a link that opens it.
export function ChainRefs({ chains, id, onOpen }: { chains: Chains; id: string; onOpen: (id: string) => void }) {
  const reviews = chains.reviews.get(id);
  const refs: [string, Conversation][] = [
    ...(reviews ? [["Reviews", reviews] as [string, Conversation]] : []),
    ...(chains.reviewedBy.get(id) ?? []).map((c) => ["Reviewed by", c] as [string, Conversation]),
    ...(chains.talksWith.get(id) ?? []).map((c) => ["Talks with", c] as [string, Conversation]),
  ];
  if (!refs.length) return null;
  return (
    <div class="chain-refs">
      {refs.map(([word, c]) => (
        <button
          type="button"
          class="chain-ref"
          key={c.id}
          title={`Open ${c.title || "Untitled"}`}
          onClick={(e) => {
            e.stopPropagation();
            onOpen(c.id);
          }}
        >
          <i class={`icon icon-${word === "Talks with" ? "send" : "chain"}`} />
          <span>{word}</span>
          <bdi>{c.title || "Untitled"}</bdi>
        </button>
      ))}
    </div>
  );
}
