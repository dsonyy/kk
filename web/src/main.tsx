import { idle } from "./carry";
import type * as preact from "preact";
import { createContext, render } from "preact";
import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { marked } from "marked";
import DOMPurify from "dompurify";
import { act, api, flash, harnessLabel, usageLabel, usageTitle, when, type Attachment, type Conversation, type Event, type Harness, type PastSession, type Repo, type Rewind } from "./api";
import { Controls } from "./controls";
import { DirField } from "./dirpicker";
import { Glenz } from "./glenz";
import { Load } from "./load";
import { ImageViewer, linkImages, showImages } from "./images";
import { fitTables } from "./tables";
import { mountTables } from "./tableview";
import { CardTitle, Star } from "./card";
import { arrange, ChainLinks, ChainRefs, type Chains } from "./chain";
import { AgentsFold, AgentTile, agentState, useUnfolded } from "./subagents";
import { byActivity, byName, bySidebar, Filters, matches, shortName, useFilter, acknowledge, blinks } from "./filter";
import { keep, useDraft } from "./drafts";
import { Attachments, PromptInput, useSkills, withPaths } from "./prompt";
import { UserMessage, useRewind } from "./rewind";
import { SettingsView } from "./settings";
import { Button, Check, Field, Scope } from "./mnemonic";
import { Terminal } from "./terminal";
import { BrowserPage, BrowserPreview, BrowserView, type BrowserTab } from "./browser";
import { Media, media } from "./media";
import { Diagrams, loadDiagram, useDrawings } from "./diagrams";
import { Logs, reportErrors } from "./logs";
import { ScheduleDialog, scheduleText } from "./schedule";
import { Stats } from "./stats";
import { PullRequests, reviewed } from "./prs";
import { Queue } from "./queue";
import { Review } from "./review";
import { deliver, type Alert } from "./notify";
import { escape, own, parseTags, type Side, type Tag as KkTag } from "./tags";
import { Chat, TagView, type Ui } from "./tagviews";
import { createPortal } from "preact/compat";
import "./app.css";

const COORDINATOR = "coordinator";
// How many events a conversation loads at first, and how many more each time the user scrolls up to the oldest.
const CHUNK = 200;
// A directory shows its sessions in the views of the second level; the global tabs are the same in every directory.
const views = ["Agents", "Review", "Stats", "Browser", "Queue"] as const;
const globals = ["Logs", "Tmux", "Settings"] as const;
type Tab = (typeof views)[number] | (typeof globals)[number];
const isView = (t: Tab) => (views as readonly string[]).includes(t);

reportErrors();

// A konduktor names a session as a link to session:<id>. The link becomes an empty slot that SessionRef fills with the
// session's current title instead of the written one.
marked.use({
  renderer: {
    link({ href }) {
      return href.startsWith("session:") ? `<span data-session="${href.slice(8)}"></span>` : false;
    },
  },
});

const Sessions = createContext<{ list: Conversation[]; show: (id: string) => void }>({ list: [], show: () => {} });

function SessionRef({ id, list, show }: { id: string; list: Conversation[]; show: (id: string) => void }) {
  const c = list.find((x) => x.id === id);
  if (!c) return <span class="session-ref unknown mono">{id}</span>;
  return (
    <button type="button" class="session-ref" title={c.title || "Untitled"} onClick={() => show(id)}>
      <Dot c={c} />
      <bdi>{c.title || "Untitled"}</bdi>
    </button>
  );
}

// The user's own ticks of the task lists in messages, per session, message and checkbox, where they differ from the agent's.
const columnWidths: Record<string, number> = JSON.parse(localStorage.getItem("kk.widths") || "{}");

const ticked: Record<string, boolean> = JSON.parse(localStorage.getItem("kk.ticked") || "{}");
const taskBoxes = (box: HTMLElement) => [...box.querySelectorAll<HTMLInputElement>("li > input[type=checkbox]")];

const mdCache = new Map<string, { html: string; tags: KkTag[] }>();
// side says who typed the text: the user or kk into the agent, or the agent. The kk tags of the other side stay text.
function Markdown({ text, images = [], tasks, side = "agent" }: { text: string; images?: Attachment[]; tasks?: string; side?: Side }) {
  const key = `${side}\0${images.length ? `${text}\0${images.map((i) => i.url).join("\0")}` : text}`;
  let parsed = mdCache.get(key);
  if (parsed === undefined) {
    const { text: md, tags } = parseTags(text, side);
    let html = DOMPurify.sanitize(marked.parse(md, { async: false, gfm: true, breaks: true }) as string);
    if (images.length) {
      const box = document.createElement("template");
      box.innerHTML = html;
      showImages(box.content, images);
      html = box.innerHTML;
    }
    parsed = { html, tags };
    mdCache.set(key, parsed);
  }
  const { html, tags } = parsed;
  const box = useRef<HTMLDivElement>(null);
  const [slots, setSlots] = useState<HTMLElement[]>([]);
  useLayoutEffect(() => setSlots(tags.length ? [...box.current!.querySelectorAll<HTMLElement>("[data-kk]")] : []), [html]);
  const { list, show } = useContext(Sessions);
  useLayoutEffect(() => {
    linkImages(box.current!);
    fitTables(box.current!, key);
    mountTables(box.current!);
    if (box.current!.querySelector("code.language-mermaid")) loadDiagram().then((m) => m.mount(box.current!));
  }, [html]);
  useLayoutEffect(() => {
    for (const slot of box.current!.querySelectorAll<HTMLElement>("[data-session]")) render(<SessionRef id={slot.dataset.session!} list={list} show={show} />, slot);
  }, [html, list]);
  useLayoutEffect(() => {
    if (!tasks) return;
    taskBoxes(box.current!).forEach((b, n) => {
      b.disabled = false;
      b.checked = ticked[`${tasks}/${n}`] ?? b.defaultChecked;
    });
  }, [html, tasks]);
  const tick = (e: MouseEvent) => {
    const b = e.target as HTMLInputElement;
    if (b.type !== "checkbox" || !b.matches("li > input")) return;
    e.stopPropagation();
    const key = `${tasks}/${taskBoxes(box.current!).indexOf(b)}`;
    if (b.checked === b.defaultChecked) delete ticked[key];
    else ticked[key] = b.checked;
    localStorage.setItem("kk.ticked", JSON.stringify(ticked));
  };
  return (
    <>
      <div ref={box} class="md" onClick={tick} dangerouslySetInnerHTML={{ __html: html }} />
      {slots.map((slot) => createPortal(<TagView tag={tags[Number(slot.dataset.kk)]} ui={ui} />, slot))}
    </>
  );
}

const ui: Ui = {
  Md: ({ text, side }) => <Markdown text={text} side={side} />,
  SessionRef: ({ id }) => {
    const { list, show } = useContext(Sessions);
    return <SessionRef id={id} list={list} show={show} />;
  },
};

// The open panels in order. Pinned ones stay until hidden; the one marked with ~ is reused by the next session the user
// opens, so at most one panel is unpinned.
type Panel = { id: string; pinned: boolean };

// Where the page is: the tab, the directory (empty until there is one), that directory's open panels and the session under review.
// The hash holds it as tab/directory/panels/review. A hash from before the directories holds only the panels.
type Place = { tab: Tab; dir: string; panels: Panel[]; review: string };

function readHash(): Place & { legacy: boolean } {
  const hash = location.hash.slice(1);
  if (!hash.includes("/")) return { tab: "Agents", dir: "", panels: parsePanels(decodeURIComponent(hash)), review: "", legacy: !!hash };
  const [tab, dir, panels = "", review = ""] = hash.split("/");
  return { tab: [...views, ...globals].find((t) => t.toLowerCase() === tab) ?? "Agents", dir: decodeURIComponent(dir), panels: parsePanels(panels), review, legacy: false };
}

const hashOf = (p: Place) => `${p.tab.toLowerCase()}/${encodeURIComponent(p.dir)}/${p.panels.map((x) => (x.pinned ? x.id : `~${x.id}`)).join(",")}${p.review ? `/${p.review}` : ""}`;

// The panels each directory had open, so coming back to it shows them again.
function storedPanels(): Record<string, Panel[]> {
  try {
    return JSON.parse(localStorage.getItem("kk.panels") || "{}");
  } catch {
    return {};
  }
}

function parsePanels(text: string): Panel[] {
  const out: Panel[] = [];
  for (const part of text.split(",")) {
    const id = part.replace(/^~/, "");
    if (id && !out.some((p) => p.id === id)) out.push({ id, pinned: !part.startsWith("~") });
  }
  const slot = out.map((p) => p.pinned).lastIndexOf(false);
  return out.map((p, i) => ({ ...p, pinned: p.pinned || i !== slot }));
}

localStorage.removeItem("kk.konduktorPin");

// A page that outlives a restart of the server still runs the build it was loaded with. It loads the server's build once:
// a page that still differs after that does not load again.
let serverBuild = "";

// Unsent text that is not kept as a draft and a field being edited keep the old build until the text is sent or cleared and the field left.
function reloadIfStale() {
  const page = document.querySelector("meta[name=kk-build]")?.getAttribute("content");
  if (!page || !serverBuild || serverBuild === page || sessionStorage.getItem("kk.reloadedFor") === serverBuild) return;
  if (!idle()) return;
  sessionStorage.setItem("kk.reloadedFor", serverBuild);
  location.reload();
}
setInterval(reloadIfStale, 1000);

// The kk app opens the session of a clicked notification, also one clicked before the page has loaded the sessions.
let toOpen = "";
let poke = () => {};
window.addEventListener("kk:open", (e) => {
  toOpen = (e as CustomEvent<string>).detail;
  poke();
});

