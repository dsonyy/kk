import { api } from "./api";

// An alert from the server: a session that now waits for the user, or a konduktor that wrote to them.
export type Alert = { id: string; conversation: string; konduktor?: boolean; title: string; kind: "attention" | "escalation" | "exited" | "message"; text: string };

// The kk app shows the page with a message handler of its own, which shows notifications the system way.
const app = (window as any).webkit?.messageHandlers?.kk as { postMessage(m: unknown): void } | undefined;
const web = !app && "Notification" in window;

// A client where the user looks at the session claims the alert at once, so no other one shows it. Otherwise the app
// claims it before a browser tab can, and the first claim wins.
const wait = app ? 300 : 1500;

export function bodyOf(a: Alert): string {
  if (a.kind === "escalation") return `konduktor hands this to you: ${a.text}`;
  if (a.kind === "exited") return "The agent exited.";
  return a.text || (a.konduktor ? "Wrote to you." : "Finished its turn.");
}

export function askPermission() {
  if (web && Notification.permission === "default") Notification.requestPermission();
}

export async function deliver(a: Alert, title: string, looking: () => boolean, open: () => void) {
  const claim = () => api<{ won: boolean }>("POST", `/api/notifications/${a.id}/claim`, {});
  if (looking()) return claim();
  if (!app && !(web && Notification.permission === "granted")) {
    if (web && Notification.permission === "default") window.addEventListener("pointerdown", askPermission, { once: true });
    return;
  }
  await new Promise((r) => setTimeout(r, wait));
  if (looking()) return claim();
  if (!(await claim()).won) return;
  const body = bodyOf(a);
  if (app) return app.postMessage({ notify: { id: a.id, conversation: a.conversation, title, body } });
  const n = new Notification(title, { body, icon: "/kk.svg", tag: a.id });
  n.onclick = () => {
    window.focus();
    open();
    n.close();
  };
}
