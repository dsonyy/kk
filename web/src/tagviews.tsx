import type * as preact from "preact";
import { createContext } from "preact";
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { api, flash, when, type Event, type PullRequest } from "./api";
import { Button, Check, Field, Scope } from "./mnemonic";
import { HtmlView } from "./htmlview";
import { escape, parseTags, tagText, type Side, type Tag } from "./tags";

// Chat is what the tags in a chat need from it: its session, its messages, its pull requests, and a way to send a message
// to its agent, which a chat that takes no input has not.
export const Chat = createContext<{ id?: string; events: Event[]; prs: PullRequest[]; send?: (text: string) => Promise<boolean> }>({ events: [], prs: [] });

// What the views of the tags take from the chat around them: Markdown for text inside a tag, and the badge of a session.
export type Ui = { Md: (p: { text: string; side: Side }) => preact.JSX.Element; SessionRef: (p: { id: string }) => preact.JSX.Element };

type Values = Record<string, string[]>;

const elements = (t: Tag) => t.children.filter((c): c is Tag => typeof c !== "string");
const options = (field: Tag) =>
  elements(field)
    .filter((o) => o.name === "option")
    .map((o) => {
      const label = tagText(o).trim();
      return { value: o.attrs.value ?? label, label: label || o.attrs.value || "" };
    });
const optional = (f: Tag) => f.attrs.optional === "true";
const FIELDS = ["choice", "checkboxes", "dropdown", "text", "textarea", "number", "confirm"];

function initial(form: Tag): Values {
  const out: Values = {};
  for (const f of elements(form)) {
    const d = f.attrs.default;
    if (!f.attrs.name || d === undefined) continue;
    out[f.attrs.name] = f.name === "checkboxes" ? d.split(",").map((v) => v.trim()).filter(Boolean) : [d];
  }
  return out;
}

function valuesOf(answer: Tag): Values {
  const out: Values = {};
  for (const v of elements(answer)) if (v.name === "value" && v.attrs.name) (out[v.attrs.name] ??= []).push(tagText(v));
  return out;
}

function answerText(id: string, form: Tag, values: Values) {
  const lines = [`<kk:answer form="${escape(id)}">`];
  for (const f of elements(form)) {
    const name = f.attrs.name;
    if (!name || !FIELDS.includes(f.name)) continue;
    for (const v of values[name] ?? []) if (v.trim()) lines.push(`<kk:value name="${escape(name)}">${escape(v)}</kk:value>`);
  }
  lines.push("</kk:answer>");
  return lines.join("\n");
}

// tagsOf reads the tags of one side out of the messages of a chat that hold any.
export function tagsOf(events: Event[], name: string, side: Side) {
  const out: { tag: Tag; time: string }[] = [];
  for (const e of events) {
    if ((e.kind === "user") !== (side === "user") || !e.text?.includes(`<kk:${name}`)) continue;
    for (const tag of parseTags(e.text, side).tags) if (tag.name === name) out.push({ tag, time: e.time });
  }
  return out;
}

