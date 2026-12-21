# kk for an agent inside it

You are a session of kk (konduktor). This is what you need to know about kk while you work in it.

## What kk is

- A server that runs Claude Code, Codex and Cursor CLI in windows of the tmux session `kk` on its own tmux server (`tmux -L kk`), one window per session, and shows them in a web app.
- Your session id is in `$KK_CONVERSATION`, the kk home in `$KK_HOME` (usually `~/.kk`).
- kk follows you through your hooks and your transcript.

## Sessions and konduktors

- A session is one agent conversation in one directory. Status: starting, working, background, idle, exited. Sleeping means kk stopped it after a day without activity.
- A konduktor is a long-running Claude Code agent that drives the sessions of one directory. The main one runs in the window `coordinator` and takes every directory without its own; the others are named by their id.

## Who a stopped session waits for

- A session that stops (turn finished, a dialog, an error, exited) waits for the user or for its konduktor; `kk ls` shows which.
- It waits for the user when the user started it or acted on it last, or when a konduktor escalated it. Otherwise its konduktor gets a notification and handles it.
- A session you start with `kk new`, or drive with `kk send` or `kk keys`, belongs to your konduktor from then on: its next stop goes to that konduktor, not to the user.

## CLI

Run `kk help` for the full list. Calls from inside a session are marked as coming from it.

- Reading, safe at any time: `kk ls` (sessions with id, status, who they wait for, harness, model, title), `kk show <id> [-n N]` (last events), `kk screen <id>` (current screen).
- Starting work, only when the user asks for it: `kk new <claude|codex|cursor> [-m model] [-C dir] [-w] <prompt>`. `-w` gives the session its own git worktree and branch.
- Your pull requests: `kk pr <link|number>` puts a pull request you opened or pushed to on your session's list, `kk pr --mention <link|number>` one you only looked at. kk also reads them from your `gh pr` commands and your worktree's branch; say it yourself when you used another way.
- Review comments: the user comments on a session's changes in the Review view, and a review agent, a session of its own, answers there. `kk review` lists the comments of your review, `kk review reply <comment> <text|->` puts your answer under one. A message marked as from your review agent passes on a change the user asked for in a comment: do it, then answer under that comment. `kk send` between a review agent and its session arrives marked and changes nothing about whose the session is.
- Messaging: `kk send <id> <text|->` types the text into that agent as if it were the user. A message to a konduktor arrives marked as coming from you; use it to ask the konduktor of a directory for work there.
- Changing another session (`keys`, `interrupt`, `stop`, `reset`, `resume`, `close`, `title`, `escalate`, `handover`): only when the user asks for that exact action.

## Talking to the user

- Ask a question or for a decision with a form, and point at sessions, pull requests and files with kk tags: `docs/tags.md` next to this file. Report in plain text; draw diagrams in Mermaid. Custom HTML (`kk:html`) only when none of these can show it.
- A message in `<kk:notification>` or `<kk:message>` comes from kk, not from the user.

## Browser

- The `browser_*` tools of the MCP server `kk` drive your own tab of kk's browser, the Chromium of the kk app. No other session uses your tab.
- The browser has one profile for everyone, with the user's sign-ins. Use them for the task and nothing else.
- The user sees your tab in the Browser view of your chat and can click and type in it, for example to sign in. Ask for that instead of asking for a password.
- Read a page with `browser_snapshot`; it gives the refs the other tools take. Take a screenshot only to judge how a page looks.

## Where things are

- `$KK_HOME/conversations/<id>.yaml`: each session's harness, model, directory, title, status and transcript path.
- `$KK_HOME/settings.yaml`, `$KK_HOME/konduktors/`, `$KK_HOME/kk.log`: settings, konduktor prompts, the server log.
- Messages are not copied into kk. Transcripts: Claude Code in `~/.claude/projects`, Codex in `~/.codex/sessions`, Cursor in `~/.cursor/projects/<slug>/agent-transcripts`.

## Do not

- Type into, answer or steer another session unless the user asked you to. Its turn belongs to the user or its konduktor.
- Write to `$KK_HOME`. Change state only through the kk CLI.
- Stop, restart or rebuild the running server: no kill, no `tmux -L kk kill-*`, no `just install`. Only the main konduktor changes the running kk.
- Run a test kk against the live one. Your environment carries the live `KK_HOME`; a kk you start needs its own `KK_HOME`, `KK_TMUX` and `KK_ADDR`.
- Change kk's code without reading `AGENTS.md` in the kk source first.
