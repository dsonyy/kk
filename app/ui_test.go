package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// page is a tab of a headless Chrome, driven over the DevTools protocol.
type page struct {
	t    *testing.T
	ctx  context.Context
	ws   *websocket.Conn
	last int
}

func (e *env) openPage(width, height int, scripts ...string) *page {
	t := e.t
	t.Helper()
	profile := t.TempDir()
	cmd := chrome(t, "--user-data-dir="+profile, "about:blank")
	cmd.Env = append(os.Environ(), "HOME="+profile, "XDG_CONFIG_HOME="+profile, "XDG_CACHE_HOME="+profile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killChrome(cmd) })
	var socket string
	for end := time.Now().Add(20 * time.Second); socket == ""; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("Chrome did not start")
		}
		data, _ := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		port, _, found := strings.Cut(string(data), "\n")
		if !found {
			continue
		}
		resp, err := http.Get("http://127.0.0.1:" + port + "/json/list")
		if err != nil {
			continue
		}
		var targets []struct {
			Type   string `json:"type"`
			Socket string `json:"webSocketDebuggerUrl"`
		}
		json.NewDecoder(resp.Body).Decode(&targets)
		resp.Body.Close()
		for _, target := range targets {
			if target.Type == "page" {
				socket = target.Socket
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, socket, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(-1)
	p := &page{t: t, ctx: ctx, ws: ws}
	p.resize(width, height)
	if len(scripts) > 0 {
		p.call("Page.enable", nil)
	}
	for _, script := range scripts {
		p.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": script})
	}
	p.call("Page.navigate", map[string]any{"url": e.url})
	p.until(`document.querySelector("nav.tabs")`)
	return p
}

func (p *page) call(method string, params any) json.RawMessage {
	p.t.Helper()
	p.last++
	data, _ := json.Marshal(map[string]any{"id": p.last, "method": method, "params": params})
	if err := p.ws.Write(p.ctx, websocket.MessageText, data); err != nil {
		p.t.Fatalf("%s: %v", method, err)
	}
	for {
		_, data, err := p.ws.Read(p.ctx)
		if err != nil {
			p.t.Fatalf("%s: %v", method, err)
		}
		var answer struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		json.Unmarshal(data, &answer)
		if answer.ID != p.last {
			continue
		}
		if answer.Error != nil {
			p.t.Fatalf("%s: %s", method, answer.Error)
		}
		return answer.Result
	}
}

// openSession opens a session's panel through the hash. The page listens for the hash where it first lists the sessions,
// so a hash set before the list shows is missed.
func (p *page) openSession(id string) {
	p.t.Helper()
	p.until(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	p.eval(fmt.Sprintf(`location.hash = %q`, "~"+id), nil)
}

func (p *page) resize(width, height int) {
	p.t.Helper()
	p.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 1, "mobile": false})
}

// eval runs a JavaScript expression in the page and decodes its value into out.
func (p *page) eval(expression string, out any) {
	p.t.Helper()
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	json.Unmarshal(p.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}), &r)
	if r.Exception != nil {
		p.t.Fatalf("%s: %s", expression, r.Exception)
	}
	if out != nil {
		if err := json.Unmarshal(r.Result.Value, out); err != nil {
			p.t.Fatalf("%s: %v: %s", expression, err, r.Result.Value)
		}
	}
}

func (p *page) until(expression string) {
	p.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		var ok bool
		p.eval("!!("+expression+")", &ok)
		if ok {
			return
		}
	}
	p.t.Fatalf("timed out waiting for %s", expression)
}

func (p *page) click(element string) {
	p.t.Helper()
	p.until(element)
	p.eval(element+".click()", nil)
}

func TestSettingsViewIsCentered(t *testing.T) {
	e := newEnv(t)
	p := e.openPage(1600, 900)
	p.click(`[...document.querySelectorAll("nav.tabs .tab")].find((a) => a.textContent === "Settings")`)
	p.until(`document.querySelector(".settings form")`)
	for _, width := range []int{1600, 900} {
		p.resize(width, 900)
		var gap struct{ Left, Right, Width, Below float64 }
		p.eval(`(() => {
			const view = document.querySelector("main.settings"), box = view.getBoundingClientRect()
			const form = view.querySelector("form").getBoundingClientRect()
			const row = view.querySelector(".row").getBoundingClientRect()
			return { left: form.left - box.left, right: box.left + view.clientWidth - form.right, width: form.width, below: box.bottom - row.bottom }
		})()`, &gap)
		if math.Abs(gap.Left-gap.Right) > 1 || gap.Left < 16 || gap.Width > 720 {
			t.Errorf("%d wide: the form is not centered: %+v", width, gap)
		}
		if math.Abs(gap.Below) > 1 {
			t.Errorf("%d wide: the form shows through below the pinned buttons: %+v", width, gap)
		}
	}
}

func TestSettingsPrompts(t *testing.T) {
	e := newEnv(t)
	p := e.openPage(1600, 900)
	p.click(`[...document.querySelectorAll("nav.tabs .tab")].find((a) => a.textContent === "Settings")`)
	p.until(`document.querySelector("[data-prompt=coordinator_prompt] textarea")`)
	type field struct {
		Value, State string
		Reset        bool
		Mono         bool
		Rows         int
		Placeholders []string
	}
	read := func(key string) field {
		var f field
		p.eval(fmt.Sprintf(`(() => {
			const box = document.querySelector("[data-prompt=%s]"), area = box.querySelector("textarea")
			const reset = [...box.querySelectorAll("button")].find((b) => b.ariaLabel === "Reset to default")
			return { value: area.value, state: box.querySelector(".badge").textContent, reset: !reset.disabled,
				mono: getComputedStyle(area).fontFamily === getComputedStyle(document.documentElement).getPropertyValue("--font-mono").trim(), rows: area.rows,
				placeholders: [...box.querySelectorAll(".placeholders dt")].map((d) => d.textContent) }
		})()`, key), &f)
		return f
	}
	typeInto := func(key, text string) {
		p.eval(fmt.Sprintf(`(() => { const a = document.querySelector("[data-prompt=%s] textarea"); a.focus(); a.select() })()`, key), nil)
		p.call("Input.insertText", map[string]any{"text": text})
	}
	save := func() {
		p.click(`document.querySelector(".settings .row button.primary:not(:disabled)")`)
		p.until(`document.querySelector(".settings .row button.primary:disabled")`)
	}
	saved := func() Settings {
		var v settingsView
		_, out := e.request("GET", "/api/settings", nil)
		json.Unmarshal(out, &v)
		return v.Settings
	}

	k := read("coordinator_prompt")
	if k.Value != coordinatorPrompt || k.State != "Default" || k.Reset || !k.Mono || k.Rows < 20 ||
		!slices.Equal(k.Placeholders, []string{"{{BIN}}", "{{HOME}}", "{{SOURCE}}"}) {
		t.Fatalf("konduktor prompt: %+v", k)
	}
	// The page shows the default with its placeholders, which kk fills in only when it starts an agent.
	if w := read("worker_prompt"); w.Value != workerPrompt || !strings.Contains(w.Value, "{{SOURCE}}/docs/agents.md") || w.State != "Default" || w.Reset || !w.Mono {
		t.Fatalf("worker prompt: %+v", w)
	}

	typeInto("coordinator_prompt", "My konduktor in {{HOME}}.")
	typeInto("worker_prompt", "Commit small.")
	if k, w := read("coordinator_prompt"), read("worker_prompt"); k.State != "Edited" || !k.Reset || w.State != "Edited" || !w.Reset {
		t.Fatalf("edited prompts: %+v %+v", k, w)
	}
	save()
	if st := saved(); st.CoordinatorPrompt != "My konduktor in {{HOME}}." || st.WorkerPrompt != "Commit small." {
		t.Fatalf("saved: %q %q", st.CoordinatorPrompt, st.WorkerPrompt)
	}
	p.call("Page.reload", nil)
	p.until(`document.querySelector("nav.tabs")`)
	p.click(`[...document.querySelectorAll("nav.tabs .tab")].find((a) => a.textContent === "Settings")`)
	p.until(`document.querySelector("[data-prompt=coordinator_prompt] textarea")`)
	if k := read("coordinator_prompt"); k.Value != "My konduktor in {{HOME}}." || k.State != "Edited" {
		t.Fatalf("after a reload: %+v", k)
	}

	p.click(`[...document.querySelectorAll("[data-prompt=coordinator_prompt] button")].find((b) => b.ariaLabel === "Reset to default")`)
	if k := read("coordinator_prompt"); k.Value != coordinatorPrompt || k.State != "Default" || k.Reset {
		t.Fatalf("after reset: %+v", k)
	}
	save()
	if st := saved(); st.CoordinatorPrompt != "" || st.WorkerPrompt != "Commit small." {
		t.Fatalf("saved after reset: %q %q", st.CoordinatorPrompt, st.WorkerPrompt)
	}

	p.click(`[...document.querySelectorAll("[data-prompt=worker_prompt] button")].find((b) => b.ariaLabel === "Reset to default")`)
	if w := read("worker_prompt"); w.Value != workerPrompt || w.State != "Default" || w.Reset {
		t.Fatalf("worker prompt after reset: %+v", w)
	}
	save()
	if st := saved(); st.WorkerPrompt != "" {
		t.Fatalf("the worker prompt saved after reset: %q", st.WorkerPrompt)
	}
	p.eval(`document.querySelector("[data-prompt=worker_prompt]").scrollIntoView({ block: "center" })`, nil)
	p.shot("settings-worker-prompt")
}

func TestSavedFilterSurvivesRebrand(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	mine := e.mustKK("new", "claude", "-C", e.work, "mine")
	e.waitFor("the user's turn", mine, func(c convView) bool { return c.WaitingFor == waitingUser })
	theirs := e.asKonduktor("new", "claude", "-C", e.work, "theirs")
	e.waitFor("konduktor's turn", theirs, func(c convView) bool { return c.WaitingFor == waitingKonduktor })
	p := e.openPage(1600, 900)
	p.eval(`localStorage.setItem("kk.filter", JSON.stringify({ states: ["Conductor's turn"] }))`, nil)
	p.call("Page.reload", nil)
	p.until(fmt.Sprintf(`document.querySelector('.tile[data-chain=%q]') && !document.querySelector('.tile[data-chain=%q]')`, theirs, mine))
}

func TestClosedFilterKeepsAWeek(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "to close")
	e.waitFor("answer", id, turnEnded)
	e.mustKK("close", id)
	open := e.mustKK("new", "claude", "-C", e.work, "open")
	e.waitFor("idle", open, func(c convView) bool { return c.Status == statusIdle })
	shown := func(days int) bool {
		t.Helper()
		p := e.openPage(1600, 900, fmt.Sprintf(`{ const now = Date.now; Date.now = () => now() + %d * 86400e3 }`, days))
		p.eval(`localStorage.setItem("kk.filter", JSON.stringify({ states: ["Closed < 48h", "Idle"] }))`, nil)
		p.call("Page.reload", nil)
		p.until(fmt.Sprintf(`document.querySelector('.tile[data-chain=%q]')`, open))
		var found bool
		p.eval(fmt.Sprintf(`!!document.querySelector('.tile[data-chain=%q]')`, id), &found)
		return found
	}
	if !shown(3) {
		t.Fatal("a session closed 3 days ago is hidden")
	}
	if shown(8) {
		t.Fatal("a session closed 8 days ago is shown")
	}
}

func TestKonduktorToggle(t *testing.T) {
	e := newEnv(t)
	p := e.openPage(1600, 900)
	type toggle struct {
		Text, Pressed, Background, Mark string
		Panel                           bool
	}
	read := func() (got toggle) {
		t.Helper()
		p.eval(`(() => {
			const b = document.querySelector("nav.tabs .konduktor-toggle")
			return {
				text: b.textContent,
				pressed: b.getAttribute("aria-pressed"),
				background: getComputedStyle(b).backgroundColor,
				mark: getComputedStyle(b, "::before").backgroundColor,
				panel: document.querySelector(".side-panel").getClientRects().length > 0,
			}
		})()`, &got)
		return got
	}
	press := func() {
		t.Helper()
		p.click(`document.querySelector("nav.tabs .konduktor-toggle")`)
	}
	on := read()
	if on.Text != "konduktor" || on.Pressed != "true" || !on.Panel {
		t.Fatalf("at the start: %+v", on)
	}
	press()
	p.until(`!document.querySelector(".side-panel").getClientRects().length`)
	off := read()
	if off.Text != "konduktor" || off.Pressed != "false" {
		t.Fatalf("switched off: %+v", off)
	}
	if off.Background == on.Background || off.Mark == on.Mark {
		t.Fatalf("the two states look the same: on %+v, off %+v", on, off)
	}
	p.call("Page.reload", nil)
	p.until(`document.querySelector("nav.tabs .konduktor-toggle") && performance.getEntriesByType("navigation")[0].type === "reload"`)
	if got := read(); got != off {
		t.Fatalf("after a reload: %+v, want %+v", got, off)
	}
	press()
	p.until(`document.querySelector(".side-panel").getClientRects().length`)
	if got := read(); got != on {
		t.Fatalf("switched on again: %+v, want %+v", got, on)
	}
}

func TestNewSessionWindowKeepsItsSize(t *testing.T) {
	e := newEnv(t)
	project := filepath.Join(filepath.Dir(e.home), ".claude", "projects", "-work")
	os.MkdirAll(project, 0o755)
	for i := range 12 {
		line := fmt.Sprintf(`{"type":"user","timestamp":"2026-11-20T10:00:00Z","cwd":%q,"message":{"content":"earlier question %d"}}`, e.work, i)
		os.WriteFile(filepath.Join(project, fmt.Sprintf("11111111-2222-4333-8444-%012d.jsonl", i)), []byte(line+"\n"), 0o644)
	}
	p := e.openPage(1600, 1100)
	p.click(`document.querySelector(".sidebar-head > button")`)
	type window struct {
		Width, Height, Content, Visible, Inner, Room float64
		Overflow                                     string
	}
	read := func(state string) (got window) {
		t.Helper()
		p.eval(`(() => {
			const w = document.querySelector(".new-session"), box = w.getBoundingClientRect(), around = getComputedStyle(w.parentElement)
			const room = w.parentElement.clientHeight - parseFloat(around.paddingTop) - parseFloat(around.paddingBottom)
			return { width: box.width, height: box.height, content: w.scrollHeight, visible: w.clientHeight, inner: w.clientWidth, room, overflow: getComputedStyle(w).overflowY }
		})()`, &got)
		if got.Overflow != "scroll" || got.Content <= got.Visible {
			t.Errorf("%s: the window does not scroll: %+v", state, got)
		}
		return got
	}
	same := func(state string, want window) {
		t.Helper()
		if got := read(state); got.Width != want.Width || got.Height != want.Height || got.Inner != want.Inner {
			t.Errorf("%s: the window changed size: %+v, want %+v", state, got, want)
		}
	}
	program := func(name string) {
		t.Helper()
		p.eval(fmt.Sprintf(`(() => { const s = document.querySelector(".new-session select"); s.value = %q; s.dispatchEvent(new Event("change", { bubbles: true })) })()`, name), nil)
	}
	p.until(`document.querySelectorAll(".past .tile").length === 12`)
	full := read("with earlier sessions")
	// The window is 1080 px tall, or as tall as the visible area when that is less.
	if full.Height != min(1080, full.Room) {
		t.Errorf("height: %+v, want %v", full, min(1080, full.Room))
	}
	p.until(`[...document.querySelector(".new-session select").options].some((o) => o.value === "codex")`)
	program("codex")
	p.until(`!document.querySelector(".past .tile")`)
	same("without earlier sessions", full)
	p.click(`[...document.querySelectorAll(".new-session button")].find((b) => b.getAttribute("aria-label") === "Cancel")`)
	p.click(`document.querySelector(".sidebar-head > button")`)
	same("opened again", full)

	// A screen lower than the window limits it to the screen.
	p.click(`[...document.querySelectorAll(".new-session button")].find((b) => b.getAttribute("aria-label") === "Cancel")`)

	// The schedule dialog borrows the look of the window and keeps the size of its content.
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	p.openSession(id)
	p.click(`[...document.querySelectorAll(".panels button")].find((b) => b.getAttribute("aria-label") === "Schedule")`)
	p.until(`document.querySelector(".new-session.schedule")`)
	var schedule struct{ Height, Content float64 }
	p.eval(`(() => { const w = document.querySelector(".new-session.schedule"); return { height: w.offsetHeight, content: w.scrollHeight + w.offsetHeight - w.clientHeight } })()`, &schedule)
	if schedule.Height >= 720 || math.Abs(schedule.Height-schedule.Content) > 1 {
		t.Errorf("the schedule dialog: %+v", schedule)
	}
	p.click(`[...document.querySelectorAll(".new-session.schedule button")].find((b) => b.getAttribute("aria-label") === "Cancel")`)
	p.click(`document.querySelector(".sidebar-head > button")`)

	p.resize(1600, 500)
	program("claude")
	p.until(`document.querySelectorAll(".past .tile").length === 12`)
	low := read("on a low screen")
	if low.Height != 500-2*12 {
		t.Errorf("height on a low screen: %+v", low)
	}
	program("codex")
	p.until(`!document.querySelector(".past .tile")`)
	same("on a low screen without earlier sessions", low)
}

// worktreeSessions starts or resumes sessions in and outside git worktrees and returns, by title, the ids and whether
// each agent works in a worktree.
func (e *env) worktreeSessions() (map[string]string, map[string]bool) {
	t := e.t
	t.Helper()
	root := filepath.Dir(e.home)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(e.work, "init", "-q", "-b", "trunk")
	os.MkdirAll(filepath.Join(e.work, "sub"), 0o755)
	os.WriteFile(filepath.Join(e.work, "sub", "file"), []byte("x"), 0o644)
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	side, own := filepath.Join(root, "side"), filepath.Join(e.work, ".claude", "worktrees", "own")
	git(e.work, "worktree", "add", "-q", "-b", "side", side)
	git(e.work, "worktree", "add", "-q", "-b", "own", own)
	link, separate, bare := filepath.Join(root, "link"), filepath.Join(root, "separate"), filepath.Join(root, "no-git")
	os.Symlink(filepath.Join(side, "sub"), link)
	os.MkdirAll(bare, 0o755)
	// Like a submodule, this checkout has a .git file and is not a linked worktree.
	git(root, "init", "-q", "--separate-git-dir", filepath.Join(root, "separate.git"), separate)

	ids, inWorktree := map[string]string{}, map[string]bool{}
	start := func(title, dir string, worktree bool, flags ...string) {
		args := append([]string{"new", "codex", "-C", dir}, flags...)
		ids[title], inWorktree[title] = e.mustKK(append(args, title)...), worktree
	}
	start("Investigate why the nightly pipeline fails on the main branch only", e.work, true, "-w")
	start("Rename_the_configuration_loader_and_every_caller_of_it_in_one_go", side, true)
	start("Made by hand", filepath.Join(side, "sub"), true)
	start("Behind a link", link, true)
	start("Main checkout", filepath.Join(e.work, "sub"), false)
	start("Separate git directory", separate, false)
	start("Outside git", bare, false)

	project := filepath.Join(root, ".claude", "projects", "-work")
	os.MkdirAll(project, 0o755)
	resume := func(n int, title, dir string, worktree bool) {
		session := fmt.Sprintf("11111111-2222-4333-8444-%012d", n)
		lines := fmt.Sprintf(`{"type":"user","timestamp":"2026-11-20T10:00:00Z","cwd":%q,"message":{"content":"earlier question"}}`+"\n"+`{"type":"ai-title","aiTitle":%q}`+"\n", dir, title)
		os.WriteFile(filepath.Join(project, session+".jsonl"), []byte(lines), 0o644)
		code, body := e.post("/api/conversations", map[string]string{"harness": "claude", "session": session})
		var c convView
		if err := json.Unmarshal([]byte(body), &c); code != 200 || err != nil {
			t.Fatalf("resume %s: %d %s", title, code, body)
		}
		ids[title], inWorktree[title] = c.ID, worktree
	}
	resume(1, "Resumed in a worktree", own, true)
	resume(2, "Resumed in the checkout", e.work, false)
	return ids, inWorktree
}