function App() {
  const [sessions, setList] = useState<Conversation[]>([]);
  const [, setAcknowledged] = useState(0);
  // browserRev grows whenever the tabs of kk's browser change, so the Browser view loads its list again.
  const [browserRev, setBrowserRev] = useState(0);
  // The sessions that have a tab in kk's browser show a small live picture of it in their head.
  const [browsing, setBrowsing] = useState<string[]>([]);
  useEffect(() => {
    api<BrowserTab[]>("GET", "/api/browser")
      .then((tabs) => setBrowsing(tabs.map((t) => t.id)))
      .catch(() => {});
  }, [browserRev]);
  const [filter, setFilter] = useFilter();
  const [place, setPlace] = useState<Place>(readHash);
  const placeRef = useRef(place);
  const { tab, dir, panels } = place;
  const open = panels.map((p) => p.id);
  // A directory opens with the view the user looked at last.
  const lastView = useRef<Tab>(isView(tab) ? tab : "Agents");
  if (isView(tab)) lastView.current = tab;
  // The review lies over the Agents or the Queue view it was opened from, which stays as it was underneath.
  const under = useRef<Tab>("Agents");
  if (tab === "Agents" || tab === "Queue") under.current = tab;
  const beneath = tab === "Review" ? under.current : tab;
  const mine = sessions.filter((c) => c.project === dir);
  const shown = mine.filter((c) => matches(filter, c));
  const list = [...shown].sort(bySidebar);
  const empty = mine.length ? "No sessions match the filters." : dir ? "No sessions in this directory." : sessions.length ? "Pick a directory in More." : "No sessions yet.";
  const filters = () => <Filters sessions={mine} shown={shown.length} filter={filter} onChange={setFilter} />;
  // Groups whose sessions are all closed start collapsed; opening one lasts until the page reloads.
  const [unfolded, setUnfolded] = useState<string[]>([]);
  const unfold = (key: string, on: boolean) => setUnfolded(on ? [...unfolded, key] : unfolded.filter((k) => k !== key));
  const [details, setDetails] = useState<Record<string, Conversation>>({});
  const [creating, setCreating] = useState(false);
  const [widths, setWidths] = useState(columnWidths);
  // The directories whose review was opened; each keeps its own in the page.
  const reviewDirs = useRef<string[]>([]);
  if (tab === "Review" && !reviewDirs.current.includes(dir)) reviewDirs.current.push(dir);
  const opened = useRef<Partial<Record<Tab, boolean>>>({});
  const reviews = useRef<Record<string, string>>({});
  const loaded = useRef(new Set<string>());
  const onAlert = useRef((_: Alert) => {});
  const onOpen = useRef((_: string) => {});
  const [, setPoked] = useState(0);
  poke = () => setPoked((n) => n + 1);
  const isOpen = (id: string) => placeRef.current.panels.some((p) => p.id === id);
  // The review agent whose chat the review shows.
  const reviewer = useRef<string | undefined>(undefined);
  const isRead = (id: string) => isOpen(id) || id === reading.current || id === reviewer.current;

  // Moving to another directory brings back the panels it had open.
  const go = (next: Partial<Place>) => {
    const cur = placeRef.current;
    const p = { ...cur, ...next };
    if (next.dir !== undefined && next.dir !== cur.dir && !next.panels) p.panels = storedPanels()[p.dir] ?? [];
    // The session under review belongs to the directory it was opened in, and coming back to the directory brings it back.
    if (next.dir !== undefined && next.dir !== cur.dir) reviews.current[cur.dir] = cur.review;
    if (next.dir !== undefined && next.dir !== cur.dir && next.review === undefined) p.review = reviews.current[p.dir] ?? "";
    placeRef.current = p;
    setPlace(p);
    const stored = { ...storedPanels(), [p.dir]: p.panels };
    if (!p.panels.length) delete stored[p.dir];
    localStorage.setItem("kk.panels", JSON.stringify(stored));
    location.hash = hashOf(p);
  };
  const setOpen = (next: Panel[]) => go({ panels: next });
  const hide = (id: string) => setOpen(placeRef.current.panels.filter((p) => p.id !== id));
  // Unpinning a panel makes it the reusable one, so the panel that held that place stays open as a pinned one.
  const pin = (id: string, on: boolean) => setOpen(placeRef.current.panels.map((p) => (p.id === id ? { id, pinned: on } : { ...p, pinned: p.pinned || !on })));
  const pick = (d: string) => {
    setAway(undefined);
    const t = placeRef.current.tab;
    go({ tab: isView(t) ? t : lastView.current, dir: d });
  };

  // The running konduktors; undefined until they are loaded. The panel shows the pinned one, else the one of the directory.
  const [konduktors, setKonduktors] = useState<Conversation[]>();
  // The konduktor the visible panel shows, which the user reads.
  const reading = useRef<string | undefined>(undefined);
  // The session the Queue view shows, and the next one, loaded ahead so it arrives ready.
  const queued = useRef<string[]>([]);
  const [queuedIds, setQueued] = useState<string[]>([]);
  queued.current = beneath === "Queue" ? queuedIds : [];
  const loadList = useCallback(
    () =>
      act(async () => {
        const [list, ks] = await Promise.all([api<Conversation[]>("GET", "/api/conversations?all=1"), api<Conversation[]>("GET", "/api/konduktors")]);
        setList(list);
        setKonduktors(ks);
      }),
    [],
  );
  // Where the loaded events of each open conversation start; scrolling up moves it back.
  const starts = useRef<Record<string, number>>({});
  const loadDetail = useCallback(async (id: string, from?: number) => {
    if (from !== undefined) starts.current[id] = from;
    const start = starts.current[id];
    try {
      const c = await api<Conversation>("GET", `/api/conversations/${id}?tail=${CHUNK}${start === undefined ? "" : `&from=${start}`}`);
      starts.current[id] = c.from;
      setDetails((d) => ({ ...d, [id]: c }));
      loaded.current.add(id);
      if (c.unread && (isRead(id) || queued.current[0] === id) && document.hasFocus()) {
        await api("POST", `/api/conversations/${id}/seen`, {});
      }
    } catch (e) {
      // A session out of sight keeps what it showed: the refresh is tried again when it is shown.
      if (!isOpen(id)) return;
      // A failed load leaves a panel that has something to show when it is pinned, or when kk could not be reached at all,
      // as during its restart.
      const unreachable = e instanceof TypeError;
      if (!(loaded.current.has(id) && (unreachable || placeRef.current.panels.find((p) => p.id === id)?.pinned))) hide(id);
      flash((e as Error).message);
    }
  }, []);

  // A hash from before the directories lists panels of any directory: each goes to its own, and the page to the first one's.
  const legacy = useRef(readHash().legacy);
  useEffect(() => {
    if (!legacy.current || !sessions.length) return;
    legacy.current = false;
    const byDir: Record<string, Panel[]> = {};
    for (const p of placeRef.current.panels) {
      const project = sessions.find((c) => c.id === p.id)?.project;
      if (project) (byDir[project] ??= []).push(p);
    }
    const first = Object.keys(byDir)[0];
    if (first === undefined) return;
    localStorage.setItem("kk.panels", JSON.stringify({ ...storedPanels(), ...byDir }));
    go({ dir: first, panels: byDir[first] });
  }, [sessions, place]);

  useEffect(() => {
    loadList();
    const pending = new Set<string>();
    let timer = 0;
    const source = new EventSource("/api/events");
    source.addEventListener("build", (e) => {
      serverBuild = e.data;
      reloadIfStale();
    });
    source.addEventListener("notification", (e) => onAlert.current(JSON.parse(e.data)));
    source.addEventListener("browser", () => setBrowserRev((n) => n + 1));
    source.onmessage = (e) => {
      pending.add(e.data);
      clearTimeout(timer);
      timer = window.setTimeout(() => {
        loadList();
        for (const id of pending) if (isRead(id) || queued.current.includes(id)) loadDetail(id);
        // A subagent changes with its session.
        for (const p of placeRef.current.panels) if (pending.has(p.id.split(":")[0]) && p.id.includes(":")) loadDetail(p.id);
        pending.clear();
      }, 100);
    };
    source.onopen = () => {
      loadList();
      if (reading.current) loadDetail(reading.current);
      if (reviewer.current) loadDetail(reviewer.current);
      for (const id of queued.current) loadDetail(id);
      for (const p of placeRef.current.panels) loadDetail(p.id);
    };
    const onHash = () => {
      const h = readHash();
      legacy.current ||= h.legacy;
      placeRef.current = h;
      setPlace(h);
    };
    window.addEventListener("hashchange", onHash);
    return () => {
      source.close();
      window.removeEventListener("hashchange", onHash);
    };
  }, []);

  useEffect(() => {
    for (const id of Object.keys(starts.current)) if (!open.includes(id) && id !== reading.current && !queued.current.includes(id)) delete starts.current[id];
    for (const id of open) loadDetail(id);
  }, [open.join(",")]);

  // The directories: a tab for each one with an open session or a running konduktor and for each one the user opened, by name.
  const scopes = (konduktors ?? []).flatMap((k) => (k.scope ? [k.scope] : []));
  const projects = [...new Set([...sessions.map((c) => c.project), ...scopes])];
  const label = (p: string) => shortName(p, projects);
  const inDir = (p: string) => sessions.filter((c) => c.project === p);
  const live = projects.filter((p) => scopes.includes(p) || inDir(p).some((c) => !c.closed));
  const konduktorOf = (d: string) => (konduktors ?? []).find((k) => (d ? k.scope === d : k.id === COORDINATOR));
  // A hidden tab stays in More, and coming back to its directory by any way brings it back.
  const [hidden, setHidden] = useState<string[]>(() => JSON.parse(localStorage.getItem("kk.hiddenTabs") || "[]"));
  const storeHidden = (next: string[]) => {
    localStorage.setItem("kk.hiddenTabs", JSON.stringify(next));
    setHidden(next);
  };
  // Closing the shown tab goes to the one beside it.
  const hideTab = (d: string) => {
    if (d === placeRef.current.dir) {
      const rest = tabDirs.filter((x) => x !== d);
      pick(rest[Math.min(tabDirs.indexOf(d), rest.length - 1)] ?? "");
    }
    storeHidden([...hidden, d]);
  };
  useEffect(() => {
    if (hidden.includes(dir)) storeHidden(hidden.filter((d) => d !== dir));
  }, [dir]);
  // A tab stays until its X is clicked, also when its directory is left with only closed sessions; a gone directory drops out.
  const [kept, setKept] = useState<string[]>(() => JSON.parse(localStorage.getItem("kk.tabs") || "[]"));
  const tabDirs = [...new Set([...live, ...kept.filter((d) => projects.includes(d)), ...(dir ? [dir] : [])])]
    .filter((d) => d === dir || !hidden.includes(d))
    .sort((a, b) => byName(label(a), label(b)));
  // The open sessions of the other directory tabs load in the background, so switching to one shows them at once.
  useEffect(() => {
    const stored = storedPanels();
    for (const d of tabDirs) if (d !== dir) for (const p of stored[d] ?? []) if (!loaded.current.has(p.id)) loadDetail(p.id);
  }, [tabDirs.join("\n")]);
  useEffect(() => {
    if (!konduktors || tabDirs.join("\n") === kept.join("\n")) return;
    localStorage.setItem("kk.tabs", JSON.stringify(tabDirs));
    setKept(tabDirs);
  }, [konduktors, tabDirs.join("\n")]);
  // A view always shows a directory once there is one. The directory has to be still missing: an old hash may have just
  // been given its own in this same update.
  useEffect(() => {
    if (isView(tab) && !dir && !placeRef.current.dir && konduktors && tabDirs.length) pick(tabDirs[0]);
  }, [tab, dir, konduktors, tabDirs.join("\n")]);
  const hiddenLive = live.filter((d) => d !== dir && hidden.includes(d)).sort((a, b) => byName(label(a), label(b)));
  const finished = projects.filter((p) => !live.includes(p)).sort((a, b) => byActivity(inDir(a), inDir(b)));
  // The top tabs are numbered from 1 in the order they stand: the directories, then the global tabs. A digit opens
  // its tab, and Alt with the digit does it while typing.
  const order = useRef<(() => void)[]>([]);
  order.current = [...tabDirs.map((d) => () => pick(d)), ...globals.map((t) => () => go({ tab: t }))];
  const number = (i: number) => (i < 9 ? String(i + 1) : undefined);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const n = /^Digit([1-9])$/.exec(e.code);
      const at = e.target as HTMLElement;
      if (!n || e.ctrlKey || e.metaKey || at.closest?.(".xterm, .browser-stage")) return;
      if (!e.altKey && at.closest?.("input, textarea, select, [contenteditable]")) return;
      const open = order.current[Number(n[1]) - 1];
      if (!open) return;
      e.preventDefault();
      open();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  // Esc leaves a text field, so a digit after it opens a tab. A field that uses Esc itself stops it first.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const at = e.target as HTMLElement;
      if (e.key !== "Escape" || e.defaultPrevented || at.closest?.(".xterm, .browser-stage") || !at.closest?.("input, textarea, select, [contenteditable]")) return;
      at.blur();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  // Page Down and Page Up go to the reply box of the session before or after the one being typed in.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const step = { PageUp: 1, PageDown: -1 }[e.key];
      const at = e.target as HTMLElement;
      if (!step || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || at.closest?.(".xterm, .browser-stage, dialog, .new-session")) return;
      const boxes = [...document.querySelectorAll<HTMLTextAreaElement>(".conversation .prompt textarea")].filter((b) => b.getClientRects().length);
      if (!boxes.length) return;
      e.preventDefault();
      const i = boxes.findIndex((b) => b.closest(".conversation")!.contains(at));
      const next = boxes[i < 0 ? (step > 0 ? 0 : boxes.length - 1) : (i + step + boxes.length) % boxes.length];
      next.focus();
      next.setSelectionRange(next.value.length, next.value.length);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const dirsRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const reveal = () => dirsRef.current?.querySelector(".on")?.scrollIntoView({ block: "nearest", inline: "nearest" });
    reveal();
    window.addEventListener("resize", reveal);
    return () => window.removeEventListener("resize", reveal);
  }, [dir, tab]);

  // The open sessions form one list in the sidebar, and the closed ones sit below it in a group that starts collapsed.
  const going = list.filter((c) => !c.closed);
  const gone = list.filter((c) => c.closed);
  const goneKey = `${dir}\nclosed`;

  const [konduktor, setKonduktor] = useState(() => localStorage.getItem("kk.conductor") !== "hidden");
  // The panel shows the konduktor of the directory, or of the one picked in its menu until the directory changes.
  const [away, setAway] = useState<string>();
  useEffect(() => setAway(undefined), [dir]);
  const panelDir = away ?? dir;
  const shownKonduktor = konduktorOf(panelDir);
  reading.current = konduktor ? shownKonduktor?.id : undefined;
  useEffect(() => {
    if (reading.current) loadDetail(reading.current);
  }, [reading.current]);
  // The review agent of the session under review: the open one, else the one closed last.
  const underReview = place.review.split("@")[0];
  const agent = underReview ? sessions.filter((s) => s.reviews === underReview).sort((a, b) => Number(!!a.closed) - Number(!!b.closed))[0] : undefined;
  reviewer.current = tab === "Review" ? agent?.id : undefined;
  useEffect(() => {
    if (reviewer.current) loadDetail(reviewer.current);
  }, [reviewer.current]);
  const reviewChat = !agent ? (
    <div class="conversation placeholder">No review agent yet. It starts with the first comment.</div>
  ) : details[agent.id] ? (
    <ConversationView key={agent.id} c={details[agent.id]} browsing={browsing.includes(agent.id)} onBrowser={() => openBrowser(agent.id)} reload={(from) => loadDetail(agent.id, from)} head={<h1>Review agent</h1>} />
  ) : (
    <div class="conversation placeholder">Loading…</div>
  );
  useEffect(() => {
    for (const id of queued.current) loadDetail(id);
  }, [queued.current.join()]);
  const konduktorName = (k: Conversation) => (k.id === COORDINATOR ? "main" : label(k.scope ?? ""));
  konduktorNames = new Map(konduktors && konduktors.length > 1 ? konduktors.map((k) => [k.id, k.id === COORDINATOR ? "main konduktor" : `konduktor ${konduktorName(k)}`]) : []);
  const konduktorHead = (
    <KonduktorPick
      dirs={["", ...[...new Set([...projects, ...tabDirs])].sort((a, b) => byName(label(a), label(b)))]}
      shown={panelDir}
      of={konduktorOf}
      label={label}
      tab={away === undefined ? undefined : dir}
      onPick={(d) => setAway(d === dir ? undefined : d)}
    />
  );

  // An object, so that showing the same panel twice scrolls to it again.
  const [focus, setFocus] = useState<{ id: string }>();
  useEffect(() => {
    if (!focus) return;
    document.getElementById(`panel-${focus.id}`)?.scrollIntoView({ behavior: "smooth", block: "nearest", inline: "nearest" });
    document.querySelector(`.sidebar .tile[data-chain="${focus.id}"]`)?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }, [focus]);
  // A session opens in its own directory, unless the directory is given.
  // over is the session whose tab of the browser lies over the screen, which stays as it is underneath.
  const [over, openBrowser] = useState<string>();
  const show = (id: string, to?: string) => {
    const cur = placeRef.current;
    const project = sessions.find((c) => c.id === id.split(":")[0])?.project;
    const target = to ?? project ?? cur.dir;
    const list = target === cur.dir ? cur.panels : (storedPanels()[target] ?? []);
    const slot = list.findIndex((p) => !p.pinned);
    const next = list.some((p) => p.id === id) ? list : slot < 0 ? [...list, { id, pinned: false }] : list.map((p, i) => (i === slot ? { id, pinned: false } : p));
    go({ tab: "Agents", dir: target, panels: next });
    setFocus({ id });
  };
  const links = useMemo(() => ({ list: sessions, show }), [sessions]);
  // A notification opens its session, or shows its konduktor in the panel.
  onOpen.current = (id) => {
    const k = konduktors?.find((x) => x.id === id);
    if (!k) return show(id);
    localStorage.setItem("kk.conductor", "");
    setKonduktor(true);
    setAway(undefined);
    if (konduktorOf(placeRef.current.dir)?.id === id) return;
    if (k.scope) pick(k.scope);
    else setAway("");
  };
  useEffect(() => {
    if (!toOpen || !konduktors) return;
    const id = toOpen;
    toOpen = "";
    onOpen.current(id);
  });
  const looking = (a: Alert) =>
    document.hasFocus() &&
    document.visibilityState === "visible" &&
    (a.konduktor ? reading.current === a.conversation : placeRef.current.tab === "Agents" && placeRef.current.panels.some((p) => p.id === a.conversation));
  onAlert.current = (a) =>
    deliver(a, a.konduktor ? (konduktorNames.get(a.conversation) ?? "konduktor") : a.title || "Untitled", () => looking(a), () => onOpen.current(a.conversation)).catch(() => {});

  return (
    <Sessions.Provider value={links}>
      <nav class="tabs">
        <span class="logo">
          <b>k</b>ondu<b>k</b>tor
        </span>
        <div class="dirs" ref={dirsRef}>
          {tabDirs.map((d, i) => (
            <DirTab
              key={d}
              n={number(i)}
              name={label(d)}
              title={d}
              mono
              list={inDir(d)}
              konduktor={konduktorOf(d)}
              on={isView(tab) && d === dir}
              onPick={() => pick(d)}
              onClose={() => hideTab(d)}
            />
          ))}
        </div>
        {projects.length > 0 && (
          <MoreDirs
            live={live.filter((d) => !hiddenLive.includes(d)).sort((a, b) => byName(label(a), label(b)))}
            hidden={hiddenLive}
            finished={finished}
            label={label}
            count={(d) => inDir(d)}
            konduktor={konduktorOf}
            onPick={pick}
          />
        )}
        {globals.map((t, i) => (
          <a class={t === tab ? "tab global on" : "tab global"} data-n={number(tabDirs.length + i)} onClick={() => go({ tab: t })}>
            {t}
          </a>
        ))}
        <Button
          class={konduktor ? "konduktor-toggle on" : "konduktor-toggle"}
          label="konduktor"
          aria-pressed={konduktor}
          title={konduktor ? "Hide the konduktor panel" : "Show the konduktor panel"}
          onClick={() => {
            localStorage.setItem("kk.conductor", konduktor ? "hidden" : "");
            setKonduktor(!konduktor);
          }}
        />
      </nav>
      {/* The konduktor panel stays mounted on the right of every tab; each tab's view goes before it. */}
      <div class="workspace">
        <div class="view">
          {isView(tab) && (
            <Scope>
              <nav class="views" data-scope="views">
                {views.map((v) => (
                  <Button key={v} label={v} class={v === tab ? "tab on" : "tab"} aria-pressed={v === tab} onClick={() => go({ tab: v })} />
                ))}
                <span class="where mono" title={dir}>
                  {dir}
                </span>
              </nav>
            </Scope>
          )}
          <div class="view-body">
            {over && (
              <div class="browser-over">
                <BrowserPage key={over} id={over} onClose={() => openBrowser(undefined)} />
              </div>
            )}
            {tab === "Settings" && <SettingsView />}
            {/* Stats and Browser stay in the page once opened too, so coming back shows them at once while they refresh. */}
            {(opened.current.Stats ||= tab === "Stats") && (
              <div class="view-keep" hidden={tab !== "Stats"}>
                <Stats dir={dir} />
              </div>
            )}
            {(opened.current.Browser ||= tab === "Browser") && (
              <div class="view-keep" hidden={tab !== "Browser"}>
                <BrowserView sessions={[...(dir ? inDir(dir) : sessions), ...(konduktors ?? [])]} rev={browserRev} />
              </div>
            )}
            {tab === "Logs" && <Logs />}
            {tab === "Tmux" && (
              <main class="tmux">
                <Terminal path="/api/tmux" />
              </main>
            )}
            <aside class="sidebar" data-scope="sidebar" hidden={beneath !== "Agents" && beneath !== "Queue"}>
              <Scope>
                <div class="sidebar-head">
                  <Button label="New session" icon="plus" class="primary" onClick={() => setCreating(true)} />
                  {filters()}
                </div>
              </Scope>
              <div class="groups">
                {list.length === 0 && <div class="empty">{empty}</div>}
                {going.length > 0 && <Tiles list={going} all={sessions} open={beneath === "Queue" ? queued.current.slice(0, 1) : open} onOpen={show} />}
                {gone.length > 0 && (
                  <Group all={sessions} name="Closed" list={gone} open={open} collapsed={!unfolded.includes(goneKey)} onCollapse={(on) => unfold(goneKey, !on)} onOpen={show} />
                )}
              </div>
              <Glenz page={`${tab} ${dir} ${konduktor} ${sessions.length} ${open.filter((id) => details[id]).join()}`} />
              <Load />
            </aside>
            <div class="panels" hidden={beneath !== "Agents"}>
              {open.length === 0 && <main class="conversation placeholder">Pick a session on the left or start a new one.</main>}
              {panels.map(({ id, pinned }) =>
                details[id] ? (
                  <ConversationView
                    key={id}
                    c={details[id]}
                    browsing={browsing.includes(id)}
                    onBrowser={() => openBrowser(id)}
                    of={sessions.find((x) => x.id === details[id].subagent?.of)}
                    onShow={show}
                    onReview={(compare) => go({ tab: "Review", review: compare ? `${id}@${compare}` : id })}
                    onAcknowledge={() => acknowledge(details[id]) && setAcknowledged((n) => n + 1)}
                    reload={(from) => loadDetail(id, from)}
                    onHide={() => hide(id)}
                    pinned={pinned}
                    onPin={(on) => pin(id, on)}
                    width={widths[id]}
                    onWidth={(w) => {
                      columnWidths[id] = w;
                      localStorage.setItem("kk.widths", JSON.stringify(columnWidths));
                      setWidths({ ...columnWidths });
                    }}
                  />
                ) : (
                  <main key={id} id={`panel-${id}`} class="conversation placeholder">
                    Loading…
                  </main>
                ),
              )}
            </div>
            {beneath === "Queue" && (
              <Queue
                list={mine.filter((c) => !c.closed)}
                dir={dir}
                konduktor={konduktorOf(dir)}
                onCurrent={setQueued}
                onStarted={loadList}
                chat={(id) =>
                  details[id] ? (
                    <ConversationView
                      c={details[id]}
                      browsing={browsing.includes(id)}
                      onBrowser={() => openBrowser(id)}
                      onShow={show}
                      onReview={(compare) => go({ tab: "Review", review: compare ? `${id}@${compare}` : id })}
                      onAcknowledge={() => acknowledge(details[id]) && setAcknowledged((n) => n + 1)}
                      reload={(from) => loadDetail(id, from)}
                    />
                  ) : (
                    <main class="conversation placeholder">Loading…</main>
                  )
                }
              />
            )}
          </div>
        </div>
        <CoordinatorPanel hidden={!konduktor}>
          {konduktors === undefined ? null : !konduktors.length ? (
            <div class="conversation placeholder">konduktor is not running.</div>
          ) : shownKonduktor ? (
            details[shownKonduktor.id] ? (
              <ConversationView key={shownKonduktor.id} c={details[shownKonduktor.id]} browsing={browsing.includes(shownKonduktor.id)} onBrowser={() => openBrowser(shownKonduktor.id)} reload={(from) => loadDetail(shownKonduktor.id, from)} side head={konduktorHead} />
            ) : (
              <div class="conversation placeholder">Loading…</div>
            )
          ) : (
            <KonduktorStart
              key={panelDir}
              dir={panelDir}
              name={label(panelDir)}
              head={konduktorHead}
              onStarted={(k) => {
                loadList();
                loadDetail(k.id);
              }}
            />
          )}
        </CoordinatorPanel>
        {/* The review lies over everything below the top bar and stays in the page once it was opened, so coming back to it,
            also from another directory, finds it as it was left. Each directory keeps its own. */}
        {reviewDirs.current.map((d) => (
          <ReviewWindow key={d} open={tab === "Review" && d === dir} onClose={() => placeRef.current.tab === "Review" && placeRef.current.dir === d && go({ tab: under.current })}>
            <Review
              all={sessions}
              sessions={inDir(d)}
              shown={tab === "Review" && d === dir}
              at={d === dir ? place.review : (reviews.current[d] ?? "")}
              chat={d === dir ? reviewChat : null}
              onPick={(at) => go({ review: at })}
              onBack={(id) => show(id)}
            />
          </ReviewWindow>
        ))}
      </div>
      {creating && (
        <NewSession
          dir={dir}
          onClose={() => setCreating(false)}
          onCreated={(c) => {
            loadList();
            setCreating(false);
            show(c.id, c.project);
          }}
        />
      )}
      <ImageViewer />
    </Sessions.Provider>
  );
}

