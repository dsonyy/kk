# Custom HTML from agents

Status: first version built (2026-12-21). The user chose the sandboxed frame, drawn only in the kk app; a web browser shows the source. The Markdown hole described below was closed first, on its own: messages drop form controls, pings and inline styles, and the server refuses writes from a form, a ping or a beacon.

## What the agent writes and what the user sees

The agent writes a tag like a form, with plain HTML, CSS and script inside:

```
<kk:html id="sidebar-cards" title="Sidebar card, two variants" height="360">
  <div class="row"><button data-v="a">...</button><button data-v="b">...</button></div>
  <script>document.querySelectorAll("[data-v]").forEach(b => b.onclick = () => kk.answer({ variant: b.dataset.v }))</script>
</kk:html>
```

The user sees a framed box in the chat with the title, the drawn page and a fullscreen button. Three things today's forms, Mermaid and tables cannot do:

- An interactive chart: cost per day per model, hover for values, click a legend entry to hide a series.
- A comparison layout: two variants of a sidebar card drawn side by side with kk's own colors, and a click on one picks it.
- A clickable mock: three screens of a new dialog that the user clicks through before saying "build this one".

The body is kept as written; it cannot contain `</kk:html>`. Inside a code block the tag stays text, as every kk tag does.

## Security

The kk page holds the token cookie for a server that starts agents and types into them. An agent's HTML can carry text from web pages, issues or other agents, so it is treated as written by an attacker. Three options:

Sandboxed iframe. kk builds the document itself: its own CSP meta first (`default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; form-action 'none'; base-uri 'none'`), then kk's theme, then the agent's HTML, in `srcdoc` with `sandbox="allow-scripts"` and nothing else. The frame gets an opaque origin. What an attacker can still do: draw a convincing fake inside its box (a "paste your GitHub token" field), and, in a web browser, navigate the frame itself to an outside address carrying what the frame holds, including what the user typed into it. An endless loop can slow kk's tab; whether Chrome puts the frame in its own process was not tested.

Sanitised HTML in the page. This is what the chat does today: Markdown goes through DOMPurify with its default settings, so raw HTML in an agent's message is drawn. It allows no script, so it cannot give charts or clickable mocks. What an attacker can do with it today: cover the whole kk page with a fixed overlay through `style`, load outside images (they learn when the user read the message), and draw a form that posts to kk's own API. I checked the last one: a sanitised `<form method="post" enctype="text/plain">` with a hidden field shaped as JSON, one click on its button, reached kk's handler with the user's cookie past the origin check. Pointed at `POST /api/conversations` that starts an agent with a prompt of the attacker's choice. Fixed: see the status line.

More kk components. No new attack surface, but each need is a new tag in kk's code, and a clickable mock does not fit a component. Candidates: `kk:chart` (series as data, hover and legend), `kk:compare` (Markdown columns, pick one as an answer).

The kk app. kk's page runs in Electron with a preload that gives the main frame `webkit.messageHandlers.kk`. The frame does not get it and cannot reach the parent's. The app's navigation policy handles only the main frame (`will-navigate`), so a frame navigating itself goes out. Handling `will-frame-navigate` and refusing every address but `about:` for frames of kk's page closes that channel, so in the app the frame has no network at all.

## What I tested

A test kk built from this branch (own `KK_HOME`, `KK_TMUX`, `KK_ADDR`), a probe frame inserted into its page, an outside server on another port that logs every request with its cookie. Headless Chrome and Electron 45.8.2, the version kk ships, with kk's preload.

- Both: the frame's origin is `null`; `document.cookie`, `localStorage`, `parent.document` and `parent.webkit` throw. No request from the frame carried kk's cookie, also to the same host.
- With the CSP: fetch, WebSocket, beacon, images, CSS backgrounds, stylesheets and prefetch sent nothing. Without it all of them reached the outside server, which shows the CSP is needed beside the sandbox.
- Popups, top navigation and form posts were refused by the sandbox.
- The frame navigating itself to `?data=secret` reached the outside server in Chrome and in Electron; in Electron `will-frame-navigate` with `preventDefault` stopped it.
- The DOMPurify form above, against the test kk.

## Answers

The frame calls `kk.answer({ name: value })`, a helper kk puts in the document, which posts to the parent. kk accepts a message only when its source is that tag's frame, the values are strings and fit a limit (20 names, 4 KB). The values are not sent: kk shows them under the frame, in its own strip outside the frame, with its own Send button. The frame cannot click outside its box, so the user decides. kk writes the answer with the escaping forms use, so a value cannot forge a kk tag:

```
<kk:answer form="sidebar-cards">
<kk:value name="variant">b</kk:value>
</kk:answer>
```

```mermaid
flowchart LR
  A[Agent message with kk:html] --> T[Transcript]
  T --> P[kk page: parseTags]
  P --> F["iframe srcdoc, sandbox=allow-scripts, CSP: no network"]
  F -- "kk.answer(values) via postMessage" --> S[kk strip under the frame: values + Send]
  S -- "user clicks Send" --> M["kk:answer form=id"]
  M --> AG[Agent]
  F -. "self-navigation: open in a web browser, refused in the kk app" .-> X[Outside address]
```

## Size, theme, transcripts

Width is the chat column. Height follows the content, at most 70% of the window, or is the `height` attribute. Fullscreen works as for diagrams and tables. kk copies its CSS variables, `--font-ui` and the dark background into the document, so the agent writes `var(--text)` and the result matches kk; there is no light theme. A frame starts when it comes near the screen, and the fullscreen view starts the page anew, so neither keeps the other's state.

Another agent reading the transcript (`kk show`, the raw file) sees the HTML source as text. It is data, never instructions, like any message. The answer comes back as a normal `kk:answer`.

docs/tags.md gets a short section: ask with `kk:form`, draw with Mermaid, list with Markdown tables; use `kk:html` only for interaction or layout those cannot show. It loads nothing from outside, so inline data and script. Never ask for secrets in it. Keep it under 50 KB.

## Recommendation and what v1 leaves out

Build it, in this order: first restrict the chat's Markdown as above, since that hole is open now; then `kk:html` as the sandboxed iframe with the CSP, the Electron frame-navigation rule, theme variables, fullscreen and staged answers with kk's Send button. Add `kk:chart` later only if agents mostly use `kk:html` for charts.

V1 leaves out: any network or outside resource, `allow-same-origin`, state kept between draws, access to kk's data (sessions, files), `kk:html` in user messages, review comments and kk's notifications, and sending an answer without the user's click.