function FormField({ f, values, set, disabled }: { f: Tag; values: Values; set: (name: string, v: string[]) => void; disabled: boolean }) {
  const name = f.attrs.name ?? "";
  const label = (f.attrs.label || name) + (optional(f) ? " (optional)" : "");
  const now = values[name] ?? [];
  const one = now[0] ?? "";
  switch (f.name) {
    case "choice":
    case "checkboxes":
    case "confirm": {
      const opts = f.name === "confirm" ? [{ value: "yes", label: "Yes" }, { value: "no", label: "No" }] : options(f);
      const multi = f.name === "checkboxes";
      return (
        <fieldset class="field" disabled={disabled}>
          <legend>{label}</legend>
          <div class={f.name === "confirm" ? "kk-options row" : "kk-options"}>
            {opts.map((o) => (
              <Check
                key={o.value}
                type={multi ? "checkbox" : "radio"}
                label={o.label}
                checked={now.includes(o.value)}
                disabled={disabled}
                onChange={(e) => set(name, multi ? (e.currentTarget.checked ? [...now, o.value] : now.filter((v) => v !== o.value)) : [o.value])}
              />
            ))}
          </div>
        </fieldset>
      );
    }
    case "dropdown":
      return (
        <Field label={label}>
          <select value={one} disabled={disabled} onChange={(e) => set(name, [e.currentTarget.value])}>
            {!options(f).some((o) => o.value === one) && <option value={one}>{one ? one : "Choose"}</option>}
            {options(f).map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </Field>
      );
    case "text":
    case "number":
      return (
        <Field label={label}>
          {f.name === "number" ? (
            <input type="number" value={one} disabled={disabled} onInput={(e) => set(name, [e.currentTarget.value])} />
          ) : (
            <input type="text" value={one} disabled={disabled} onInput={(e) => set(name, [e.currentTarget.value])} />
          )}
        </Field>
      );
    case "textarea":
      return (
        <Field label={label}>
          <textarea rows={3} value={one} disabled={disabled} onInput={(e) => set(name, [e.currentTarget.value])} />
        </Field>
      );
  }
  return <p class="kk-raw">{f.source}</p>;
}

// Form draws a form an agent asks with. Its answer goes to the agent as a message; the form shows the latest answer,
// and can be answered again. A form shown inside an answer only shows what was answered.
function Form({ form, given, sent, readOnly }: { form: Tag; given?: Values; sent?: string; readOnly?: boolean }) {
  const { send } = useContext(Chat);
  const id = form.attrs.id ?? "";
  const start = () => given ?? initial(form);
  const [values, setValues] = useState<Values>(start);
  const [busy, setBusy] = useState(false);
  const key = JSON.stringify(given ?? null);
  useEffect(() => setValues(start()), [key]);
  const fields = elements(form);
  const missing = fields.filter((f) => FIELDS.includes(f.name) && !optional(f) && !(values[f.attrs.name ?? ""] ?? []).some((v) => v.trim())).map((f) => f.attrs.label || f.attrs.name);
  const off = readOnly || busy || !send;
  const submit = async () => {
    setBusy(true);
    await send?.(answerText(id, form, values));
    setBusy(false);
  };
  return (
    <div class="kk-form" data-scope={`form-${id}`}>
      <Scope>
        {(form.attrs.title || readOnly) && <div class="kk-head">{readOnly ? `Your answer${form.attrs.title ? `: ${form.attrs.title}` : ""}` : form.attrs.title}</div>}
        {fields.map((f, i) => (
          <FormField key={i} f={f} values={values} disabled={off} set={(name, v) => setValues({ ...values, [name]: v })} />
        ))}
        {!readOnly && (
          <div class="kk-actions">
            {sent && <span class="muted">Answered {when(sent)}</span>}
            <Button
              label={sent ? "Answer again" : "Answer"}
              icon="send"
              class="small primary"
              disabled={off || missing.length > 0 || !id}
              title={!send ? "This chat takes no answers" : missing.length ? `Still to fill in: ${missing.join(", ")}` : "Send the answer to the agent"}
              onClick={submit}
            />
          </div>
        )}
      </Scope>
    </div>
  );
}

function FormView({ tag }: { tag: Tag }) {
  const { events } = useContext(Chat);
  const id = tag.attrs.id;
  const answers = useMemo(() => (id ? tagsOf(events, "answer", "user").filter((a) => a.tag.attrs.form === id) : []), [events, id]);
  const last = answers[answers.length - 1];
  return <Form form={tag} given={last && valuesOf(last.tag)} sent={last?.time} />;
}

// AnswerView shows the user's answer as the form it answers, filled in, or as a list when that form is not loaded.
function AnswerView({ tag }: { tag: Tag }) {
  const { events } = useContext(Chat);
  const id = tag.attrs.form;
  const forms = useMemo(() => tagsOf(events, "form", "agent").filter((f) => f.tag.attrs.id === id), [events, id]);
  const values = valuesOf(tag);
  const form = forms[forms.length - 1]?.tag;
  if (form) return <Form form={form} given={values} readOnly />;
  return (
    <div class="kk-form">
      <div class="kk-head">Your answer to {id}</div>
      <dl>
        {Object.entries(values).map(([k, v]) => [<dt key={`t${k}`}>{k}</dt>, <dd key={`d${k}`}>{v.join(", ")}</dd>])}
      </dl>
    </div>
  );
}

function PrRef({ tag }: { tag: Tag }) {
  const { prs } = useContext(Chat);
  const url = tag.attrs.url ?? "";
  const number = /\/pull\/(\d+)/.exec(url)?.[1];
  if (!/^https:\/\//.test(url) || !number) return <span>{tag.source}</span>;
  const p = prs.find((x) => x.url === url);
  return (
    <a class="pr kk-pr" href={url} target="_blank" rel="noreferrer" title={p ? [`${p.repo}#${p.number}`, p.title, p.state].filter(Boolean).join(" · ") : url}>
      <span class="mono">#{number}</span>
      {p?.title && <span class="name">{p.title}</span>}
      {p?.state && (
        <span class={`state ${p.state}`}>
          <i class="dot" />
          {p.state}
        </span>
      )}
    </a>
  );
}

function FileRef({ tag }: { tag: Tag }) {
  const { id } = useContext(Chat);
  const [shown, setShown] = useState<{ path: string; text: string }>();
  const { path, line } = tag.attrs;
  if (!path) return <span>{tag.source}</span>;
  const at = line ? `${path}:${line}` : path;
  const open = async (e: MouseEvent) => {
    e.preventDefault();
    if (!id) return;
    try {
      setShown(await api<{ path: string; text: string }>("GET", `/api/conversations/${id}/file?path=${encodeURIComponent(path)}`));
    } catch (err) {
      flash(`${(err as Error).message}: ${path}`);
    }
  };
  return (
    <>
      <a class="kk-file mono" href="#" title={at} onClick={open}>
        <i class="icon icon-file" />
        {at}
      </a>
      {shown && <FileViewer path={shown.path} text={shown.text} line={Number(line) || undefined} onClose={() => setShown(undefined)} />}
    </>
  );
}

// FileViewer shows a file of the session read-only, its line framed and in view, in a modal dialog that closes on Escape.
function FileViewer({ path, text, line, onClose }: { path: string; text: string; line?: number; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    dialog.current!.showModal();
    let gone = false;
    let view: { dispose: () => void } | undefined;
    import("./diff").then((m) => {
      if (!gone) view = m.file(box.current!, path, text, line);
    });
    return () => {
      gone = true;
      view?.dispose();
    };
  }, [path, text, line]);
  return (
    <dialog ref={dialog} class="overlay viewer" aria-label={path} onClose={onClose} onClick={(e) => e.target === e.currentTarget && dialog.current!.close()}>
      <Scope>
        <div class="viewer-bar">
          <span class="mono">{line ? `${path}:${line}` : path}</span>
          <Button label="Close" icon="close" autofocus onClick={() => dialog.current!.close()} />
        </div>
      </Scope>
      <div class="review-editor file-view" ref={box} />
    </dialog>
  );
}

function Quote({ tag }: { tag: Tag }) {
  const time = tag.attrs.time;
  return (
    <blockquote class="kk-quote">
      <div class="kk-head">{time ? `Quoted from the message of ${when(time)}` : "Quoted"}</div>
      <div class="kk-quote-text">{tagText(tag).trim()}</div>
    </blockquote>
  );
}

// The first line of a message kk typed in keeps its wording from before the tags, which running konduktors look for.
const body = (inner: string) => inner.replace(/^\s*\[[^\]\n]*\]\s*\n/, "").trim();