// What a directory asks of the user: attention when one of its sessions needs them, unread when it or its konduktor wrote
// something they have not read.
function dirMark(list: Conversation[], konduktor?: Conversation) {
  if (list.some((c) => !c.closed && c.attention && c.waiting_for !== "conductor")) return "attention";
  return list.some((c) => c.unread) || konduktor?.unread ? "unread" : "";
}

type DirTabProps = { n?: string; name: string; title: string; mono?: boolean; list: Conversation[]; konduktor?: Conversation; on: boolean; onPick: () => void; onClose?: () => void };

// The tooltip of a directory tab names the state of its loudest session, like a collapsed group.
function DirTab({ n, name, title, mono, list, konduktor, on, onPick, onClose }: DirTabProps) {
  const loud = loudest(list);
  const cls = ["tab", "dir", on && "on", dirMark(list, konduktor), list.some((c) => !c.closed && blinks(c)) && "yours"];
  return (
    <div class={cls.filter(Boolean).join(" ")} title={loud ? `${title}\n${stateLabel(loud)}` : title} data-n={n} onClick={onPick}>
      <span class={mono ? "mono" : undefined}>{name}</span>
      {onClose && (
        <button
          type="button"
          class="tab-close"
          aria-label={`Hide the tab of ${name}`}
          title="Hide this tab, it stays in More and its sessions keep running"
          onClick={(e) => {
            e.stopPropagation();
            onClose();
          }}
        >
          <Icon name="close" />
        </button>
      )}
    </div>
  );
}