func TestWorktreeSessionsAreMarked(t *testing.T) {
	e := newEnv(t)
	ids, want := e.worktreeSessions()
	check := func(state string) {
		t.Helper()
		for title, id := range ids {
			if got := e.conv(id).InWorktree; got != want[title] {
				t.Errorf("%s: %q in a worktree: %v, want %v", state, title, got, want[title])
			}
		}
	}
	check("at the start")
	// A removed worktree stays marked when kk made it or its path says what it was.
	kk := e.conv(ids["Investigate why the nightly pipeline fails on the main branch only"])
	for _, dir := range []string{kk.Dir, e.conv(ids["Resumed in a worktree"]).Dir} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	check("after the worktrees were removed")
}

func TestWorktreeIcon(t *testing.T) {
	e := newEnv(t)
	ids, want := e.worktreeSessions()
	for title, id := range ids {
		if !strings.HasPrefix(title, "Resumed") {
			e.waitFor(title, id, turnEnded)
		}
	}
	p := e.openPage(1600, 1000)
	type card struct {
		Title, Label, Tooltip, Dir string
		Icon                       bool
		// Distances in pixels: from the title to the icon, from the icon to the star, and between the middles of the icon and the title's first line.
		Gap, Star, Middle float64
		// Start is how far below the top of the title its text begins, past the mark of an unread card.
		Width, Height, Lines, Start float64
	}
	// The sidebar shows the sessions of one directory: each directory's tab shows its own cards.
	titles := map[string][]string{}
	for title, id := range ids {
		dir := e.conv(id).Project
		titles[dir] = append(titles[dir], title)
	}
	var cards []card
	for dir, names := range titles {
		slices.Sort(names)
		shown, _ := json.Marshal(names)
		p.eval(fmt.Sprintf(`location.hash = "agents/%s/"`, url.PathEscape(dir)), nil)
		p.until(fmt.Sprintf(`JSON.stringify([...document.querySelectorAll(".sidebar .tile .title")].map((t) => t.textContent).sort()) === %q`, shown))
		var in []card
		p.eval(`[...document.querySelectorAll(".sidebar .tile")].map((tile) => {
			const title = tile.querySelector(".title"), icon = tile.querySelector(".icon-worktree")
			const out = { title: title.textContent, icon: !!icon }
			const line = parseFloat(getComputedStyle(title).lineHeight), t = title.getBoundingClientRect()
			out.lines = t.height / line
			const first = document.createRange()
			first.setStart(title.firstChild, 0)
			first.setEnd(title.firstChild, 1)
			out.start = first.getBoundingClientRect().top - t.top
			if (!icon) return out
			const i = icon.getBoundingClientRect()
			return { ...out, label: icon.getAttribute("aria-label"), tooltip: icon.title, width: i.width, height: i.height,
				gap: i.left - t.right, star: tile.querySelector(".star .icon").getBoundingClientRect().left - i.right,
				middle: i.top + i.height / 2 - (t.top + line / 2) }
		})`, &in)
		cards = append(cards, in...)
	}
	if len(cards) != len(ids) {
		t.Fatalf("%d cards, want %d", len(cards), len(ids))
	}
	long := 0
	for _, c := range cards {
		if c.Icon != want[c.Title] {
			t.Errorf("icon on %q: %v, want %v", c.Title, c.Icon, want[c.Title])
		}
		if c.Lines > 2.05 || c.Start > 10 {
			t.Errorf("%q takes %.1f lines, starting %.0f px down", c.Title, c.Lines, c.Start)
		}
		if !c.Icon {
			continue
		}
		if c.Lines > 1.5 {
			long++
		}
		if dir := e.conv(ids[c.Title]).Dir; c.Label != "Git worktree" || c.Tooltip != "Works in a git worktree: "+dir {
			t.Errorf("tooltip of %q: %q %q", c.Title, c.Label, c.Tooltip)
		}
		if c.Width != 12 || c.Height != 12 || c.Gap < 6 || math.Abs(c.Star-c.Gap) > 0.5 || math.Abs(c.Middle) > 1 {
			t.Errorf("icon of %q is out of place: %+v", c.Title, c)
		}
	}
	if long == 0 {
		t.Errorf("no title long enough to wrap next to the icon")
	}
}

func TestLogo(t *testing.T) {
	e := newEnv(t)
	p := e.openPage(1600, 900)
	for _, width := range []int{1600, 800, 420} {
		p.resize(width, 900)
		var got struct {
			Text, Bold, Rest, Transform, Line, TabLine string
			// Distances in pixels: of the logo from the left end of the bar and from where the directory tabs start, between their bottom edges
			// and between the baselines of their texts. Hidden is how much of the logo does not fit in its box.
			Left, ToTabs, Bottom, Baseline, Hidden float64
		}
		p.eval(`(() => {
			const bar = document.querySelector("nav.tabs"), logo = bar.querySelector(".logo"), tab = bar.querySelector(".tab")
			const weights = { bold: "", rest: "" }
			for (const walk = document.createTreeWalker(logo, NodeFilter.SHOW_TEXT); walk.nextNode(); ) {
				const weight = Number(getComputedStyle(walk.currentNode.parentElement).fontWeight)
				weights[weight >= 700 ? "bold" : weight <= 400 ? "rest" : "between"] += walk.currentNode.data
			}
			// An empty inline block sits on the baseline.
			const baseline = (text) => {
				const mark = text.appendChild(document.createElement("i"))
				mark.style.display = "inline-block"
				const y = mark.getBoundingClientRect().bottom
				mark.remove()
				return y
			}
			const line = (el) => { const s = getComputedStyle(el); return s.borderBottomWidth + " " + s.borderBottomColor }
			const l = logo.getBoundingClientRect(), t = tab.getBoundingClientRect()
			return { text: logo.textContent, ...weights, transform: getComputedStyle(logo).textTransform, line: line(logo), tabLine: line(bar.querySelector(".tab:not(.on)")),
				left: l.left - bar.getBoundingClientRect().left, toTabs: bar.querySelector(".dirs").getBoundingClientRect().left - l.right, bottom: l.bottom - t.bottom,
				baseline: baseline(logo) - baseline(tab), hidden: logo.scrollWidth - logo.clientWidth }
		})()`, &got)
		if got.Text != "konduktor" || got.Bold != "kk" || got.Rest != "ondutor" || got.Transform != "none" {
			t.Errorf("%d wide: the logo reads wrong: %+v", width, got)
		}
		if got.Left != 0 || got.ToTabs != 0 || math.Abs(got.Bottom) > 0.5 || math.Abs(got.Baseline) > 0.5 || got.Hidden > 0 || got.Line != got.TabLine {
			t.Errorf("%d wide: the logo is out of place: %+v", width, got)
		}
	}
}

func TestNoAccentStripes(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	for _, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(filepath.Dir(e.home), ".claude", "skills", name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: A skill\n---\n"), 0o644)
	}
	idle := func(c convView) bool { return c.Status == statusIdle }
	e.waitFor("konduktor start", coordinatorID, idle)
	escalated := e.asKonduktor("new", "claude", "-C", e.work, "escalated work")
	e.waitFor("a stop to escalate", escalated, turnEnded)
	e.asKonduktor("escalate", escalated, "Pick a database")
	held := e.asKonduktor("new", "claude", "-C", e.work, "held work")
	e.waitFor("the konduktor's turn", held, turnEnded)
	quoting := e.mustKK("new", "claude", "-C", e.work, "> a quoted line\n\nmy reply")
	e.waitFor("answer to the quote", quoting, turnEnded)

	p := e.openPage(1600, 900)
	p.openSession(quoting)
	p.click(`document.querySelector(".panels textarea")`)
	p.eval(`document.querySelector(".panels textarea").focus()`, nil)
	p.call("Input.insertText", map[string]any{"text": "/"})
	p.until(`document.querySelectorAll(".suggest li").length === 2 && document.querySelector(".msg.user blockquote") && document.querySelector(".sidebar .tile.unread:not(.yours)")`)

	var got struct {
		Stripes                                             []string
		Rules                                               int
		Dot, Shadow, Quote, Selected, SelectedShadow, Other string
		// The space between the frame of the quote and its text, above it and below it.
		Above, Below float64
	}
	p.eval(`(() => {
		const stripes = []
		let rules = 0
		// A stripe is a left border of 2px or more that the top does not share, or an inset shadow pushed to one side.
		const visit = (list) => {
			for (const rule of list) {
				if (rule.cssRules?.length) visit(rule.cssRules)
				if (!rule.style || rule.selectorText?.includes(".xterm")) continue
				rules++
				const s = rule.style
				// Chrome keeps a shorthand with a variable only in the text of the rule.
				const border = /border-(left|inline-start)(-width)?:\s*([2-9]|[1-9]\d)(\.\d+)?px/.test(s.cssText) ||
					(parseFloat(s.borderLeftWidth) >= 2 && s.borderLeftWidth !== s.borderTopWidth)
				const shadow = s.getPropertyValue("box-shadow").split(/,(?![^(]*\))/).some((part) =>
					part.includes("inset") && part.replace(/(var|rgba?)\([^)]*\)|#\w+|inset/g, "").trim().split(/\s+/).slice(0, 2).some((v) => parseFloat(v)))
				if (border || shadow) stripes.push(rule.selectorText)
			}
		}
		for (const sheet of document.styleSheets) visit(sheet.cssRules)
		const style = (selector, pseudo) => getComputedStyle(document.querySelector(selector), pseudo)
		const frame = (s) => [s.borderTopWidth, s.borderRightWidth, s.borderBottomWidth, s.borderLeftWidth, s.borderLeftStyle].join(" ")
		const outline = (s) => s.outlineStyle + " " + s.outlineWidth
		const quote = document.querySelector(".msg.user blockquote"), box = quote.getBoundingClientRect()
		return {
			above: quote.firstElementChild.getBoundingClientRect().top - box.top,
			below: box.bottom - quote.lastElementChild.getBoundingClientRect().bottom,
			stripes, rules,
			dot: style(".sidebar .tile.unread:not(.yours) .title", "::before").content,
			shadow: style(".sidebar .tile.unread:not(.yours)").boxShadow,
			quote: frame(style(".msg.user blockquote")),
			selected: outline(style(".suggest li.on")),
			selectedShadow: style(".suggest li.on").boxShadow,
			other: style(".suggest li:not(.on)").outlineStyle,
		}
	})()`, &got)
	if got.Rules < 100 || len(got.Stripes) > 0 {
		t.Errorf("accent stripes in %d rules: %q", got.Rules, got.Stripes)
	}
	const framed = "1px 1px 1px 1px solid"
	if !strings.HasPrefix(got.Dot, `"●`) || got.Shadow != "none" {
		t.Errorf("unread card: dot %q, shadow %q", got.Dot, got.Shadow)
	}
	if got.Quote != framed {
		t.Errorf("quote %q is not framed", got.Quote)
	}
	if math.Abs(got.Above-got.Below) > 0.5 {
		t.Errorf("the quote has %.0f px above its text and %.0f px below", got.Above, got.Below)
	}
	if got.Selected != "solid 1px" || got.SelectedShadow != "none" || got.Other != "none" {
		t.Errorf("selected suggestion: %q, shadow %q, others %q", got.Selected, got.SelectedShadow, got.Other)
	}
}

// press sends a key to the page the way a keyboard does.
func (p *page) press(key string, code int, text string) {
	p.t.Helper()
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": key, "windowsVirtualKeyCode": code, "text": text})
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": key, "windowsVirtualKeyCode": code})
}

// tap clicks an element with the mouse, in the middle of its first line: the middle of an inline element that wraps lies
// between its lines.
func (p *page) tap(element string) {
	p.t.Helper()
	p.until(element)
	var at struct{ X, Y float64 }
	p.eval(fmt.Sprintf(`(() => { const e = %s; e.scrollIntoView({ block: "center" }); const r = e.getClientRects()[0]; return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`, element), &at)
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": at.X, "y": at.Y, "button": "left", "clickCount": 1})
	}
}

func TestMessageImages(t *testing.T) {
	e := newEnv(t)
	dark := image.NewRGBA(image.Rect(0, 0, 2400, 1600))
	draw.Draw(dark, dark.Bounds(), image.NewUniform(color.RGBA{20, 20, 20, 255}), image.Point{}, draw.Src)
	var data bytes.Buffer
	png.Encode(&data, dark)
	attached, inline, linked := e.upload("attached.png", data.Bytes()), e.upload("inline.png", data.Bytes()), e.upload("linked.png", data.Bytes())
	prompt := fmt.Sprintf("![inline](%s)\n\n[![linked](%s)](https://example.com/)\n\n%s", inline.URL, linked.URL, attached.Path)
	id := e.mustKK("new", "claude", "-C", e.work, prompt)
	e.waitFor("answer", id, turnEnded)

	p := e.openPage(1600, 900)
	p.openSession(id)
	// The user's message and the echo of it hold the two markdown images, and the user's message the attachment.
	p.until(`[...document.querySelectorAll(".feed img")].filter((i) => i.naturalWidth).length >= 5`)
	var frames []struct {
		Alt, Width, Style string
		Brightness        float64
	}
	p.eval(`[...document.querySelectorAll(".feed img")].map((img) => {
		const s = getComputedStyle(img.closest(".attachments li") ?? img)
		const [r, g, b] = s.borderTopColor.match(/[\d.]+/g).map(Number)
		const doubled = img.closest(".attachments li") && parseFloat(getComputedStyle(img).borderTopWidth)
		return { alt: img.alt, width: doubled ? "doubled" : s.borderTopWidth + " " + s.borderLeftWidth, style: s.borderTopStyle, brightness: (r + g + b) / 3 }
	})`, &frames)
	for _, f := range frames {
		// The line colors of the page are too close to a dark picture to separate them.
		if f.Width != "1px 1px" || f.Style != "solid" || f.Brightness < 80 {
			t.Errorf("frame of %q: %+v", f.Alt, f)
		}
	}

	type viewer struct {
		Open, OnClose, Inside bool
		Src, Focus, Konduktor string
		Width, Height         float64
		Fit                   string
	}
	read := func() (got viewer) {
		t.Helper()
		p.eval(`(() => {
			const d = document.querySelector("dialog.viewer"), a = document.activeElement
			const img = d?.querySelector("img"), box = img?.getBoundingClientRect()
			return { open: !!d?.open, onClose: a?.getAttribute("aria-label") === "Close" && !!d?.contains(a), inside: a === document.body || !!d?.contains(a),
				src: img?.getAttribute("src") ?? "", focus: a?.querySelector?.("img")?.alt ?? "", width: box?.width ?? 0, height: box?.height ?? 0, fit: img ? getComputedStyle(img).objectFit : "",
				konduktor: document.querySelector(".konduktor-toggle").getAttribute("aria-pressed") }
		})()`, &got)
		return got
	}
	closed := func(how, focus string) {
		t.Helper()
		p.until(`!document.querySelector("dialog.viewer")`)
		if got := read(); got.Focus != focus || got.Konduktor != "true" {
			t.Errorf("closed with %s: %+v, want the focus on %q", how, got, focus)
		}
	}
	picture := func(alt string) string {
		// The echo names the attachment's path too, and shows it as a thumbnail of its own.
		return fmt.Sprintf(`document.querySelector('.msg.assistant .md > p img[alt="%s"]') ?? document.querySelector('.feed .attachments img[alt="%s"]')`, alt, alt)
	}
	for alt, file := range map[string]Attachment{"inline": inline, "linked": linked, "attached.png": attached} {
		p.eval(fmt.Sprintf(`(%s).closest("a").focus()`, picture(alt)), nil)
		p.press("Enter", 13, "\r")
		p.until(`document.querySelector("dialog.viewer img")?.naturalWidth`)
		got := read()
		if !got.Open || !got.OnClose || !strings.HasSuffix(got.Src, file.URL) {
			t.Errorf("%s opened from the keyboard: %+v", alt, got)
		}
		// Large: as big as the screen allows, with its shape kept.
		if got.Height < 700 || got.Width < 1500 || got.Fit != "contain" {
			t.Errorf("%s is not shown large: %+v", alt, got)
		}
		for range 3 {
			p.press("Tab", 9, "")
			if got := read(); !got.Inside {
				t.Errorf("%s: Tab left the open image: %+v", alt, got)
			}
		}
		p.press("Escape", 27, "")
		closed("Escape", alt)

		p.tap(picture(alt))
		p.until(`document.querySelector("dialog.viewer[open] img")?.naturalWidth`)
		p.tap(`document.querySelector("dialog.viewer img")`)
		closed("a click on the image", alt)

		p.tap(picture(alt))
		p.until(`document.querySelector("dialog.viewer[open]")`)
		p.tap(`document.querySelector('dialog.viewer button[aria-label="Close"]')`)
		closed("the close button", alt)

		p.tap(picture(alt))
		p.until(`document.querySelector("dialog.viewer[open]")`)
		p.press("c", 67, "c")
		closed("the mnemonic of the close button", alt)
	}
	var url string
	p.eval(`location.href`, &url)
	if !strings.Contains(url, e.addr) {
		t.Errorf("a click on a linked image left the page: %s", url)
	}
}

func TestLocalImagesInChat(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	var shots []string
	for i, size := range []image.Point{{1600, 900}, {800, 1200}, {300, 200}} {
		img := image.NewRGBA(image.Rectangle{Max: size})
		draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{uint8(40 * i), 30, 30, 255}), image.Point{}, draw.Src)
		var data bytes.Buffer
		png.Encode(&data, img)
		shots = append(shots, filepath.Join(dir, fmt.Sprintf("shot-%d.png", i+1)))
		os.WriteFile(shots[i], data.Bytes(), 0o644)
	}
	gone := filepath.Join(dir, "gone.png")
	prompt := fmt.Sprintf("## Screenshots\n\n```\n%s\n```\n\nThe first is `%s`, and %s is gone.\n\n![second](%s)", strings.Join(shots, "\n"), shots[0], gone, shots[1])
	id := e.mustKK("new", "claude", "-C", e.work, prompt)
	e.waitFor("answer", id, turnEnded)

	p := e.openPage(1600, 900)
	p.openSession(id)
	answer := `document.querySelector(".msg.assistant .md")`
	p.until(answer + `?.querySelectorAll(".images img").length === 4 && [...` + answer + `.querySelectorAll("img")].every((i) => i.naturalWidth)`)
	var got struct {
		Pre, InlineImage           bool
		Strips                     [][]string
		Titles                     []string
		Code, Plain                string
		StripHeight, Border, Width float64
	}
	p.eval(`(() => {
		const md = `+answer+`, strips = [...md.querySelectorAll(".images")]
		return {
			pre: !!md.querySelector("pre"),
			inlineImage: md.querySelector(":scope > p > a > img")?.getAttribute("src").startsWith("/api/conversations/"),
			strips: strips.map((s) => [...s.querySelectorAll("span")].map((c) => c.textContent)),
			titles: [...strips[0].querySelectorAll("a")].map((a) => a.title),
			code: md.querySelector("code > a.image")?.textContent ?? "",
			plain: [...md.querySelectorAll(":scope > p")].map((p) => p.textContent).join("\n"),
			stripHeight: strips[0].getBoundingClientRect().height,
			border: parseFloat(getComputedStyle(strips[0].querySelector("img")).borderTopWidth),
			width: strips[0].querySelector("img").getBoundingClientRect().width,
		}
	})()`, &got)
	names := []string{"shot-1.png", "shot-2.png", "shot-3.png"}
	if got.Pre || len(got.Strips) != 2 || !slices.Equal(got.Strips[0], names) || !slices.Equal(got.Strips[1], names[:1]) || !slices.Equal(got.Titles, shots) {
		t.Fatalf("a code block of paths did not become thumbnails named by file: %+v", got)
	}
	if got.Code != shots[0] || !got.InlineImage || !strings.Contains(got.Plain, gone+" is gone") {
		t.Fatalf("paths in the text: %+v", got)
	}
	// Three screenshots sit side by side in one row, framed like the other pictures.
	if got.StripHeight > 200 || got.Width > 300 || got.Border != 1 {
		t.Fatalf("thumbnails are not compact: %+v", got)
	}

	caption := func() string {
		var s string
		p.eval(`document.querySelector("dialog.viewer[open] .caption")?.textContent ?? ""`, &s)
		return s
	}
	p.tap(answer + `.querySelectorAll(".images img")[1]`)
	p.until(`document.querySelector("dialog.viewer[open] img")?.naturalWidth`)
	if c := caption(); c != shots[1] {
		t.Fatalf("the viewer shows %q, want %q", c, shots[1])
	}
	for _, want := range []string{shots[2], shots[0]} {
		p.press("ArrowRight", 39, "")
		if c := caption(); c != want {
			t.Fatalf("after the right arrow the viewer shows %q, want %q", c, want)
		}
	}
	p.press("Escape", 27, "")
	p.until(`!document.querySelector("dialog.viewer")`)
	p.tap(answer + `.querySelector("code > a.image")`)
	p.until(`document.querySelector("dialog.viewer[open]")`)
	if c := caption(); c != shots[0] {
		t.Fatalf("a path in code opens %q, want %q", c, shots[0])
	}
}

