# kk

konduktor runs coding agents on tmux and shows them on the web: Claude Code, Codex and Cursor CLI side by side, with a main agent, konduktor, that knows all of them.

## Install

Needs Go, Node.js, tmux, curl and [just](https://just.systems), plus the agent CLIs you want to use.

```sh
just install    # builds, installs ~/.local/bin/kk and starts kk as a user service
kk url          # web address with the access token
tmux -L kk attach -t kk   # look at the agents
```

`just install` uses a launchd agent on macOS and a systemd user unit on Linux. Both start kk at login and restart it after a crash. The services get the PATH of the shell that ran `just install`; run it again after moving a tool such as Go or Node.js.

A second service watches the main branch of the checkout `just install` ran in. When main moves, it builds main in `~/.kk/build`, swaps the binary and restarts kk. A failed build leaves the running kk alone and goes to `~/.kk/redeploy.log`. Agents and konduktors run on kk's own tmux server, `tmux -L kk`, apart from your default one, and keep running through every restart. A kk from before kept its agents on the default server; the first start of a newer kk keeps them running there and names that server `kk` as well, until it ends. An open page loads again when the restarted server brings a different web client, once text boxes hold no unsent text and no field is being edited.

Without the service: `just build && ./kk`.

`just install` also installs the kk app, a window onto the local kk with its own Dock or taskbar icon, and opens it at every login. It gets the address and token from `kk url`, shows "kk is not running" with a retry while the server is down, and loads kk once it answers.

- macOS: `~/Applications/kk.app`, a Swift program with a WKWebView, built with `swiftc` from the Xcode command line tools (`xcode-select --install`). A launchd agent, `~/Library/LaunchAgents/kk.app.plist`, opens it at login.
- Linux: a Python program with GTK 3 and WebKitGTK 4.1 in `~/.local/share/kk`, a desktop file `com.konduktor.kk.desktop` and a copy of it in `~/.config/autostart`. It needs PyGObject and WebKitGTK 4.1: `python3-gi gir1.2-webkit2-4.1` on Debian and Ubuntu, `python3-gobject webkit2gtk4.1` on Fedora, `python-gobject webkit2gtk-4.1` on Arch.

The icon has one source, `web/public/kk.svg`. It is the favicon and the web manifest icon as it is, the Linux app icon as a scalable icon, and the macOS app icon through `sips` and `iconutil` at install. kk shows no desktop notifications, so no notification uses an icon.

## Use

- New session: prompt, program, model and directory. Each session gets its own window in the tmux session `kk` on the tmux server `kk`.
- Every session that stops waits either for konduktor or for you. It waits for you when you started it or acted on it last, or when konduktor escalated it with a reason. Otherwise konduktor handles it. "Your turn" has a filled square, "konduktor's turn" a hollow one.
- A blinking tile needs you: a permission prompt, a trust dialog or a question. Answer in the reply box or with the screen keys. The same prompt on a session konduktor handles has an orange border and does not blink.
- Each session has controls in its header: Interrupt stops the current turn, Kill ends the agent process and keeps the session for Resume, Reset starts the conversation over with a clean context. A control shows only when the session's program and state allow it.
- konduktor on the right is a Claude Code session that can list, start and steer the other agents through the `kk` CLI (`kk help`), and hand one to you with `kk escalate`.
- kk tells konduktor when an agent whose turn goes to it needs action (a permission or trust dialog, an API error), exits without being stopped, works for 10 minutes with no visible progress, or finishes its turn. konduktor handles routine cases and escalates the rest to you.
- Settings, Prompts holds the two prompts kk gives its agents. The konduktor prompt (`coordinator_prompt`) is the system prompt of every konduktor; kk fills in `{{BIN}}`, `{{HOME}}` and `{{SOURCE}}` and appends its generated section about the konduktors, which overrides the editable text where they differ. The worker prompt (`worker_prompt`) goes to every session kk starts for work: as a system prompt in Claude Code (`--append-system-prompt`) and Codex (`developer_instructions`), before the first prompt in Cursor, inside a `<kk_worker>` tag that the conversation does not show, at most 8000 bytes. Its default only points the agent to `kk help`, [docs/agents.md](docs/agents.md) and AGENTS.md, to read when the user brings up kk, and kk fills in the same placeholders. The inbox checks get neither. An empty setting means the built-in default. A change applies to new agents at once, to running konduktors and running Claude Code and Codex sessions after their next restart, and not to running Cursor sessions.
- State lives in `~/.kk`.