type MoreProps = {
  live: string[];
  hidden: string[];
  finished: string[];
  label: (dir: string) => string;
  count: (dir: string) => Conversation[];
  konduktor: (dir: string) => Conversation | undefined;
  onPick: (dir: string) => void;
};

// More lists every directory, so one whose tab is scrolled away or that has only closed sessions is a click away.
function MoreDirs({ live, hidden, finished, label, count, konduktor, onPick }: MoreProps) {
  const [at, setAt] = useState<{ top: number; left: number }>();
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!at) return;
    const close = (e: globalThis.Event) => {
      if (e instanceof KeyboardEvent ? e.key === "Escape" : !ref.current?.contains(e.target as Node)) setAt(undefined);
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    window.addEventListener("resize", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("keydown", close);
      window.removeEventListener("resize", close);
    };
  }, [at]);
  const item = (d: string, closed: boolean) => {
    const list = count(d);
    return (
      <button
        type="button"
        key={d}
        class={["dir-item", hidden.includes(d) && dirMark(list, konduktor(d))].filter(Boolean).join(" ")}
        title={d}
        onClick={() => {
          setAt(undefined);
          onPick(d);
        }}
      >
        <span class="mono">{label(d)}</span>
        <span class="count">{closed ? list.length : list.filter((c) => !c.closed).length}</span>
      </button>
    );
  };
  const marks = hidden.map((d) => dirMark(count(d), konduktor(d)));
  const mark = marks.includes("attention") ? "attention" : marks.includes("unread") ? "unread" : "";
  const yours = hidden.some((d) => count(d).some((c) => !c.closed && blinks(c)));
  return (
    <div class="more" ref={ref}>
      <a
        class={["tab", "more-tab", at && "on", mark, yours && "yours"].filter(Boolean).join(" ")}
        title={mark === "attention" ? "A directory with a hidden tab needs you" : undefined}
        aria-expanded={!!at}
        onClick={(e) => {
          const r = e.currentTarget.getBoundingClientRect();
          setAt(at ? undefined : { top: r.bottom, left: Math.max(0, Math.min(r.left, window.innerWidth - 320)) });
        }}
      >
        More
        <i class="icon icon-chevron" />
      </a>
      {at && (
        <div class="dir-menu" style={{ top: `${at.top}px`, left: `${at.left}px` }}>
          {live.map((d) => item(d, false))}
          {hidden.length > 0 && <div class="dir-menu-label">Hidden tabs</div>}
          {hidden.map((d) => item(d, false))}
          {finished.length > 0 && <div class="dir-menu-label">Only closed sessions</div>}
          {finished.map((d) => item(d, true))}
        </div>
      )}
    </div>
  );
}

// The names of the konduktors, set while more than one runs, so a session says whose turn it is.
let konduktorNames = new Map<string, string>();

function stateLabel(c: Conversation) {
  if (c.closed) return "Closed";
  if (c.sleeping) return "Sleeping";
  if (c.waiting_for === "conductor") {
    const turn = `${(c.konduktor && konduktorNames.get(c.konduktor)) || "konduktor"}'s turn`;
    return c.status === "exited" ? `Exited · ${turn}` : turn;
  }
  if (c.attention) return "Action required";
  if (c.waiting_for === "user") return c.status === "exited" ? "Exited · your turn" : "Your turn";
  // A review agent that is done waits for the next comment, not for the user.
  if (c.reviews && c.status === "idle") return "Waiting for comments";
  return { starting: "Starting", working: "Working", background: "Background working", idle: "Your turn", exited: "Exited" }[c.status];
}

function Dot({ c }: { c: Conversation }) {
  return <i class={`dot ${c.attention ? "attention" : c.sleeping ? "sleeping" : c.status} ${c.waiting_for}`} />;
}

function attention(c: Conversation) {
  if (c.attention) return c.waiting_for === "conductor" ? "warn" : "attention";
  return c.run_done ? "called" : "";
}

// A collapsed group speaks for the sessions it hides: one that needs the user first, then one at work, then one konduktor holds.
function loudness(c: Conversation) {
  if (c.waiting_for === "user") return c.attention || c.run_done ? 0 : 1;
  if (c.status === "working" || c.status === "starting" || c.status === "background") return 2;
  return c.waiting_for === "conductor" ? 3 : 4;
}

// The session a collapsed group or a directory tab shows the state of.
const loudest = (list: Conversation[]) => list.filter((c) => !c.closed && loudness(c) < 4).sort((a, b) => loudness(a) - loudness(b))[0];

type GroupProps = {
  all: Conversation[];
  name: string;
  list: Conversation[];
  open: string[];
  collapsed: boolean;
  onCollapse: (on: boolean) => void;
  onOpen: (id: string) => void;
};

