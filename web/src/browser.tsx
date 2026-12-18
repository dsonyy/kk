import { useEffect, useRef, useState } from "preact/hooks";
import { api, type Conversation } from "./api";
import { Button, Scope } from "./mnemonic";

export type BrowserTab = { id: string; url: string; title: string };

// The tab the Browser view shows is remembered.
const CHOSEN_TAB = "kk.browser.tab";

type PageState = { url: string; title: string; width: number; height: number; dialog: { type: string; message: string } | null };
type Status = "connecting" | "open" | "closed";

// watchTab connects to a tab of kk's browser for as long as it is watched. It keeps the tab's state and, given a
// width, draws the tab's pictures on a canvas.
function watchTab(id: string, on: { canvas: { current: HTMLCanvasElement | null }; state: (s: PageState) => void; status: (s: Status) => void }, width = 0) {
  let ws: WebSocket;
  let retry = 0;
  let stopped = false;
  const connect = () => {
    on.status("connecting");
    ws = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/browser/${id}/view${width ? `?width=${width}` : ""}`);
    ws.binaryType = "blob";
    ws.onopen = () => on.status("open");
    ws.onmessage = async (e) => {
      if (typeof e.data === "string") {
        on.state(JSON.parse(e.data));
        return;
      }
      const picture = await createImageBitmap(e.data);
      const c = on.canvas.current;
      if (!c || stopped) return;
      if (c.width !== picture.width || c.height !== picture.height) {
        c.width = picture.width;
        c.height = picture.height;
      }
      c.getContext("2d")!.drawImage(picture, 0, 0);
      picture.close();
    };
    // The server closes a tab that is gone with a normal close; anything else is a restart, and the view connects again.
    ws.onclose = (e) => {
      if (stopped) return;
      if (e.code === 1000) return on.status("closed");
      on.status("connecting");
      retry = window.setTimeout(connect, 2000);
    };
  };
  connect();
  return {
    send: (message: object) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify(message)),
    stop: () => {
      stopped = true;
      clearTimeout(retry);
      ws.close();
    },
  };
}

// BrowserPreview is a small live picture of a session's tab, to see what the agent's browser shows without opening
// it. The page gets no input from it; a click opens the tab over the screen.
export function BrowserPreview({ id, onOpen }: { id: string; onOpen?: () => void }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const box = useRef<HTMLButtonElement>(null);
  const [state, setState] = useState<PageState | null>(null);
  const [status, setStatus] = useState<Status>("connecting");
  useEffect(() => watchTab(id, { canvas, state: setState, status: setStatus }, Math.ceil(box.current!.clientWidth * devicePixelRatio)).stop, [id]);
  if (status === "closed") return null;
  return (
    <button
      type="button"
      class="browser-preview"
      ref={box}
      aria-label="Open the browser"
      title={`Open this session's tab over this screen${state ? `: ${state.title || state.url}` : ""}`}
      style={state ? { aspectRatio: `${state.width} / ${state.height}` } : undefined}
      onClick={onOpen}
    >
      <canvas ref={canvas} />
    </button>
  );
}

// The kk app shows a page of its browser itself, over the place this page gives it. A place has a key of its own, so
// two views of one tab do not take it from each other.
const app = (window as any).webkit?.messageHandlers?.kk as { postMessage(m: unknown): void } | undefined;
let places = 0;

// place tells the app, frame by frame, where the stage is, and takes the page away while something covers the stage:
// the page lies over everything this page draws, also over a dialog or a menu.
function place(id: string, stage: HTMLElement) {
  const key = `${++places}`;
  let sent = "";
  let frame = 0;
  const tell = () => {
    frame = requestAnimationFrame(tell);
    const r = stage.getBoundingClientRect();
    const free = [0.1, 0.5, 0.9].every((x) => [0.1, 0.5, 0.9].every((y) => stage.contains(document.elementFromPoint(r.left + r.width * x, r.top + r.height * y))));
    const rect = r.width > 0 && r.height > 0 && free ? { x: r.left, y: r.top, width: r.width, height: r.height } : null;
    const next = JSON.stringify(rect);
    if (next === sent) return;
    sent = next;
    app!.postMessage({ browser: { key, id, rect } });
  };
  tell();
  return () => {
    cancelAnimationFrame(frame);
    app!.postMessage({ browser: { key, id, rect: null } });
  };
}

