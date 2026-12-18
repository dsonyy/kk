import { useLayoutEffect, useRef, useState } from "preact/hooks";
import type { Attachment } from "./api";
import { useAttachments } from "./prompt";

// The server keeps what was written into a field and not sent, and gives it to the page it serves, so the text is back
// after a reload, a restart of the app or of kk.
export type Draft = { text: string; files?: Attachment[]; place?: Record<string, unknown> };

const drafts: Record<string, Draft> = JSON.parse(document.getElementById("kk-drafts")?.textContent || "{}");
const sending = new Set<string>();
const again = new Set<string>();
const open = new Map<string, (a: Attachment) => void>();

export const draft = (key: string): Draft | undefined => drafts[key];

export const saving = () => sending.size > 0;

export function keep(key: string, d: Draft) {
  const next = d.text || d.files?.length ? d : undefined;
  if (JSON.stringify(next) === JSON.stringify(drafts[key])) return;
  if (next) drafts[key] = next;
  else delete drafts[key];
  push(key);
}

// One save per field is under way at a time, and the newest text goes next; a server that is down is asked again.
function push(key: string) {
  if (sending.has(key)) return again.add(key);
  sending.add(key);
  const done = () => {
    sending.delete(key);
    if (again.delete(key)) push(key);
  };
  const body = JSON.stringify({ key, ...(drafts[key] ?? { text: "" }) });
  // A save that is under way when the page goes away still arrives, within the browser's limit for that.
  fetch("/api/drafts", { method: "PUT", headers: { "Content-Type": "application/json" }, body, keepalive: body.length < 60000 })
    .then((res) => (res.ok ? done() : Promise.reject()))
    .catch(() =>
      setTimeout(() => {
        again.add(key);
        done();
      }, 2000),
    );
}

// useDraft is the text and the files of a message field, kept under key until the field is sent or emptied. It saves in
// the render that changes them, as a field closed right after would not run a later effect.
export function useDraft(key: string) {
  const [text, setText] = useState(() => drafts[key]?.text ?? "");
  const shown = useRef(true);
  // A file that finishes uploading is kept with the draft at once, and joins the field opened since its own was closed.
  const attachments = useAttachments(drafts[key]?.files, (a) => {
    keep(key, { text: drafts[key]?.text ?? "", files: [...(drafts[key]?.files ?? []), a] });
    if (!shown.current) open.get(key)?.(a);
  });
  useLayoutEffect(() => {
    const put = attachments.put;
    open.set(key, put);
    return () => {
      shown.current = false;
      if (open.get(key) === put) open.delete(key);
    };
  }, []);
  useLayoutEffect(() => {
    const files = attachments.items.filter((d) => d.path).map(({ key: _, ...a }) => a as Attachment);
    keep(key, { text, files: files.length ? files : undefined });
  }, [text, attachments.items]);
  return { text, setText, attachments };
}