function Group({ all, name, list, open, collapsed, onCollapse, onOpen }: GroupProps) {
  const loud = loudest(list);
  const unread = list.some((c) => c.unread && !open.includes(c.id));
  const cls = ["group", collapsed && loud && attention(loud), collapsed && unread && "unread"];
  return (
    <details class={cls.filter(Boolean).join(" ")} open={!collapsed} onToggle={(e) => e.currentTarget.open === collapsed && onCollapse(!collapsed)}>
      <summary>
        <Icon name="chevron" />
        <span class="name muted">{name}</span>
        {collapsed && loud && (
          <span class={`state ${loud.waiting_for}`} title={loud.escalation || loud.attention || undefined}>
            <Dot c={loud} />
            {stateLabel(loud)}
          </span>
        )}
        <span class="count">{list.length}</span>
      </summary>
      <Tiles list={list} all={all} open={open} onOpen={onOpen} />
    </details>
  );
}

function Tiles({ list, all, open, onOpen }: { list: Conversation[]; all: Conversation[]; open: string[]; onOpen: (id: string) => void }) {
  const [unfolded] = useUnfolded();
  const chains = arrange(list, all, unfolded);
  return (
    <ChainLinks chains={chains} hot={(id) => open.includes(id)}>
      <ul class="tiles">
        {chains.order.map((r) =>
          r.a ? (
            <AgentTile key={r.id} row={r} on={open.includes(r.id)} onOpen={() => onOpen(r.id)} />
          ) : (
            <Tile key={r.id} c={r.c} chains={chains} on={open.includes(r.id)} onOpen={onOpen} />
          ),
        )}
      </ul>
    </ChainLinks>
  );
}

// A card holds only what tells sessions apart at a glance; the rest is in the head of the open session.
function Tile({ c, chains, on, onOpen }: { c: Conversation; chains: Chains; on: boolean; onOpen: (id: string) => void }) {
  const pulse = attention(c);
  const cls = ["tile", on && "on", pulse || (["working", "background"].includes(c.status) && c.status), c.unread && !on && "unread", c.closed ? "closed" : c.status === "exited" && "exited", blinks(c) && "yours"];
  return (
    <li class={cls.filter(Boolean).join(" ")} data-chain={c.id} onClick={() => onOpen(c.id)} title={c.attention || c.escalation || undefined}>
      <CardTitle c={c} />
      <ChainRefs chains={chains} id={c.id} onOpen={onOpen} />
      <div class={`state ${c.waiting_for}`}>
        {!pulse && !blinks(c) && <Dot c={c} />}
        {stateLabel(c)}
      </div>
      <AgentsFold c={c} hidden={chains.folded.get(c.id)} />
    </li>
  );
}

function Icon({ name }: { name: string }) {
  return <i class={`icon icon-${name}`} />;
}

const TOOL_ICONS: [RegExp, string][] = [
  [/^mcp(__|[._:-])/i, "mcp"],
  [/bash|shell|exec|command|terminal/i, "terminal"],
  [/edit|write|patch|notebook/i, "edit"],
  [/grep|glob|search|find|ls\b|list_dir/i, "search"],
  [/read|file|view/i, "file"],
  [/web|fetch|browser|url/i, "globe"],
  [/task|agent/i, "agent"],
  [/todo|plan/i, "list"],
];

function toolIcon(tool = "") {
  return TOOL_ICONS.find(([re]) => re.test(tool))?.[1] ?? "tool";
}

function Feed({ c, rewind, retry }: { c: Conversation; rewind?: Rewind; retry?: () => void }) {
  const events = c.events;
  const total = c.from + events.length;
  const running = c.status === "working";
  const out: preact.JSX.Element[] = [];
  let steps: [Event, number][] = [];
  const flush = (key: number) => {
    if (steps.length) {
      const [last, at] = steps[steps.length - 1];
      const active = running && at === total - 1 && !last.output && !last.failed;
      out.push(
        <details class="steps" key={`s${key}`}>
          <summary>
            {steps.length === 1 ? "1 step" : `${steps.length} steps`}
            <Icon name="chevron" />
          </summary>
          {steps.map(([e, i]) => (
            <Step key={i} e={e} running={active && i === at} />
          ))}
        </details>,
      );
    }
    steps = [];
  };
  events.forEach((e, j) => {
    const i = c.from + j;
    if (e.kind === "tool" || e.kind === "thinking") {
      steps.push([e, i]);
      return;
    }
    flush(i);
    if (e.kind === "error")
      out.push(
        <div class="error" key={i}>
          {retry && i === total - 1 && <Button label="Retry" icon="reset" class="small primary" title={`Send to the agent: ${RETRY}`} onClick={retry} />}
          <Icon name="alert" />
          {e.text}
        </div>,
      );
    else if (e.kind === "note") out.push(<div class="note" key={i}>{e.text}</div>);
    else if (e.kind === "user" && e.text && own(e.text))
      out.push(
        <div class={own(e.text) === "answer" ? "msg kk mine" : "msg kk"} key={i} title={when(e.time)} data-event={i}>
          <Markdown text={e.text} side="user" />
        </div>,
      );
    else if (e.kind === "user")
      out.push(
        // Claude Code lists only real prompts in its rewind menu; those carry their transcript id.
        <UserMessage key={i} id={c.id} index={i} event={e} rewind={c.harness !== "claude" || e.id ? rewind : undefined}>
          {e.text && <Markdown text={e.text} images={e.images} tasks={`${c.id}/${i}`} side="user" />}
          <Attachments items={e.attachments ?? []} />
        </UserMessage>,
      );
    else
      out.push(
        <div class={`msg ${e.kind}`} key={i} title={when(e.time)} data-event={i}>
          {e.text && <Markdown text={e.text} images={e.images} tasks={`${c.id}/${i}`} />}
          <Attachments items={e.attachments ?? []} />
        </div>,
      );
  });
  flush(total);
  return <>{out}</>;
}

function Step({ e, running }: { e: Event; running: boolean }) {
  if (e.kind === "thinking") {
    return (
      <details class="tool">
        <summary>
          <Icon name="think" />
          <b>Thinking</b>
          <span class="input">{firstWords(e.text ?? "")}</span>
          <Icon name="chevron" />
        </summary>
        <Markdown text={e.text ?? ""} />
      </details>
    );
  }
  return (
    <details class={e.failed ? "tool failed" : "tool"}>
      <summary>
        <Icon name={toolIcon(e.tool)} />
        <b>{e.tool}</b>
        <span class="input mono">{e.input}</span>
        {running && <i class="spinner" />}
        {e.failed && <Icon name="alert" />}
        <Icon name="chevron" />
      </summary>
      {e.detail && <pre>{e.detail}</pre>}
      {e.output && <pre>{e.output}</pre>}
    </details>
  );
}

function firstWords(s: string) {
  const line = s.trim().split("\n")[0];
  return line.length > 120 ? line.slice(0, 119) + "…" : line;
}

const KEYS: [string, string][] = [
  ["Enter", "Enter"],
  ["Esc", "Escape"],
  ["↑", "Up"],
  ["↓", "Down"],
  ["Tab", "Tab"],
  ["1", "1"],
  ["2", "2"],
  ["3", "3"],
  ["Ctrl-C", "C-c"],
];

function useScreen(id: string, active: boolean) {
  const [screen, setScreen] = useState("");
  useEffect(() => {
    if (!active) return;
    let stop = false;
    const poll = async () => {
      try {
        const r = await api<{ screen: string }>("GET", `/api/conversations/${id}/screen`);
        if (!stop) setScreen(r.screen.replace(/\s+$/, ""));
      } catch {}
    };
    poll();
    const t = setInterval(poll, 1000);
    return () => {
      stop = true;
      clearInterval(t);
    };
  }, [id, active]);
  return screen;
}

function Keys({ id }: { id: string }) {
  return (
    <div class="keys">
      {KEYS.map(([label, key]) => (
        <button class="small" key={key} onClick={() => act(() => api("POST", `/api/conversations/${id}/keys`, { keys: [key] }))}>
          {label}
        </button>
      ))}
    </div>
  );
}

const QUICK_REPLIES: [string, string][] = [
  ["Ack", "Acknowledged, I agree with this. Go ahead."],
  ["Explain", "Explain this part: what it means, why it is so, and what follows from it."],
  ["Out-of-scope", "This is out of scope. Drop it and do not work on it."],
];

// Resending the prompt would start a turn over that was cut after many steps, so a retry asks the agent to go on.
const RETRY = "The last turn was cut off by an API error. Continue from where you stopped.";

type Pending = { text: string; files: Attachment[]; expect: number };

type ConversationViewProps = {
  c: Conversation;
  // Loads the conversation again; from loads its events from that index on.
  reload: (from?: number) => Promise<void>;
  side?: boolean;
  onHide?: () => void;
  pinned?: boolean;
  onPin?: (on: boolean) => void;
  // The session this one follows in a chain.
  // The session that started this subagent.
  of?: Conversation;
  onShow?: (id: string) => void;
  // Opens the review of the session's changes.
  onReview?: (compare: string) => void;
  onAcknowledge?: () => void;
  // The session has a tab in kk's browser.
  browsing?: boolean;
  // Opens this session's tab of the browser over the screen.
  onBrowser?: () => void;
  // What the konduktor panel shows in place of the title.
  head?: preact.ComponentChildren;
  // The column's width set by dragging its edge; without one it shares the row with the others.
  width?: number;
  onWidth?: (width: number) => void;
};