// BrowserPage shows one tab of kk's browser: the page itself, which the app lays over the stage, as large as the
// stage is. With onClose the bar starts with a button that closes the view.
export function BrowserPage({ id, onClose }: { id: string; onClose?: () => void }) {
  const stage = useRef<HTMLDivElement>(null);
  const socket = useRef<{ send: (message: object) => void } | null>(null);
  const [state, setState] = useState<PageState | null>(null);
  const [status, setStatus] = useState<Status>("connecting");
  const [attempt, setAttempt] = useState(0);
  const [address, setAddress] = useState<string | null>(null);
  const [answer, setAnswer] = useState("");

  const send = (message: object) => socket.current?.send(message);

  useEffect(() => {
    setState(null);
    const tab = watchTab(id, { canvas: { current: null }, state: setState, status: setStatus });
    socket.current = tab;
    return tab.stop;
  }, [id, attempt]);

  useEffect(() => {
    if (app && status === "open") return place(id, stage.current!);
  }, [id, status]);

  const go = (e: Event) => {
    e.preventDefault();
    const url = (e.currentTarget as HTMLFormElement).querySelector("input")!.value.trim();
    if (url) send({ t: "navigate", url });
    setAddress(null);
    (document.activeElement as HTMLElement | null)?.blur();
  };
  const dialog = state?.dialog;
  const reply = (accept: boolean) => {
    send({ t: "dialog", accept, text: answer });
    setAnswer("");
  };

  return (
    <div class="browser-page" data-scope="browser">
      <Scope>
        <form class="browser-bar" onSubmit={go}>
          {onClose && (
            <button type="button" class="icon-button" aria-label="Close the browser" title="Close the browser" onClick={onClose}>
              <i class="icon icon-close" />
            </button>
          )}
          <Button label="Back" class="small" onClick={() => send({ t: "back" })} />
          <Button label="Forward" class="small" onClick={() => send({ t: "forward" })} />
          <Button label="Reload" class="small" onClick={() => send({ t: "reload" })} />
          <input
            class="mono"
            aria-label="Address"
            placeholder="Address"
            spellcheck={false}
            value={address ?? state?.url ?? ""}
            onFocus={(e) => e.currentTarget.select()}
            onInput={(e) => setAddress(e.currentTarget.value)}
            onBlur={() => setAddress(null)}
          />
        </form>
      </Scope>
      {dialog && status === "open" && (
        <form
          class="box-warn browser-dialog"
          onSubmit={(e) => {
            e.preventDefault();
            reply(true);
          }}
        >
          <p>{dialog.message || "The page asks to confirm."}</p>
          {dialog.type === "prompt" && <input aria-label="Answer" value={answer} onInput={(e) => setAnswer(e.currentTarget.value)} />}
          <div class="button-row">
            <Button label="OK" type="submit" class="small primary" />
            {dialog.type !== "alert" && <Button label="Cancel" class="small" onClick={() => reply(false)} />}
          </div>
        </form>
      )}
      <div class="browser-stage" ref={stage}>
        {!app && <div class="browser-note">The page is shown in the kk app.</div>}
        {app && status === "connecting" && <div class="browser-note">Connecting to the browser…</div>}
        {status === "closed" && (
          <div class="browser-note">
            <span>This tab was closed.</span>
            <Button label="Open it again" class="small" onClick={() => setAttempt(attempt + 1)} />
          </div>
        )}
      </div>
    </div>
  );
}

// BrowserView is the Browser tab: every open tab of kk's browser on the left, the chosen one on the right. A tab
// belongs to a session, which opens it with its browser tools or from its chat, or to the user.
export function BrowserView({ sessions, rev }: { sessions: Conversation[]; rev: number }) {
  const [tabs, setTabs] = useState<BrowserTab[] | null>(null);
  const [chosen, setChosen] = useState(() => localStorage.getItem(CHOSEN_TAB) ?? "");
  const [error, setError] = useState("");
  const act = (run: () => Promise<void>) => run().catch((e) => setError(String(e.message ?? e)));
  const load = () =>
    act(async () => {
      setTabs(await api<BrowserTab[]>("GET", "/api/browser"));
      setError("");
    });
  useEffect(() => void load(), [rev]);
  const pick = (id: string) => {
    localStorage.setItem(CHOSEN_TAB, id);
    setChosen(id);
  };
  // Tabs of sessions outside the chosen directory stay out of the list, like their sessions.
  const session = (id: string) => sessions.find((s) => s.id === id);
  const list = (tabs ?? []).filter((t) => t.id.startsWith("tab-") || session(t.id));
  const shown = list.find((t) => t.id === chosen) ?? list[0];
  const add = () =>
    act(async () => {
      const tab = await api<BrowserTab>("POST", "/api/browser");
      setTabs((list) => (list?.some((t) => t.id === tab.id) ? list : [...(list ?? []), tab]));
      pick(tab.id);
    });
  return (
    <div class="browser-view">
      <aside class="sidebar" data-scope="browser-tabs">
        <Scope>
          <div class="sidebar-head">
            <Button label="New tab" icon="plus" class="primary" onClick={add} />
          </div>
          <div class="browser-tabs">
            {error && <p class="browser-empty err">{error}</p>}
            {tabs && !list.length && <p class="browser-empty">No tabs yet. A session opens its own when it uses the browser, and New tab opens one for you, for example to sign in.</p>}
            {list.map((t) => (
              <div key={t.id} class={t.id === shown?.id ? "tile on" : "tile"} data-tab={t.id} onClick={() => pick(t.id)}>
                <div class="browser-tab-head">
                  <span class="browser-tab-name">{session(t.id) ? session(t.id)!.title || "Untitled" : "Your tab"}</span>
                  <button
                    type="button"
                    class="icon-button"
                    aria-label="Close tab"
                    title="Close tab"
                    onClick={(e) => {
                      e.stopPropagation();
                      act(async () => {
                        await api("DELETE", `/api/browser/${t.id}`);
                        await load();
                      });
                    }}
                  >
                    <i class="icon icon-close" />
                  </button>
                </div>
                <span class="browser-tab-page">{t.title || t.url || "Empty page"}</span>
              </div>
            ))}
          </div>
        </Scope>
      </aside>
      {shown ? <BrowserPage key={shown.id} id={shown.id} /> : <main class="conversation placeholder">Pick a tab on the left or open a new one.</main>}
    </div>
  );
}
