import DOMPurify from "dompurify";
import { marked } from "marked";
import { createPortal } from "preact/compat";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { act, api, flash, when, type Conversation } from "./api";
import { Button, Field, Scope } from "./mnemonic";
import type { Diff, Picked, Side, Zone } from "./diff";
import { draft as keptDraft, keep as keepDraft } from "./drafts";

type Entry = { path: string; status?: "modified" | "added" | "deleted" };
type Choice = { key: string; label: string };
// One run of lines that differs between the two sides of a file, with up to 5 unchanged lines inside it. Added and
// deleted count the lines that differ.
type Change = { id: string; path: string; old_line: number; old_count: number; new_line: number; new_count: number; added: number; deleted: number; text: string; quote: string };
type Tree = { root: string; compare: string; compares: Choice[]; files: Entry[]; changes: Change[] };
// Both versions of the file at path.
type Sides = { path: string; old: string | null; new: string | null; binary: boolean; large: boolean; changes: Change[] };

// A folder of the project with the folders and files right inside it. Changed counts the changed files anywhere below.
type Folder = { name: string; path: string; folders: Folder[]; files: Entry[]; changed: number };

function folders(files: Entry[]): Folder {
  const root: Folder = { name: "", path: "", folders: [], files: [], changed: 0 };
  const byPath = new Map<string, Folder>([["", root]]);
  const folder = (path: string): Folder => {
    let f = byPath.get(path);
    if (!f) {
      const cut = path.lastIndexOf("/");
      f = { name: path.slice(cut + 1), path, folders: [], files: [], changed: 0 };
      byPath.set(path, f);
      folder(cut < 0 ? "" : path.slice(0, cut)).folders.push(f);
    }
    return f;
  };
  for (const e of files) {
    const cut = e.path.lastIndexOf("/");
    folder(cut < 0 ? "" : e.path.slice(0, cut)).files.push(e);
    if (!e.status) continue;
    for (let p = cut < 0 ? "" : e.path.slice(0, cut); ; p = p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "") {
      byPath.get(p)!.changed++;
      if (!p) break;
    }
  }
  return root;
}

type Message = { from: "user" | "review" | "session"; text: string; time: string };
type Thread = { id: string; path: string; side: Side; line: number; end: number; quote: string; compare: string; change?: string; resolved: boolean; messages: Message[] };
type Draft = Picked & { path: string; compare: string; change?: string };
// A place to bring into view: a line of one side of a file, or the lines a thread is about.
type Jump = { path: string; side: Side; line: number; thread?: Thread };

// What a review looked like when the user left it, so coming back to the session finds it the same: the comparison, the
// file, the folders opened by hand, the change they were on, where they were in each file they read, and what it showed,
// which is on screen at once while it is read again.
type Kept = { compare: string; path: string; toggled: Record<string, boolean>; at: number; views: Map<string, unknown>; tree?: Tree; sides?: Sides; threads: Thread[]; approved: string[] };
const kept = new Map<string, Kept>();

// The answers the user has taken note of, by thread: how many messages it had then. An answer after that pulses.
const noted: Record<string, number> = JSON.parse(localStorage.getItem("kk.review.noted") || "{}");
const fresh = (t: Thread) => !t.resolved && t.messages[t.messages.length - 1]?.from !== "user" && noted[t.id] !== t.messages.length;
function note(t: Thread) {
  if (noted[t.id] === t.messages.length) return false;
  noted[t.id] = t.messages.length;
  localStorage.setItem("kk.review.noted", JSON.stringify(noted));
  return true;
}

// Where a change is read: on the new side, or on the old one when its lines are only taken away.
const sideOf = (ch: Change): Side => (ch.new_count > 0 || ch.old_count === 0 ? "new" : "old");
const lineOfChange = (ch: Change) => Math.max(1, sideOf(ch) === "new" ? ch.new_line : ch.old_line);
const endOfChange = (ch: Change) => lineOfChange(ch) + Math.max(1, sideOf(ch) === "new" ? ch.new_count : ch.old_count) - 1;

const ICONS: [RegExp, string][] = [
  [/\.(png|jpe?g|gif|svg|webp|ico|bmp|avif)$/i, "image"],
  [/\.(md|mdx|txt|rst|adoc)$/i, "file"],
  [/(^|\/)(\.[^/]+rc|\.gitignore|\.env[^/]*|Dockerfile|Makefile|justfile)$|\.(json|ya?ml|toml|ini|lock|conf|cfg|plist|xml)$/i, "gear"],
  [/\.[a-z0-9]+$/i, "code"],
];
const iconOf = (path: string) => ICONS.find(([re]) => re.test(path))?.[1] ?? "file";

