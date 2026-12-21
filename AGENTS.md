# AGENTS.md

kk is konduktor, a web app for coding agents; the two k's of konduktor give kk its name. The server starts Claude Code, Codex and Cursor CLI in windows of the tmux session `kk` on its own tmux server (`tmux -L kk`, `tmuxServer` in `app/tmux.go`), reads their hooks and transcripts, and shows the conversations in a single-page app. A konduktor is a long-running Claude Code agent that drives the sessions of one directory. The main one runs in the window `coordinator` and takes every directory without its own; the others start on the first message to their directory and run in windows named by their id. Their prompts are in `~/.kk/konduktors`. Internal names keep the word coordinator, and the API and saved state keep the value conductor, so a running konduktor and `~/.kk` carry over.

Design and plan: `~/brain/projects/kk/`.

## Always

- English in code, UI text and commits.
- Reproduce a bug with a failing end-to-end test before fixing it.
- `just test` before committing. Tests need `tmux` and `curl`; the UI tests in `app/ui_test.go` need Chrome and are skipped without it.

## Never

- Never edit `web/dist/` or `web/node_modules/`.
- Never write to agent configuration (`~/.claude.json`, `~/.claude/settings.json`, `~/.codex/config.toml`). Hooks are passed per run with `--settings` and `-c`.
- Never store kk state outside `~/.kk`. State files are YAML; the only JSON files are `~/.kk/hooks/claude.json` and the Cursor plugin in `~/.kk/hooks/cursor`, because the harnesses require them.
- Never log message contents, prompts, titles, hook payloads, tokens or keys. Log events and metadata with `log.Printf`, one line each, only when something happens. The log is plain text in `~/.kk/kk.log`, which keeps its newer half past 1 MB.
- Never copy agent messages into `~/.kk`. The agents' transcripts are the source. The one exception is what an agent hands to kk through a command: the reason of `kk escalate`, and a reply to a review comment (`kk review reply`), which is saved with the comment in `~/.kk/reviews`.

## Layout

- `app/` - Go server and CLI in one binary. No arguments: server. Arguments: client over `~/.kk/kk.sock`.
- `app/harness.go` - how each agent is started and resumed. `app/transcript.go` - transcript parsers into one event model.
- `app/usage.go` - token usage and cost per harness, with list price tables taken from the vendors' pricing pages. Cursor CLI reports no usage. Counts and cost per transcript file go into the conversation's YAML; the Stats tab reads them through `/api/activity`.
- `app/prs.go` - the pull requests of a session: read from its `gh pr` commands, its pushed branches and its worktree's branch, reported by the agent with `kk pr`, and completed by the GitHub CLI. Each one a session works on has a Review button in the chat, which opens the review of that pull request alone; a session without one keeps a general Review button.
- `app/review.go` - the Review view's data: the whole project of a session with what changed, and both sides of a file, read with git. `web/src/diff.ts` holds Monaco, loaded only when Review opens. The view lists every change of the comparison, which the user goes through one by one and marks as good or gives feedback on; the marks are kept with the comments. It stays in the page once opened, so it is found as it was left.
- `app/comments.go` - the comments of a review, saved per session in `~/.kk/reviews`, and the review agent: a session of its own that kk starts on the first comment and that answers with `kk review reply`. Its program and model are a setting. It and its session write to each other with `kk send`, which marks the message and leaves the session's owner alone; a comment tells it which files the session changed since its last message.
- `app/chrome.go`, `app/tabs.go` - kk's own browser: the Chromium of the kk app, on a profile in `~/.kk/app`. The app holds the pages; kk drives them over the DevTools protocol, whose port the app writes into its user data, and asks the app over `~/.kk/app.sock` to open and close tabs, as only the app can. kk starts the app when an agent needs the browser and it does not run (`~/.kk/desktop.yaml`, written by the app's install). Every conversation has one tab, and the user opens more. `app/tabtools.go` holds the `browser_*` tools and the script that reads a page as an outline, `app/mcp.go` serves them to agents as `kk mcp <id>`, which `app/harness.go` passes to every harness at start. `app/tabview.go` gives the web client a tab's address, title and dialogs, takes the toolbar's commands, and sends pictures to the small live preview in the head of a chat. `web/src/browser.tsx` is the view, in a chat, in the Browser tab and over the screen from the preview: it tells the app where its stage is, and the app lays the page itself over it, as large as the stage. A page nobody looks at lies under kk's page at the size from the settings. kk in a web browser shows no pages.
- `app/rewind.go` - how each harness goes back to an earlier message. It drives the harness's own rewind in the terminal and checks the screen at each step.
- `app/testdata/fakeagent` - fake `claude`, `codex` and `cursor-agent` for the end-to-end tests. Keep it in step with the real formats; `testdata/*.jsonl` are trimmed real transcripts.
- `web/` - Vite, TypeScript and Preact, built into `web/dist` and embedded.
- `web/src/htmlview.tsx` - `kk:html`, an agent's HTML in a sandboxed frame without network, drawn only in the kk app, whose rule in `desktop/main.js` keeps the frame from navigating. Design and what it must not allow: `docs/design/custom-html.md`.
- `desktop/` - the kk app, one Electron app for macOS and Linux (`main.js`), installed by `install.sh`, which `deploy/install.sh` runs and the redeploy runs again when `desktop/` or the icon changed. It shows kk's page, the pages of kk's browser and kk's notifications the system way; the app bundle must be signed as a whole for macOS to allow them. kk's page reaches the app through `webkit.messageHandlers.kk`, which `preload.js` provides. The icon's only source is `web/public/kk.svg`; every other size is generated at install. The browser tests run the app from `desktop/node_modules` without a window and are skipped without it.
- `docs/agents.md` - kk for an agent working inside it. The default worker prompt points there; keep it under 60 lines.
- `deploy/` - `just install`: the launchd agents and systemd units that start kk and rebuild it when main moves, rendered by `install.sh`.

## UI conventions

- Rectangles, black and greys, no rounded corners. Colors only as CSS variables in `web/src/app.css`.
- No accent stripes (thick left border, one-sided inset shadow) to mark or highlight. Use a 1px frame, a background or a dot.
- Buttons are dark, never filled white. The main action gets `.primary`. A box that asks for a decision uses `.box-warn`.
- `--font-ui` for interface text, `--font-mono` only for paths, code, commands and ids.
- Buttons and field labels use `Button` and `Field` from `web/src/mnemonic.tsx`, which assign keyboard mnemonics. Do not hard-code mnemonics.
- Sentence case. The brand name konduktor stays lowercase; in the logo every k is bold and the other letters are not.