function Own({ head, tag, ui }: { head: preact.ComponentChildren; tag: Tag; ui: Ui }) {
  return (
    <div class="kk-own">
      <div class="kk-head">{head}</div>
      <ui.Md text={body(tag.inner)} side="user" />
    </div>
  );
}

const SENDERS: Record<string, string> = {
  konduktor: "konduktor",
  session: "session",
  "review-agent": "your review agent",
  "reviewed-session": "the session under review",
};

function MessageView({ tag, ui }: { tag: Tag; ui: Ui }) {
  const { from = "", id, name } = tag.attrs;
  if (from === "review-comment") return <Own tag={tag} ui={ui} head={<>Review comment{id ? ` ${id}` : ""}</>} />;
  const who = SENDERS[from] ?? "an agent";
  return <Own tag={tag} ui={ui} head={<>From {who} {name ? `"${name}"` : id && (from === "konduktor" ? <span class="mono">{id}</span> : <ui.SessionRef id={id} />)}</>} />;
}

// TagView draws one tag of a message.
export function TagView({ tag, ui }: { tag: Tag; ui: Ui }) {
  switch (tag.name) {
    case "form":
      return <FormView tag={tag} />;
    case "answer":
      return <AnswerView tag={tag} />;
    case "html":
      return <HtmlView tag={tag} />;
    case "session":
      return tag.attrs.id ? <ui.SessionRef id={tag.attrs.id} /> : <span>{tag.source}</span>;
    case "pr":
      return <PrRef tag={tag} />;
    case "file":
      return <FileRef tag={tag} />;
    case "quote":
      return <Quote tag={tag} />;
    case "notification":
      return <Own tag={tag} ui={ui} head="kk notification" />;
    case "message":
      return <MessageView tag={tag} ui={ui} />;
  }
  return <span>{tag.source}</span>;
}
