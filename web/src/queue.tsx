import { useEffect, useLayoutEffect, useState } from "preact/hooks";
import { act, api, type Attachment, type Conversation } from "./api";
import { lastActive } from "./filter";
import { Button, Scope } from "./mnemonic";
import { keep, useDraft } from "./drafts";
import { PromptInput, useSkills, withPaths } from "./prompt";

const REVIEW = "Look over this project and its priorities, and propose what to do next.";

const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

type Props = {
  // The open sessions of the directory.
  list: Conversation[];
  dir: string;
  konduktor?: Conversation;
  // The session the queue shows and the one after it, so the page keeps them loaded.
  onCurrent: (ids: string[]) => void;
  chat: (id: string) => preact.ComponentChildren;
  onStarted: () => void;
};

// One session at a time: the one that has waited for the user the longest, and the next one once it no longer waits.
// A skipped session goes to the end of the line until it stops waiting.
export function Queue({ list, dir, konduktor, onCurrent, chat, onStarted }: Props) {
  const [skipped, setSkipped] = useState<string[]>([]);
  const [current, setCurrent] = useState<string>();
  const [leaving, setLeaving] = useState<string>();
  const waiting = list.filter((c) => c.waiting_for === "user" && !c.role);
  const ids = waiting.map((c) => c.id);
  const line = [
    ...waiting
      .filter((c) => !skipped.includes(c.id))
      .sort((a, b) => lastActive(a) - lastActive(b) || a.id.localeCompare(b.id))
      .map((c) => c.id),
    ...skipped.filter((id) => ids.includes(id)),
  ];
  const head = current && ids.includes(current) ? current : line[0];
  const move = (next: string | undefined) => {
    if (current && current !== next && !still()) setLeaving(current);
    setCurrent(next);
  };
  useLayoutEffect(() => {
    if (skipped.some((id) => !ids.includes(id))) setSkipped(skipped.filter((id) => ids.includes(id)));
    if (head !== current) move(head);
  }, [head, ids.join()]);
  const next = line.find((id) => id !== head);
  useEffect(() => onCurrent([head, next].filter((id) => id !== undefined)), [head, next]);
  const skip = () => {
    if (!head) return;
    const rest = [...skipped.filter((id) => id !== head), head];
    setSkipped(rest);
    move(line.filter((id) => id !== head)[0] ?? head);
  };
  const at = head ? line.indexOf(head) + 1 : 0;
  return (
    <div class="queue">
      {head && (
        <Scope>
          <div class="queue-bar" data-scope="queue">
            <span class="muted">
              {at} of {line.length} waiting for you
            </span>
            <Button label="Skip" class="small" title="Put this session at the end of the line" disabled={line.length < 2} onClick={skip} />
          </div>
        </Scope>
      )}
      <div class="queue-stage">
        {leaving && leaving !== head && (
          <div key={`out-${leaving}`} class="queue-item leave" onAnimationEnd={() => setLeaving(undefined)}>
            {chat(leaving)}
          </div>
        )}
        {head ? (
          <div key={head} class={leaving ? "queue-item arrive" : "queue-item"}>
            {chat(head)}
          </div>
        ) : (
          <Idle key={dir} dir={dir} konduktor={konduktor} onStarted={onStarted} />
        )}
      </div>
    </div>
  );
}

function Idle({ dir, konduktor, onStarted }: { dir: string; konduktor?: Conversation; onStarted: () => void }) {
  const { text, setText, attachments } = useDraft(`queue ${dir}`);
  const [busy, setBusy] = useState(false);
  const [asked, setAsked] = useState(false);
  const harness = localStorage.getItem("kk.harness") || "claude";
  const skills = useSkills(harness, dir);
  const run = (work: () => Promise<void>) => {
    setBusy(true);
    act(async () => {
      try {
        await work();
        onStarted();
      } finally {
        setBusy(false);
      }
    });
  };
  const ask = () =>
    run(async () => {
      if (konduktor) await api("POST", `/api/conversations/${konduktor.id}/send`, { text: REVIEW });
      else await api("POST", "/api/konduktors", { dir, prompt: REVIEW });
      setAsked(true);
    });
  const start = () => {
    if (attachments.uploading || (!text.trim() && !attachments.items.length)) return;
    const model = JSON.parse(localStorage.getItem("kk.models") || "{}")[harness] ?? "";
    run(async () => {
      await api("POST", "/api/conversations", { harness, model, dir, prompt: withPaths(text, attachments.items as Attachment[]), worktree: localStorage.getItem("kk.worktree") === "1", conductor: localStorage.getItem("kk.managed") === "1" });
      setText("");
      attachments.setItems([]);
      keep(`queue ${dir}`, { text: "" });
    });
  };
  return (
    <Scope>
      <div class="queue-idle" data-scope="queue-idle">
        <h1>Nothing waits for you</h1>
        <section>
          <p class="muted">Ask the konduktor to look over the project and its priorities and propose what to do next.</p>
          <Button label={asked ? "Asked the konduktor" : "Ask the konduktor"} icon="send" disabled={busy || asked} onClick={ask} />
        </section>
        <section>
          <p class="muted">Or start a new agent with your own prompt.</p>
          <div class="composer">
            <PromptInput
              rows={2}
              skills={skills}
              attachments={attachments}
              value={text}
              onValue={setText}
              placeholder="What should the agent do?"
              onEnter={(e) => {
                if (!e.shiftKey && !e.isComposing) {
                  e.preventDefault();
                  start();
                }
              }}
            />
            <Button label="Start" icon="play" class="primary" disabled={busy || attachments.uploading || (!text.trim() && !attachments.items.length)} onClick={start} />
          </div>
        </section>
      </div>
    </Scope>
  );
}