const FROM = { user: "You", review: "Review agent", session: "Session" };

// lineOf finds where a thread belongs in a version of its file: under the lines the user selected when they still hold
// the selected text, else under the nearest line that does. 0 means the text is gone.
function lineOf(t: Thread, text: string | null): number {
  const lines = (text ?? "").split("\n");
  const quoted = t.quote.split("\n");
  // The first line of the selection with text on it, and how far below the selection's start it is.
  const skip = Math.max(0, quoted.findIndex((l) => l.trim()));
  const first = quoted[skip]?.trim();
  const last = Math.min(Math.max(t.end, t.line), lines.length);
  if (!first || lines[t.line - 1 + skip]?.includes(first)) return last;
  // A few characters, such as a closing brace, are found all over a file and say nothing about where the lines went.
  if (first.length < 8) return 0;
  let best = 0;
  lines.forEach((l, i) => {
    if (l.includes(first) && (!best || Math.abs(i + 1 - skip - t.line) < Math.abs(best - t.line))) best = i + 1 - skip;
  });
  return best > 0 ? Math.min(best + t.end - t.line, lines.length) : 0;
}

const MARK = { modified: "M", added: "A", deleted: "D" };
const base = (path: string) => path.slice(path.lastIndexOf("/") + 1);

// shown is false while another view covers the review, which stays in the page.
// at names the session under review and, after an @, what to compare: "id@pr:12" is the review of its pull request 12.
// chat is the chat of the review agent of the session under review, shown beside the files.
type ReviewProps = { all: Conversation[]; sessions: Conversation[]; shown: boolean; at: string; chat: preact.ComponentChildren; onPick: (id: string) => void; onBack: (id: string) => void };

// Review shows one session's whole project with the files it changed marked, and the chosen file complete, the version
// before on the left and the one after on the right.
export function Review({ all, sessions, shown, at, chat, onPick, onBack }: ReviewProps) {
  const [id, want = ""] = at.split("@");
  // A session that is missing from the list for a moment, as while the list is read again, keeps its review: taking it
  // away would lose the selection, a comment being written and the place in the file.
  const last = useRef<Conversation | undefined>(undefined);
  const found = all.find((s) => s.id === id);
  if (found || last.current?.id !== id) last.current = found;
  const c = last.current;
  // Until the sessions are loaded, the one in the address is not missing yet.
  if (id && !all.length && !c) return <main class="review" />;
  if (!c) return <Pick sessions={sessions} onPick={onPick} />;
  return <SessionReview key={id} c={c} visible={shown} chat={chat} want={want} onCompare={(key) => onPick(`${id}@${key}`)} onBack={() => onBack(id)} onOther={() => onPick("")} />;
}

function Pick({ sessions, onPick }: { sessions: Conversation[]; onPick: (id: string) => void }) {
  const list = sessions.filter((s) => s.reviewable && !s.closed);
  return (
    <main class="review-pick">
      <h2>Review</h2>
      {list.length ? <p>Choose the session whose changes you want to see.</p> : <p>No session here works in a git repository.</p>}
      <ul>
        {list.map((s) => (
          <li key={s.id}>
            <a onClick={() => onPick(s.id)}>
              <span class="name">{s.title || "Untitled"}</span>
              {(s.prs ?? []).filter((p) => !p.mention).map((p) => (
                <span key={p.url} class="mono">
                  #{p.number}
                </span>
              ))}
            </a>
          </li>
        ))}
      </ul>
    </main>
  );
}

type SessionReviewProps = { c: Conversation; visible: boolean; chat: preact.ComponentChildren; want: string; onCompare: (key: string) => void; onBack: () => void; onOther: () => void };