// The card names only the session and its state; the tokens, cost, harness, model and last message are in the head.
func TestHeadTokensLeaveOutCacheReads(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-m", "opus", "-C", e.work, "ask a subagent")
	waitUsage(e, id, answerTokens+1100, opusAnswer+haikuAgent)
	p := e.openPage(1600, 900)
	tile := fmt.Sprintf(`document.querySelector('.sidebar .tile[data-chain=%q]')`, id)
	p.until(tile)
	var lines []string
	p.eval(tile+`.innerText.split("\n").filter(Boolean)`, &lines)
	if len(lines) < 2 || lines[0] != "Title: ask a subagent" || lines[1] != "Your turn" || strings.Contains(strings.Join(lines, " "), "tokens") {
		t.Errorf("card: %q, want the title and the state and no usage", lines)
	}
	p.until(tile + `.classList.contains("yours")`)
	var dot bool
	p.eval(`!!`+tile+`.querySelector(".state .dot") || getComputedStyle(`+tile+`.querySelector(".title"), "::before").content !== "none"`, &dot)
	if dot {
		t.Error("a blinking card also shows a dot by its state or its title")
	}
	p.shot("card")
	p.openSession(id)
	sel := fmt.Sprintf(`[...document.querySelectorAll('#panel-%s .conv-head .meta > span')].find((s) => s.textContent.includes("tokens"))`, id)
	p.until(sel)
	var head struct{ Text, Title, Meta string }
	p.eval(fmt.Sprintf(`(() => { const s = %s; return { text: s.textContent, title: s.title, meta: s.parentElement.textContent } })()`, sel), &head)
	if head.Text != "1.2k tokens · <$0.01" {
		t.Errorf("head: %q, want the tokens without the 990 cache reads", head.Text)
	}
	for _, part := range []string{"Claude Code · opus", "Last "} {
		if !strings.Contains(head.Meta, part) {
			t.Errorf("head lacks %q: %q", part, head.Meta)
		}
	}
	card := head
	for _, line := range []string{"1,160 tokens without cache reads", "New input 1,010", "Cache writes 0", "Output 150", "Cache reads 990, the context read again on each request", "Cost <$0.01 at API list prices"} {
		if !strings.Contains(card.Title, line) {
			t.Errorf("tooltip lacks %q:\n%s", line, card.Title)
		}
	}
}

const discussionTable = `## Przebieg dyskusji

| Kiedy | Kto | Co |
|---|---|---|
| 17.11 | Chi | Pyta Armanda, jak bardzo jesteśmy "committed" do tasky. Myślał, że to POC pod designy Dimy. Prosi o tech proposal i przegląd z góry, zanim Build zacznie od tego zależeć. |
| 17.11 | Armand | Pełny proposal to przesada: tasky to "agent + skill + tools", prompt i wstępnie wypełniona lista zadań. Osobna definicja agenta to hack pod flagi, do usunięcia. |
| 19.11 | Loughlin | Tasky zaraz będzie core produktem, więc prosi o dwie rzeczy: dyskusję techniczną (strona w Notion + tablica) i plan komunikacji. |
| 19.11 | Miranda | Przy podmianie thready na tasky u klientów chce tej samej komunikacji co poprzednio, bo to druga zmiana UI w kilka tygodni. |

| Session | Harness | Model | Started | Turns | Input | Output | Cache reads | Cost | Directory |
|---|---|---|---|---|---|---|---|---|---|
| a1b2c3d4 | Claude Code | opus-4.5 | 2026-11-24 09:12 | 42 | 1,204,331 | 88,120 | 9,812,004 | $41.20 | /Users/someone/repos/conduct-monorepo |
| e5f6a7b8 | Codex | gpt-5.5 | 2026-11-25 14:03 | 7 | 120,553 | 9,431 | 802,113 | $3.05 | /Users/someone/repos/kk |
`

// tableLayout reads how the tables of the assistant's messages in a part of the page are laid out: the words that a line
// break cuts in two, the cells of the first two columns that take more than one line, and whether the wide table or the
// feed scrolls sideways.
func (p *page) tableLayout(part string) (got struct {
	Broken, Wrapped   []string
	Scrolls, Overflow bool
}) {
	p.t.Helper()
	p.eval(fmt.Sprintf(`(() => {
		const part = document.querySelector(%q)
		const lines = (r) => new Set([...r.getClientRects()].map((x) => Math.round(x.top))).size
		const broken = [], wrapped = []
		const tables = [...part.querySelectorAll(".msg.assistant .md table")]
		for (const table of tables) for (const cell of table.querySelectorAll("th, td")) {
			const tops = new Set()
			const walk = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT)
			for (let n; (n = walk.nextNode()); ) for (const m of n.data.matchAll(/\S+/g)) {
				const r = document.createRange()
				r.setStart(n, m.index)
				r.setEnd(n, m.index + m[0].length)
				if (lines(r) > 1) broken.push(m[0])
				tops.add(Math.round(r.getBoundingClientRect().top))
			}
			if (cell.cellIndex < 2 && tops.size > 1) wrapped.push(cell.textContent.trim())
		}
		const wide = tables.find((t) => t.querySelectorAll("th").length > 3)
		const feed = part.querySelector(".feed")
		return { broken, wrapped, scrolls: wide.scrollWidth > wide.clientWidth, overflow: feed.scrollWidth > feed.clientWidth }
	})()`, part), &got)
	return got
}

func TestMarkdownTables(t *testing.T) {
	e := newCoordinatorEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, discussionTable)
	e.waitFor("answer", id, turnEnded)
	e.startKonduktor(e.work, discussionTable)

	p := e.openPage(1600, 900)
	p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs > div")].find((d) => d.title.startsWith(%q))`, e.work))
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	for _, part := range []string{".panels", ".side-panel"} {
		p.until(fmt.Sprintf(`document.querySelectorAll("%s .msg.assistant .md table").length === 2`, part))
	}
	for _, size := range []struct {
		name  string
		width int
	}{{"wide", 1600}, {"narrow", 1200}} {
		p.resize(size.width, 900)
		p.eval(`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))`, nil)
		p.shot("tables-" + size.name)
		for _, part := range []string{".panels", ".side-panel"} {
			got := p.tableLayout(part)
			if len(got.Broken) > 0 || len(got.Wrapped) > 0 || !got.Scrolls || got.Overflow {
				t.Errorf("%s %s: %+v, want no broken words, short columns on one line and the wide table scrolling inside the message", size.name, part, got)
			}
		}
	}

	// The second column of the discussion in the chat, dragged by the handle on its header's right border.
	p.resize(1600, 900)
	const head = `document.querySelector(".panels .msg.assistant .md table th:nth-child(2)")`
	width := func() (w float64) {
		t.Helper()
		p.eval(head+`.getBoundingClientRect().width`, &w)
		return w
	}
	mouse := func(kind string, x, y float64, clicks int) {
		t.Helper()
		p.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": clicks})
	}
	handle := func() (at struct{ X, Y float64 }) {
		t.Helper()
		p.eval(`(() => { const r = `+head+`.querySelector(".col-resize").getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`, &at)
		return at
	}
	dragBy := func(dx float64) {
		t.Helper()
		at := handle()
		mouse("mousePressed", at.X, at.Y, 1)
		mouse("mouseMoved", at.X+dx/2, at.Y, 0)
		mouse("mouseMoved", at.X+dx, at.Y, 0)
		mouse("mouseReleased", at.X+dx, at.Y, 1)
	}
	auto := width()
	p.eval(head+`.scrollIntoView({ block: "center" })`, nil)
	dragBy(80)
	if got := width(); math.Abs(got-(auto+80)) > 1 {
		t.Fatalf("dragged 80px wider: %.0f, want %.0f", got, auto+80)
	}
	p.shot("tables-resized")
	e.mustKK("send", id, "one more message")
	p.until(`document.querySelectorAll(".panels .msg.assistant").length === 2`)
	if got := width(); math.Abs(got-(auto+80)) > 1 {
		t.Errorf("after the next message: %.0f, want %.0f", got, auto+80)
	}
	dragBy(-500)
	if got := width(); got != 48 {
		t.Errorf("dragged far left: %.0f, want the minimum of 48", got)
	}
	at := handle()
	mouse("mousePressed", at.X, at.Y, 1)
	mouse("mouseReleased", at.X, at.Y, 1)
	mouse("mousePressed", at.X, at.Y, 2)
	mouse("mouseReleased", at.X, at.Y, 2)
	if got := width(); got != auto {
		t.Errorf("after a double click: %.0f, want the automatic %.0f", got, auto)
	}
}

// TestSendingKeepsTheScrollPosition sends in every way from a chat scrolled up to an earlier message, in a session and in
// the konduktor panel: the feed must not move by a pixel, also while the message and the answer arrive. From the bottom,
// the feed keeps following the answer.
func TestSendingKeepsTheScrollPosition(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	skill := filepath.Join(filepath.Dir(e.home), ".claude/skills/alpha")
	os.MkdirAll(skill, 0o755)
	os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: alpha\ndescription: A skill\n---\nbody\n"), 0o644)
	var lines []string
	for i := range 80 {
		lines = append(lines, fmt.Sprintf("Line %d of an earlier message.", i))
	}
	long := strings.Join(lines, "\n\n")
	id := e.mustKK("new", "claude", "-C", e.work, long)
	e.waitFor("answer", id, turnEnded)
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	e.mustKK("send", coordinatorID, long)
	e.waitFor("konduktor answer", coordinatorID, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: "+long) })

	p := e.openPage(1600, 900)
	p.openSession(id)
	for _, panel := range []struct{ name, root string }{
		{"session", fmt.Sprintf(`document.getElementById("panel-%s")`, id)},
		{"konduktor", `document.querySelector(".side-panel .conversation")`},
	} {
		feed := panel.root + `.querySelector(".feed")`
		area := panel.root + `.querySelector(".composer textarea")`
		if panel.name == "konduktor" {
			p.pickKonduktor("main")
		}
		p.until(feed + `?.scrollHeight > 3 * ` + feed + `?.clientHeight`)
		typeText := func(text string) {
			t.Helper()
			p.eval(area+".focus()", nil)
			p.call("Input.insertText", map[string]any{"text": text})
		}
		sends := []struct {
			name, echo string
			send       func()
		}{
			{"the Send button", "echo: by button", func() {
				typeText("by button")
				p.tap(panel.root + `.querySelector(".composer button.primary")`)
			}},
			{"the Enter key", "echo: by key", func() {
				typeText("by key")
				p.press("Enter", 13, "\r")
			}},
			{"an attachment", "echo: with a file", func() {
				typeText("with a file")
				p.eval(area+`.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: (() => {
					const d = new DataTransfer(); d.items.add(new File(["notes"], "notes.txt", { type: "text/plain" })); return d })() }))`, nil)
				p.until(panel.root + `.querySelector(".composer .attachments li") && !` + panel.root + `.querySelector(".composer button.primary").disabled`)
				p.press("Enter", 13, "\r")
			}},
			{"a slash command", "echo: /alpha now", func() {
				typeText("/alph")
				p.until(panel.root + `.querySelector(".composer .suggest li")`)
				p.press("Enter", 13, "\r")
				p.until(area + `.value === "/alpha "`)
				typeText("now")
				p.press("Enter", 13, "\r")
			}},
		}
		// The feed follows new messages by what its last scroll event saw, so each scroll waits for its event.
		scroll := func(top string) {
			t.Helper()
			p.eval(fmt.Sprintf(`(() => { const f = %s; window.scrolled = false; f.addEventListener("scroll", () => (window.scrolled = true), { once: true }); f.scrollTop = %s })()`, feed, top), nil)
			p.until(`window.scrolled`)
		}
		answered := func(echo string) {
			t.Helper()
			p.until(fmt.Sprintf(`[...%s.querySelectorAll(".msg.assistant")].some((m) => m.textContent.includes(%q)) && !%s.querySelector(".busy, .msg.sending")`, feed, echo, feed))
		}
		for i, s := range sends {
			at := 200 + 100*i
			scroll(fmt.Sprint(at))
			p.until(fmt.Sprintf(`%s.scrollTop === %d`, feed, at))
			p.eval(fmt.Sprintf(`(() => {
				const f = %s, seen = window.seen = [f.scrollTop]
				const tick = () => { seen.push(f.scrollTop); window.frame = requestAnimationFrame(tick) }
				tick()
				f.addEventListener("scroll", () => seen.push(f.scrollTop))
			})()`, feed), nil)
			s.send()
			answered(s.echo)
			var seen []float64
			p.eval(`cancelAnimationFrame(window.frame), window.seen`, &seen)
			for _, top := range seen {
				if top != float64(at) {
					t.Errorf("%s, sent with %s: the feed moved from %d to %v", panel.name, s.name, at, top)
					break
				}
			}
		}
		scroll(feed + ".scrollHeight")
		typeText("at the bottom")
		p.press("Enter", 13, "\r")
		answered("echo: at the bottom")
		p.until(fmt.Sprintf(`(() => { const f = %s; return f.scrollHeight - f.scrollTop - f.clientHeight <= 1 })()`, feed))
	}
}

func TestResumeEarlierSessionFromItsTile(t *testing.T) {
	e := newEnv(t)
	project := filepath.Join(filepath.Dir(e.home), ".claude", "projects", "-work")
	os.MkdirAll(project, 0o755)
	write := func(id, title string, messages int) string {
		var b strings.Builder
		for i := range messages / 2 {
			fmt.Fprintf(&b, `{"type":"user","timestamp":"2026-11-20T10:00:00Z","cwd":%q,"message":{"content":"question %d"}}`+"\n", e.work, i)
			fmt.Fprintf(&b, `{"type":"assistant","timestamp":"2026-11-20T10:30:00Z","message":{"content":[{"type":"text","text":"answer %d"}]}}`+"\n", i)
		}
		fmt.Fprintf(&b, `{"type":"ai-title","aiTitle":%q}`+"\n", title)
		path := filepath.Join(project, id+".jsonl")
		os.WriteFile(path, []byte(b.String()), 0o644)
		return path
	}
	large, gone, typed := "11111111-2222-4333-8444-000000000001", "11111111-2222-4333-8444-000000000002", "11111111-2222-4333-8444-000000000003"
	write(large, "Large session", 800)
	missing := write(gone, "Gone session", 2)
	write(typed, "Typed session", 2)

	p := e.openPage(1600, 1100)
	tile := func(title string) string {
		return fmt.Sprintf(`[...document.querySelectorAll(".past .tile")].find((t) => t.querySelector(".title").textContent === %q)`, title)
	}
	button := func(title string) string {
		return tile(title) + `?.querySelector("button")`
	}
	open := func() {
		t.Helper()
		p.click(`document.querySelector(".sidebar-head > button")`)
		p.until(`document.querySelectorAll(".past .tile").length >= 1`)
	}
	resumed := func(session string) {
		t.Helper()
		p.until(`!document.querySelector(".new-session")`)
		var id string
		for _, c := range e.list() {
			if c.Session == session {
				id = c.ID
			}
		}
		if id == "" {
			t.Fatalf("session %s was not resumed", session)
		}
		p.until(fmt.Sprintf(`document.querySelector(".sidebar .tile[data-chain='%s']") && location.hash.includes(%q)`, id, id))
	}
	hold := func() {
		p.eval(`(() => {
			window.release = null
			const fetch = window.held ??= window.fetch
			window.fetch = (url, opts) => url === "/api/conversations" && opts?.method === "POST" ? new Promise((r) => (window.release = r)).then(() => fetch(url, opts)) : fetch(url, opts)
		})()`, nil)
	}
	working := func(title string) {
		t.Helper()
		p.until(`window.release`)
		var got struct {
			On       bool
			Disabled bool
			Label    string
		}
		p.eval(fmt.Sprintf(`(() => { const t = %s, b = t?.querySelector("button"); return { on: !!t?.classList.contains("on"), disabled: !!b?.disabled, label: b?.getAttribute("aria-label") } })()`, tile(title)), &got)
		if !got.On || !got.Disabled || got.Label != "Resuming" {
			t.Errorf("%s while the request runs: %+v", title, got)
		}
		p.shot("resuming " + title)
		p.eval(`window.release()`, nil)
	}

	// A session that is gone by the time of the click says so and keeps the window open.
	open()
	p.tap(tile("Gone session"))
	os.Remove(missing)
	p.tap(button("Gone session"))
	p.until(`document.getElementById("flash")?.textContent.includes("no claude session")`)
	var still bool
	p.eval(`!!(`+tile("Gone session")+`?.classList.contains("on") && document.querySelector(".new-session"))`, &still)
	if !still {
		t.Errorf("a failed resume closed the window or cleared the selection")
	}
	p.shot("resume failed")
	p.click(`[...document.querySelectorAll(".new-session button")].find((b) => b.getAttribute("aria-label") === "Cancel")`)

	// A mouse click on the button of a large session resumes it.
	open()
	hold()
	p.tap(tile("Large session"))
	p.tap(button("Large session"))
	working("Large session")
	resumed(large)
	p.shot("resumed")

	// Enter on the button does the same.
	open()
	hold()
	p.tap(tile("Typed session"))
	p.eval(button("Typed session")+`.focus()`, nil)
	p.press("Enter", 13, "\r")
	working("Typed session")
	resumed(typed)
}

// A page that outlives a restart of the server loads again when the server brings a new build, with its drafts, but not while
// a field is being edited, and only once for a build.
func TestPageReloadsOnNewBuild(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	p := e.openPage(1600, 900)
	p.openSession(id)
	p.until(`document.querySelector(".panels textarea")`)
	p.eval(`window.loaded = 1`, nil)
	loaded := func() bool {
		var ok bool
		p.eval(`window.loaded === 1`, &ok)
		return ok
	}
	restart := func() {
		t.Helper()
		var since float64
		p.eval(`performance.now()`, &since)
		e.stop()
		e.start()
		p.until(fmt.Sprintf(`performance.getEntriesByType("resource").some((r) => new URL(r.name).pathname === "/api/conversations" && r.startTime > %f)`, since))
		time.Sleep(300 * time.Millisecond)
	}
	oldBuild := `document.querySelector("meta[name=kk-build]").setAttribute("content", "old")`
	setText := func(text string) {
		p.eval(fmt.Sprintf(`(() => { const a = document.querySelector(".panels textarea"); a.value = %q; a.dispatchEvent(new Event("input", { bubbles: true })) })()`, text), nil)
	}

	restart()
	if !loaded() {
		t.Fatal("the page loaded again after a restart with the same build")
	}

	p.eval(oldBuild, nil)
	p.eval(`document.querySelector(".panels textarea").focus()`, nil)
	setText("unsent")
	restart()
	time.Sleep(300 * time.Millisecond)
	if !loaded() {
		t.Fatal("the page loaded again while a field was being edited")
	}
	p.eval(`document.querySelector(".panels textarea").blur()`, nil)
	p.until(`window.loaded === undefined && document.querySelector(".panels textarea")?.value === "unsent"`)

	p.eval(`window.loaded = 1`, nil)
	p.eval(oldBuild, nil)
	restart()
	if !loaded() {
		t.Fatal("the page loaded again for a build it already loaded")
	}
}

// What is written into a field and not sent is there again after its chat was closed, the page loaded again and kk
// restarted, with its files, until it is sent.
func TestDraftsSurvive(t *testing.T) {
	e := newEnv(t)
	a := e.mustKK("new", "claude", "-C", e.work, "first")
	b := e.mustKK("new", "claude", "-C", e.work, "second")
	e.waitFor("first answer", a, turnEnded)
	e.waitFor("second answer", b, turnEnded)
	p := e.openPage(1600, 900)
	box := fmt.Sprintf(`document.querySelector("#panel-%s .composer textarea")`, a)
	write := func(el, text string) {
		t.Helper()
		p.until(el)
		p.eval(fmt.Sprintf(`(() => { const a = %s; a.value = %q; a.dispatchEvent(new Event("input", { bubbles: true })) })()`, el, text), nil)
	}
	saved := func(text string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			data, _ := os.ReadFile(filepath.Join(e.home, "drafts.yaml"))
			if strings.Contains(string(data), text) {
				return
			}
		}
		t.Fatalf("the draft %q was not saved", text)
	}
	reload := func() {
		t.Helper()
		p.eval(`window.loaded = 1`, nil)
		p.call("Page.reload", nil)
		p.until(`window.loaded === undefined && document.querySelector(".tile")`)
	}

	p.openSession(a)
	write(box, "half a thought")
	p.eval(fmt.Sprintf(`document.querySelector("#panel-%s").dispatchEvent(new DragEvent("drop", { bubbles: true, dataTransfer: (() => { const d = new DataTransfer(); d.items.add(new File(["notes"], "notes.txt")); return d })() }))`, a), nil)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s .attachments li")`, a))
	p.openSession(b)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s .composer textarea") && !%s`, b, box))
	p.openSession(a)
	p.until(box + `?.value === "half a thought"`)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s .attachments a")?.title === "notes.txt"`, a))
	saved("notes.txt")

	reload()
	p.until(box + `?.value === "half a thought"`)
	e.stop()
	e.start()
	reload()
	p.until(box + `?.value === "half a thought"`)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s .attachments a")?.title === "notes.txt"`, a))

	p.click(fmt.Sprintf(`document.querySelector("#panel-%s .composer button.primary")`, a))
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(e.home, "drafts.yaml"))
		if !strings.Contains(string(data), "half a thought") && strings.Contains(e.mustKK("show", a), "half a thought") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the draft was not sent, or is still kept: %s", data)
		}
	}
	reload()
	p.until(box + `?.value === ""`)

	prompt := `document.querySelector(".new-session textarea")`
	p.click(`document.querySelector(".sidebar-head > button")`)
	write(prompt, "a new task")
	p.eval(`document.querySelector(".overlay").dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }))`, nil)
	p.until(`!` + prompt)
	p.click(`document.querySelector(".sidebar-head > button")`)
	p.until(prompt + `?.value === "a new task"`)
	saved("a new task")
	reload()
	p.click(`document.querySelector(".sidebar-head > button")`)
	p.until(prompt + `?.value === "a new task"`)
}