function ConversationView({ c, reload, side, onHide, pinned, onPin, of, onShow, onReview, onAcknowledge, head, browsing, onBrowser, width, onWidth }: ConversationViewProps) {
  const [chosen, setView] = useState<"chat" | "terminal" | "browser" | "media" | "diagrams">("chat");
  // A subagent is read only: it has no window of its own and takes no input; its session does.
  const sub = c.subagent;
  // Closing kills the window, so a closed session has no terminal to show.
  const images = useMemo(() => media(c.events), [c.events]);
  const diagrams = useDrawings(c.events);
  const view = ((chosen === "terminal" || chosen === "browser") && (c.closed || sub)) || (chosen === "diagrams" && !diagrams.length) ? "chat" : chosen;
  const [scheduling, setScheduling] = useState(false);
  const [pending, setPending] = useState<Pending[]>([]);
  const screen = useScreen(c.id, !!c.attention);
  const feed = useRef<HTMLDivElement>(null);
  const inner = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const rewind = useRewind(c);
  const composer = useRef<((text: string) => void) | undefined>(undefined);
  const [quote, setQuote] = useState<{ text: string; x: number; y: number }>();

  useEffect(() => {
    const onSelect = () => {
      const sel = getSelection();
      const text = sel?.toString().trim() ?? "";
      const node = sel?.anchorNode;
      const el = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>(".msg.assistant");
      if (!sel || sel.isCollapsed || !text || !el || !feed.current?.contains(el)) return setQuote(undefined);
      const e = c.events[Number(el.dataset.event) - c.from];
      const rect = sel.getRangeAt(0).getBoundingClientRect();
      const box = feed.current.getBoundingClientRect();
      if (rect.bottom < box.top || rect.top > box.bottom) return setQuote(undefined);
      const quoted = `<kk:quote time="${escape(e.time)}"${e.id ? ` transcript="${escape(e.id)}"` : ""}>\n${escape(text)}\n</kk:quote>`;
      setQuote({ text: `${quoted}\n\n`, x: Math.max(4, Math.min(rect.right, window.innerWidth) - 290), y: Math.max(rect.top - 30, box.top) });
    };
    const el = feed.current;
    document.addEventListener("selectionchange", onSelect);
    el?.addEventListener("scroll", onSelect);
    return () => {
      document.removeEventListener("selectionchange", onSelect);
      el?.removeEventListener("scroll", onSelect);
    };
  }, [c.events]);

  // Older events load when the user nears the top of the feed, or while the feed is too short to scroll, and the
  // feed keeps its distance from the bottom so the messages on screen stay in place.
  const older = useRef<number | undefined>(undefined);
  const more = () => {
    const el = feed.current;
    if (!el || el.hidden || !c.from || older.current !== undefined || el.scrollTop > el.clientHeight) return;
    older.current = el.scrollHeight - el.scrollTop;
    reload(Math.max(0, c.from - CHUNK)).finally(() => (older.current = undefined));
  };
  useLayoutEffect(() => {
    const el = feed.current;
    if (el && older.current !== undefined) el.scrollTop = el.scrollHeight - older.current;
  }, [c.from]);
  useEffect(() => {
    const el = feed.current;
    if (el && el.scrollHeight < el.clientHeight * 2) more();
  });
  useEffect(() => {
    if (view === "media" && c.from) reload(0);
  }, [view, c.from]);

  useLayoutEffect(() => {
    let shown = false;
    const observer = new ResizeObserver(([entry]) => {
      const visible = entry.contentRect.height > 0;
      if (visible && !shown) reload();
      shown = visible;
      if (stick.current && feed.current) feed.current.scrollTop = feed.current.scrollHeight;
    });
    observer.observe(inner.current!);
    return () => observer.disconnect();
  }, []);

  const exited = c.status === "exited";
  const users = c.users + c.queued.length;
  const working = useRef(false);
  working.current = c.status === "working";
  const sending = pending.filter((p) => users < p.expect);
  // A rewind lowers the count again, which must not bring back messages that already arrived.
  if (sending.length < pending.length) setPending(sending);
  const busy = !exited && !c.attention && (c.status !== "idle" || sending.length > 0);
  const last = c.events[c.events.length - 1];

  const send = async (text: string, files: Attachment[]) => {
    const p = { text, files, expect: users + sending.length + 1 };
    const drop = () => setPending((q) => q.filter((x) => x !== p));
    setPending([...sending, p]);
    // A harness that does not record its queue shows the message only when the agent takes it, after its turn at the latest.
    const expire = () => (working.current ? setTimeout(expire, 30000) : drop());
    setTimeout(expire, 30000);
    try {
      await api("POST", `/api/conversations/${c.id}/send`, { text: withPaths(text, files) });
      return true;
    } catch (e) {
      drop();
      flash((e as Error).message);
      return false;
    }
  };
  const resume = () => act(async () => (await api("POST", `/api/conversations/${c.id}/resume`, {}), reload()));
  const close = () =>
    act(async () => {
      await api("POST", `/api/conversations/${c.id}/close`, {});
      onHide?.();
    });
  const Tag = side ? "div" : "main";
  // The preview stands in for the tab while the panel shows something else.
  const preview = browsing && view !== "browser" && !c.closed && !sub;
  return (
    <Tag class={onPin && !pinned ? "conversation unpinned" : "conversation"} id={`panel-${c.id}`} onInput={(e) => (e.target as HTMLTextAreaElement).closest(".composer") && (e.target as HTMLTextAreaElement).value && onAcknowledge?.()} data-scope={side ? "coordinator" : `conversation-${c.id}`} style={width ? { flex: `0 0 ${width}px` } : undefined}>
      {onWidth && <ColumnResize onWidth={onWidth} />}
      <Scope>
       <Chat.Provider value={{ id: c.id, events: c.events, prs: c.prs ?? [], send: sub ? undefined : (text) => send(text, []) }}>
        <header class="conv-head">
          {onPin && (
            <button
              type="button"
              class={pinned ? "pin on" : "pin"}
              aria-label={pinned ? "Unpin" : "Pin"}
              title={pinned ? "Unpin: the next session you open replaces this panel" : "Pin: keep this panel open when you open another session"}
              onClick={() => onPin(!pinned)}
            >
              <Icon name="pin" />
            </button>
          )}
          {!side && !sub && <Star c={c} />}
          {head ?? (side || sub ? <h1>{side ? "konduktor" : c.title || "Untitled"}</h1> : <Title c={c} />)}
          {onHide && (
            <button type="button" class="head-window" aria-label="Hide" title="Hide this panel, the agent keeps running" onClick={onHide}>
              <Icon name="minimize" />
            </button>
          )}
          {(!side || c.id !== COORDINATOR) && !c.closed && !sub && (
            <button
              type="button"
              class="head-window"
              aria-label="Close"
              title={side ? "Stop this konduktor, your next message to it starts it again" : "Stop the agent and move the session to the closed ones"}
              onClick={close}
            >
              <Icon name="close" />
            </button>
          )}
          {sub && (
            <a class="subagent-of" title="Open the session that started this subagent" onClick={() => onShow?.(sub.of)}>
              <Icon name="agent" />
              <span>Subagent of</span>
              <bdi>{of?.title || "Untitled"}</bdi>
            </a>
          )}
          <div class="actions">
            <div class="button-row">
              <div class="modes">
                <Button label="Chat" class={view === "chat" ? "small on" : "small"} onClick={() => setView("chat")} />
                {!c.closed && !sub && <Button label="Terminal" icon="terminal" class={view === "terminal" ? "small on" : "small"} onClick={() => setView("terminal")} />}
                {!c.closed && !sub && (
                  <Button label="Browser" icon="globe" class={view === "browser" ? "small on" : "small"} title="This session's tab of kk's browser. You and the agent use the same page." onClick={() => setView("browser")} />
                )}
                <Button
                  label="Media"
                  icon="image"
                  class={view === "media" ? "small on" : "small"}
                  data-count={images.length || undefined}
                  title={images.length ? `${images.length} ${images.length === 1 ? "image" : "images"}` : "No images"}
                  onClick={() => setView("media")}
                />
                {diagrams.length > 0 && (
                  <Button
                    label="Diagrams"
                    icon="diagram"
                    class={view === "diagrams" ? "small on" : "small"}
                    data-count={diagrams.length}
                    title={`${diagrams.length} ${diagrams.length === 1 ? "diagram" : "diagrams"}`}
                    onClick={() => setView("diagrams")}
                  />
                )}
              </div>
              {/* A session with pull requests is reviewed by pull request, from their rows. One without has this way in. */}
              {onReview && c.reviewable && !sub && !reviewed(c).length && (
                <Button label="Review" icon="search" class="small" data-count={c.review_open || undefined} title="See the whole project with what this session changed, side by side" onClick={() => onReview("")} />
              )}
            </div>
            {!sub && (
              <div class="button-row">
                {(exited || c.closed) && <Button label={c.closed ? "Reopen" : "Resume"} icon="play" class="small primary" onClick={resume} />}
                <Controls c={c} reload={reload} />
                {!side && !c.closed && (
                  <Button label="Schedule" icon="clock" class={c.schedule ? "small on" : "small"} title="Resume the session with a prompt on set days and times" onClick={() => setScheduling(true)} />
                )}
              </div>
            )}
          </div>
          <div class="meta">
            {sub ? (
              <span class="status">
                <i class={`dot agent-${sub.state}`} />
                {agentState(sub)}
              </span>
            ) : (
              <span class={`status ${attention(c)} ${c.waiting_for}`}>
                <Dot c={c} />
                {stateLabel(c)}
              </span>
            )}
            <span>
              {sub?.type ? `${sub.type} · ` : `${harnessLabel(c.harness)} · `}
              {c.model || "default"}
            </span>
            {sub ? (
              <span title={usageTitle(sub.usage, c.harness)}>{usageLabel(sub.usage)}</span>
            ) : (
              !side && <span title={usageTitle(c.usage, c.harness)}>{usageLabel(c.usage)}</span>
            )}
            {!side && <span>Last {when(sub ? sub.last : c.last_message)}</span>}
            {sub?.branch && (
              <span class="branch mono" title={sub.worktree}>
                <Icon name="worktree" />
                {sub.branch}
              </span>
            )}
            {c.schedule && (
              <span class="schedule-meta" title={c.schedule.prompt}>
                <Icon name="clock" />
                {scheduleText(c)}
                {c.next_run && ` · next ${when(c.next_run)}`}
              </span>
            )}
            {c.context_tokens > 0 && <span>{Math.round(c.context_tokens / 1000)}k context</span>}
            {!side && (
              <span class="dir mono" title={c.dir}>
                <Icon name="folder" />
                <span class="path">
                  <bdi>{c.dir}</bdi>
                </span>
              </span>
            )}
          </div>
          {!sub && <PullRequests c={c} onReview={onReview} />}
          {preview && <BrowserPreview id={c.id} onOpen={onBrowser} />}
        </header>
        {view === "terminal" && <Terminal path={`/api/conversations/${c.id}/terminal`} />}
        {view === "browser" && <BrowserPage id={c.id} />}
        {view === "media" && <Media items={images} />}
        {view === "diagrams" && <Diagrams items={diagrams} />}
        <div
          hidden={view !== "chat"}
          class={blinks(c) ? "feed yours" : "feed"}
          ref={feed}
          onScroll={(e) => {
            const el = e.currentTarget;
            stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
            more();
          }}
        >
          <div class="feed-inner" ref={inner}>
            {c.events.length === 0 && !c.attention && !busy && <div class="empty">No messages yet.</div>}
            <Feed c={c} rewind={sub ? undefined : rewind} retry={c.status === "idle" && !sending.length && !sub ? () => send(RETRY, []) : undefined} />
            {c.queued.map((e, i) => (
              <div class="msg user queued" key={`q${i}`} title="The agent reads this message at its next step">
                {e.text && <Markdown text={e.text} side="user" />}
                <Attachments items={e.attachments ?? []} />
                <span class="queued-note">Queued</span>
              </div>
            ))}
            {sending.map((p, i) => (
              <div class={own(p.text) === "answer" ? "msg kk mine sending" : "msg user sending"} key={`p${i}`}>
                {p.text.trim() && <Markdown text={p.text} side="user" />}
                <Attachments items={p.files} />
              </div>
            ))}
            {busy && (
              <div class="busy">
                <i class="pulse" />
                <span>{c.status === "starting" ? "Starting the agent" : c.status === "background" ? "Background working" : last?.kind === "tool" && !last.output ? `Running ${last.tool}` : "Working"}</span>
              </div>
            )}
            {c.escalation && (
              <div class="box-warn">
                <p>
                  <Icon name="alert" />
                  konduktor hands this to you: {c.escalation}
                </p>
              </div>
            )}
            {c.attention && (
              <div class="box-warn">
                <p>
                  <Icon name="alert" />
                  {c.attention}
                </p>
                <Keys id={c.id} />
                {screen && <pre>{screen}</pre>}
              </div>
            )}
          </div>
        </div>
        {quote && view === "chat" && !exited && !sub && (
          <div class="quote-bar" style={{ left: `${quote.x}px`, top: `${quote.y}px` }} onMouseDown={(e) => e.preventDefault()}>
            <Button
              label="Quote"
              icon="quote"
              class="small"
              title="Put the quote in the reply box"
              onClick={() => {
                composer.current?.(quote.text);
                getSelection()?.removeAllRanges();
              }}
            />
            {QUICK_REPLIES.map(([label, reply]) => (
              <Button
                key={label}
                label={label}
                class="small"
                title={`Add to the reply box: ${reply}`}
                onClick={() => {
                  composer.current?.(`${quote.text}${reply}\n\n`);
                  getSelection()?.removeAllRanges();
                }}
              />
            ))}
          </div>
        )}
        {(view === "chat" || view === "browser") && !sub && <Composer c={c} exited={exited || !!c.closed} onResume={resume} onSend={send} insert={composer} />}
        {scheduling && <ScheduleDialog c={c} onClose={() => setScheduling(false)} />}
       </Chat.Provider>
      </Scope>
    </Tag>
  );
}