// want is the comparison the address asks for, such as one pull request. It wins over the one the review was left on.
function SessionReview({ c, visible, chat, want, onCompare, onBack, onOther }: SessionReviewProps) {
  // A comment left unsent before the page was loaded is where the review opens.
  const unsent = keptDraft(`comment ${c.id}`)?.place as Draft | undefined;
  const mem = useMemo(() => {
    if (!kept.has(c.id)) kept.set(c.id, { compare: unsent?.compare ?? "all", path: unsent?.path ?? "", toggled: {}, at: 0, views: new Map(), threads: [], approved: [] });
    return kept.get(c.id)!;
  }, []);
  const [compare, setCompare] = useState(want || mem.compare);
  const [tree, setTree] = useState<Tree | undefined>(mem.tree?.compare === compare ? mem.tree : undefined);
  const [failed, setFailed] = useState("");
  const [path, setPath] = useState(mem.path);
  // The change the arrows are on, counted over every file.
  const [at, setAt] = useState(mem.at);
  const [approved, setApproved] = useState(mem.approved);
  const [wrap, setWrap] = useState(() => localStorage.getItem("kk.review.wrap") === "on");
  const [inline, setInline] = useState(() => localStorage.getItem("kk.review.inline") === "on");
  const [blanks, setBlanks] = useState(() => localStorage.getItem("kk.review.blanks") === "on");
  // The file tree shows only the changed files and the folders they are in.
  const [onlyChanged, setOnlyChanged] = useState(() => localStorage.getItem("kk.review.tree") === "changed");
  const [, setNoted] = useState(0);
  const [sides, setSides] = useState(tree && mem.sides);
  const [fileFailed, setFileFailed] = useState("");
  const [refreshed, setRefreshed] = useState(0);
  const commented = useRef(new Set<string>());
  // The comparison of the tree on screen.
  const treeOf = useRef("");
  // The folders the user opened or shut by hand; every other one is open when something below it changed.
  const [toggled, setToggled] = useState<Record<string, boolean>>(mem.toggled);
  const [threads, setThreads] = useState(mem.threads);
  Object.assign(mem, { compare, path, toggled, at, tree, sides, threads, approved });
  const [picked, setPicked] = useState<Picked>();
  const [draft, setDraft] = useState<Draft | undefined>(unsent);
  const [jump, setJump] = useState<Jump | undefined>(() => (unsent && unsent.path === mem.path ? { path: unsent.path, side: unsent.side, line: unsent.line } : undefined));
  const drafting = draft && draft.path === path && draft.compare === compare ? draft : undefined;
  // A new comment takes the place of one left unsent elsewhere.
  const write = (d: Draft) => {
    keepDraft(`comment ${c.id}`, { text: "" });
    setDraft(d);
  };
  // The elements the threads are drawn into, which the editor places under their lines.
  const hosts = useRef(new Map<string, HTMLElement>());
  const host = (key: string) => {
    let el = hosts.current.get(key);
    if (!el) {
      el = document.createElement("div");
      el.className = "review-zone";
      hosts.current.set(key, el);
    }
    return el;
  };
  const pickHost = useMemo(() => Object.assign(document.createElement("div"), { className: "review-pick-button" }), []);
  const box = useRef<HTMLDivElement>(null);
  const editor = useRef<Diff | undefined>(undefined);

  // The tree follows the session: a turn that ends may have changed files.
  const stamp = `${c.turn_ended} ${(c.prs ?? []).map((p) => `${p.number}${p.branch ?? ""}`).join()} ${refreshed}`;
  useEffect(() => {
    let stale = false;
    api<Tree>("GET", `/api/conversations/${c.id}/review?compare=${encodeURIComponent(compare)}`)
      .then((t) => {
        if (stale) return;
        setTree(t);
        setFailed("");
        // A file that left the tree stays open while it has comments, which are read there.
        // Another comparison opens on a file it changed, unless the file on screen is one of them.
        const moved = treeOf.current !== "" && treeOf.current !== t.compare;
        treeOf.current = t.compare;
        setPath((p) => {
          const here = t.files.find((f) => f.path === p);
          const stay = here ? !moved || !!here.status : !!p && commented.current.has(p);
          return stay ? p : (t.files.find((f) => f.status)?.path ?? "");
        });
        if (moved) setAt(0);
      })
      .catch((e) => !stale && setFailed((e as Error).message));
    return () => {
      stale = true;
    };
  }, [c.id, compare, stamp]);

  // A file is read once the tree of this comparison is there, which may have moved the choice to another file.
  const ready = tree?.compare === compare && tree.files.some((f) => f.path === path);
  useEffect(() => {
    setFileFailed("");
    if (!ready) return setSides(undefined);
    let stale = false;
    api<Omit<Sides, "path">>("GET", `/api/conversations/${c.id}/review/file?compare=${encodeURIComponent(compare)}&path=${encodeURIComponent(path)}`)
      // The same content keeps the editor as it is, with its scroll position and a comment being typed.
      .then((s) => !stale && setSides((was) => (was && was.path === path && was.old === s.old && was.new === s.new && was.binary === s.binary && was.large === s.large && was.changes.map((ch) => `${ch.id} ${ch.new_line}`).join() === s.changes.map((ch) => `${ch.id} ${ch.new_line}`).join() ? was : { ...s, path })))
      .catch((e) => {
        if (stale) return;
        setSides(undefined);
        setFileFailed((e as Error).message);
      });
    return () => {
      stale = true;
    };
  }, [c.id, compare, path, ready, stamp]);

  useEffect(() => {
    let stale = false;
    api<Thread[]>("GET", `/api/conversations/${c.id}/review/threads`)
      .then((list) => !stale && setThreads(list ?? []))
      .catch(() => {});
    api<string[]>("GET", `/api/conversations/${c.id}/review/approved`)
      .then((list) => !stale && setApproved(list ?? []))
      .catch(() => {});
    return () => {
      stale = true;
    };
  }, [c.id, c.review_rev]);
  commented.current = new Set(threads.map((t) => t.path));

  // The file on screen, once its content is the content of the chosen path.
  const file = sides?.path === path ? sides : undefined;
  const text = file && !file.binary && !file.large;
  // The threads of the open file, each with the line it sits under, and the comment being written.
  const here = threads.filter((t) => t.path === path);
  const placed: Zone[] = text
    ? [
        ...here.map((t) => ({ key: t.id, side: t.side, line: lineOf(t, t.side === "old" ? file.old : file.new), el: host(t.id) })),
        ...(drafting ? [{ key: "draft", side: drafting.side, line: drafting.end, el: host("draft") }] : []),
      ]
    : [];
  const changes = tree?.changes ?? [];
  const cur = changes.length ? changes[Math.min(at, changes.length - 1)] : undefined;
  // The change the arrows are on as it is in the file on screen. The list of changes is read when a turn ends and the
  // file when it is opened, so while the agent works the same lines may have moved; a change whose own lines were
  // rewritten since is the one nearest to where it was.
  const near = (list: Change[], to: Change) => list.reduce<Change | undefined>((best, ch) => (!best || Math.abs(lineOfChange(ch) - lineOfChange(to)) < Math.abs(lineOfChange(best) - lineOfChange(to)) ? ch : best), undefined);
  const onScreen = sides?.path === path ? sides : undefined;
  const curNow = cur && cur.path === path && onScreen ? (onScreen.changes.find((ch) => ch.id === cur.id) ?? near(onScreen.changes, cur) ?? cur) : undefined;
  // A file that was read with other changes than the list has means the list is old, and it is read again.
  const asked = useRef("");
  useEffect(() => {
    if (!onScreen || !tree || tree.compare !== compare) return;
    const sign = (list: Change[]) => list.map((ch) => `${ch.id}:${ch.old_line}:${ch.new_line}`).join();
    const now = sign(onScreen.changes);
    if (now === sign(tree.changes.filter((ch) => ch.path === path)) || asked.current === `${path} ${now}`) return;
    asked.current = `${path} ${now}`;
    setRefreshed((n) => n + 1);
  }, [onScreen, tree]);
  // The change the arrows are on stays in sight in the list of changes too.
  const list = useRef<HTMLUListElement>(null);
  useEffect(() => list.current?.querySelector("li.on")?.scrollIntoView({ block: "nearest" }), [cur?.id]);
  const shown = useRef<Sides | undefined>(undefined);
  // The comparison and file the editor shows, under which the place in it is kept.
  const shownAs = useRef("");
  const keep = () => {
    if (editor.current && shownAs.current) mem.views.set(shownAs.current, editor.current.state());
  };
  useEffect(() => {
    if (!text || !box.current) return;
    let stale = false;
    const show = () => {
      let fresh = false;
      if (shown.current !== file) {
        // The same file with new content keeps its place. Another file's place was kept when the user left it: by now
        // its threads are gone from the page and its lines have moved.
        if (shownAs.current === `${compare} ${path}`) keep();
        editor.current!.show(path, file.old ?? "", file.new ?? "");
        shown.current = file;
        shownAs.current = `${compare} ${path}`;
        fresh = true;
      }
      editor.current!.zones(placed);
      // The change the arrows are on is framed, on each side that has lines of it, where it is in the file as read.
      editor.current!.mark(
        curNow
          ? [
              ...(curNow.old_count > 0 ? [{ side: "old" as const, line: curNow.old_line, end: curNow.old_line + curNow.old_count - 1 }] : []),
              ...(curNow.new_count > 0 ? [{ side: "new" as const, line: curNow.new_line, end: curNow.new_line + curNow.new_count - 1 }] : []),
            ]
          : [],
      );
      // The file opens where the user left it, also when its content has changed since. The threads are in place by
      // then, because they take room above that place.
      // A jump to a line of the file wins over where the user was in it.
      const was = fresh && !(jump && jump.path === path) && mem.views.get(shownAs.current);
      if (was) editor.current!.restore(was);
      if (jump && jump.path === path) {
        editor.current!.reveal(jump.side, jump.thread ? lineOf(jump.thread, jump.side === "old" ? file.old : file.new) : curNow ? lineOfChange(curNow) : jump.line);
        setJump(undefined);
      }
    };
    if (editor.current) show();
    else
      import("./diff").then((m) => {
        if (stale || !box.current) return;
        editor.current = m.mount(box.current);
        editor.current.onPick(pickHost, setPicked);
        editor.current.wrap(wrap);
        editor.current.inline(inline);
        editor.current.blanks(blanks);
        show();
      });
    return () => {
      stale = true;
    };
  }, [file, placed.map((z) => `${z.key} ${z.side} ${z.line}`).join(), jump, curNow?.id, curNow?.old_line, curNow?.new_line, curNow?.old_count, curNow?.new_count]);
  useEffect(
    () => () => {
      keep();
      editor.current?.dispose();
    },
    [],
  );
  // A hidden editor has no size and loses its place, so the place is kept as the review is covered and put back as it
  // comes into view again.
  const wasVisible = useRef(visible);
  useLayoutEffect(() => {
    if (wasVisible.current && !visible) keep();
    const was = !wasVisible.current && visible && mem.views.get(shownAs.current);
    if (was) editor.current?.restore(was);
    wasVisible.current = visible;
  }, [visible]);
  useEffect(() => {
    localStorage.setItem("kk.review.wrap", wrap ? "on" : "off");
    localStorage.setItem("kk.review.inline", inline ? "on" : "off");
    localStorage.setItem("kk.review.blanks", blanks ? "on" : "off");
    localStorage.setItem("kk.review.tree", onlyChanged ? "changed" : "all");
    editor.current?.wrap(wrap);
    editor.current?.inline(inline);
    editor.current?.blanks(blanks);
  }, [wrap, inline, blanks, onlyChanged]);
  useEffect(() => {
    if (!want || want === compare) return;
    keep();
    setCompare(want);
  }, [want]);
  // A comment being written belongs to its file and comparison, and is there again on coming back to them.
  useEffect(() => setPicked(undefined), [path, compare]);

  const comment = (text: string) =>
    act(async () => {
      const { path: file, compare: _, ...at } = draft!;
      const made = await api<{ warning?: string }>("POST", `/api/conversations/${c.id}/review/threads`, { ...at, path: file, compare, text });
      setDraft(undefined);
      setPicked(undefined);
      if (made.warning) flash(made.warning);
    });
  const open = (t: Thread) => {
    keep();
    setPath(t.path);
    setJump({ path: t.path, side: t.side, line: t.line, thread: t });
  };

  const feedback = new Map(threads.filter((t) => t.change).map((t) => [t.change!, t]));
  const good = changes.filter((ch) => approved.includes(ch.id)).length;
  const goTo = (i: number) => {
    const ch = changes[(i + changes.length) % changes.length];
    if (!ch) return;
    setAt(changes.indexOf(ch));
    keep();
    setPath(ch.path);
    setJump({ path: ch.path, side: sideOf(ch), line: lineOfChange(ch) });
  };
  const approve = (ch: Change) =>
    act(async () => {
      const on = !approved.includes(ch.id);
      await api("PUT", `/api/conversations/${c.id}/review/changes/${ch.id}/approved`, { approved: on });
      setApproved(on ? [...approved, ch.id] : approved.filter((id) => id !== ch.id));
      // A change marked as good leads on to the next one that is not.
      const next = changes.findIndex((o, i) => i > changes.indexOf(ch) && !approved.includes(o.id) && !feedback.has(o.id));
      if (on && next >= 0) goTo(next);
    });
  const giveFeedback = (ch: Change) => {
    const had = feedback.get(ch.id);
    goTo(changes.indexOf(ch));
    if (had) return open(had);
    write({ path: ch.path, compare, side: sideOf(ch), line: lineOfChange(ch), end: endOfChange(ch), quote: ch.quote, change: ch.id });
  };
  const pickFile = (p: string) => {
    keep();
    setPath(p);
    const first = changes.findIndex((ch) => ch.path === p);
    if (first >= 0 && cur?.path !== p) setAt(first);
  };
  const took = (t: Thread) => note(t) && setNoted((n) => n + 1);
  const counts = new Map<string, number>();
  for (const t of threads) if (!t.resolved) counts.set(t.path, (counts.get(t.path) ?? 0) + 1);

  const root = useMemo(() => folders(tree?.files ?? []), [tree]);
  const entry = tree?.files.find((f) => f.path === path);
  const changed = tree?.files.filter((f) => f.status).length ?? 0;
  const isOpen = (f: Folder) => toggled[f.path] ?? f.changed > 0;

  const rows = (f: Folder, depth: number): preact.JSX.Element[] => [
    ...f.folders.filter((d) => !onlyChanged || d.changed).flatMap((d) => [
      <li key={`${d.path}/`} class={d.changed ? "folder changed" : "folder"} style={{ paddingLeft: `${depth * 12 + 6}px` }} aria-expanded={isOpen(d)} onClick={() => setToggled({ ...toggled, [d.path]: !isOpen(d) })}>
        <i class="icon icon-chevron" />
        <i class={`icon kind icon-${isOpen(d) ? "folder-open" : "folder"}`} />
        <span class="name">{d.name}</span>
        {d.changed > 0 && <i class="dot" title={`${d.changed} changed`} />}
      </li>,
      ...(isOpen(d) ? rows(d, depth + 1) : []),
    ]),
    ...f.files.filter((e) => !onlyChanged || e.status).map((e) => (
      <li key={e.path} class={["file", e.status, e.path === path && "on"].filter(Boolean).join(" ")} style={{ paddingLeft: `${depth * 12 + 21}px` }} title={e.path} onClick={() => pickFile(e.path)}>
        <i class={`icon kind icon-${iconOf(e.path)}`} />
        <span class="name">{base(e.path)}</span>
        {counts.has(e.path) && (
          <span class="comments" title={`${counts.get(e.path)} open ${counts.get(e.path) === 1 ? "comment" : "comments"}`}>
            {counts.get(e.path)}
          </span>
        )}
        {e.status && <span class="mark">{MARK[e.status]}</span>}
      </li>
    )),
  ];

  return (
    <main class="review">
      <Scope>
        <header class="review-head">
          <Button label="Back to chat" class="small" onClick={onBack} />
          <h1 title={c.title}>{c.title || "Untitled"}</h1>
          {tree && (
            <Field label="Compare">
              <select
                value={compare}
                onChange={(e) => {
                  keep();
                  setCompare(e.currentTarget.value);
                  // The address follows, so the same link leads here again.
                  onCompare(e.currentTarget.value);
                }}
              >
                {tree.compares.map((o) => (
                  <option key={o.key} value={o.key}>
                    {o.label}
                  </option>
                ))}
              </select>
            </Field>
          )}
          {tree && !failed && <span class="count">{changed === 1 ? "1 file changed" : `${changed} files changed`}</span>}
          <div class="modes">
            <Button label="Wrap" class={wrap ? "small on" : "small"} aria-pressed={wrap} title="Break long lines instead of scrolling them" onClick={() => setWrap(!wrap)} />
            <Button label="Inline" class={inline ? "small on" : "small"} aria-pressed={inline} title="Show both versions in one column instead of side by side" onClick={() => setInline(!inline)} />
            <Button label="Ignore blanks" class={blanks ? "small on" : "small"} aria-pressed={blanks} title="Leave out changes that are only spaces at the start or end of a line" onClick={() => setBlanks(!blanks)} />
          </div>
          <Button label="Refresh" icon="reset" class="small" title="Read the project again" onClick={() => setRefreshed((n) => n + 1)} />
          <Button label="Other session" class="small" title="Choose another session to review" onClick={onOther} />
        </header>
      </Scope>
      {failed && (
        <div class="review-empty">
          <p>{failed}</p>
          {compare !== "all" && (
            <Scope>
              <Button
                label="Show everything this session changed"
                class="small"
                onClick={() => {
                  setCompare("all");
                  onCompare("all");
                }}
              />
            </Scope>
          )}
        </div>
      )}
      {/* The editor lives in this box, so it stays in the page while a message stands in for it. */}
      {
        <div class="review-body" hidden={!!failed}>
          <div class="review-side">
            {tree && !changes.length && <p class="review-none">No changes.</p>}
            {changes.length > 0 && (
              <>
                <h2 class="review-label">
                  Changes
                  <b class="add">+{changes.reduce((n, ch) => n + ch.added, 0)}</b>
                  <b class="del">-{changes.reduce((n, ch) => n + ch.deleted, 0)}</b>
                  <span>
                    {good} of {changes.length} approved
                  </span>
                </h2>
                <ul class="review-changes" ref={list}>
                  {changes.map((ch, i) => (
                    <li
                      key={ch.id + i}
                      class={[ch === cur && "on", approved.includes(ch.id) && "approved", feedback.has(ch.id) && "feedback", feedback.has(ch.id) && fresh(feedback.get(ch.id)!) && "fresh"].filter(Boolean).join(" ") || undefined}
                      title={`${ch.path}:${lineOfChange(ch)}`}
                      onClick={() => goTo(i)}
                    >
                      <span class="where mono">
                        {base(ch.path)}:{lineOfChange(ch)}
                      </span>
                      <span class="name mono">{ch.text.trim()}</span>
                      {approved.includes(ch.id) && <i class="icon icon-check" title="Approved" />}
                      {feedback.has(ch.id) && <i class="icon icon-quote" title="Has feedback" />}
                    </li>
                  ))}
                </ul>
              </>
            )}
            {threads.length > 0 && <h2 class="review-label">Comments</h2>}
            {threads.length > 0 && (
              <ul class="review-threads">
                {threads.map((t) => (
                  <li key={t.id} class={[t.resolved && "resolved", fresh(t) && "fresh"].filter(Boolean).join(" ") || undefined} title={t.messages[0]?.text} onClick={() => open(t)}>
                    <span class="where mono">
                      {base(t.path)}:{t.line}
                    </span>
                    <span class="name">{t.messages[0]?.text}</span>
                    <span class="state">{t.resolved ? "resolved" : t.messages[t.messages.length - 1]?.from === "user" ? "waiting" : "answered"}</span>
                  </li>
                ))}
              </ul>
            )}
          </div>
          <div class="review-side review-files">
            <Scope>
              <h2 class="review-label">
                Files
                <Button label="Changed only" class={onlyChanged ? "small on" : "small"} aria-pressed={onlyChanged} title="Show only the changed files instead of all files and folders" onClick={() => setOnlyChanged(!onlyChanged)} />
              </h2>
            </Scope>
            <ul class="review-tree">{rows(root, 0)}</ul>
          </div>
          <section class="review-file">
            <div class="review-path">
              <span class="mono">{path}</span>
              {entry?.status && <span class={`mark ${entry.status}`}>{entry.status}</span>}
              {entry && !entry.status && <span class="mark">not changed</span>}
              {cur && (
                <Scope>
                  <div class="review-nav">
                    <Button label="Previous" class="small" title="Go to the change before this one" onClick={() => goTo(changes.indexOf(cur) - 1)} />
                    <span class="at" title={`${cur.path}:${lineOfChange(cur)}`}>
                      Change {changes.indexOf(cur) + 1} of {changes.length}
                    </span>
                    <Button label="Next" class="small" title="Go to the change after this one" onClick={() => goTo(changes.indexOf(cur) + 1)} />
                    <Button
                      label={approved.includes(cur.id) ? "Approved" : "Approve"}
                      icon="check"
                      class={approved.includes(cur.id) ? "small on" : "small"}
                      aria-pressed={approved.includes(cur.id)}
                      title="Mark this change as good"
                      onClick={() => approve(cur)}
                    />
                    <Button label="Feedback" icon="quote" class={feedback.has(cur.id) ? "small on" : "small"} title="Say what is wrong with this change; the review agent gets it with the change cited" onClick={() => giveFeedback(cur)} />
                  </div>
                </Scope>
              )}
            </div>
            {file?.binary && <p class="review-empty">This is a binary file.</p>}
            {file?.large && <p class="review-empty">This file is too large to show.</p>}
            {tree && path && !entry && <p class="review-empty">This file is not in this comparison.</p>}
            {/* Comments on a file that is not shown as text are read here. */}
            {!text && here.length > 0 && (file || fileFailed || !entry) && (
              <div class="review-loose">
                {here.map((t) => (
                  <ThreadView key={t.id} c={c} t={t} gone={false} onNote={took} />
                ))}
              </div>
            )}
            {fileFailed && <p class="review-empty">{fileFailed}</p>}
            {tree && !path && <p class="review-empty">Nothing changed. Choose a file on the left to read it.</p>}
            <div class="review-editor" ref={box} hidden={!text} />
            {picked && !drafting && createPortal(<Button label="Comment" class="small primary" onClick={() => write({ ...picked, path, compare })} />, pickHost)}
            {text && here.map((t) => createPortal(<ThreadView key={t.id} c={c} t={t} gone={lineOf(t, t.side === "old" ? file.old : file.new) === 0} onNote={took} />, host(t.id)))}
            {drafting &&
              createPortal(
                <Compose
                  key={`${drafting.side} ${drafting.line} ${drafting.end}`}
                  name={`comment ${c.id}`}
                  place={drafting}
                  label={drafting.change ? "Send feedback" : "Comment"}
                  hint={drafting.change ? "What is wrong with this change?" : undefined}
                  onSend={comment}
                  onCancel={() => {
                    keepDraft(`comment ${c.id}`, { text: "" });
                    setDraft(undefined);
                  }}
                />,
                host("draft"),
              )}
          </section>
          <div class="review-chat">{chat}</div>
        </div>
      }
    </main>
  );
}