// The prompt of the Queue tab, with nothing waiting, keeps its text across views and reloads.
func TestQueuePromptSurvives(t *testing.T) {
	e := newEnv(t)
	p := e.openPage(1600, 900)
	view := func(name string) {
		t.Helper()
		p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.views .tab")].find((a) => a.textContent.trim() === %q)`, name))
	}
	box := `document.querySelector(".queue-idle textarea")`
	view("Queue")
	p.until(box)
	p.eval(`(() => { const a = `+box+`; Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(a, "next idea"); a.dispatchEvent(new Event("input", { bubbles: true })) })()`, nil)
	view("Agents")
	p.until(`!` + box)
	view("Queue")
	p.until(box + `?.value === "next idea"`)
	time.Sleep(time.Second)
	p.eval(`window.loaded = 1`, nil)
	p.call("Page.reload", nil)
	p.until(`window.loaded === undefined && document.querySelector("nav.views")`)
	view("Queue")
	p.until(box + `?.value === "next idea"`)
}

func TestStarredSessions(t *testing.T) {
	e := newEnv(t)
	long := "Investigate why the nightly pipeline fails on the main branch only and fix the flaky integration tests for good"
	starred := e.mustKK("new", "codex", "-C", e.work, long)
	plain := e.mustKK("new", "codex", "-C", e.work, "Short one")
	e.waitFor("answer", starred, turnEnded)
	e.waitFor("answer", plain, turnEnded)
	followUp := e.mustKK("new", "codex", "-C", e.work, "Follow-up")
	p := e.openPage(1600, 900)
	card := func(view, id string) string {
		return fmt.Sprintf(`document.querySelector("%s .tile[data-chain='%s']")`, view, id)
	}
	star := func(view, id string) string { return card(view, id) + `.querySelector(".star")` }
	shown := func(view string, ids ...string) {
		t.Helper()
		want := strings.Join(slices.Sorted(slices.Values(ids)), ",")
		list := fmt.Sprintf(`[...document.querySelectorAll("%s .tile")].map((t) => t.dataset.chain).sort().join()`, view)
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			var got string
			p.eval(list, &got)
			if got == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s shows %s, want %s", view, got, want)
			}
		}
	}
	type box struct{ Width, Height float64 }
	size := func(id string) (b box) {
		p.eval(fmt.Sprintf(`(() => { const r = %s.getBoundingClientRect(); return { width: r.width, height: r.height } })()`, card(".sidebar", id)), &b)
		return
	}

	shown(".sidebar", starred, plain, followUp)
	before := size(starred)
	p.tap(star(".sidebar", starred))
	p.until(star(".sidebar", starred) + `.classList.contains("on")`)
	if after := size(starred); after != before {
		t.Errorf("the card changed size when starred: %+v, then %+v", before, after)
	}
	var opened string
	p.eval(`location.hash + [...document.querySelectorAll(".panels .conversation:not(.placeholder)")].map((c) => c.id).join()`, &opened)
	if strings.Contains(opened, starred) {
		t.Errorf("starring opened the session: %q", opened)
	}
	e.waitFor("star saved", starred, func(c convView) bool { return c.Starred })
	p.tap(star(".sidebar", followUp))
	e.waitFor("follow-up star saved", followUp, func(c convView) bool { return c.Starred })

	// The star sits at the card's inner edge, centered on the first line of the title, and the long title still takes two lines.
	var got struct{ Edge, Middle, Gap, Lines float64 }
	p.eval(fmt.Sprintf(`(() => {
		const tile = %s, title = tile.querySelector(".title"), icon = tile.querySelector(".star .icon")
		const t = title.getBoundingClientRect(), i = icon.getBoundingClientRect(), s = getComputedStyle(tile), line = parseFloat(getComputedStyle(title).lineHeight)
		return { edge: tile.getBoundingClientRect().right - parseFloat(s.paddingRight) - parseFloat(s.borderRightWidth) - i.right,
			middle: i.top + i.height / 2 - (t.top + line / 2), gap: i.left - t.right, lines: t.height / line }
	})()`, card(".sidebar", starred)), &got)
	if math.Abs(got.Edge) > 0.5 || math.Abs(got.Middle) > 1 || got.Gap < 6 || math.Abs(got.Lines-2) > 0.05 {
		t.Errorf("star of a long title is out of place: %+v", got)
	}
	var colors []string
	p.eval(fmt.Sprintf(`[%s, %s].map((s) => getComputedStyle(s).color)`, star(".sidebar", starred), star(".sidebar", plain)), &colors)
	if colors[0] == colors[1] {
		t.Errorf("starred and plain stars share the color %s", colors[0])
	}
	p.shot("star panel")

	filter := `[...document.querySelectorAll(".sidebar .filters button")].find((b) => b.getAttribute("aria-label") === "Starred")`
	p.click(filter)
	shown(".sidebar", starred, followUp)
	p.shot("star filter")
	// The filter combines with the state filter, as the other filters do.
	e.mustKK("stop", followUp)
	e.waitFor("the follow-up exited", followUp, func(c convView) bool { return c.Status == statusExited })
	p.eval(`localStorage.setItem("kk.filter", JSON.stringify({ states: ["Exited"], starred: true }))`, nil)
	p.call("Page.reload", nil)
	shown(".sidebar", followUp)
	p.eval(`localStorage.setItem("kk.filter", JSON.stringify({ states: [], starred: true }))`, nil)
	p.call("Page.reload", nil)
	shown(".sidebar", starred, followUp)

	p.tap(star(".sidebar", followUp))
	shown(".sidebar", starred)
	if e.conv(followUp).Starred {
		t.Error("the card did not remove the star")
	}
	p.click(`[...document.querySelectorAll(".sidebar .filters button")].find((b) => b.textContent === "Clear")`)
	shown(".sidebar", starred, plain, followUp)

	p.openSession(plain)
	head := fmt.Sprintf(`document.querySelector("#panel-%s .conv-head .star")`, plain)
	p.tap(head)
	e.waitFor("header star saved", plain, func(c convView) bool { return c.Starred })
	p.until(head + `.classList.contains("on") && ` + star(".sidebar", plain) + `.classList.contains("on")`)
	p.shot("star header")
	p.call("Page.reload", nil)
	p.until(head + `?.classList.contains("on")`)
}

// TestSessionBadges has the konduktor name sessions as links to session:<id> in a sentence, a list, a table, code and for an
// id nobody knows. Each known one shows the session's current title in a badge that keeps the line height and opens the
// session, with its card highlighted and scrolled into view.
func TestSessionBadges(t *testing.T) {
	e := newCoordinatorEnv(t)
	var ids []string
	for i := range 8 {
		ids = append(ids, e.mustKK("new", "claude", "-C", e.work, fmt.Sprintf("task number %d", i)))
	}
	for _, id := range ids {
		e.waitFor("answer", id, turnEnded)
	}
	first, long := ids[0], ids[1]
	e.mustKK("send", long, "/rename", "Investigate why the nightly pipeline fails on the main branch only and fix the flaky tests")
	e.waitFor("long title", long, func(c convView) bool { return strings.HasPrefix(c.Title, "Investigate") })
	var list strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&list, "- [Task](session:%s) is idle\n", id)
	}
	e.startKonduktor(e.work, fmt.Sprintf("Done in [Task zero](session:%[1]s), merged today.\n\n%[2]s\n| Session | State |\n|---|---|\n| [Task](session:%[1]s) | idle |\n| Plain | idle |\n\nNot `[Task](session:%[1]s)` in code, and closed: [Gone](session:deadbeef).\n\n```\n[Task](session:%[1]s)\n```\n", first, list.String()))

	p := e.openPage(1600, 900)
	p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs > div")].find((d) => d.title.startsWith(%q))`, e.work))
	const md = `document.querySelector(".side-panel .msg.assistant .md")`
	p.until(md + `?.querySelectorAll("button.session-ref").length === 10`)
	var got struct {
		Sentence, Code, Block, Unknown, UnknownTag string
		Truncated                                  bool
		Lines                                      []float64
		Baselines                                  []float64
	}
	p.eval(`(() => {
		const md = `+md+`, line = parseFloat(getComputedStyle(md).lineHeight)
		const p = md.querySelector("p"), li = md.querySelector("li"), rows = md.querySelectorAll("tbody tr")
		const bdi = md.querySelector(".session-ref[title^='Investigate'] bdi")
		// An empty inline block sits on the baseline of its line: one in the text, one in a badge.
		const mark = (parent, before) => { const m = document.createElement("span"); m.style.cssText = "display:inline-block;width:0;height:0"; parent.insertBefore(m, before); return m }
		const baselines = [p, li, rows[0].cells[0]].map((box) => {
			const slot = box.querySelector("[data-session]"), a = mark(box, slot), b = mark(slot.querySelector("bdi"), null)
			const d = b.getBoundingClientRect().top - a.getBoundingClientRect().top
			a.remove(); b.remove()
			return d
		})
		const unknown = md.querySelector(".session-ref.unknown")
		return {
			sentence: p.textContent, code: md.querySelector("p code").textContent, block: md.querySelector("pre code").textContent.trim(),
			unknown: unknown.textContent, unknownTag: unknown.tagName, truncated: bdi.scrollWidth > bdi.clientWidth,
			lines: [p.getBoundingClientRect().height / line, li.getBoundingClientRect().height / line, rows[0].getBoundingClientRect().height - rows[1].getBoundingClientRect().height],
			baselines,
		}
	})()`, &got)
	if got.Sentence != "echo: Done in Title: task number 0, merged today." || got.Code != fmt.Sprintf("[Task](session:%s)", first) || got.Block != got.Code {
		t.Errorf("badge text or code: %+v", got)
	}
	if got.Unknown != "deadbeef" || got.UnknownTag != "SPAN" || !got.Truncated {
		t.Errorf("unknown id or long title: %+v", got)
	}
	if math.Abs(got.Lines[0]-1) > 0.01 || math.Abs(got.Lines[1]-1) > 0.01 || math.Abs(got.Lines[2]) > 0.5 {
		t.Errorf("a badge changes the line height: %v (lines of the sentence and the list item, row height difference)", got.Lines)
	}
	for i, d := range got.Baselines {
		if math.Abs(d) > 1 {
			t.Errorf("badge %d sits %.1fpx off the baseline", i, d)
		}
	}
	p.eval(md+`.scrollIntoView()`, nil)
	p.shot("badges-sentence")
	p.eval(md+`.querySelector("table").scrollIntoView()`, nil)
	p.shot("badges-list")

	e.mustKK("send", first, "/rename", "Billing export")
	p.until(md + `.querySelector("p .session-ref").textContent === "Billing export"`)

	// The cards are short enough for all eight to fit a tall window.
	p.resize(1600, 500)
	p.eval(`document.querySelector(".sidebar .groups").scrollTop = 1e6`, nil)
	var hidden string
	p.eval(`(() => {
		const box = document.querySelector(".sidebar .groups").getBoundingClientRect()
		return [...document.querySelectorAll(".sidebar .tile")].find((t) => t.getBoundingClientRect().bottom <= box.top)?.dataset.chain ?? ""
	})()`, &hidden)
	if hidden == "" {
		t.Fatal("no card is scrolled out of the sidebar")
	}
	p.click(fmt.Sprintf(md+`.querySelector("li:nth-child(%d) .session-ref")`, slices.Index(ids, hidden)+1))
	card := fmt.Sprintf(`document.querySelector(".sidebar .tile[data-chain='%s']")`, hidden)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s:not(.placeholder)") && %s.classList.contains("on")`, hidden, card))
	p.until(`(() => { const r = ` + card + `.getBoundingClientRect(), box = document.querySelector(".sidebar .groups").getBoundingClientRect(); return r.top >= box.top - 0.5 && r.bottom <= box.bottom + 0.5 })()`)
	p.shot("badges-opened")
}

// TestRenameInHeader renames a session by clicking its title in the header. The field takes the title's place without moving
// it, Enter and a click elsewhere save, Escape keeps the title, and an empty title brings back the automatic one.
func TestRenameInHeader(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "plan the refactor")
	other := e.mustKK("new", "claude", "-C", e.work, "something else")
	e.waitFor("automatic title", id, func(c convView) bool { return turnEnded(c) && c.Title == "Title: plan the refactor" })
	e.waitFor("answer", other, turnEnded)
	p := e.openPage(1400, 800)
	p.openSession(id)
	head := fmt.Sprintf(`document.querySelector("#panel-%s .conv-head h1")`, id)
	input := head + `.querySelector("input")`
	card := fmt.Sprintf(`document.querySelector(".sidebar .tile[data-chain='%s'] .title")`, id)
	type box struct{ Left, Top, Width, Height, Size, Text float64 }
	measure := func() (b box) {
		p.eval(`(() => {
			const h = `+head+`, r = h.getBoundingClientRect(), f = h.querySelector("input") ?? h
			const range = document.createRange(); range.selectNodeContents(f.tagName === "INPUT" ? h : f)
			return { left: r.left, top: r.top, width: r.width, height: r.height, size: parseFloat(getComputedStyle(f).fontSize), text: f.tagName === "INPUT" ? 0 : range.getBoundingClientRect().height }
		})()`, &b)
		return
	}
	edit := func() {
		t.Helper()
		p.tap(head)
		p.until(`document.activeElement === ` + input)
	}
	typeText := func(text string) {
		p.call("Input.insertText", map[string]any{"text": text})
	}
	p.until(head + `?.textContent === "Title: plan the refactor"`)
	rest := measure()
	p.shot("title-at-rest")

	edit()
	var sel struct{ Start, End, Length int }
	p.eval(`(() => { const i = `+input+`; return { start: i.selectionStart, end: i.selectionEnd, length: i.value.length } })()`, &sel)
	if sel.Start != 0 || sel.End != sel.Length || sel.Length != len("Title: plan the refactor") {
		t.Errorf("the title is not selected in the field: %+v", sel)
	}
	if editing := measure(); editing.Left != rest.Left || editing.Top != rest.Top || editing.Width != rest.Width || editing.Height != rest.Height || editing.Size != rest.Size {
		t.Errorf("the header moved when the title turned into a field: %+v, then %+v", rest, editing)
	}
	var font [2]string
	p.eval(`[getComputedStyle(`+input+`).font, getComputedStyle(`+head+`).font]`, &font)
	if font[0] != font[1] {
		t.Errorf("the field's font %q differs from the title's %q", font[0], font[1])
	}
	p.shot("title-editing")

	typeText("Discarded")
	p.press("Escape", 27, "")
	p.until(head + `.textContent === "Title: plan the refactor" && !` + input)
	if c := e.conv(id); c.Title != "Title: plan the refactor" {
		t.Fatalf("Escape saved the title: %q", c.Title)
	}

	edit()
	typeText("Tasky refactor")
	p.press("Enter", 13, "\r")
	p.until(head + `.textContent === "Tasky refactor" && ` + card + `.textContent === "Tasky refactor"`)
	e.waitFor("saved title", id, func(c convView) bool { return c.Title == "Tasky refactor" })
	if after := measure(); after != rest {
		t.Errorf("the header changed size after the rename: %+v, then %+v", rest, after)
	}
	p.shot("title-renamed")

	// The session changes while its title is being typed, which draws the header again: the field keeps what was typed.
	edit()
	typeText("Tasky refactor, part two")
	e.request("PUT", "/api/conversations/"+id+"/star", nil)
	p.until(fmt.Sprintf(`document.querySelector(".sidebar .tile[data-chain='%s'] .star.on")`, id))
	var typed string
	p.eval(input+`.value`, &typed)
	if typed != "Tasky refactor, part two" {
		t.Errorf("the field holds %q after the session changed", typed)
	}
	p.tap(fmt.Sprintf(`document.querySelector("#panel-%s .feed")`, id))
	e.waitFor("title saved on blur", id, func(c convView) bool { return c.Title == "Tasky refactor, part two" })
	p.call("Page.reload", nil)
	p.until(head + `?.textContent === "Tasky refactor, part two"`)

	edit()
	p.press("Backspace", 8, "")
	p.press("Enter", 13, "\r")
	e.waitFor("automatic title back", id, func(c convView) bool { return c.Title == "Title: plan the refactor" })
	p.until(head + `.textContent === "Title: plan the refactor" && ` + card + `.textContent === "Title: plan the refactor"`)
	if c := e.conv(other); c.Title != "Title: something else" {
		t.Errorf("another session changed its title: %q", c.Title)
	}
}

