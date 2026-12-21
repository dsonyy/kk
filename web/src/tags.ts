// kk tags: small XML elements with the prefix kk: inside an otherwise ordinary Markdown message. parseTags takes out the
// ones kk draws and leaves a slot for each; every other kk tag, and a malformed one, stays as the plain text it is.

export type Tag = { name: string; attrs: Record<string, string>; children: (Tag | string)[]; inner: string; source: string };

// Where a tag counts: in what the user and kk type into an agent, in what the agent writes, or in both. Trust comes from
// the channel: an agent cannot write an answer or a message of kk's, and kk neutralises tags in text it passes on.
export type Side = "user" | "agent";
export const TAGS: Record<string, { block: boolean; side?: Side }> = {
  form: { block: true, side: "agent" },
  html: { block: true, side: "agent" },
  answer: { block: true, side: "user" },
  notification: { block: true, side: "user" },
  message: { block: true, side: "user" },
  quote: { block: true },
  session: { block: false },
  pr: { block: false },
  file: { block: false },
};

const ENTITIES: Record<string, string> = { lt: "<", gt: ">", amp: "&", quot: '"', apos: "'" };
export const decode = (s: string) =>
  s.replace(/&(lt|gt|amp|quot|apos|#\d+|#x[0-9a-f]+);/gi, (m, e: string) =>
    e[0] === "#" ? String.fromCodePoint(e[1] === "x" || e[1] === "X" ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10)) : (ENTITIES[e.toLowerCase()] ?? m),
  );
export const escape = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

const OPEN = /<kk:([a-z][a-z0-9-]*)/y;
const ATTR = /\s+([a-z][a-z0-9-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/y;
const END = /\s*(\/?)>/y;

// element reads the kk element that starts at i, with every kk element inside it, or nothing when it is malformed.
function element(s: string, i: number): { tag: Tag; end: number } | undefined {
  OPEN.lastIndex = i;
  const open = OPEN.exec(s);
  if (!open) return;
  const name = open[1];
  const attrs: Record<string, string> = {};
  let at = OPEN.lastIndex;
  for (;;) {
    ATTR.lastIndex = at;
    const a = ATTR.exec(s);
    if (!a) break;
    attrs[a[1]] = decode(a[2] ?? a[3]);
    at = ATTR.lastIndex;
  }
  END.lastIndex = at;
  const end = END.exec(s);
  if (!end) return;
  at = END.lastIndex;
  if (end[1]) return { tag: { name, attrs, children: [], inner: "", source: s.slice(i, at) }, end: at };
  const children: (Tag | string)[] = [];
  const start = at;
  const close = new RegExp(`</kk:${name}\\s*>`, "y");
  for (;;) {
    const next = s.indexOf("<", at);
    if (next < 0) return;
    if (next > at) children.push(decode(s.slice(at, next)));
    close.lastIndex = next;
    if (close.exec(s)) return { tag: { name, attrs, children, inner: s.slice(start, next), source: s.slice(i, close.lastIndex) }, end: close.lastIndex };
    if (s.startsWith("<kk:", next)) {
      const child = element(s, next);
      if (!child) return;
      children.push(child.tag);
      at = child.end;
    } else if (s.startsWith("</kk:", next)) {
      return;
    } else {
      children.push("<");
      at = next + 1;
    }
  }
}

const FENCE = /^ {0,3}(`{3,}|~{3,})/;

// parseTags returns the message with a slot in place of every tag kk draws on this side, and those tags by slot number.
// Tags inside code stay as they are written.
export function parseTags(text: string, side: Side): { text: string; tags: Tag[] } {
  if (!text.includes("<kk:") && !text.includes("</kk:")) return { text, tags: [] };
  const tags: Tag[] = [];
  let out = "";
  let i = 0;
  let fence = "";
  while (i < text.length) {
    const lineStart = i === 0 || text[i - 1] === "\n";
    if (lineStart) {
      const eol = text.indexOf("\n", i) < 0 ? text.length : text.indexOf("\n", i) + 1;
      const m = FENCE.exec(text.slice(i, eol));
      if (fence) {
        if (m && m[1][0] === fence[0] && m[1].length >= fence.length) fence = "";
        out += text.slice(i, eol);
        i = eol;
        continue;
      }
      if (m) {
        fence = m[1];
        out += text.slice(i, eol);
        i = eol;
        continue;
      }
    }
    const ch = text[i];
    if (ch === "`") {
      let n = 1;
      while (text[i + n] === "`") n++;
      const run = "`".repeat(n);
      let close = text.indexOf(run, i + n);
      while (close >= 0 && text[close + n] === "`") close = text.indexOf(run, close + n + 1);
      const to = close < 0 ? i + n : close + n;
      out += text.slice(i, to);
      i = to;
      continue;
    }
    if (ch === "<" && (text.startsWith("<kk:", i) || text.startsWith("</kk:", i))) {
      const el = text.startsWith("<kk:", i) ? element(text, i) : undefined;
      const def = el && TAGS[el.tag.name];
      if (el && def && (!def.side || def.side === side)) {
        const slot = `data-kk="${tags.length}"`;
        tags.push(el.tag);
        out += def.block ? `\n\n<div ${slot}></div>\n\n` : `<span ${slot}></span>`;
        i = el.end;
        continue;
      }
      out += "&lt;";
      i++;
      continue;
    }
    out += ch;
    i++;
  }
  return { text: out, tags };
}

// own tells whether a message is drawn by kk instead of as the user's bubble: a notification or a message kk typed into
// the agent, or the user's answer to a form. It names which.
export const own = (text: string) => /^\s*<kk:(notification|message|answer)[\s>]/.exec(text)?.[1];

export const tagText = (t: Tag | string): string => (typeof t === "string" ? t : t.children.map(tagText).join(""));
