import { useEffect, useRef, useState } from "preact/hooks";
import { api, type Conversation } from "./api";
import { Button, Scope } from "./mnemonic";

export type BrowserTab = { id: string; url: string; title: string };

// The tab the Browser view shows is remembered.
const CHOSEN_TAB = "kk.browser.tab";

type PageState = { url: string; title: string; width: number; height: number; dialog: { type: string; message: string } | null };
// A view shows the page at a scale and an offset inside its stage. Without a scale of its own it fits the stage.
type Zoom = { scale: number; x: number; y: number };

const MAC = /Mac|iPhone|iPad/.test(navigator.platform);
const MAX_SCALE = 4;
const BUTTONS = ["left", "middle", "right"];
// The keys that, with the platform's command key, edit text in the page. Every other shortcut stays with kk's own browser.
const EDITING = ["a", "c", "x", "z", "y"];

const modifiers = (e: MouseEvent | KeyboardEvent) => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);

type Status = "connecting" | "open" | "closed";

// watchTab connects to a tab of kk's browser and draws its pictures on a canvas for as long as it is watched.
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
        const message = JSON.parse(e.data);
        if (message.copied !== undefined) navigator.clipboard?.writeText(message.copied).catch(() => {});
        else on.state(message);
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

// BrowserPage shows one tab of kk's browser, live, and passes the mouse and the keyboard on to it. The page keeps the
// size from the settings whatever the size of the view; the view scales it, and the user zooms and moves it inside.
// With onClose the bar starts with a button that closes the view.
export function BrowserPage({ id, onClose }: { id: string; onClose?: () => void }) {
  const stage = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const keys = useRef<HTMLTextAreaElement>(null);
  const socket = useRef<{ send: (message: object) => void } | null>(null);
  const [state, setState] = useState<PageState | null>(null);
  const [status, setStatus] = useState<Status>("connecting");
  const [attempt, setAttempt] = useState(0);
  const [address, setAddress] = useState<string | null>(null);
  const [zoom, setZoom] = useState<Zoom | null>(null);
  const [box, setBox] = useState({ width: 0, height: 0 });
  const [answer, setAnswer] = useState("");
  const space = useRef({ held: false, used: false });
  const drag = useRef<{ x: number; y: number } | null>(null);

  const send = (message: object) => socket.current?.send(message);

  useEffect(() => {
    setState(null);
    const tab = watchTab(id, { canvas, state: setState, status: setStatus });
    socket.current = tab;
    return tab.stop;
  }, [id, attempt]);

  useEffect(() => {
    const el = stage.current!;
    const observer = new ResizeObserver(() => setBox({ width: el.clientWidth, height: el.clientHeight }));
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const width = state?.width ?? 0;
  const height = state?.height ?? 0;
  // Fit shows the whole page and never enlarges it: a page larger than life is only blurred.
  const fit = width && box.width ? Math.min(1, box.width / width, box.height / height) : 1;
  // A page smaller than the stage sits at the top, centered; a larger one cannot be moved past its own edges.
  const clamp = (z: Zoom): Zoom => {
    const along = (offset: number, page: number, room: number, rest: number) => (page <= room ? rest * (room - page) : Math.min(0, Math.max(room - page, offset)));
    return { scale: z.scale, x: along(z.x, width * z.scale, box.width, 0.5), y: along(z.y, height * z.scale, box.height, 0) };
  };
  const view = clamp(zoom ?? { scale: fit, x: 0, y: 0 });
  const shown = useRef(view);
  shown.current = view;
  const minScale = fit;

  // The server sends the picture as wide as it is drawn here, in the screen's own pixels, and no wider.
  const need = Math.ceil(width * view.scale * devicePixelRatio);
  useEffect(() => {
    if (status !== "open" || !need) return;
    const timer = setTimeout(() => send({ t: "need", width: need }), 150);
    return () => clearTimeout(timer);
  }, [need, status]);

  // zoomTo changes the scale and keeps the point of the page under (x, y) of the stage where it is.
  const zoomTo = (scale: number, x = box.width / 2, y = box.height / 2) => {
    const from = shown.current;
    scale = Math.min(MAX_SCALE, Math.max(minScale, scale));
    setZoom({ scale, x: x - ((x - from.x) / from.scale) * scale, y: y - ((y - from.y) / from.scale) * scale });
  };
  const zoomRef = useRef(zoomTo);
  zoomRef.current = zoomTo;

  const at = (e: MouseEvent) => {
    const r = stage.current!.getBoundingClientRect();
    return { x: (e.clientX - r.left - shown.current.x) / shown.current.scale, y: (e.clientY - r.top - shown.current.y) / shown.current.scale };
  };

  // The wheel listener is not passive: a pinch must not zoom kk itself.
  useEffect(() => {
    const el = stage.current!;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const r = el.getBoundingClientRect();
      if (e.ctrlKey || e.metaKey) return zoomRef.current(shown.current.scale * Math.exp(-e.deltaY * 0.01), e.clientX - r.left, e.clientY - r.top);
      send({ t: "mouse", type: "mouseWheel", ...at(e), deltaX: e.deltaX, deltaY: e.deltaY, modifiers: modifiers(e) });
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  const moved = useRef<MouseEvent | null>(null);
  const held = useRef(false);
  const onMove = (e: MouseEvent) => {
    if (drag.current) {
      const from = shown.current;
      setZoom({ scale: from.scale, x: from.x + e.clientX - drag.current.x, y: from.y + e.clientY - drag.current.y });
      drag.current = { x: e.clientX, y: e.clientY };
      return;
    }
    // A mouse reports faster than a page repaints, so one move goes out per frame.
    if (!moved.current) {
      requestAnimationFrame(() => {
        const last = moved.current!;
        moved.current = null;
        send({ t: "mouse", type: "mouseMoved", ...at(last), button: BUTTONS[[1, 4, 2].indexOf(last.buttons & -last.buttons)] ?? "none", buttons: last.buttons, modifiers: modifiers(last) });
      });
    }
    moved.current = e;
  };
  // While a button is down the mouse belongs to the page, also outside the stage, so a drag can end anywhere.
  const onDown = (e: MouseEvent) => {
    e.preventDefault();
    keys.current!.focus({ preventScroll: true });
    const pan = space.current.held || e.button === 1;
    if (pan) {
      space.current.used = true;
      drag.current = { x: e.clientX, y: e.clientY };
    } else send({ t: "mouse", type: "mousePressed", ...at(e), button: BUTTONS[e.button], buttons: e.buttons, clickCount: e.detail || 1, modifiers: modifiers(e) });
    held.current = true;
    const onUp = (up: MouseEvent) => {
      document.removeEventListener("mousemove", onMove);
      document.removeEventListener("mouseup", onUp);
      held.current = false;
      drag.current = null;
      if (!pan) send({ t: "mouse", type: "mouseReleased", ...at(up), button: BUTTONS[e.button], buttons: up.buttons, clickCount: e.detail || 1, modifiers: modifiers(up) });
    };
    document.addEventListener("mousemove", onMove);
    document.addEventListener("mouseup", onUp);
  };

  const key = (e: KeyboardEvent, type: "keyDown" | "keyUp") => {
    const typed = type === "keyDown" && !e.ctrlKey && !e.metaKey ? (e.key === "Enter" ? "\r" : e.key.length === 1 ? e.key : "") : "";
    // Option on a Mac and AltGr elsewhere type a letter; sent as modifiers they would make it a shortcut.
    send({ t: "key", type, key: e.key, code: e.code, keyCode: e.keyCode, text: typed, modifiers: typed ? modifiers(e) & 8 : modifiers(e) });
  };
  const onKey = (e: KeyboardEvent, type: "keyDown" | "keyUp") => {
    if (e.isComposing) return;
    const command = MAC ? e.metaKey : e.ctrlKey;
    if (command && !EDITING.includes(e.key.toLowerCase())) return;
    e.preventDefault();
    // Space with a drag moves the view, so a space reaches the page only when it was let go without one.
    if (e.code === "Space" && !command) {
      if (type === "keyDown") {
        if (!e.repeat) space.current = { held: true, used: false };
        return;
      }
      const typedSpace = space.current.held && !space.current.used;
      space.current.held = false;
      if (!typedSpace) return;
      key(e, "keyDown");
    }
    // The selection is read before a cut removes it.
    if (command && type === "keyDown" && ["c", "x"].includes(e.key.toLowerCase())) send({ t: "copy" });
    key(e, type);
  };

  const go = (e: Event) => {
    e.preventDefault();
    const url = (e.currentTarget as HTMLFormElement).querySelector("input")!.value.trim();
    if (url) send({ t: "navigate", url });
    setAddress(null);
    keys.current!.focus({ preventScroll: true });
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
          <span class="browser-zoom">
            <Button label="-" title="Zoom out" class="small" onClick={() => zoomTo(view.scale / 1.25)} />
            <span class="mono">{Math.round(view.scale * 100)}%</span>
            <Button label="+" title="Zoom in" class="small" onClick={() => zoomTo(view.scale * 1.25)} />
            <Button label="Fit" title="Show the whole page" class={zoom ? "small" : "small on"} onClick={() => setZoom(null)} />
            <Button label="100%" title="Show the page at its real size" class="small" onClick={() => zoomTo(1, 0, 0)} />
          </span>
        </form>
      </Scope>
      <div
        class="browser-stage"
        ref={stage}
        title="Ctrl with the wheel or a pinch zooms. Space with a drag moves the page."
        onMouseDown={onDown}
        onMouseMove={(e) => !held.current && onMove(e)}
        onContextMenu={(e) => e.preventDefault()}
      >
        <canvas ref={canvas} style={{ width: `${width}px`, height: `${height}px`, transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})` }} hidden={!state} />
        <textarea
          ref={keys}
          class="browser-keys"
          aria-label="Page keyboard"
          autocomplete="off"
          spellcheck={false}
          onKeyDown={(e) => onKey(e, "keyDown")}
          onKeyUp={(e) => onKey(e, "keyUp")}
          onPaste={(e) => {
            e.preventDefault();
            send({ t: "text", text: e.clipboardData?.getData("text/plain") ?? "" });
          }}
          onCompositionEnd={(e) => {
            send({ t: "text", text: e.data });
            e.currentTarget.value = "";
          }}
          onBlur={() => (space.current.held = false)}
        />
        {status === "connecting" && <div class="browser-note">Connecting to the browser…</div>}
        {status === "closed" && (
          <div class="browser-note">
            <span>This tab was closed.</span>
            <Button label="Open it again" class="small" onClick={() => setAttempt(attempt + 1)} />
          </div>
        )}
        {dialog && status === "open" && (
          <form
            class="box-warn browser-dialog"
            onMouseDown={(e) => e.stopPropagation()}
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
