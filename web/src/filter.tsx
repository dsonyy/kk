import { useEffect, useRef, useState } from "preact/hooks";
import type { Conversation } from "./api";
import { Button, Check } from "./mnemonic";

export type Filter = { states: string[]; starred: boolean };

const yourTurn = (c: Conversation) => !c.closed && c.waiting_for === "user";
// A konduktor waits for the user whenever it is idle; only an agent stopped mid-task awaits an answer.
const awaitsAnswer = (c: Conversation) => yourTurn(c) && !c.role;
// The end of the turn whose wait the user acknowledged, per session. A new turn ending makes the session blink again.
const acknowledged: Record<string, string> = JSON.parse(localStorage.getItem("kk.acknowledged") || "{}");
export const blinks = (c: Conversation) => awaitsAnswer(c) && acknowledged[c.id] !== c.turn_ended;
export const acknowledge = (c: Conversation | undefined) => {
  if (!c || !blinks(c)) return false;
  acknowledged[c.id] = c.turn_ended;
  localStorage.setItem("kk.acknowledged", JSON.stringify(acknowledged));
  return true;
};

// The states overlap: an exited session also waits for someone, and a session that needs action is its own and someone's turn.
const states: Record<string, (c: Conversation) => boolean> = {
  Working: (c) => !c.closed && (c.status === "working" || c.status === "starting"),
  "Background working": (c) => !c.closed && c.status === "background",
  "Your turn": yourTurn,
  "konduktor's turn": (c) => !c.closed && c.waiting_for === "conductor",
  "Action required": (c) => !c.closed && !!c.attention,
  Idle: (c) => !c.closed && c.status === "idle",
  Queued: (c) => !c.closed && c.status === "queued",
  Exited: (c) => !c.closed && c.status === "exited" && !c.sleeping,
  Sleeping: (c) => !c.closed && !!c.sleeping,
  Scheduled: (c) => !!c.schedule,
  Closed: (c) => !!c.closed,
  "Closed < 7d": (c) => !!c.closed && !!c.closed_at && Date.now() - Date.parse(c.closed_at) < 7 * 86400e3,
};

export function matches(f: Filter, c: Conversation) {
  return (!f.states.length || f.states.some((s) => states[s]?.(c))) && (!f.starred || !!c.starred);
}

export function useFilter(): [Filter, (f: Filter) => void] {
  const [filter, setFilter] = useState<Filter>(() => {
    const f: Filter = { states: [], starred: false, ...JSON.parse(localStorage.getItem("kk.filter") || "{}") };
    const renamed: Record<string, string> = { "Conductor's turn": "konduktor's turn", "Closed < 48h": "Closed < 7d" };
    return { states: f.states.map((s) => renamed[s] ?? s), starred: f.starred };
  });
  return [
    filter,
    (f) => {
      localStorage.setItem("kk.filter", JSON.stringify(f));
      setFilter(f);
    },
  ];
}

export const time = (iso: string) => Date.parse(iso) || 0;

// The same signal the server orders its list by.
export const lastActive = (c: Conversation) => Math.max(time(c.created), time(c.last_message), time(c.activity));

const inProgress = (list: Conversation[]) => list.some((c) => !c.closed && c.status !== "exited");
const finished = (c: Conversation) => Math.max(lastActive(c), time(c.closed_at ?? ""));

// When a group was last active, or, once none of its sessions is in progress, when it finished.
export const groupTime = (list: Conversation[]) => Math.max(...list.map(inProgress(list) ? lastActive : finished));

// The default order of groups: those with a session in progress first, then the finished ones, each the most recent first.
export const byActivity = (a: Conversation[], b: Conversation[]) => Number(inProgress(b)) - Number(inProgress(a)) || groupTime(b) - groupTime(a);

// The sidebar: action required the longest waiting first, then starred the oldest first, then the rest the last active
// first, then closed the last closed first.
const tier = (c: Conversation) => (c.closed ? 3 : c.attention ? 0 : c.starred ? 1 : 2);
export function bySidebar(a: Conversation, b: Conversation) {
  const t = tier(a);
  if (t !== tier(b)) return t - tier(b);
  if (t === 0) return lastActive(a) - lastActive(b);
  if (t === 1) return time(a.created) - time(b.created);
  if (t === 2) return lastActive(b) - lastActive(a);
  return finished(b) - finished(a);
}

const collator = new Intl.Collator("en", { sensitivity: "base", numeric: true });
export const byName = (a: string, b: string) => collator.compare(a, b);

// A directory goes by its last segment, and by its last two when another group ends the same way.
export function shortName(project: string, all: string[]) {
  const parts = project.split("/").filter(Boolean);
  const last = parts[parts.length - 1] ?? project;
  return all.filter((p) => p.endsWith(`/${last}`)).length > 1 ? parts.slice(-2).join("/") : last;
}

type MenuProps = { label: string; options: [string, string][]; selected: string[]; onChange: (selected: string[]) => void };

function Menu({ label, options, selected, onChange }: MenuProps) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: Event) => {
      if (e instanceof KeyboardEvent ? e.key === "Escape" : !ref.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("keydown", close);
    };
  }, [open]);
  const toggle = (value: string, on: boolean) => onChange(options.map(([v]) => v).filter((v) => (v === value ? on : selected.includes(v))));
  const text = selected.length ? `${label} (${selected.length})` : label;
  return (
    <div class="menu" ref={ref}>
      <Button label={text} class={selected.length ? "small on" : "small"} aria-expanded={open} onClick={() => setOpen(!open)} />
      {open && (
        <div class="menu-list">
          {options.map(([value, text]) => (
            <div key={value}>
              <Check label={text} checked={selected.includes(value)} onChange={(e) => toggle(value, e.currentTarget.checked)} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

type FiltersProps = { sessions: Conversation[]; shown: number; filter: Filter; onChange: (f: Filter) => void };

export function Filters({ sessions, shown, filter, onChange }: FiltersProps) {
  const active = filter.states.length > 0 || filter.starred;
  return (
    <div class="filters">
      <Menu label="State" options={Object.keys(states).map((s) => [s, s])} selected={filter.states} onChange={(s) => onChange({ ...filter, states: s })} />
      <Button
        label="Starred"
        icon={filter.starred ? "star-filled" : "star"}
        class={filter.starred ? "small on" : "small"}
        aria-pressed={filter.starred}
        title="Show only starred sessions"
        onClick={() => onChange({ ...filter, starred: !filter.starred })}
      />
      {active && <Button label="Clear" class="small" title="Show all sessions" onClick={() => onChange({ states: [], starred: false })} />}
      {active && (
        <span class="muted">
          {shown} of {sessions.length}
        </span>
      )}
    </div>
  );
}