type ComposeProps = { name: string; place?: Draft; label: string; hint?: string; onSend: (text: string) => void; onCancel?: () => void; onResolve?: () => void; onType?: () => void };

function Compose({ name, place, label, hint, onSend, onCancel, onResolve, onType }: ComposeProps) {
  const [text, setText] = useState(() => keptDraft(name)?.text ?? "");
  useLayoutEffect(() => keepDraft(name, { text, place }), [text]);
  const input = useRef<HTMLTextAreaElement>(null);
  // The editor puts the box into the page after it is drawn, so the focus waits for that.
  useEffect(() => {
    if (onCancel) setTimeout(() => input.current?.focus());
  }, []);
  const send = () => {
    if (!text.trim()) return;
    onSend(text);
    setText("");
  };
  return (
    <Scope>
      <div class="review-compose">
        <textarea
          ref={input}
          data-draft
          rows={2}
          value={text}
          placeholder={hint ?? (onCancel ? "Ask or comment on these lines" : "Reply")}
          onInput={(e) => {
            setText(e.currentTarget.value);
            onType?.();
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) send();
            if (e.key === "Escape") onCancel?.();
          }}
        />
        <div class="row">
          {onCancel && <Button label="Cancel" class="small" onClick={onCancel} />}
          {onResolve && <Button label="Resolve" class="small" onClick={onResolve} />}
          <Button label={label} class="small primary" disabled={!text.trim()} onClick={send} />
        </div>
      </div>
    </Scope>
  );
}