// Title turns into a field on a click. An empty title gives the session its automatic one back.
function Title({ c }: { c: Conversation }) {
  const [editing, setEditing] = useState(false);
  const [want, setWant] = useState<string>();
  if (want === c.title) setWant(undefined);
  const current = want ?? c.title;
  const input = useRef<HTMLInputElement>(null);
  useLayoutEffect(() => input.current?.select(), [editing]);
  const save = (value: string) => {
    setEditing(false);
    const title = value.trim();
    if (title === current) return;
    if (title) setWant(title);
    act(async () => {
      try {
        await api("PUT", `/api/conversations/${c.id}/title`, { title });
      } catch (err) {
        setWant(undefined);
        throw err;
      }
    });
  };
  if (!editing)
    return (
      <h1 class="renamable" title="Rename" onClick={() => setEditing(true)}>
        {current || "Untitled"}
      </h1>
    );
  return (
    <h1>
      <input
        ref={input}
        aria-label="Title"
        placeholder="Untitled"
        defaultValue={current}
        onBlur={(e) => save(e.currentTarget.value)}
        onKeyDown={(e) => {
          if (e.key !== "Enter" && e.key !== "Escape") return;
          e.stopPropagation();
          if (e.key === "Escape") e.currentTarget.value = current;
          e.currentTarget.blur();
        }}
      />
    </h1>
  );
}

type ComposerProps = {
  c: Conversation;
  exited: boolean;
  onResume: () => void;
  onSend: (text: string, files: Attachment[]) => Promise<boolean>;
  insert: preact.RefObject<((text: string) => void) | undefined>;
};

