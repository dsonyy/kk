import { saving } from "./drafts";

const app = !!(window as { webkit?: { messageHandlers?: { kk?: unknown } } }).webkit?.messageHandlers?.kk;
const taken = "kk.fromBrowser";

// A field whose draft the server keeps does not hold the page back once the draft is saved.
export const idle = () =>
  ![...document.querySelectorAll<HTMLTextAreaElement>("textarea:not([data-draft])")].some((t) => t.value.trim()) &&
  !saving() &&
  !document.activeElement?.matches("input, textarea, select, [contenteditable]");

function parse(text: string | null) {
  try {
    const v = JSON.parse(text ?? "");
    return v && typeof v === "object" && !Array.isArray(v) ? v : undefined;
  } catch {
    return undefined;
  }
}

function take(browser: Record<string, string>) {
  for (const [key, value] of Object.entries(browser)) {
    const mine = parse(localStorage.getItem(key));
    const theirs = parse(value);
    localStorage.setItem(key, mine && theirs ? JSON.stringify({ ...mine, ...theirs }) : value);
  }
  localStorage.setItem(taken, new Date().toISOString());
}

async function browserSettings(): Promise<Record<string, string>> {
  const res = await fetch("/api/browser-settings");
  return res.ok ? res.json() : {};
}

if (!app) {
  let sent = "";
  const send = () => {
    const settings = JSON.stringify(Object.fromEntries(Object.keys(localStorage).filter((k) => k.startsWith("kk.")).map((k) => [k, localStorage.getItem(k)])));
    if (settings === sent) return;
    sent = settings;
    fetch("/api/browser-settings", { method: "PUT", headers: { "Content-Type": "application/json" }, body: settings }).catch(() => (sent = ""));
  };
  send();
  setInterval(send, 5000);
} else if (!localStorage.getItem(taken)) {
  const shipped = document.getElementById("kk-browser")?.textContent;
  if (shipped) take(JSON.parse(shipped));
  else {
    const poll = setInterval(async () => {
      const settings = await browserSettings().catch(() => ({}));
      if (!Object.keys(settings).length || !idle()) return;
      clearInterval(poll);
      location.reload();
    }, 5000);
  }
}