// TestTaskListCheckboxes ticks the task lists of an answer in a session and in the konduktor panel. Nothing reaches the
// agent; the ticks stay through new messages and a reload, each panel keeps its own.
func TestTaskListCheckboxes(t *testing.T) {
	const tasks = "Plan:\n\n- [ ] Write the test\n- [x] Read the code\n- [ ] Ship it"
	e := newCoordinatorEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, tasks)
	e.waitFor("answer", id, turnEnded)
	e.startKonduktor(e.work, tasks)

	p := e.openPage(1400, 800)
	p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs > div")].find((d) => d.title.startsWith(%q))`, e.work))
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	boxes := func(part string) string {
		return fmt.Sprintf(`[...document.querySelectorAll("%s .msg.assistant .md li > input[type=checkbox]")]`, part)
	}
	for _, part := range []string{".panels", ".side-panel"} {
		p.until(boxes(part) + `.length === 3`)
	}
	ticks := func(part string) (got []bool) {
		t.Helper()
		p.eval(boxes(part)+`.map((b) => b.checked)`, &got)
		return got
	}
	expect := func(when, part string, want ...bool) {
		t.Helper()
		if got := ticks(part); !slices.Equal(got, want) {
			t.Errorf("%s, %s: ticks %v, want %v", when, part, got, want)
		}
	}
	clickBox := func(part string, n, clicks int) {
		t.Helper()
		var at struct{ X, Y float64 }
		p.eval(fmt.Sprintf(`(() => { const b = %s[%d]; b.scrollIntoView({ block: "center" }); const r = b.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`, boxes(part), n), &at)
		for i := 1; i <= clicks; i++ {
			p.call("Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": at.X, "y": at.Y, "button": "left", "buttons": 1, "clickCount": i})
			p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": at.X, "y": at.Y, "button": "left", "clickCount": i})
		}
	}
	// A background tab of headless Chrome holds the messages at the start of their fade-in, so the screenshots stop it.
	still := func() {
		p.eval(`document.head.insertAdjacentHTML("beforeend", "<style>* { animation: none !important; }</style>")`, nil)
	}
	expect("at first", ".panels", false, true, false)
	var look struct{ Cursor, Disabled string }
	p.eval(`(() => { const b = `+boxes(".panels")+`[0]; return { cursor: getComputedStyle(b).cursor, disabled: String(b.disabled) } })()`, &look)
	if look.Cursor != "pointer" || look.Disabled != "false" {
		t.Errorf("checkbox %+v, want an enabled box with a pointer cursor", look)
	}
	still()
	p.shot("tasks-unchecked")

	clickBox(".panels", 0, 1)
	clickBox(".panels", 1, 1)
	clickBox(".panels", 2, 3)
	expect("after the clicks", ".panels", true, false, true)
	var selected struct {
		Text  string
		Quote bool
	}
	p.eval(`({ text: getSelection().toString(), quote: !!document.querySelector(".quote-bar") })`, &selected)
	if selected.Text != "" || selected.Quote {
		t.Errorf("clicking the checkboxes selected text: %+v", selected)
	}
	clickBox(".side-panel", 2, 1)
	expect("in the konduktor panel", ".side-panel", false, true, true)
	expect("the session after a tick in the konduktor panel", ".panels", true, false, true)
	still()
	p.shot("tasks-checked")

	e.mustKK("send", id, "one more message")
	p.until(`document.querySelectorAll(".panels .msg.assistant").length === 2`)
	expect("after the next message", ".panels", true, false, true)
	users := 0
	for _, ev := range e.conv(id).Events {
		if ev.Kind == "user" {
			users++
		}
	}
	if users != 2 {
		t.Errorf("the session has %d user messages, want the 2 that were sent", users)
	}

	p.call("Page.reload", nil)
	p.until(boxes(".panels") + `.length === 3`)
	p.until(boxes(".side-panel") + `.length === 3`)
	expect("after a reload", ".panels", true, false, true)
	expect("after a reload", ".side-panel", false, true, true)
	still()
	p.shot("tasks-reloaded")
}

// watchFeeds counts, in every frame the page paints, the answers whose text grew and the messages that play an
// animation that ends, under the phase named by window.phase. A reload starts the phase "load".
func (p *page) watchFeeds() {
	p.t.Helper()
	p.call("Page.enable", nil)
	p.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": `(() => {
		window.phase = "load"; window.phases = {};
		const sizes = new WeakMap();
		const tick = () => requestAnimationFrame(() => setTimeout(() => {
			const seen = (phases[phase] ||= { typed: 0, entering: 0 });
			for (const feed of document.querySelectorAll(".feed-inner")) {
				for (const m of feed.querySelectorAll(".msg.assistant")) {
					if (sizes.get(m) < m.textContent.length) seen.typed++;
					sizes.set(m, m.textContent.length);
				}
				seen.entering += feed.getAnimations({ subtree: true }).filter((a) => a.effect.getTiming().iterations !== Infinity && a.playState === "running" && a.effect.target.parentElement === feed).length;
			}
			tick();
		}));
		tick();
	})()`})
	p.call("Page.reload", map[string]any{})
	p.until(`window.phases && document.querySelector("nav.tabs")`)
}

type feedPhase struct{ Typed, Entering int }

func (p *page) phase(name string) (seen feedPhase) {
	p.t.Helper()
	time.Sleep(300 * time.Millisecond)
	p.eval(fmt.Sprintf(`phases[%q] ?? {}`, name), &seen)
	return seen
}

func (p *page) shownAtOnce(name string) {
	p.t.Helper()
	if seen := p.phase(name); seen.Typed > 0 || seen.Entering > 0 {
		p.t.Errorf("%s: answers grew in %d frames and messages played an animation in %d", name, seen.Typed, seen.Entering)
	}
}

var longAnswer = strings.TrimSpace(strings.Repeat("Words that make a longer answer. ", 40))

func TestShownMessagesAppearAtOnce(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "first "+longAnswer)
	e.waitFor("answer", id, turnEnded)
	sendAndWait := func(word string) {
		t.Helper()
		e.mustKK("send", id, word+" "+longAnswer)
		e.waitFor(word+" answer", id, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: "+word+" "+longAnswer) })
	}
	sendAndWait("second")

	p := e.openPage(1400, 900)
	p.watchFeeds()
	answers := fmt.Sprintf(`document.getElementById("panel-%s")?.querySelectorAll(".msg.assistant")`, id)
	work := `[...document.querySelectorAll("nav.tabs .dirs > *")].find((d) => d.textContent.startsWith("work"))`
	view := func(name string) string {
		return fmt.Sprintf(`[...document.querySelectorAll("nav.views button")].find((b) => b.textContent === %q)`, name)
	}
	p.click(work)
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	p.until(answers + `?.length === 2`)
	p.shownAtOnce("load")

	p.eval(`phase = "directory tab"`, nil)
	p.click(`[...document.querySelectorAll("nav.tabs .tab.global")].find((a) => a.textContent === "Logs")`)
	sendAndWait("third")
	p.eval(work+".click()", nil)
	p.until(answers + `?.length === 3`)
	p.shownAtOnce("directory tab")

	p.eval(`phase = "views"`, nil)
	p.click(view("Stats"))
	sendAndWait("fourth")
	p.eval(view("Agents")+".click()", nil)
	p.until(answers + `?.length === 4`)
	p.shownAtOnce("views")

	p.call("Page.reload", map[string]any{})
	p.until(answers + `?.length === 4`)
	p.shownAtOnce("load")

	time.Sleep(time.Second)
	p.eval(`phase = "live"`, nil)
	sendAndWait("fifth")
	p.until(fmt.Sprintf(`%s?.[4]?.textContent.trim() === %q`, answers, "echo: fifth "+longAnswer))
	p.shownAtOnce("live")
}

func TestKonduktorPanelShowsMessagesAtOnce(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	sendAndWait := func(word string) {
		t.Helper()
		e.mustKK("send", coordinatorID, word+" "+longAnswer)
		e.waitFor(word+" answer", coordinatorID, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: "+word+" "+longAnswer) })
	}
	sendAndWait("first")
	p := e.openPage(1400, 900)
	p.watchFeeds()
	answers := `document.querySelector(".side-panel .conversation")?.querySelectorAll(".msg.assistant")`
	p.until(answers + `?.length === 1`)
	p.shownAtOnce("load")

	p.eval(`phase = "toggle"`, nil)
	p.click(`document.querySelector(".konduktor-toggle")`)
	sendAndWait("second")
	p.eval(`document.querySelector(".konduktor-toggle").click()`, nil)
	p.until(answers + `?.length === 2`)
	p.shownAtOnce("toggle")
}

// TestEditEarlierMessageInNarrowTerminal edits a message two turns back from the chat while the agent's terminal is as
// narrow as a side panel, where Claude Code wraps the lines of its rewind dialog.
func TestEditEarlierMessageInNarrowTerminal(t *testing.T) {
	const target = "edit two: rename the handler and update every caller in the package"
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "one")
	answered := func(text string) convView {
		return e.waitFor("answer to "+text, id, func(c convView) bool { return c.Status == statusIdle && hasEvent(c, kindAssistant, "echo: "+text) })
	}
	answered("one")
	for _, text := range []string{target, "three"} {
		e.mustKK("send", id, text)
		answered(text)
	}
	sock := strings.TrimPrefix(e.vars[2], "KK_TMUX=")
	if out, err := exec.Command("tmux", "-L", sock, "resize-window", "-t", e.conv(id).Window, "-x", "52", "-y", "75").CombinedOutput(); err != nil {
		t.Fatalf("resize-window: %v %s", err, out)
	}
	p := e.openPage(1400, 900)
	p.openSession(id)
	msg := fmt.Sprintf(`[...document.querySelectorAll("#panel-%s .msg.user")].find((m) => m.textContent.startsWith("edit two"))`, id)
	p.until(msg)
	var at struct{ X, Y float64 }
	p.eval(fmt.Sprintf(`(() => { const r = %s.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`, msg), &at)
	p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": at.X, "y": at.Y})
	p.click(msg + `?.querySelector("button.edit")`)
	p.until(`document.activeElement === document.querySelector(".rewind textarea")`)
	p.eval(`document.querySelector(".rewind textarea").select()`, nil)
	p.call("Input.insertText", map[string]any{"text": "changed"})
	p.click(`[...document.querySelectorAll(".rewind button")].find((b) => b.textContent === "Restore files and send")`)
	p.shot("edit-going-back")
	c := answered("changed")
	var users []string
	for _, ev := range c.Events {
		if ev.Kind == kindUser {
			users = append(users, ev.Text)
		}
	}
	if !slices.Equal(users, []string{"one", "changed"}) {
		t.Fatalf("messages after the edit: %q", users)
	}
	if log, _ := os.ReadFile(filepath.Join(e.fake, "rewind.log")); string(log) != "claude: Restore code and conversation: "+target+"\n" {
		t.Fatalf("rewind.log: %q", log)
	}
	p.until(`!document.querySelector(".rewind")`)
	p.until(fmt.Sprintf(`[...document.querySelectorAll("#panel-%s .msg.user")].map((m) => m.querySelector(":scope > :not(button)").textContent.trim()).join("|") === "one|changed"`, id))
	p.shot("edit-sent")
}

// The server restarts on every redeploy; an open terminal connects again by itself.
func TestTerminalReconnectsAfterRestart(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	p := e.openPage(1600, 900)
	p.openSession(id)
	p.click(`[...document.querySelectorAll(".panels button")].find((b) => b.textContent.trim() === "Terminal")`)
	text := `(document.querySelector(".xterm")?.innerText ?? "")`
	p.until(text + `.includes("fake claude started")`)
	e.stop()
	p.until(text + `.includes("[disconnected]")`)
	e.start()
	p.until(text + `.includes("fake claude started") && !` + text + `.includes("[disconnected]")`)
}

// The Tmux tab opens on a list of every session, which a status line cannot fit, and the label on its left opens it again.
func TestTmuxTabListsEverySession(t *testing.T) {
	e := newEnv(t)
	var ids []string
	for i := range 12 {
		ids = append(ids, e.mustKK("new", "claude", "-C", e.work, fmt.Sprintf("s%d", i)))
	}
	for i, id := range ids {
		e.waitFor("idle", id, turnEnded)
		e.mustKK("title", id, fmt.Sprintf("Session %02d with a long title that the status line cuts", i))
	}
	e.mustKK("send", ids[11], "exit")
	e.waitFor("exit", ids[11], func(c convView) bool { return c.Status == statusExited })
	text := `(document.querySelector(".xterm")?.innerText ?? "")`
	listed := text + `.includes("(exited) Session 11") && ` + text + `.includes("Session 00 with")`
	p := e.openPage(1440, 900)
	p.click(`[...document.querySelectorAll("nav.tabs a.global")].find((a) => a.textContent.trim() === "Tmux")`)
	p.until(listed)
	p.shot("tmux-list")
	for range 6 {
		p.press("ArrowDown", 40, "")
	}
	p.press("Enter", 13, "\r")
	p.until(text + `.includes("echo: s5") && !` + text + `.includes("Session 00 with")`)
	p.shot("tmux-picked")
	var box struct{ X, Y, H float64 }
	p.eval(`(() => { const r = document.querySelector(".xterm-screen").getBoundingClientRect(); return { x: r.x, y: r.y, h: r.height } })()`, &box)
	for _, typ := range []string{"mousePressed", "mouseReleased"} {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": typ, "x": box.X + 20, "y": box.Y + box.H - 6, "button": "left", "clickCount": 1})
	}
	p.until(listed)
	p.call("Page.reload", nil)
	p.click(`[...document.querySelectorAll("nav.tabs a.global")].find((a) => a.textContent.trim() === "Tmux")`)
	p.until(listed)
	p.shot("tmux-reloaded")
	p.resize(700, 900)
	e.stop()
	p.until(text + `.includes("[disconnected]")`)
	e.start()
	p.until(listed + ` && !` + text + `.includes("[disconnected]")`)
	p.shot("tmux-restarted-narrow")
}

// On macOS, Option turns a letter into another character, so a mnemonic pressed while typing comes from the key's code.
func TestMnemonicWithOptionWhileTyping(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	p := e.openPage(1600, 900)
	p.openSession(id)
	area := `document.querySelector(".composer textarea")`
	p.until(area)
	p.eval(fmt.Sprintf(`(() => { const a = %s; a.focus(); a.value = "from option"; a.dispatchEvent(new Event("input", { bubbles: true })) })()`, area), nil)
	var key string
	p.eval(`[...document.querySelectorAll(".composer [data-key]")].find((b) => b.textContent.trim() === "Send").dataset.key`, &key)
	time.Sleep(100 * time.Millisecond)
	code := "Key" + string(key[0]-'a'+'A')
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": "ß", "code": code, "modifiers": 1})
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": "ß", "code": code, "modifiers": 1})
	e.waitFor("the message sent with Option", id, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: from option") })
}

// Attach and Send are small and sit in a row under the reply box, which takes the whole width.
func TestComposerButtonsUnderField(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	p := e.openPage(1600, 900)
	p.openSession(id)
	p.until(`document.querySelector("main .composer-actions")`)
	var g struct{ Field, Box, Attach, Send map[string]float64 }
	p.eval(`(() => { const r = (s) => { const b = document.querySelector("main .composer " + s).getBoundingClientRect(); return { left: b.left, right: b.right, top: b.top, bottom: b.bottom, height: b.height } };
		return { field: r("textarea"), box: r(".prompt"), attach: r("button[aria-label=Attach]"), send: r("button[aria-label=Send]") } })()`, &g)
	if g.Attach["top"] < g.Field["bottom"] || g.Send["top"] < g.Field["bottom"] || g.Attach["top"] != g.Send["top"] {
		t.Errorf("Attach and Send are not in one row under the field: %v", g)
	}
	if g.Field["right"] != g.Box["right"] || g.Send["right"] != g.Field["right"] {
		t.Errorf("the field does not take the whole width: %v", g)
	}
	if g.Send["height"] >= 30 {
		t.Errorf("Send is %vpx high, not small", g.Send["height"])
	}
	area := `document.querySelector("main .composer textarea")`
	p.eval(fmt.Sprintf(`(() => { const a = %s; a.value = "under"; a.dispatchEvent(new Event("input", { bubbles: true })) })()`, area), nil)
	p.tap(`document.querySelector("main .composer button[aria-label=Send]")`)
	p.until(area + `.value === "" && [...document.querySelectorAll(".msg.user")].some((m) => m.textContent.includes("under"))`)
	e.waitFor("the message sent", id, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: under") })
	p.shot("composer-buttons-under-field")
}

// Esc leaves the reply box, so a digit pressed next opens its tab.
func TestEscLeavesInputForDigits(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	p := e.openPage(1600, 900)
	p.openSession(id)
	area := `document.querySelector(".composer textarea")`
	p.until(area)
	press := func(key, code string, vk int) {
		t.Helper()
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "rawKeyDown", "key": key, "code": code, "windowsVirtualKeyCode": vk})
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": key, "code": code, "windowsVirtualKeyCode": vk})
	}
	on := func(name string) string {
		return fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .tab.on")].some((t) => t.textContent.trim() === %q)`, name)
	}
	for _, s := range []struct{ digit, tab string }{{"2", "Logs"}} {
		p.eval(area+`.focus()`, nil)
		press("Escape", "Escape", 27)
		p.until(`document.activeElement === document.body`)
		press(s.digit, "Digit"+s.digit, int(s.digit[0]))
		p.until(on(s.tab))
	}
}

const inApp = `window.webkit = { messageHandlers: { kk: { postMessage() {} } } }`

func TestAppTakesTheBrowserSettings(t *testing.T) {
	e := newEnv(t)
	app := e.openPage(1600, 900, inApp)
	app.eval(`localStorage.setItem("kk.acknowledged", JSON.stringify({ app: "1" })); localStorage.setItem("kk.sample", "created"); window.loaded = 1`, nil)
	time.Sleep(6 * time.Second)
	if _, mine := e.request("GET", "/api/browser-settings", nil); string(mine) != "{}\n" {
		t.Fatalf("the app sent its own settings: %s", mine)
	}

	browser := e.openPage(1600, 900)
	browser.click(`document.querySelector("nav.tabs .konduktor-toggle")`)
	browser.until(`!document.querySelector(".side-panel").getClientRects().length`)
	browser.eval(`localStorage.setItem("kk.acknowledged", JSON.stringify({ browser: "2" })); localStorage.setItem("kk.sample", "title")`, nil)
	browser.call("Page.reload", nil)

	app.until(`window.loaded === undefined && document.querySelector("nav.tabs")`)
	app.until(`!document.querySelector(".side-panel").getClientRects().length`)
	var got struct{ Acknowledged, Sort, Taken string }
	app.eval(`({ acknowledged: localStorage.getItem("kk.acknowledged"), sort: localStorage.getItem("kk.sample"), taken: localStorage.getItem("kk.fromBrowser") })`, &got)
	if got.Acknowledged != `{"app":"1","browser":"2"}` || got.Sort != "title" || got.Taken == "" {
		t.Fatalf("the app after taking the browser's settings: %+v", got)
	}

	browser.eval(`localStorage.setItem("kk.sample", "state")`, nil)
	browser.call("Page.reload", nil)
	time.Sleep(6 * time.Second)
	app.call("Page.reload", nil)
	app.until(`document.querySelector("nav.tabs") && performance.getEntriesByType("navigation")[0].type === "reload"`)
	if app.eval(`localStorage.getItem("kk.sample")`, &got.Sort); got.Sort != "title" {
		t.Fatalf("the app took the browser's settings a second time: sort %q", got.Sort)
	}

	fresh := e.openPage(1600, 900, inApp)
	fresh.until(`!document.querySelector(".side-panel").getClientRects().length`)
	if fresh.eval(`localStorage.getItem("kk.sample")`, &got.Sort); got.Sort != "state" {
		t.Fatalf("a new app on its first load: sort %q", got.Sort)
	}
}

// A session waiting for the user glows, card, directory tab and last message alike, until the user types in its reply box; a click is not enough.
func TestYourTurnGlowsUntilTyping(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("answer", id, turnEnded)
	p := e.openPage(1400, 900)
	tile := fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id)
	p.click(tile)
	panel := fmt.Sprintf(`document.getElementById("panel-%s")`, id)
	last := panel + `.querySelector(".feed.yours .feed-inner > :nth-last-child(1 of .msg)")`
	p.until(last)
	dirTab := `document.querySelector(".tabs .tab.dir.yours")`
	p.until(last + `.getAnimations().some((a) => a.animationName === "turn") && ` + tile + `.getAnimations().some((a) => a.animationName === "turn") && ` + dirTab + `?.getAnimations().some((a) => a.animationName === "turn")`)
	p.click(panel + `.querySelector(".feed")`)
	p.click(panel + `.querySelector(".composer textarea")`)
	time.Sleep(300 * time.Millisecond)
	var glows bool
	p.eval(tile+`.classList.contains("yours") && !!`+last, &glows)
	if !glows {
		t.Fatal("a click marked the session as read")
	}
	p.eval(panel+`.querySelector(".composer textarea").focus()`, nil)
	p.call("Input.insertText", map[string]any{"text": "o"})
	p.until(`!` + tile + `.classList.contains("yours") && !` + panel + `.querySelector(".feed.yours") && !` + dirTab)
}

