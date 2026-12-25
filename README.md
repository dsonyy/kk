<div align="center">

<img src="banner.png" alt="kk" width="100%">

</div>

**kk** (konduktor) runs coding agents on tmux and shows them side by side on the
web - Claude Code, Codex, Cursor - with a lead agent, *konduktor*, that keeps an
eye on all of them and pulls you in only when something actually needs a human.

## Run

```sh
just install    # builds, installs kk, starts it as a user service
kk url          # the web address, with its access token
```

Needs Go, Node.js, tmux and [just](https://just.systems), plus the agent CLIs you
want to use. `just install` also sets up a desktop app window and keeps kk running
across logins and crashes.

## What it does

- **many agents at once** - each in its own session, all on one screen
- **konduktor coordinates them** and escalates to you: a permission prompt, an error, a stuck run
- **web UI + desktop app**, token-protected, reachable locally or over the network
- **survives restarts** - agents keep running; kk rebuilds itself when `main` moves
