import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { api, type Conversation } from "./api";
import { Button, Field, Scope } from "./mnemonic";
import type { Diff } from "./diff";

type Entry = { path: string; status?: "modified" | "added" | "deleted" };
type Choice = { key: string; label: string };
type Tree = { root: string; compare: string; compares: Choice[]; files: Entry[] };
type Sides = { old: string | null; new: string | null; binary: boolean; large: boolean };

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

const MARK = { modified: "M", added: "A", deleted: "D" };
const base = (path: string) => path.slice(path.lastIndexOf("/") + 1);

type ReviewProps = { all: Conversation[]; sessions: Conversation[]; id: string; onPick: (id: string) => void; onBack: (id: string) => void };

// Review shows one session's whole project with the files it changed marked, and the chosen file complete, the version
// before on the left and the one after on the right.
export function Review({ all, sessions, id, onPick, onBack }: ReviewProps) {
  const c = all.find((s) => s.id === id);
  // Until the sessions are loaded, the one in the address is not missing yet.
  if (id && !all.length) return <main class="review" />;
  if (!c) return <Pick sessions={sessions} onPick={onPick} />;
  return <SessionReview key={id} c={c} onBack={() => onBack(id)} onOther={() => onPick("")} />;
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

function SessionReview({ c, onBack, onOther }: { c: Conversation; onBack: () => void; onOther: () => void }) {
  const [compare, setCompare] = useState("all");
  const [tree, setTree] = useState<Tree>();
  const [failed, setFailed] = useState("");
  const [path, setPath] = useState("");
  const [sides, setSides] = useState<Sides>();
  const [fileFailed, setFileFailed] = useState("");
  const [refreshed, setRefreshed] = useState(0);
  // The folders the user opened or shut by hand; every other one is open when something below it changed.
  const [toggled, setToggled] = useState<Record<string, boolean>>({});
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
        setPath((p) => (t.files.some((f) => f.path === p) ? p : (t.files.find((f) => f.status)?.path ?? "")));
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
    api<Sides>("GET", `/api/conversations/${c.id}/review/file?compare=${encodeURIComponent(compare)}&path=${encodeURIComponent(path)}`)
      .then((s) => !stale && setSides(s))
      .catch((e) => {
        if (stale) return;
        setSides(undefined);
        setFileFailed((e as Error).message);
      });
    return () => {
      stale = true;
    };
  }, [c.id, compare, path, ready, stamp]);

  const text = sides && !sides.binary && !sides.large;
  useEffect(() => {
    if (!text || !box.current) return;
    let stale = false;
    const show = () => editor.current!.show(path, sides.old ?? "", sides.new ?? "");
    if (editor.current) show();
    else
      import("./diff").then((m) => {
        if (stale || !box.current) return;
        editor.current = m.mount(box.current);
        show();
      });
    return () => {
      stale = true;
    };
  }, [sides]);
  useEffect(() => () => editor.current?.dispose(), []);

  const root = useMemo(() => folders(tree?.files ?? []), [tree]);
  const entry = tree?.files.find((f) => f.path === path);
  const changed = tree?.files.filter((f) => f.status).length ?? 0;
  const isOpen = (f: Folder) => toggled[f.path] ?? f.changed > 0;

  const rows = (f: Folder, depth: number): preact.JSX.Element[] => [
    ...f.folders.flatMap((d) => [
      <li key={`${d.path}/`} class={d.changed ? "folder changed" : "folder"} style={{ paddingLeft: `${depth * 12 + 6}px` }} aria-expanded={isOpen(d)} onClick={() => setToggled({ ...toggled, [d.path]: !isOpen(d) })}>
        <i class="icon icon-chevron" />
        <span class="name">{d.name}</span>
        {d.changed > 0 && <i class="dot" title={`${d.changed} changed`} />}
      </li>,
      ...(isOpen(d) ? rows(d, depth + 1) : []),
    ]),
    ...f.files.map((e) => (
      <li key={e.path} class={["file", e.status, e.path === path && "on"].filter(Boolean).join(" ")} style={{ paddingLeft: `${depth * 12 + 21}px` }} title={e.path} onClick={() => setPath(e.path)}>
        <span class="name">{base(e.path)}</span>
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
              <select value={compare} onChange={(e) => setCompare(e.currentTarget.value)}>
                {tree.compares.map((o) => (
                  <option key={o.key} value={o.key}>
                    {o.label}
                  </option>
                ))}
              </select>
            </Field>
          )}
          {tree && <span class="count">{changed === 1 ? "1 file changed" : `${changed} files changed`}</span>}
          <Button label="Refresh" icon="reset" class="small" title="Read the project again" onClick={() => setRefreshed((n) => n + 1)} />
          <Button label="Other session" class="small" title="Choose another session to review" onClick={onOther} />
        </header>
      </Scope>
      {failed && <p class="review-empty">{failed}</p>}
      {/* The editor lives in this box, so it stays in the page while a message stands in for it. */}
      {
        <div class="review-body" hidden={!!failed}>
          <ul class="review-tree">{rows(root, 0)}</ul>
          <section class="review-file">
            <div class="review-path">
              <span class="mono">{path}</span>
              {entry?.status && <span class={`mark ${entry.status}`}>{entry.status}</span>}
              {entry && !entry.status && <span class="mark">not changed</span>}
            </div>
            {sides?.binary && <p class="review-empty">This is a binary file.</p>}
            {sides?.large && <p class="review-empty">This file is too large to show.</p>}
            {fileFailed && <p class="review-empty">{fileFailed}</p>}
            {tree && !path && <p class="review-empty">Nothing changed. Choose a file on the left to read it.</p>}
            <div class="review-editor" ref={box} hidden={!text} />
          </section>
        </div>
      }
    </main>
  );
}