// macOS scrolls a text box on Home and End; in the prompt they move the caret to the start and end of the line, with
// Shift they select, and with Ctrl or Cmd they go to the start and end of the text.
func TestHomeAndEndInPrompt(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	p := e.openPage(1600, 900)
	p.openSession(id)
	area := `document.querySelector(".composer textarea")`
	p.until(area)
	long := strings.Repeat("word ", 2000)
	p.eval(fmt.Sprintf(`(() => { const a = %s; a.focus(); a.value = "one two\nthree four\n%s"; a.dispatchEvent(new Event("input", { bubbles: true })); a.setSelectionRange(10, 10) })()`, area, long), nil)
	time.Sleep(100 * time.Millisecond)
	key := func(name string, code, modifiers int) [2]int {
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "rawKeyDown", "key": name, "code": name, "windowsVirtualKeyCode": code, "modifiers": modifiers})
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": name, "code": name, "windowsVirtualKeyCode": code, "modifiers": modifiers})
		var at [2]int
		p.eval(fmt.Sprintf(`(() => { const a = %s; return [a.selectionStart, a.selectionEnd] })()`, area), &at)
		return at
	}
	const shift, ctrl = 8, 2
	steps := []struct {
		name            string
		code, modifiers int
		want            [2]int
	}{
		{"End", 35, 0, [2]int{18, 18}},
		{"Home", 36, 0, [2]int{8, 8}},
		{"End", 35, shift, [2]int{8, 18}},
		{"Home", 36, ctrl, [2]int{0, 0}},
		{"End", 35, ctrl | shift, [2]int{0, 19 + len(long)}},
	}
	for _, s := range steps {
		if got := key(s.name, s.code, s.modifiers); got != s.want {
			t.Fatalf("%s with modifiers %d: selection %v, want %v", s.name, s.modifiers, got, s.want)
		}
	}
	var scrolled bool
	p.eval(fmt.Sprintf(`(() => { const a = %s; return a.scrollHeight > a.clientHeight && a.scrollTop + a.clientHeight >= a.scrollHeight - 1 })()`, area), &scrolled)
	if !scrolled {
		t.Fatal("the end of the text is out of view after Ctrl+End")
	}
	p.eval(fmt.Sprintf(`%s.setSelectionRange(19, 19)`, area), nil)
	if got := key("End", 35, 0); got[0] <= 19 || got[0] >= 19+len(long)-1 {
		t.Fatalf("End on a wrapped line went to %d, not to the end of its first row", got[0])
	}
}

// A long session loads its latest messages first and the older ones as the user scrolls up to them.
func TestLongSessionLoadsOlderMessagesOnScroll(t *testing.T) {
	e := newEnv(t)
	session := "11111111-2222-4333-8444-555555555555"
	project := filepath.Join(filepath.Dir(e.home), ".claude", "projects", "-work")
	var lines strings.Builder
	for i := range 500 {
		fmt.Fprintf(&lines, `{"type":"user","timestamp":"2026-11-20T10:00:00Z","cwd":%q,"message":{"content":"question %d"}}`+"\n", e.work, i)
		fmt.Fprintf(&lines, `{"type":"assistant","timestamp":"2026-11-20T10:00:01Z","message":{"content":[{"type":"text","text":"answer %d"}]}}`+"\n", i)
	}
	// The fake agent writes a resumed session to a transcript of its own.
	for _, dir := range []string{project, filepath.Join(e.fake, "claude")} {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, session+".jsonl"), []byte(lines.String()), 0o644)
	}
	code, body := e.post("/api/conversations", map[string]string{"harness": "claude", "session": session})
	var c convView
	if err := json.Unmarshal([]byte(body), &c); code != 200 || err != nil {
		t.Fatalf("resume: %d %s", code, body)
	}
	e.waitFor("the whole transcript", c.ID, func(c convView) bool { return len(c.Events) == 1000 })

	_, out := e.request("GET", "/api/conversations/"+c.ID+"?tail=10", nil)
	var tail convView
	json.Unmarshal(out, &tail)
	if tail.From != 990 || len(tail.Events) != 10 || tail.Events[9].Text != "answer 499" || tail.Users != 500 {
		t.Fatalf("the last 10 events: from %d, %d events, %d users", tail.From, len(tail.Events), tail.Users)
	}
	_, out = e.request("GET", "/api/conversations/"+c.ID+"?tail=10&from=500", nil)
	json.Unmarshal(out, &tail)
	if tail.From != 500 || len(tail.Events) != 500 || tail.Events[0].Text != "question 250" {
		t.Fatalf("the events from 500: from %d, %d events", tail.From, len(tail.Events))
	}

	p := e.openPage(1200, 800)
	p.openSession(c.ID)
	feed := fmt.Sprintf(`document.querySelector("#panel-%s .feed")`, c.ID)
	oldest := feed + `.querySelector("[data-event]").dataset.event`
	p.until(feed + ` && ` + feed + `.textContent.includes("answer 499")`)
	var first int
	p.eval(`+`+oldest, &first)
	if first != 800 {
		t.Fatalf("the oldest message shown at first is %d, want 800", first)
	}
	p.until(feed + `.scrollHeight - ` + feed + `.scrollTop - ` + feed + `.clientHeight < 40`)
	p.eval(feed+`.scrollTop = 0`, nil)
	p.until(`+` + oldest + ` < 800 && ` + feed + `.scrollTop > 0`)
	p.until(`(` + feed + `.scrollTop = 0, ` + feed + `.textContent.includes("question 0"))`)
}

// Page Down and Page Up move the caret to the reply box of the previous or next session on screen, from anywhere but the terminal.
func TestPageKeysMoveBetweenReplyBoxes(t *testing.T) {
	e := newEnv(t)
	a := e.mustKK("new", "claude", "-C", e.work, "first")
	b := e.mustKK("new", "claude", "-C", e.work, "second")
	e.waitFor("first answer", a, turnEnded)
	e.waitFor("second answer", b, turnEnded)
	p := e.openPage(1600, 900)
	p.until(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, b))
	p.eval(fmt.Sprintf(`location.hash = "agents/%s/%s,~%s"`, url.PathEscape(e.work), a, b), nil)
	box := func(id string) string {
		return fmt.Sprintf(`document.querySelector("#panel-%s .composer textarea")`, id)
	}
	p.until(box(a) + ` && ` + box(b))
	press := func(key string, code int) {
		t.Helper()
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "rawKeyDown", "key": key, "code": key, "windowsVirtualKeyCode": code})
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": key, "code": key, "windowsVirtualKeyCode": code})
	}
	focused := func(id string) {
		t.Helper()
		p.until(`document.activeElement === ` + box(id))
	}
	p.eval(box(a)+`.focus()`, nil)
	press("PageUp", 33)
	focused(b)
	press("PageDown", 34)
	focused(a)
	p.eval(`document.activeElement.blur()`, nil)
	press("PageUp", 33)
	focused(a)
}

func TestChatListsPullRequests(t *testing.T) {
	e := newEnv(t, "KK_PR_INTERVAL=0s")
	prs := []map[string]any{fakePR(7, "CSV export endpoint", "OPEN", "export")}
	cmd := "gh pr create --title x"
	for n := 20; n < 30; n++ {
		prs = append(prs, fakePR(n, fmt.Sprintf("Other %d", n), "MERGED", fmt.Sprintf("b%d", n)))
		cmd += fmt.Sprintf(" && gh pr view %d", n)
	}
	e.ghPRs(prs...)
	exec.Command("git", "-C", e.work, "init", "-q", "-b", "export").Run()
	id := e.mustKK("new", "claude", "-C", e.work, "run: "+cmd)
	e.waitFor("pull requests", id, func(c convView) bool { return len(c.PRs) == 11 && c.PRs[10].State == "merged" })
	p := e.openPage(1400, 900)
	p.openSession(id)
	p.until(`document.querySelectorAll(".conv-head .prs .pr").length === 9`)
	var row struct {
		Texts []string
		Hrefs []string
		Label string
		Fits  bool
	}
	read := `(() => { const prs = [...document.querySelectorAll(".conv-head .prs .pr, .conv-head .pr-extras > button")], head = document.querySelector(".conv-head").getBoundingClientRect();
		return { texts: prs.map((a) => [...a.children].map((s) => s.textContent).join("|") || a.textContent), hrefs: prs.map((a) => a.getAttribute("href") || ""),
			label: document.querySelector(".conv-head .prs .label").textContent, fits: prs.every((a) => { const r = a.getBoundingClientRect(); return r.left >= head.left && r.right <= head.right; }) }; })()`
	p.eval(read, &row)
	if row.Texts[0] != "#7|CSV export endpoint|open" || row.Hrefs[0] != "https://github.com/acme/app/pull/7" || row.Label != "Mentions" {
		t.Fatalf("the pull request the session works on: %+v", row)
	}
	if row.Texts[1] != "#20" || row.Hrefs[8] != "https://github.com/acme/app/pull/27" || row.Texts[9] != "2 more" || !row.Fits {
		t.Fatalf("the mentioned pull requests: %+v", row)
	}
	p.shot("prs")
	p.click(`document.querySelector(".conv-head .pr-extras > button")`)
	p.until(`document.querySelectorAll(".conv-head .prs .pr").length === 11`)
	p.eval(read, &row)
	if row.Texts[10] != "#29" || row.Texts[11] != "Fewer" {
		t.Fatalf("every mentioned pull request: %+v", row)
	}
	// Narrow, the row wraps inside the chat.
	p.resize(700, 900)
	p.eval(read, &row)
	if !row.Fits {
		t.Fatalf("the row leaves the chat when it is narrow: %+v", row)
	}
}

func TestReviewScreen(t *testing.T) {
	e := newEnv(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(dir, name, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(e.work, "init", "-q", "-b", "trunk")
	long := strings.Repeat("// filler\n", 80)
	write(e.work, "src/billing/export.ts", "import { db } from \"../db\";\n\nexport function rows() {\n  return db.all();\n}\n"+long)
	write(e.work, "src/billing/invoice.ts", "export const invoice = 1;\n")
	write(e.work, "src/auth/login.ts", "export const login = 1;\n")
	write(e.work, "README.md", "# App\n")
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	write(c.Dir, "src/billing/export.ts", "import { db } from \"../db\";\nimport { csv } from \"./csv\";\n\nexport function rows() {\n  return csv(db.all());\n}\n"+long+"// the end\n")
	write(c.Dir, "src/billing/csv.ts", "export const csv = (rows: unknown[]) => rows.join(\",\");\n")

	p := e.openPage(2000, 900)
	p.openSession(id)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	p.until(`document.querySelector(".review-tree .file.on")`)
	var tree []string
	p.eval(`[...document.querySelectorAll(".review-tree li")].map((li) => li.className.replace(" on", "") + " " + li.textContent)`, &tree)
	want := []string{"folder changed src", "folder auth", "folder changed billing", "file added csv.tsA", "file modified export.tsM", "file invoice.ts", "file README.md"}
	if !slices.Equal(tree, want) {
		t.Fatalf("the project tree: %q", tree)
	}
	// The first changed file is open, both versions whole and side by side.
	lines := func(side string) string {
		return fmt.Sprintf(`[...document.querySelectorAll(".review-editor .editor.%s .view-line")].map((l) => l.textContent.replaceAll(" ", " ")).join("\n")`, side)
	}
	p.until(lines("modified") + `.includes("export const csv")`)
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent.startsWith("export.ts"))`)
	p.until(lines("original") + `.includes("return db.all();") && ` + lines("modified") + `.includes("return csv(db.all());")`)
	// The language of a file is loaded when it is first shown, and colors its text a moment later.
	p.until(`new Set([...document.querySelectorAll(".review-editor .editor.modified .view-line span span")].map((s) => getComputedStyle(s).color)).size > 2`)
	var shape struct {
		Left, Right, Width float64
		Colored            bool
		Folded             int
		Path               string
	}
	p.eval(`(() => { const box = (s) => document.querySelector(".review-editor .editor." + s).getBoundingClientRect(), l = box("original"), r = box("modified");
		const colors = new Set([...document.querySelectorAll(".review-editor .editor.modified .view-line span span")].map((s) => getComputedStyle(s).color));
		return { left: l.width, right: r.width, width: document.querySelector(".review-editor").getBoundingClientRect().width, colored: colors.size > 2,
			folded: document.querySelectorAll(".review-editor .diff-hidden-lines").length, path: document.querySelector(".review-path .mono").textContent + document.querySelector(".review-path .mark").textContent }; })()`, &shape)
	if shape.Left < 300 || shape.Right < 300 || shape.Left+shape.Right > shape.Width+1 || !shape.Colored || shape.Folded != 0 || shape.Path != "src/billing/export.tsmodified" {
		t.Fatalf("the two sides: %+v", shape)
	}
	p.shot("review")
	// What the editor brings along is there: the map of the file, the right-click menu, and the two versions in one
	// column on demand.
	var has struct{ Minimap, SideBySide, Workers bool }
	p.eval(`({ minimap: !!document.querySelector(".review-editor .editor.modified .minimap canvas"), sideBySide: !!document.querySelector(".review-editor .monaco-diff-editor.side-by-side") })`, &has)
	if !has.Minimap || !has.SideBySide {
		t.Fatalf("the editor's own features: %+v", has)
	}
	var at struct{ X, Y float64 }
	p.eval(`(() => { const r = document.querySelector(".review-editor .editor.modified .view-line").getBoundingClientRect(); return { x: r.x + 40, y: r.y + 8 } })()`, &at)
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": at.X, "y": at.Y, "button": "right", "buttons": 2, "clickCount": 1})
	}
	p.until(`[...document.querySelectorAll(".monaco-menu .action-label")].some((a) => a.textContent.includes("Command Palette"))`)
	p.shot("review-menu")
	var round string
	p.eval(`getComputedStyle(document.querySelector(".monaco-menu")).borderRadius`, &round)
	var solid bool
	p.eval(`(() => { const m = getComputedStyle(document.querySelector(".monaco-menu-container")).backgroundColor.match(/[\d.]+/g); return m.length < 4 || Number(m[3]) === 1; })()`, &solid)
	if round != "0px" || !solid {
		t.Fatalf("the editor's menu: corners %s, solid background %v", round, solid)
	}
	p.press("Escape", 27, "")
	p.click(`document.querySelector(".review-head button[aria-label='Inline']")`)
	p.until(`!document.querySelector(".review-editor .monaco-diff-editor.side-by-side") && document.querySelector(".review-head button[aria-label='Inline']").classList.contains("on")`)
	p.click(`document.querySelector(".review-head button[aria-label='Inline']")`)
	p.until(`document.querySelector(".review-editor .monaco-diff-editor.side-by-side")`)
	// An unchanged file opens too, and a folder opens on a click.
	p.click(`[...document.querySelectorAll(".review-tree .folder")].find((li) => li.textContent === "auth")`)
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent === "login.ts")`)
	p.until(lines("original") + `.includes("export const login") && ` + lines("modified") + `.includes("export const login")`)
	// The address keeps the session, so a reload stays on its review.
	p.call("Page.reload", nil)
	p.until(`document.querySelector(".review-head h1")?.textContent === "Title: Export invoices as" && document.querySelector(".review-tree .file.on")`)
	// The review lies over the chats, which stay as they were underneath; Esc closes it and they are back.
	p.until(fmt.Sprintf(`document.querySelector(".review-window").open && document.querySelector("#panel-%s .feed").getClientRects().length > 0`, id))
	p.press("Escape", 27, "")
	p.until(fmt.Sprintf(`!document.querySelector(".review-window").open && document.querySelector("#panel-%s .feed").getClientRects().length > 0 && location.hash.startsWith("#agents/")`, id))
	p.shot("review-closed")
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	p.until(`document.querySelector(".review-window").open && document.querySelector(".review-tree .file.on")`)
	p.click(`document.querySelector(".review-head button[aria-label='Back to chat']")`)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s .feed") && !document.querySelector(".review-window").open`, id))
}

func TestReviewCommentsInline(t *testing.T) {
	e := newEnv(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(e.work, "init", "-q", "-b", "trunk")
	os.WriteFile(filepath.Join(e.work, "export.ts"), []byte("export function rows() {\n  return db.all();\n}\n"+strings.Repeat("// filler\n", 30)), 0o644)
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	os.WriteFile(filepath.Join(c.Dir, "export.ts"), []byte("export function rows() {\n  return streamed(db.all());\n}\n"+strings.Repeat("// filler\n", 30)), 0o644)

	p := e.openPage(2000, 900)
	p.openSession(id)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	word := `[...document.querySelectorAll(".review-editor .editor.modified .view-line span span")].find((s) => s.textContent.includes("streamed"))`
	p.until(word + ` && document.querySelector(".review-editor .editor.modified .line-insert")`)
	// The file is ready to work in once its language has colored it.
	p.until(`new Set([...document.querySelectorAll(".review-editor .editor.modified .view-line span span")].map((s) => getComputedStyle(s).color)).size > 2`)
	// The word is found by its letters, because a line is one piece of text until its language has colored it. It is
	// selected by dragging over it: the editor counts a double click by its own clock, which a slow test does not meet.
	var span struct{ Left, Right, Y float64 }
	p.eval(`(() => { const walk = document.createTreeWalker(`+word+`, NodeFilter.SHOW_TEXT); for (let n; (n = walk.nextNode()); ) { const i = n.textContent.indexOf("streamed"); if (i < 0) continue;
		const range = document.createRange(); range.setStart(n, i); range.setEnd(n, i + 8); const r = range.getBoundingClientRect(); return { left: r.left, right: r.right, y: r.y + r.height / 2 }; } })()`, &span)
	// Now and then the editor takes no selection from the first drag, for a reason not found yet, so the test drags
	// again before it gives up.
	for try := 1; ; try++ {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": span.Left + 1, "y": span.Y, "button": "left", "buttons": 1, "clickCount": 1})
		for _, x := range []float64{span.Left + 20, span.Right - 1} {
			p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": span.Y, "button": "left", "buttons": 1})
		}
		p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": span.Right - 1, "y": span.Y, "button": "left", "clickCount": 1})
		var offered bool
		for end := time.Now().Add(2 * time.Second); !offered && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			p.eval(`!!document.querySelector(".review-pick-button button")`, &offered)
		}
		if offered {
			break
		}
		if try == 3 {
			t.Fatal("selecting text three times offered no comment")
		}
		t.Logf("the selection offered no comment, try %d", try)
	}
	p.tap(`document.querySelector(".review-pick-button button")`)
	p.until(`document.activeElement === document.querySelector(".review-zone textarea")`)
	p.call("Input.insertText", map[string]any{"text": "Why streamed?"})
	p.shot("review-draft")
	p.tap(`document.querySelector(".review-zone button[aria-label='Comment']")`)
	p.until(`document.querySelector(".review-thread .said.review")`)
	var thread struct {
		Said    []string
		Top     float64
		LineTop float64
		Left    float64
		Editor  struct{ Left, Right float64 }
		Right   float64
		List    string
	}
	read := `(() => { const t = document.querySelector(".review-thread").getBoundingClientRect(), ed = document.querySelector(".review-editor .editor.modified").getBoundingClientRect();
		const line = [...document.querySelectorAll(".review-editor .editor.modified .view-line")].find((l) => l.textContent.includes("streamed")).getBoundingClientRect();
		return { said: [...document.querySelectorAll(".review-thread .said")].map((s) => s.className + ": " + s.querySelector(".md").textContent.trim()), top: t.top, lineTop: line.bottom, left: t.left, right: t.right,
			editor: { left: ed.left, right: ed.right }, list: document.querySelector(".review-threads li").textContent }; })()`
	p.eval(read, &thread)
	threads := e.threads(id)
	if len(thread.Said) != 2 || thread.Said[0] != "said user: Why streamed?" || thread.Said[1] != "said review fresh: answer 1 to "+threads[0].ID {
		t.Fatalf("the thread: %+v", thread)
	}
	if threads[0].Path != "export.ts" || threads[0].Side != "new" || threads[0].Line != 2 || threads[0].Quote != "streamed" {
		t.Fatalf("where the comment is: %+v", threads[0])
	}
	// The thread sits right under its line, inside the side it was written on.
	if thread.Top < thread.LineTop-1 || thread.Top > thread.LineTop+12 || thread.Left < thread.Editor.Left || thread.Right > thread.Editor.Right || thread.List != "export.ts:2Why streamed?answered" {
		t.Fatalf("where the thread is drawn: %+v", thread)
	}
	p.shot("review-thread")

	// A reply goes to the same thread, and resolving folds it.
	p.tap(`document.querySelector(".review-thread textarea")`)
	p.call("Input.insertText", map[string]any{"text": "And how large?"})
	p.tap(`document.querySelector(".review-thread button[aria-label='Reply']")`)
	p.until(`document.querySelectorAll(".review-thread .said").length === 4`)
	p.click(`document.querySelector(".review-head button[aria-label='Back to chat']")`)
	p.until(`document.querySelector(".conv-head button[aria-label='Review']")?.dataset.count === "1"`)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	p.until(`document.querySelectorAll(".review-thread .said").length === 4`)
	p.click(`document.querySelector(".review-thread button[aria-label='Resolve']")`)
	p.until(`document.querySelector(".review-thread.resolved") && document.querySelector(".review-threads li.resolved")`)
	// The review agent is a session of its own in the list.
	p.click(`document.querySelector(".review-head button[aria-label='Back to chat']")`)
	p.until(`[...document.querySelectorAll(".tile")].some((t) => t.textContent.includes("Review of Title: Export invoices as"))`)
}