function Composer({ c, exited, onResume, onSend, insert }: ComposerProps) {
  const { text, setText, attachments } = useDraft(`chat ${c.id}`);
  const area = useRef<HTMLTextAreaElement>(null);
  const skills = useSkills(c.harness, c.dir);
  insert.current = (quoted) => {
    setText((cur) => (cur.trim() ? cur.replace(/\n*$/, "\n\n") : "") + quoted);
    requestAnimationFrame(() => {
      area.current?.focus();
      area.current?.setSelectionRange(area.current.value.length, area.current.value.length);
    });
  };
  useLayoutEffect(() => {
    const el = area.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight + 2}px`;
  }, [text]);
  const send = async () => {
    const body = text;
    const files = attachments.items;
    if (attachments.uploading || (!body.trim() && !files.length)) return;
    setText("");
    attachments.setItems([]);
    if (!(await onSend(body, files as Attachment[]))) {
      setText((cur) => cur || body);
      attachments.setItems((cur) => [...files, ...cur]);
    }
  };
  if (exited) {
    return (
      <div class="composer">
        <span class="muted" style="flex:1;align-self:center">{c.closed ? "The session is closed." : c.sleeping ? "The agent sleeps after a long time without activity." : "The agent has exited."}</span>
        <Button label={c.closed ? "Reopen session" : "Resume session"} icon="play" class="primary" onClick={onResume} />
      </div>
    );
  }
  return (
    <div class="composer">
      <PromptInput
        inputRef={area}
        rows={1}
        up
        value={text}
        onValue={setText}
        skills={skills}
        attachments={attachments}
        placeholder={c.role === COORDINATOR ? "Message konduktor" : "Reply to the agent, / for skills"}
        onEnter={(e) => {
          if (!e.shiftKey && !e.isComposing) {
            e.preventDefault();
            send();
          }
        }}
      />
      <div class="composer-actions">
        <Button label="Attach" icon="file" class="small" title="Attach files, or paste or drop them" onClick={attachments.pick} />
        <Button label="Send" icon="send" class="small primary" disabled={attachments.uploading} onClick={send} />
      </div>
    </div>
  );
}

function ColumnResize({ onWidth }: { onWidth: (width: number) => void }) {
  const [drag, setDrag] = useState<{ x: number; width: number }>();
  const column = (e: PointerEvent) => (e.currentTarget as HTMLElement).parentElement!;
  const widthAt = (e: PointerEvent) => Math.round(Math.max(320, drag!.width + e.clientX - drag!.x));
  return (
    <div
      class={drag ? "column-resize dragging" : "column-resize"}
      title="Drag to change the width of this column"
      onPointerDown={(e) => {
        (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
        setDrag({ x: e.clientX, width: column(e).getBoundingClientRect().width });
      }}
      onPointerMove={(e) => drag && (column(e).style.flex = `0 0 ${widthAt(e)}px`)}
      onPointerUp={(e) => {
        if (!drag) return;
        onWidth(widthAt(e));
        setDrag(undefined);
      }}
    />
  );
}

function CoordinatorPanel({ hidden, children }: { hidden: boolean; children: preact.ComponentChildren }) {
  const [width, setWidth] = useState(() => Number(localStorage.getItem("kk.panel")) || 440);
  const [dragging, setDragging] = useState(false);
  useEffect(() => {
    if (!dragging) return;
    const move = (e: PointerEvent) => setWidth(Math.max(280, Math.min(window.innerWidth * 0.6, window.innerWidth - e.clientX)));
    const up = () => setDragging(false);
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    return () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      localStorage.setItem("kk.panel", String(width));
    };
  }, [dragging, width]);
  return (
    <aside class="side-panel" hidden={hidden} style={{ "--panel-width": `${width}px` }}>
      <div class={dragging ? "panel-resize dragging" : "panel-resize"} onPointerDown={() => setDragging(true)} />
      {children}
    </aside>
  );
}

type PickProps = {
  dirs: string[];
  shown: string;
  of: (dir: string) => Conversation | undefined;
  label: (dir: string) => string;
  tab?: string;
  onPick: (dir: string) => void;
};

// The head of the konduktor panel: a menu of the main konduktor and every directory, and while the menu's choice differs from the tab,
// the way back to the tab's directory.
function KonduktorPick({ dirs, shown, of, label, tab, onPick }: PickProps) {
  const [at, setAt] = useState<{ top: number; left: number }>();
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!at) return;
    const close = (e: globalThis.Event) => {
      if (e instanceof KeyboardEvent ? e.key === "Escape" : !ref.current?.contains(e.target as Node)) setAt(undefined);
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("keydown", close);
    };
  }, [at]);
  const k = of(shown);
  const name = (d: string) => (d ? label(d) : "main");
  return (
    <div class="konduktor-pick" ref={ref}>
      <h1>
        <button
          type="button"
          class="konduktor-name small"
          aria-expanded={!!at}
          title={`${shown || "Every directory without its own konduktor"}\n${k ? stateLabel(k) : "not started"}`}
          onClick={(e) => {
            const r = e.currentTarget.getBoundingClientRect();
            setAt(at ? undefined : { top: r.bottom + 2, left: Math.max(0, Math.min(r.left, window.innerWidth - 320)) });
          }}
        >
          <span class="mono">{name(shown)}</span>
          <Icon name="chevron" />
        </button>
        {!k && <span class="muted">not started</span>}
      </h1>
      {tab !== undefined && (
        <div class="konduktor-away">
          <span>
            Showing <span class="mono">{name(shown)}</span>, not <span class="mono">{name(tab)}</span>.
          </span>
          <Button label={`Back to ${name(tab)}`} class="small" onClick={() => onPick(tab)} />
        </div>
      )}
      {at && (
        <div class="dir-menu" style={{ top: `${at.top}px`, left: `${at.left}px` }}>
          {dirs.map((d) => {
            const k = of(d);
            return (
              <button
                type="button"
                key={d}
                class={["dir-item", k?.unread && "unread", d === shown && "on"].filter(Boolean).join(" ")}
                title={d || "Every directory without its own konduktor"}
                onClick={() => {
                  setAt(undefined);
                  onPick(d);
                }}
              >
                <span>
                  {k ? <Dot c={k} /> : <i class="dot none" />}
                  <span class="mono">{name(d)}</span>
                </span>
                <span class="count">{k ? stateLabel(k) : "not started"}</span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

// The panel of a directory whose konduktor has not started: the first message starts it.
function KonduktorStart({ dir, name, head, onStarted }: { dir: string; name: string; head: preact.ComponentChildren; onStarted: (k: Conversation) => void }) {
  const { text, setText, attachments } = useDraft(`konduktor ${dir}`);
  const [busy, setBusy] = useState(false);
  const skills = useSkills("claude", dir);
  const send = () => {
    if (busy || attachments.uploading || (!text.trim() && !attachments.items.length)) return;
    setBusy(true);
    act(async () => {
      try {
        const k = await api<Conversation>("POST", "/api/konduktors", { dir, prompt: withPaths(text, attachments.items as Attachment[]) });
        setText("");
        attachments.setItems([]);
        keep(`konduktor ${dir}`, { text: "" });
        onStarted(k);
      } finally {
        setBusy(false);
      }
    });
  };
  return (
    <div class="conversation" data-scope="coordinator">
      <Scope>
        <header class="conv-head">{head}</header>
        <div class="feed">
          <p class="konduktor-hint">The konduktor of {name} starts with your first message.</p>
        </div>
        <div class="composer">
          <PromptInput
            rows={1}
            up
            value={text}
            onValue={setText}
            skills={skills}
            attachments={attachments}
            placeholder="Message konduktor"
            onEnter={(e) => {
              if (!e.shiftKey && !e.isComposing) {
                e.preventDefault();
                send();
              }
            }}
          />
          <div class="composer-actions">
            <Button label="Attach" icon="file" class="small" title="Attach files, or paste or drop them" onClick={attachments.pick} />
            <Button label="Send" icon="send" class="small primary" disabled={busy || attachments.uploading} onClick={send} />
          </div>
        </div>
      </Scope>
    </div>
  );
}

// span is how long a session ran, from its first message to its last.
function span(from: string, to: string): string {
  const minutes = Math.round((new Date(to).getTime() - new Date(from).getTime()) / 60000);
  if (!(minutes >= 1)) return "under 1 min";
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} h ${minutes % 60} min`;
  return `${Math.floor(hours / 24)} d ${hours % 24} h`;
}

function NewSession({ dir: here, onClose, onCreated }: { dir: string; onClose: () => void; onCreated: (c: Conversation) => void }) {
  const [harnesses, setHarnesses] = useState<Harness[]>([]);
  const [dirs, setDirs] = useState<string[]>([]);
  const { text: prompt, setText: setPrompt, attachments } = useDraft("new");
  const [harness, setHarness] = useState(localStorage.getItem("kk.harness") || "claude");
  const [models, setModels] = useState<Record<string, string>>(() => JSON.parse(localStorage.getItem("kk.models") || "{}"));
  // The directory shown, or the one used last.
  const [dir, setDir] = useState(here || localStorage.getItem("kk.dir") || "");
  const [busy, setBusy] = useState(false);
  const [past, setPast] = useState<PastSession[]>([]);
  const [resume, setResume] = useState<PastSession>();
  const [filter, setFilter] = useState("");
  const [worktree, setWorktree] = useState(localStorage.getItem("kk.worktree") === "1");
  const [managed, setManaged] = useState(localStorage.getItem("kk.managed") === "1");
  const [repo, setRepo] = useState<Repo>();
  const promptRef = useRef<HTMLTextAreaElement>(null);
  // Cursor keeps its history per directory; the others have one history for all directories.
  const pastDir = harness === "cursor" ? dir : "";

  useEffect(() => {
    let stop = false;
    setResume(undefined);
    const timer = setTimeout(
      () =>
        act(async () => {
          const list = await api<PastSession[]>("GET", `/api/sessions?harness=${harness}&dir=${encodeURIComponent(pastDir)}`);
          if (!stop) setPast(list);
        }),
      200,
    );
    return () => {
      stop = true;
      clearTimeout(timer);
    };
  }, [harness, pastDir]);

  useEffect(() => {
    let stop = false;
    const timer = setTimeout(
      () =>
        act(async () => {
          const info = await api<Repo>("GET", `/api/repo?dir=${encodeURIComponent(dir)}`);
          if (!stop) setRepo(info);
        }),
      200,
    );
    return () => {
      stop = true;
      clearTimeout(timer);
    };
  }, [dir]);

  useEffect(() => {
    promptRef.current?.focus();
    act(async () => setHarnesses(await api<Harness[]>("GET", "/api/harnesses")));
    act(async () => {
      const d = await api<string[]>("GET", "/api/dirs");
      setDirs(d);
      if (d[0]) setDir((cur) => cur || d[0]);
    });
  }, []);

  const h = harnesses.find((x) => x.name === harness);
  const skills = useSkills(harness, dir);
  const empty = !prompt.trim() && !attachments.items.length;
  const blocked = busy || attachments.uploading || (!resume && empty);
  const model = h && h.models.includes(models[harness] ?? "") ? models[harness] ?? "" : h?.models[0] ?? "";
  const inWorktree = worktree && !!repo?.git && !resume;
  const submit = (e?: SubmitEvent) => {
    e?.preventDefault();
    if (blocked) return;
    setBusy(true);
    act(async () => {
      try {
        const c = await api<Conversation>("POST", "/api/conversations", { harness, model, dir, prompt: withPaths(prompt, attachments.items as Attachment[]), session: resume?.id, worktree: inWorktree, conductor: managed });
        localStorage.setItem("kk.harness", harness);
        localStorage.setItem("kk.models", JSON.stringify({ ...models, [harness]: model }));
        localStorage.setItem("kk.dir", dir);
        localStorage.setItem("kk.worktree", worktree ? "1" : "");
        localStorage.setItem("kk.managed", managed ? "1" : "");
        keep("new", { text: "" });
        onCreated(c);
      } finally {
        setBusy(false);
      }
    });
  };

  return (
    <div class="overlay" data-scope="new" onPointerDown={(e) => e.target === e.currentTarget && onClose()}>
      <Scope>
        <form class="new-session" onSubmit={submit as any} onKeyDown={(e) => e.key === "Escape" && onClose()}>
          <h1>New session</h1>
          <div class="fields">
            <Field label="Program">
              <select value={harness} onChange={(e) => setHarness(e.currentTarget.value)}>
                {(harnesses.length ? harnesses : [{ name: "claude", label: "Claude Code" } as Harness]).map((x) => (
                  <option value={x.name} key={x.name}>
                    {x.label}
                  </option>
                ))}
              </select>
            </Field>
            <Field label="Model">
              <select value={model} onChange={(e) => setModels({ ...models, [harness]: e.currentTarget.value })}>
                {(h?.models ?? [""]).map((m) => (
                  <option value={m} key={m}>
                    {m || "Default"}
                  </option>
                ))}
              </select>
            </Field>
          </div>
          <DirField label="Directory" hint="The folder the agent starts in and works on." value={dir} onValue={setDir} recent={dirs} />
          <div class="field">
            <Check label="Worktree" checked={inWorktree} disabled={!repo?.git || !!resume} onChange={(e) => setWorktree(e.currentTarget.checked)} />
            <span class="hint">
              {resume
                ? "An earlier session resumes in its own directory."
                : !repo
                  ? "Checking the directory."
                  : !repo.git
                    ? "The directory is not a git repository."
                    : `The agent works in its own git worktree on a new branch off ${repo.branch}, apart from this checkout.`}
            </span>
          </div>
          <div class="field">
            <Check label="Hand over to konduktor" checked={managed} onChange={(e) => setManaged(e.currentTarget.checked)} />
            <span class="hint">The konduktor of {dir.replace(/\/+$/, "").split("/").pop() || "this directory"} drives the session when it stops, until you write into it yourself. It starts if it is not running.</span>
          </div>
          <Field label={resume ? "Prompt, optional" : "Prompt"}>
            <PromptInput
              inputRef={promptRef}
              value={prompt}
              onValue={setPrompt}
              skills={skills}
              attachments={attachments}
              onEnter={(e) => {
                if (e.ctrlKey || e.metaKey) {
                  e.preventDefault();
                  submit();
                }
              }}
            />
            <span class="hint">
              {skills.length} skills available to {h?.label ?? harness} in this directory. Type {harness === "codex" ? "$" : "/"} to insert one.
            </span>
          </Field>
          <div class="row">
            <Button label="Attach" icon="file" class="small" title="Attach files, or paste or drop them" onClick={attachments.pick} />
            <Button label="Cancel" class="small" onClick={onClose} />
            <Button label={resume ? (busy ? "Resuming" : "Resume") : busy ? "Starting" : "Start"} icon="play" class="small primary" type="submit" disabled={blocked} />
          </div>
          <h1>Earlier sessions</h1>
          <input placeholder={`Filter ${past.length} earlier ${h?.label ?? harness} sessions`} value={filter} onInput={(e) => setFilter(e.currentTarget.value)} />
          <ul class="past">
            {past
              .filter((p) => `${p.title} ${p.dir}`.toLowerCase().includes(filter.toLowerCase()))
              .map((p) => (
                <li
                  key={p.id}
                  class={resume?.id === p.id ? "tile on" : "tile"}
                  onClick={() => {
                    setResume(resume?.id === p.id ? undefined : p);
                    setDir(p.dir);
                  }}
                >
                  <div class="title">{p.title}</div>
                  <div class="meta">
                    <span class="mono" title={p.dir}>
                      <bdi>{p.dir}</bdi>
                    </span>
                  </div>
                  <div class="meta">
                    <span>
                      {p.messages} {p.messages === 1 ? "message" : "messages"} · {span(p.started, p.ended)}
                    </span>
                    <span>Last {when(p.ended)}</span>
                  </div>
                  {resume?.id === p.id && (
                    <Button label={busy ? "Resuming" : "Resume this session"} icon="play" class="small primary" type="submit" disabled={blocked} onClick={(e) => e.stopPropagation()} />
                  )}
                </li>
              ))}
          </ul>
        </form>
      </Scope>
    </div>
  );
}

// ReviewWindow opens the review like an opened diagram over everything below the top bar, and keeps it in the page while
// closed. It is not modal: the directory tabs above it stay in reach, and the page under it is not made inert, which
// would style the whole page again on every opening.
function ReviewWindow({ open, onClose, children }: { open: boolean; onClose: () => void; children: preact.ComponentChildren }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  useLayoutEffect(() => {
    const d = dialog.current!;
    if (open && !d.open) d.show();
    if (!open && d.open) d.close();
    if (!open) return;
    // Esc outside a field closes the review, wherever the focus is, unless an opened diagram or another window takes it.
    const onKey = (e: KeyboardEvent) => {
      const at = e.target as HTMLElement;
      if (e.key !== "Escape" || e.defaultPrevented || at.closest?.("input, textarea, select, [contenteditable], dialog:modal")) return;
      e.preventDefault();
      close.current();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open]);
  return (
    <dialog
      ref={dialog}
      class="overlay viewer review-window"
      aria-label="Review"
      onClose={(e) => !e.currentTarget.open && onClose()}
      onClick={(e) => e.target === e.currentTarget && onClose()}
      onKeyDown={(e) => {
        // Esc in a field leaves the field, as everywhere else, and the next one closes the review.
        const at = e.target as HTMLElement;
        if (e.key !== "Escape" || e.defaultPrevented || !at.closest("input, textarea, select, [contenteditable]")) return;
        e.preventDefault();
        at.blur();
      }}
    >
      <Scope>
        <div class="viewer-bar">
          <Button label="Close" icon="close" autofocus onClick={onClose} />
        </div>
      </Scope>
      {children}
    </dialog>
  );
}

// Every blink of a session waiting for the user runs on the document clock, so a card and its open chat blink together.
document.addEventListener("animationstart", (e) => {
  if (e.animationName !== "turn") return;
  for (const a of (e.target as Element).getAnimations()) if ((a as CSSAnimation).animationName === "turn") a.startTime = 0;
});

const root = document.createElement("div");
root.id = "app";
document.body.prepend(root);
render(<App />, root);