// ThreadView is a comment with its answers, drawn under the lines it is about.
function ThreadView({ c, t, gone, onNote }: { c: Conversation; t: Thread; gone: boolean; onNote: (t: Thread) => void }) {
  const url = `/api/conversations/${c.id}/review/threads/${t.id}`;
  const resolve = (resolved: boolean) => {
    onNote(t);
    return act(() => api("PUT", `${url}/resolved`, { resolved }));
  };
  if (t.resolved)
    return (
      <div class="review-thread resolved">
        <span class="name">{t.messages[0]?.text}</span>
        <Button label="Reopen" class="small" onClick={() => resolve(false)} />
      </div>
    );
  const waiting = t.messages[t.messages.length - 1]?.from === "user";
  return (
    <div class="review-thread">
      {gone && <p class="note">The lines this comment was written on have changed.</p>}
      {t.messages.map((m, i) => (
        <div key={i} class={`said ${m.from}${i === t.messages.length - 1 && fresh(t) ? " fresh" : ""}`}>
          <div class="who">
            <b>{FROM[m.from]}</b>
            <span>{when(m.time)}</span>
          </div>
          <div class="md" dangerouslySetInnerHTML={{ __html: DOMPurify.sanitize(marked.parse(m.text, { async: false, gfm: true, breaks: true }) as string) }} />
        </div>
      ))}
      {waiting && <p class="note">The review agent is answering…</p>}
      <Compose
        name={`reply ${c.id} ${t.id}`}
        label="Reply"
        onType={() => onNote(t)}
        onSend={(text) =>
          act(async () => {
            const made = await api<{ warning?: string }>("POST", `${url}/messages`, { text });
            if (made.warning) flash(made.warning);
          })
        }
        onResolve={() => resolve(true)}
      />
    </div>
  );
}