func TestReviewAgentIsLinkedToItsSession(t *testing.T) {
	e := newEnv(t)
	exec.Command("git", "-C", e.work, "init", "-q", "-b", "trunk").Run()
	id := e.mustKK("new", "claude", "-C", e.work, "Export invoices")
	e.waitFor("answer", id, turnEnded)
	other := e.mustKK("new", "claude", "-C", e.work, "Something else")
	e.waitFor("answer", other, turnEnded)
	e.post("/api/conversations/"+id+"/review/threads", map[string]any{"path": "a.txt", "side": "new", "line": 1, "text": "Why?"})
	p := e.openPage(1400, 900)
	p.until(`[...document.querySelectorAll(".sidebar .tile")].some((t) => t.textContent.includes("Review of"))`)
	p.until(`document.querySelector(".sidebar .chain-links .leg.review")`)
	var list struct {
		Order []string
		Legs  int
	}
	p.eval(`({ order: [...document.querySelectorAll(".sidebar .tile")].map((t) => t.dataset.chain), legs: document.querySelectorAll(".sidebar .chain-links .leg.review").length })`, &list)
	// The review agent sits right under the session it reviews, joined to it by one line.
	agent := e.reviewAgents(id)[0].ID
	if list.Legs != 1 || slices.Index(list.Order, agent) != slices.Index(list.Order, id)+1 {
		t.Fatalf("the list: %+v, session %s, review agent %s", list, id, agent)
	}
	var card string
	p.eval(fmt.Sprintf(`document.querySelector(".sidebar .tile[data-chain='%s']").className + " | " + document.querySelector(".sidebar .tile[data-chain='%s'] .state").textContent`, agent, agent), &card)
	if e.waitFor("the review agent's turn end", agent, func(c convView) bool { return c.Status == statusIdle }); strings.Contains(card, "unread") || strings.Contains(card, "yours") {
		t.Fatalf("the review agent's card asks for the user: %s", card)
	}
	p.until(fmt.Sprintf(`document.querySelector(".sidebar .tile[data-chain='%s'] .state").textContent === "Waiting for comments"`, agent))
	p.shot("review-arrow")
}

func TestSessionHeadGroupsRows(t *testing.T) {
	e := newEnv(t)
	p := e.openPage(1400, 800)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	p.openSession(id)
	p.until(`document.querySelector(".conv-head button[aria-label='Close']")`)
	var rows []struct {
		Left, Top float64
		Labels    []string
	}
	p.eval(`[...document.querySelectorAll(".conv-head .actions > *")].filter((g) => g.offsetParent).map((g) => {
		const r = g.getBoundingClientRect();
		const tops = new Set([...g.querySelectorAll("button")].map((b) => b.getBoundingClientRect().top));
		return { left: r.left, top: tops.size === 1 ? r.top : -1, labels: [...g.querySelectorAll("button")].map((b) => b.textContent.trim()) };
	})`, &rows)
	p.shot("session-head")
	if len(rows) != 2 {
		t.Fatalf("want views and controls in two rows, got %+v", rows)
	}
	for i, r := range rows {
		if r.Top < 0 || r.Left != rows[0].Left || (i > 0 && r.Top <= rows[i-1].Top) {
			t.Fatalf("rows are not stacked and aligned to the left: %+v", rows)
		}
	}
	// Hide and close sit at the top right like a window's buttons, and one click on close closes the session.
	var corner struct {
		Labels      []string
		Right, Head float64
		Top, Title  float64
	}
	p.eval(`(() => {
		const head = document.querySelector(".conv-head"), bs = [...head.querySelectorAll(".head-window")], last = bs.at(-1).getBoundingClientRect();
		return { labels: bs.map((b) => b.ariaLabel), right: last.right, head: head.getBoundingClientRect().right - parseFloat(getComputedStyle(head).paddingRight), top: last.top, title: head.querySelector("h1").getBoundingClientRect().bottom };
	})()`, &corner)
	if !slices.Equal(corner.Labels, []string{"Hide", "Close"}) || corner.Head-corner.Right > 6 || corner.Top > corner.Title {
		t.Fatalf("hide and close are not at the top right: %+v", corner)
	}
	p.click(`document.querySelector(".conv-head button[aria-label='Close']")`)
	e.waitFor("the session closed", id, func(c convView) bool { return c.Closed })
}

func TestReviewChangesOneByOne(t *testing.T) {
	e := newEnv(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(dir, name, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	filler := strings.Repeat("// filler\n", 60)
	git(e.work, "init", "-q", "-b", "trunk")
	write(e.work, "src/a.ts", "const first = 1;\n"+filler+"const last = 1;\n")
	write(e.work, "src/b.ts", "export const b = 1;\n")
	write(e.work, "config.json", "{}\n")
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	long := "const last = \"" + strings.Repeat("a very long line ", 40) + "\";\n"
	write(c.Dir, "src/a.ts", "const first = 2;\n"+filler+long)
	write(c.Dir, "src/b.ts", "export const b = 2;\n")

	p := e.openPage(2000, 900)
	p.openSession(id)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	at := `document.querySelector(".review-nav .at")?.textContent`
	path := `document.querySelector(".review-path .mono").textContent`
	p.until(at + ` === "Change 1 of 3"`)
	var list []string
	p.eval(`[...document.querySelectorAll(".review-changes li")].map((li) => li.className + "|" + li.textContent)`, &list)
	if len(list) != 3 || list[0] != "on|a.ts:1const first = 2;" || !strings.HasPrefix(list[1], "|a.ts:62const last") || list[2] != "|b.ts:1export const b = 2;" {
		t.Fatalf("the changes: %q", list)
	}
	// The lines the changes add and take away are counted, each in its color.
	var stat []string
	p.eval(`[...document.querySelectorAll(".review-label b")].map((b) => b.textContent + " " + (getComputedStyle(b).color !== getComputedStyle(b.parentElement).color))`, &stat)
	if !slices.Equal(stat, []string{"+3 true", "-3 true"}) {
		t.Fatalf("the lines added and taken away: %q", stat)
	}
	// The files have icons by their kind, and folders one that says whether they are open.
	var icons []string
	p.eval(`[...document.querySelectorAll(".review-tree li")].map((li) => li.textContent + " " + li.querySelector(".kind").className.replace("icon kind icon-", ""))`, &icons)
	if !slices.Equal(icons, []string{"src folder-open", "a.tsM code", "b.tsM code", "config.json gear"}) {
		t.Fatalf("the icons of the tree: %q", icons)
	}

	// The arrows go through every change, from one file into the next and round again.
	visible := func(text string) string {
		return fmt.Sprintf(`[...document.querySelectorAll(".review-editor .editor.modified .view-line")].some((l) => l.textContent.replaceAll("\u00a0", " ").includes(%q))`, text)
	}
	next := `document.querySelector(".review-nav button[aria-label='Next']")`
	p.click(next)
	p.until(at + ` === "Change 2 of 3" && ` + visible("const last"))
	p.click(next)
	p.until(at + ` === "Change 3 of 3" && ` + path + ` === "src/b.ts" && ` + visible("export const b = 2"))
	p.click(next)
	p.until(at + ` === "Change 1 of 3" && ` + path + ` === "src/a.ts"`)
	p.click(`document.querySelector(".review-nav button[aria-label='Previous']")`)
	p.until(at + ` === "Change 3 of 3"`)

	// A change marked as good is counted, and the next one that is not comes up.
	p.click(`document.querySelector(".review-changes li")`)
	p.until(at + ` === "Change 1 of 3"`)
	p.click(`document.querySelector(".review-nav button[aria-label='Approve']")`)
	p.until(at + ` === "Change 2 of 3" && document.querySelector(".review-changes li.approved") && document.querySelector(".review-label span").textContent === "1 of 3 approved"`)

	// Long lines wrap on demand.
	lines := `document.querySelectorAll(".review-editor .editor.modified .view-line").length`
	p.until(visible("a very long line"))
	var before, after int
	p.eval(lines, &before)
	p.click(`document.querySelector(".review-head button[aria-label='Wrap']")`)
	p.until(lines + ` > 0 && document.querySelector(".review-head button[aria-label='Wrap']").classList.contains("on")`)
	time.Sleep(500 * time.Millisecond)
	var wide bool
	p.eval(`(() => { const l = [...document.querySelectorAll(".review-editor .editor.modified .view-line")].find((l) => l.textContent.replaceAll("\u00a0", " ").includes("a very long line")), box = document.querySelector(".review-editor .editor.modified").getBoundingClientRect(); return l.firstElementChild.getBoundingClientRect().right > box.right + 50; })()`, &wide)
	p.eval(lines, &after)
	if wide {
		t.Fatalf("a long line still runs out of its side after Wrap (%d lines before, %d after)", before, after)
	}

	// Feedback on a change cites it, makes a thread and goes to the review agent, whose answer pulses until it is read.
	p.click(`document.querySelector(".review-nav button[aria-label='Feedback']")`)
	p.until(`document.activeElement === document.querySelector(".review-zone textarea") && document.activeElement.placeholder === "What is wrong with this change?"`)
	p.call("Input.insertText", map[string]any{"text": "Too long, split it."})
	p.tap(`document.querySelector(".review-zone button[aria-label='Send feedback']")`)
	p.until(`document.querySelector(".review-thread .said.review.fresh") && document.querySelector(".review-threads li.fresh") && document.querySelector(".review-changes li.feedback.fresh")`)
	threads := e.threads(id)
	if len(threads) != 1 || threads[0].Change == "" || threads[0].Line != 62 || !strings.HasPrefix(string(threads[0].Quote), "const last = \"a very long line") {
		t.Fatalf("the feedback thread: %+v", threads)
	}
	p.shot("review-changes")

	// Leaving the review and coming back finds it as it was: the same change, file, thread and place.
	var top float64
	scroll := `document.querySelector(".review-editor").getBoundingClientRect().top - document.querySelector(".review-thread").getBoundingClientRect().top`
	p.until(scroll + ` < -100`)
	p.eval(scroll, &top)
	p.click(`document.querySelector(".review-window .viewer-bar button[aria-label='Close']")`)
	p.until(`!document.querySelector(".review-window").open && document.querySelector(".sidebar .tile")`)
	p.click(`[...document.querySelectorAll("nav.views button")].find((b) => b.textContent === "Review")`)
	p.until(`document.querySelector(".review-window").open && ` + at + ` === "Change 2 of 3" && document.querySelector(".review-thread .said.review")`)
	p.until(fmt.Sprintf(`Math.abs((%s) - (%v)) <= 2`, scroll, top))
	// Another file and back keeps the place too.
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent.startsWith("b.ts"))`)
	p.until(path + ` === "src/b.ts" && ` + visible("export const b = 2"))
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent.startsWith("a.ts"))`)
	p.until(path + ` === "src/a.ts" && document.querySelector(".review-thread .said.review")`)
	// The editor puts the place back once it has compared the two sides again.
	p.until(fmt.Sprintf(`Math.abs((%s) - (%v)) <= 2`, scroll, top))

	// Typing an answer takes the pulse away.
	p.eval(`document.querySelector(".review-thread textarea").focus()`, nil)
	p.call("Input.insertText", map[string]any{"text": "ok"})
	p.until(`!document.querySelector(".review-thread .said.fresh") && !document.querySelector(".review-threads li.fresh")`)
}

// The change the arrows are on is framed in the code and in the list of changes, and the frame moves with the arrows,
// also between two changes that are in view together and into another file.
func TestReviewMarksTheCurrentChange(t *testing.T) {
	e := newEnv(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	file := func(lines int, marks map[int]string) string {
		var b strings.Builder
		for i := 1; i <= lines; i++ {
			if m, ok := marks[i]; ok {
				fmt.Fprintf(&b, "const %s = %d;\n", m, i)
			} else {
				fmt.Fprintf(&b, "// line %d\n", i)
			}
		}
		return b.String()
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(e.work, "init", "-q", "-b", "trunk")
	write(e.work, "a_long.ts", file(300, nil))
	write(e.work, "b_other.ts", file(40, nil))
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	// Three changes of the first file are in view together; one of them is two lines long, one only adds a line.
	// They lie more than 5 unchanged lines apart, so each is a change of its own.
	long := file(300, map[int]string{5: "MARK_A1", 12: "MARK_A2", 13: "MARK_A2b", 250: "MARK_A4"})
	long = strings.Replace(long, "// line 20\n", "// line 20\nconst MARK_A3 = 0;\n", 1)
	write(c.Dir, "a_long.ts", long)
	write(c.Dir, "b_other.ts", file(40, map[int]string{20: "MARK_B1"}))

	p := e.openPage(1700, 900)
	p.openSession(id)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	// The frame is read as the lines it lies on, per side, and the entry of the list that is marked.
	read := `(() => { const lines = (side) => { const ed = document.querySelector(".review-editor .editor." + side); if (!ed) return ""; const tops = [...ed.querySelectorAll(".review-current")].map((m) => Math.round(m.getBoundingClientRect().top));
			return [...ed.querySelectorAll(".view-line")].filter((l) => tops.includes(Math.round(l.getBoundingClientRect().top))).map((l) => l.textContent.replaceAll("\u00a0", " ").trim()).sort().join(" + "); };
		const first = document.querySelector(".review-editor .editor.modified .review-current-first, .review-editor .editor.original .review-current-first");
		return { at: document.querySelector(".review-nav .at")?.textContent ?? "", old: lines("original"), new: lines("modified"), list: [...document.querySelectorAll(".review-changes li.on")].map((l) => l.querySelector(".name").textContent).join(" + "),
			frame: first ? getComputedStyle(first).borderTopColor + " " + getComputedStyle(first).borderTopWidth : "" }; })()`
	type state struct{ At, Old, New, List, Frame string }
	step := func(how string, want state) {
		t.Helper()
		var got state
		for end := time.Now().Add(6 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			p.eval(read, &got)
			got.Frame = ""
			if got == want {
				return
			}
			if time.Now().After(end) {
				p.shot("review-current-failed")
				t.Fatalf("after %s:\n got %+v\nwant %+v", how, got, want)
			}
		}
	}
	next, prev := `document.querySelector(".review-nav button[aria-label='Next']")`, `document.querySelector(".review-nav button[aria-label='Previous']")`
	step("opening the review", state{At: "Change 1 of 5", Old: "// line 5", New: "const MARK_A1 = 5;", List: "const MARK_A1 = 5;"})
	var frame struct{ Frame string }
	p.eval(read, &frame)
	if frame.Frame != "rgb(255, 255, 255) 1px" {
		t.Fatalf("the frame of the current change: %q", frame.Frame)
	}
	p.tap(next)
	step("Next to a change in view beside the first", state{At: "Change 2 of 5", Old: "// line 12 + // line 13", New: "const MARK_A2 = 12; + const MARK_A2b = 13;", List: "const MARK_A2 = 12;"})
	p.shot("review-current")
	p.tap(next)
	step("Next to a change that only adds a line", state{At: "Change 3 of 5", New: "const MARK_A3 = 0;", List: "const MARK_A3 = 0;"})
	p.tap(next)
	step("Next to a change further down", state{At: "Change 4 of 5", Old: "// line 250", New: "const MARK_A4 = 250;", List: "const MARK_A4 = 250;"})
	p.tap(next)
	step("Next into another file", state{At: "Change 5 of 5", Old: "// line 20", New: "const MARK_B1 = 20;", List: "const MARK_B1 = 20;"})
	p.tap(prev)
	step("Previous into the first file", state{At: "Change 4 of 5", Old: "// line 250", New: "const MARK_A4 = 250;", List: "const MARK_A4 = 250;"})
	// A click on a change in the list moves the frame too, and a file opened from the tree marks its first change.
	p.click(`document.querySelectorAll(".review-changes li")[1]`)
	step("a click in the list of changes", state{At: "Change 2 of 5", Old: "// line 12 + // line 13", New: "const MARK_A2 = 12; + const MARK_A2b = 13;", List: "const MARK_A2 = 12;"})
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent.startsWith("b_other.ts"))`)
	step("opening another file from the tree", state{At: "Change 5 of 5", Old: "// line 20", New: "const MARK_B1 = 20;", List: "const MARK_B1 = 20;"})
}

// The frame of the current change starts on a line the editor colors for it, on both sides, for every change
// of a file whose changes sit close together: modified lines, lines only added, lines only taken away. Changed lines
// up to 5 unchanged lines apart are one change, so a frame holds the unchanged lines between them too.
func TestReviewFrameLiesOnTheChangedLines(t *testing.T) {
	e := newEnv(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	before := []string{
		`import { Separator } from "ui/components/separator";`,
		`import { Legacy } from "ui/components/legacy";`,
		`import { LegacyRow } from "ui/components/legacy-row";`,
		`import { LegacyCell } from "ui/components/legacy-cell";`,
		`import { Tooltip, TooltipContent, TooltipTrigger } from "ui/components/tooltip";`,
		`import { childCrid, childOf, specRow } from "ui/lib/editable-table";`,
		`import { useMemo, useState } from "react";`,
		`import { createPortal } from "react-dom";`,
		`import { toast } from "sonner";`,
		`import { useStore } from "zustand";`,
		`import { runWorkflowFunction } from "../../hooks/workflow-functions";`,
		`import { buildConfigurationExportRef } from "../../lib/file-download-tokens";`,
		`import { useKettlewebClient } from "../../lib/kettleweb/use-kettleweb-client";`,
		`import { oldHelper } from "../../lib/old-helper";`,
		`import { last } from "../../lib/last";`,
	}
	after := []string{
		`import { Separator } from "ui/components/separator";`,
		`import { TableAlert } from "ui/components/editable-table";`,
		`import { Tooltip, TooltipContent, TooltipTrigger } from "ui/components/tooltip";`,
		`import { childCrid, childOf, specRow } from "ui/lib/editable-table";`,
		`import { useRouter } from "@tanstack/react-router";`,
		`import { useEffect, useMemo, useState } from "react";`,
		`import { createPortal } from "react-dom";`,
		`import { toast } from "sonner";`,
		`import { useStore } from "zustand";`,
		`import { FeatureFlagNames } from "../../constants/feature-flags";`,
		`import { useFeatureFlag } from "../../hooks/use-feature-flags";`,
		`import { runWorkflowFunction } from "../../hooks/workflow-functions";`,
		`import { downloadFile } from "../../lib/download";`,
		`import { buildConfigurationBcSetRef, buildConfigurationExportRef } from "../../lib/file-download-tokens";`,
		`import { useKettlewebClient } from "../../lib/kettleweb/use-kettleweb-client";`,
		`import { last } from "../../lib/last";`,
	}
	filler := strings.Repeat("// filler\n", 20)
	git(e.work, "init", "-q", "-b", "trunk")
	os.WriteFile(filepath.Join(e.work, "table.tsx"), []byte(strings.Join(before, "\n")+"\n"+filler), 0o644)
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	os.WriteFile(filepath.Join(c.Dir, "table.tsx"), []byte(strings.Join(after, "\n")+"\n"+filler), 0o644)

	p := e.openPage(1900, 900)
	p.openSession(id)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	p.until(`document.querySelector(".review-nav .at") && document.querySelector(".review-editor .editor.modified .line-insert")`)
	// Per side: the line numbers the frame lies on, and the runs of lines the editor colors as changed.
	read := `(() => { const side = (name, colored) => { const ed = document.querySelector(".review-editor .editor." + name); const tops = (sel) => new Set([...ed.querySelectorAll(sel)].map((m) => Math.round(m.getBoundingClientRect().top)));
			const framed = tops(".view-overlays .review-current"), marked = tops(".view-overlays ." + colored); const rows = [...ed.querySelectorAll(".margin-view-overlays > div")].map((d) => [Math.round(d.getBoundingClientRect().top), d.querySelector(".line-numbers")?.textContent]).filter((r) => r[1]).sort((a, b) => a[0] - b[0]);
			const runs = []; let run = []; for (const [top, n] of rows) { if (marked.has(top)) run.push(n); else if (run.length) { runs.push(run.join(",")); run = []; } } if (run.length) runs.push(run.join(","));
			return { frame: rows.filter((r) => framed.has(r[0])).map((r) => r[1]).join(","), runs }; };
		return { at: document.querySelector(".review-nav .at").textContent, old: side("original", "line-delete"), new: side("modified", "line-insert") }; })()`
	type side struct {
		Frame string
		Runs  []string
	}
	var got struct {
		At       string
		Old, New side
	}
	// The frame is right when there is a frame at all, it has moved on from the change before, and on each side no colored
	// run reaches into it from above and it starts and ends on the colored runs in it. Changes up to 5 lines apart are one
	// change, which starts and ends where git's diff does: that may be the line next to a colored run, as the editor
	// colors the lines by its own diff, which also takes in the empty last line of a file.
	fits := func(frame string, runs []string) bool {
		if frame == "" {
			return true
		}
		span := func(lines string) (first, last int) {
			n := strings.Split(lines, ",")
			first, _ = strconv.Atoi(n[0])
			last, _ = strconv.Atoi(n[len(n)-1])
			return first, last
		}
		first, last := span(frame)
		top, bottom := last+1, first-1
		for _, run := range runs {
			a, b := span(run)
			if a < first && b >= first {
				return false
			}
			if a >= first && a <= last {
				top, bottom = min(top, a), max(bottom, min(b, last))
			}
		}
		return top <= bottom && top-first <= 1 && last-bottom <= 1
	}
	last := ""
	walk := func(what string) {
		t.Helper()
		p.click(`document.querySelector(".review-changes li")`)
		p.until(`document.querySelector(".review-nav .at").textContent.startsWith("Change 1 of")`)
		var total int
		p.eval(`Number(document.querySelector(".review-nav .at").textContent.split(" of ")[1])`, &total)
		if total < 1 {
			t.Fatalf("%s: only %d changes in the file", what, total)
		}
		for n := 1; n <= total; n++ {
			want := fmt.Sprintf("Change %d of %d", n, total)
			ok := func() bool {
				p.eval(read, &got)
				frame := got.Old.Frame + "|" + got.New.Frame
				return got.At == want && frame != "|" && frame != last && fits(got.Old.Frame, got.Old.Runs) && fits(got.New.Frame, got.New.Runs)
			}
			for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(100 * time.Millisecond) {
				if time.Now().After(end) {
					p.shot("review-frame-failed")
					t.Fatalf("%s, %s: the frame lies on old lines %q and new lines %q, after %q; the editor colors old %q and new %q", what, want, got.Old.Frame, got.New.Frame, last, got.Old.Runs, got.New.Runs)
				}
			}
			last = got.Old.Frame + "|" + got.New.Frame
			if n == 3 {
				p.shot("review-frame")
			}
			p.click(`document.querySelector(".review-nav button[aria-label='Next']")`)
		}
	}
	walk("as the turn left the file")

	// The agent goes on working: lines come in above the changes and one change is rewritten, with no turn ending. The
	// file is read again when it is opened, and the frame lies on its lines as they are now.
	now := append([]string{`import { early } from "early";`, `import { earlier } from "earlier";`, `import { earliest } from "earliest";`}, after...)
	now[8] = `import { useEffect, useMemo, useRef, useState } from "react";`
	os.WriteFile(filepath.Join(c.Dir, "other.ts"), []byte("export const other = 1;\n"), 0o644)
	os.WriteFile(filepath.Join(c.Dir, "table.tsx"), []byte(strings.Join(now, "\n")+"\n"+filler), 0o644)
	p.click(`document.querySelector(".review-head button[aria-label='Refresh']")`)
	p.until(`[...document.querySelectorAll(".review-tree .file")].some((li) => li.textContent.startsWith("other.ts"))`)
	now = append([]string{`import { zero } from "zero";`}, now...)
	os.WriteFile(filepath.Join(c.Dir, "table.tsx"), []byte(strings.Join(now, "\n")+"\n"+filler), 0o644)
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent.startsWith("other.ts"))`)
	p.until(`document.querySelector(".review-path .mono").textContent === "other.ts"`)
	p.click(`[...document.querySelectorAll(".review-tree .file")].find((li) => li.textContent.startsWith("table.tsx"))`)
	p.until(`[...document.querySelectorAll(".review-editor .editor.modified .view-line")].some((l) => l.textContent.includes("zero"))`)
	last = ""
	walk("after the agent changed the file again")
}

// Each pull request of a session has a button that opens the review of exactly its changes, also when it is merged and
// its branch is gone. A session with pull requests has no other review button; one without keeps the general one.
func TestReviewOfEachPullRequest(t *testing.T) {
	e := newEnv(t, "KK_PR_INTERVAL=0s")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(e.work, "init", "-q", "-b", "trunk")
	write(e.work, "a.ts", "export const a = 1;\n")
	write(e.work, "b.ts", "export const b = 1;\n")
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	trunk := git(e.work, "rev-parse", "HEAD")
	// A pull request that was merged long ago: its commit is still in the repository, its branch is not.
	git(e.work, "switch", "-q", "-c", "old-work")
	write(e.work, "b.ts", "export const b = 2;\n")
	git(e.work, "commit", "-q", "-am", "old work")
	merged := git(e.work, "rev-parse", "HEAD")
	git(e.work, "switch", "-q", "trunk")
	git(e.work, "branch", "-q", "-D", "old-work")

	plain := e.mustKK("new", "claude", "-C", e.work, "No pull request here")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	write(c.Dir, "a.ts", "export const a = 2;\n")
	git(c.Dir, "commit", "-q", "-am", "work")
	write(c.Dir, "c.ts", "export const c = 1;\n")
	open := fakePR(4, "feat(export): export invoices as csv with a header row and quoted customer names", "OPEN", "export-invoices-as-csv-"+id)
	old := fakePR(5, "fix(router): connect to systems whose certificate is larger than the buffer", "MERGED", "old-work")
	old["headRefOid"], old["baseRefOid"] = merged, trunk
	lost := fakePR(6, "fix(router): return only the transport asked for from a read", "CLOSED", "lost-work")
	lost["headRefOid"] = "1111111111111111111111111111111111111111"
	draft := fakePR(7, "fix(router): read a transport from the transport tables when it is locked", "OPEN", "export-invoices-as-csv-"+id)
	draft["isDraft"] = true
	open["additions"], open["deletions"], open["changedFiles"] = 1240, 3, 2
	old["additions"], old["deletions"], old["changedFiles"] = 1, 1, 1
	e.ghPRs(open, old, lost, draft, fakePR(8, "chore: an older merged one", "MERGED", "older"), fakePR(9, "chore: an older closed one", "CLOSED", "oldest"))
	e.mustKK("send", id, "run: gh pr edit 5 && gh pr edit 6 && gh pr edit 8 && gh pr edit 9")
	e.waitFor("pull requests", id, func(c convView) bool { return len(c.PRs) == 6 && c.PRs[5].State != "" })
	e.waitFor("the other session", plain, turnEnded)

	p := e.openPage(1400, 900)
	p.openSession(id)
	panel := fmt.Sprintf(`document.querySelector("#panel-%s")`, id)
	p.until(panel + `?.querySelectorAll(".pr-row button").length === 4`)
	// Four rows show, the ones that still need work first, and the rest waits behind a button. Every row has its
	// button and lies on a line of its own, the session has no general button, and the header keeps its width, wide and
	// narrow. The state has the color of its token and keeps its word.
	var head struct {
		Buttons []string
		General bool
		Fits    bool
		OneLine bool
		Stacked bool
		Colors  []string
		More    string
	}
	read := `(() => { const p = ` + panel + `, h = p.querySelector(".conv-head"), box = h.getBoundingClientRect(); const rows = [...p.querySelectorAll(".pr-row")];
		return { buttons: rows.map((r) => r.querySelector(".mono").textContent + " " + r.querySelector(".state").textContent + " " + r.querySelector("button").getAttribute("aria-label")), general: !!p.querySelector(".conv-head .actions button[aria-label='Review']"),
			fits: h.scrollWidth <= h.clientWidth && rows.every((r) => { const b = r.getBoundingClientRect(); return b.left >= box.left && b.right <= box.right; }), oneLine: rows.every((r) => r.getBoundingClientRect().height < 30),
			stacked: rows.every((r, i) => i === 0 || (r.getBoundingClientRect().top >= rows[i - 1].getBoundingClientRect().bottom && r.getBoundingClientRect().left === rows[0].getBoundingClientRect().left)) && [...p.querySelectorAll(".pr-extras > *")].every((x) => x.getBoundingClientRect().top >= rows[rows.length - 1].getBoundingClientRect().bottom),
			colors: rows.map((r) => { const s = r.querySelector(".state"), probe = document.createElement("i"); probe.style.color = "var(--pr-" + s.textContent + ")"; document.body.append(probe); const want = getComputedStyle(probe).color; probe.remove();
				return s.textContent + (getComputedStyle(s).color === want && getComputedStyle(s.querySelector(".dot")).backgroundColor === want ? " token" : " " + getComputedStyle(s).color); }),
			more: p.querySelector(".pr-extras > button")?.textContent ?? "" }; })()`
	for _, width := range []int{1400, 1100} {
		p.resize(width, 900)
		p.eval(read, &head)
		if !slices.Equal(head.Buttons, []string{"#4 open Review #4", "#7 draft Review #7", "#5 merged Review #5", "#8 merged Review #8"}) || head.General || !head.Fits || !head.OneLine || !head.Stacked || head.More != "2 more pull requests" {
			t.Fatalf("the header at %d wide: %+v", width, head)
		}
		if !slices.Equal(head.Colors, []string{"open token", "draft token", "merged token", "merged token"}) {
			t.Fatalf("the colors of the states: %q", head.Colors)
		}
		p.shot(fmt.Sprintf("pr-rows-%d", width))
	}
	// A row shows the size of its pull request as GitHub counts it, added lines green and removed ones red, and nothing
	// for one GitHub gave no size.
	var sizes []string
	p.eval(`[...`+panel+`.querySelectorAll(".pr-row")].map((r) => { const s = r.querySelector(".size"); if (!s) return ""; const probe = (v) => { const i = document.createElement("i"); i.style.color = "var(" + v + ")"; document.body.append(i); const c = getComputedStyle(i).color; i.remove(); return c; };
		return [...s.children].map((x) => x.textContent).join(" ") + (getComputedStyle(s.querySelector(".add")).color === probe("--diff-add-text") && getComputedStyle(s.querySelector(".del")).color === probe("--diff-del-text") ? " colored" : " plain"); })`, &sizes)
	if !slices.Equal(sizes, []string{"+1240 −3 2 files colored", "", "+1 −1 1 file colored", ""}) {
		t.Fatalf("the sizes of the pull requests: %q", sizes)
	}
	p.resize(1400, 900)
	// The states have four colors that differ, and the rest of the row has none of them.
	var tokens []string
	p.eval(`["open", "draft", "merged", "closed"].map((s) => getComputedStyle(document.documentElement).getPropertyValue("--pr-" + s).trim() && (() => { const probe = document.createElement("i"); probe.style.color = "var(--pr-" + s + ")"; document.body.append(probe); const c = getComputedStyle(probe).color; probe.remove(); return c; })())`, &tokens)
	if slices.Contains(tokens, "") || len(slices.Compact(slices.Sorted(slices.Values(tokens)))) != 4 {
		t.Fatalf("the state tokens: %q", tokens)
	}
	// The rest of the rows comes on a click, closed ones in their color.
	p.click(panel + `.querySelector(".pr-extras > button")`)
	p.until(panel + `.querySelectorAll(".pr-row").length === 6`)
	p.eval(read, &head)
	if !slices.Equal(head.Buttons[4:], []string{"#6 closed Review #6", "#9 closed Review #9"}) || !slices.Equal(head.Colors[4:], []string{"closed token", "closed token"}) || !head.Stacked || head.More != "Fewer pull requests" {
		t.Fatalf("every pull request: %+v", head)
	}
	p.shot("pr-rows-all")

	compare := `document.querySelector(".review-head select")?.value`
	changed := `[...document.querySelectorAll(".review-tree .file")].filter((li) => li.querySelector(".mark")).map((li) => li.textContent).join(" ")`
	back := `document.querySelector(".review-head button[aria-label='Back to chat']")`
	review := func(n int) string {
		return fmt.Sprintf(`%s.querySelector(".pr-row button[aria-label='Review #%d']")`, panel, n)
	}
	// The open pull request: what is committed on its branch, without what is not committed yet.
	p.click(review(4))
	p.until(compare + ` === "pr:4" && ` + changed + ` === "a.tsM" && location.hash.endsWith("/` + id + `@pr:4")`)
	p.shot("pr-review")
	p.click(back)
	// The merged one, whose branch is gone, by the commit GitHub names.
	p.click(review(5))
	p.until(compare + ` === "pr:5" && ` + changed + ` === "b.tsM"`)
	p.until(`[...document.querySelectorAll(".review-editor .editor.modified .view-line")].some((l) => l.textContent.replaceAll(" ", " ").includes("export const b = 2;"))`)
	p.click(back)
	// One whose commits are nowhere says so, and leads on to the whole session.
	p.click(review(6))
	p.until(`document.querySelector(".review-empty p")?.textContent.includes("The changes of pull request #6 cannot be shown here")`)
	p.shot("pr-review-gone")
	p.click(`document.querySelector(".review-empty button")`)
	p.until(compare + ` === "all" && ` + changed + ` === "a.tsM c.tsA"`)
	// The Compare choice moves the address along, and an address with a pull request leads to its review.
	p.eval(`(() => { const s = document.querySelector(".review-head select"); s.value = "pr:7"; s.dispatchEvent(new Event("change", { bubbles: true })); })()`, nil)
	p.until(`location.hash.endsWith("/` + id + `@pr:7") && ` + changed + ` === "a.tsM"`)
	p.eval(`location.hash = location.hash.replace("@pr:7", "@pr:5")`, nil)
	p.until(compare + ` === "pr:5" && ` + changed + ` === "b.tsM"`)
	p.click(back)
	// The letter underlined on a row's button opens that row's review.
	var key string
	p.eval(review(4)+`.dataset.key`, &key)
	if key == "" {
		t.Fatal("the review button of a row has no letter")
	}
	p.eval(`document.activeElement?.blur()`, nil)
	p.press(key, int(strings.ToUpper(key)[0]), key)
	p.until(compare + ` === "pr:4" && document.querySelector(".review-window").open`)
	p.click(back)

	// A session without a pull request keeps the one button, which opens everything it changed.
	p.openSession(plain)
	general := fmt.Sprintf(`document.querySelector("#panel-%s .conv-head .actions button[aria-label='Review']")`, plain)
	p.until(general + fmt.Sprintf(` && !document.querySelector("#panel-%s .pr-row")`, plain))
	p.click(general)
	p.until(compare + ` === "all" && location.hash.endsWith("/` + plain + `") && document.querySelector(".review-head h1").textContent.includes("No pull request")`)
}

// The review stands in four columns: the changes, the file tree, the file and the chat of the review agent.
func TestReviewLayout(t *testing.T) {
	e := newEnv(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(dir, name, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lines := func(changed ...int) string {
		var out []string
		for i := 1; i <= 40; i++ {
			l := fmt.Sprintf("const line%d = %d;", i, i)
			if slices.Contains(changed, i) {
				l = fmt.Sprintf("const line%d = %d * 2;", i, i)
			}
			out = append(out, l)
		}
		return strings.Join(out, "\n") + "\n"
	}
	git(e.work, "init", "-q", "-b", "trunk")
	write(e.work, "src/a.ts", lines())
	write(e.work, "docs/readme.md", "# Readme\n")
	git(e.work, "add", ".")
	git(e.work, "commit", "-q", "-m", "first")
	id := e.mustKK("new", "claude", "-w", "-C", e.work, "Export invoices as CSV")
	c := e.waitFor("answer", id, turnEnded)
	write(c.Dir, "src/a.ts", lines(3, 9, 20))

	p := e.openPage(1700, 900)
	p.openSession(id)
	p.click(`document.querySelector(".conv-head button[aria-label='Review']")`)
	p.until(`document.querySelector(".review-nav .at")?.textContent === "Change 1 of 2" && document.querySelector(".review-editor .view-line")`)
	var columns []string
	p.eval(`[...document.querySelector(".review-body").children].map((el) => el.className)`, &columns)
	if !slices.Equal(columns, []string{"review-side", "review-side review-files", "review-file", "review-chat"}) {
		t.Fatalf("the columns: %q", columns)
	}
	var chat string
	p.eval(`document.querySelector(".review-chat").textContent`, &chat)
	if chat != "No review agent yet. It starts with the first comment." {
		t.Fatalf("the chat before a comment: %q", chat)
	}
	// Lines 3 and 9 have 5 unchanged lines between them and are one change; line 20 is another.
	var list []string
	p.eval(`[...document.querySelectorAll(".review-changes li .where")].map((li) => li.textContent)`, &list)
	if !slices.Equal(list, []string{"a.ts:3", "a.ts:20"}) {
		t.Fatalf("the changes: %q", list)
	}
	p.shot("review-layout")

	tree := `[...document.querySelectorAll(".review-tree li")].map((li) => li.textContent).join(",")`
	var all, changed string
	p.eval(tree, &all)
	p.click(`document.querySelector(".review-files button[aria-label='Changed only']")`)
	p.until(`document.querySelector(".review-files button[aria-label='Changed only']").classList.contains("on")`)
	p.eval(tree, &changed)
	if all != "docs,src,a.tsM" || changed != "src,a.tsM" {
		t.Fatalf("the tree with every file: %q, with the changed ones: %q", all, changed)
	}
	p.shot("review-layout-changed-only")

	// The first comment starts the review agent, whose chat comes into the column with its message field.
	comment := map[string]any{"path": "src/a.ts", "side": "new", "line": 3, "end": 3, "quote": "const line3 = 3 * 2;", "compare": "all", "text": "Why double it?"}
	if code, body := e.post("/api/conversations/"+id+"/review/threads", comment); code != 200 {
		t.Fatalf("comment: %d %s", code, body)
	}
	p.until(`document.querySelector(".review-chat .conversation .feed") && document.querySelector(".review-chat .prompt textarea") && document.querySelector(".review-chat .conv-head h1")?.textContent === "Review agent"`)
	p.until(`document.querySelector(".review-chat .feed").textContent.includes("Why double it?")`)
	p.shot("review-layout-agent")
}
