package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"go.yaml.in/yaml/v3"
)

const shopPage = `<!doctype html><title>Shop</title>
<h1>Shop</h1>
<p>Welcome to <b>the</b> shop.</p>
<nav><a href="/second">Second page</a></nav>
<form onsubmit="event.preventDefault(); document.querySelector('#out').textContent = 'Hello ' + this.name.value + ' in ' + this.size.value">
  <label>Name <input name="name" value="old"></label>
  <label>Password <input name="secret" type="password" value="hunter2"></label>
  <select name="size" aria-label="Size"><option value="s">Small</option><option value="l">Large</option></select>
  <button>Greet</button>
</form>
<div id="out"></div>
<div style="display:none">Hidden words</div>
<div style="cursor:pointer" onclick="console.log('asked'); document.querySelector('#out').textContent = confirm('Sure?') ? 'yes' : 'no'">Ask me</div>
<a href="/popup" target="_blank">Open a window</a>`

// browserEnv is a kk whose browser is a kk app of the test's own, without a window on the screen and closed when the
// test ends. A test that measures time runs alone.
func browserEnv(t *testing.T, alone ...bool) (*env, string) {
	desktop, _ := filepath.Abs("../desktop")
	electron := filepath.Join(desktop, "node_modules/electron/dist/electron")
	if runtime.GOOS == "darwin" {
		electron = filepath.Join(desktop, "node_modules/electron/dist/Electron.app/Contents/MacOS/Electron")
	}
	if _, err := os.Stat(electron); err != nil {
		t.Skip("needs the app's Electron: npm install in desktop")
	}
	start := newEnv
	if len(alone) > 0 {
		start = newSerialEnv
	}
	e := start(t)
	command, _ := yaml.Marshal(map[string][]string{"command": {"env", "KK_APP_HIDDEN=1", "KK_BIN=" + kkBin, electron, desktop}})
	if err := os.WriteFile(filepath.Join(e.home, "desktop.yaml"), command, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// An app that was started has its user data, where Chromium notes the process that holds it as host-pid.
		data := filepath.Join(e.home, "app")
		if _, err := os.Stat(data); err != nil {
			return
		}
		pid := 0
		for end := time.Now().Add(20 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			lock, _ := os.Readlink(filepath.Join(data, "SingletonLock"))
			pid, _ = strconv.Atoi(lock[strings.LastIndex(lock, "-")+1:])
		}
		if pid == 0 {
			t.Error("the app of the test was started and never ran")
			return
		}
		syscall.Kill(pid, syscall.SIGTERM)
		for end := time.Now().Add(20 * time.Second); syscall.Kill(pid, 0) == nil && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		}
		// The app's helpers write into its user data for a moment after it.
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
			if _, err := os.Stat(data); err != nil {
				break
			}
			os.RemoveAll(data)
		}
	})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/second":
			fmt.Fprint(w, `<!doctype html><title>Second</title><h1>Second page</h1>`)
		case "/popup":
			fmt.Fprint(w, `<!doctype html><title>Popup</title><button onclick="window.close()">Close me</button>`)
		default:
			fmt.Fprint(w, shopPage)
		}
	}))
	t.Cleanup(site.Close)
	return e, site.URL
}

// appPage is kk's own page in the window of the test's kk app, which runs once the browser was used.
func (e *env) appPage() *page {
	t := e.t
	t.Helper()
	var socket string
	for end := time.Now().Add(20 * time.Second); socket == ""; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the app does not show kk")
		}
		data, _ := os.ReadFile(filepath.Join(e.home, "app", "DevToolsActivePort"))
		port, _, found := strings.Cut(string(data), "\n")
		if !found {
			continue
		}
		resp, err := http.Get("http://127.0.0.1:" + port + "/json/list")
		if err != nil {
			continue
		}
		var targets []struct {
			URL    string `json:"url"`
			Socket string `json:"webSocketDebuggerUrl"`
		}
		json.NewDecoder(resp.Body).Decode(&targets)
		resp.Body.Close()
		for _, target := range targets {
			if strings.HasPrefix(target.URL, "http://"+e.addr) {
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
	p.until(`document.querySelector("nav.tabs")`)
	return p
}

// placed is where the app shows the page of a tab over kk's page, or nil while it does not.
func (e *env) placed(id string) *struct{ X, Y, Width, Height float64 } {
	e.t.Helper()
	var tabs map[string]struct {
		Shown *struct{ X, Y, Width, Height float64 }
	}
	ctx, cancel := cdpContext()
	defer cancel()
	if err := askApp(ctx, e.home, "GET", "/tabs", &tabs); err != nil {
		e.t.Fatal(err)
	}
	return tabs[id].Shown
}

// mcpClient talks to `kk mcp` the way an agent does.
type mcpClient struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Reader
	next int
}

func (e *env) mcp(conversation string) *mcpClient {
	e.t.Helper()
	cmd := exec.Command(kkBin, "mcp", conversation)
	cmd.Env = e.environ()
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		in.Close()
		cmd.Wait()
	})
	return &mcpClient{t: e.t, in: in, out: bufio.NewReader(out)}
}

func (m *mcpClient) request(method string, params any, result any) {
	m.t.Helper()
	m.next++
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.next, "method": method, "params": params})
	if _, err := m.in.Write(append(data, '\n')); err != nil {
		m.t.Fatal(err)
	}
	line, err := m.out.ReadBytes('\n')
	if err != nil {
		m.t.Fatalf("%s: %v", method, err)
	}
	var answer struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(line, &answer); err != nil || answer.ID != m.next {
		m.t.Fatalf("%s: bad answer %s", method, line)
	}
	if answer.Error != nil {
		m.t.Fatalf("%s: %s", method, answer.Error)
	}
	if result != nil {
		json.Unmarshal(answer.Result, result)
	}
}

// tool calls a browser tool and returns its text, failing the test when the tool failed.
func (m *mcpClient) tool(name string, args map[string]any) string {
	m.t.Helper()
	text, failed := m.try(name, args)
	if failed {
		m.t.Fatalf("%s %v: %s", name, args, text)
	}
	return text
}

func (m *mcpClient) try(name string, args map[string]any) (string, bool) {
	m.t.Helper()
	var r toolResult
	m.request("tools/call", map[string]any{"name": name, "arguments": args}, &r)
	if len(r.Content) == 0 {
		m.t.Fatalf("%s: no content", name)
	}
	if r.Content[0].Type == "image" {
		return r.Content[0].MimeType + " " + r.Content[0].Data, r.IsError
	}
	return r.Content[0].Text, r.IsError
}

// ref finds the ref of the snapshot line that contains text.
func (m *mcpClient) ref(snapshot, text string) string {
	m.t.Helper()
	for _, line := range strings.Split(snapshot, "\n") {
		if strings.Contains(line, text) {
			if _, rest, ok := strings.Cut(line, "[ref="); ok {
				return rest[:strings.Index(rest, "]")]
			}
		}
	}
	m.t.Fatalf("no ref for %q in:\n%s", text, snapshot)
	return ""
}

func wants(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Fatalf("missing %q in:\n%s", p, text)
		}
	}
}

func (e *env) tabs() []tabView {
	e.t.Helper()
	_, out := e.request("GET", "/api/browser", nil)
	var tabs []tabView
	json.Unmarshal(out, &tabs)
	return tabs
}

func TestBrowserTools(t *testing.T) {
	e, site := browserEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	m := e.mcp(id)

	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	m.request("initialize", map[string]any{"protocolVersion": "2025-06-18"}, &init)
	if init.ProtocolVersion != "2025-06-18" {
		t.Fatalf("protocol version %q", init.ProtocolVersion)
	}
	var list struct {
		Tools []mcpTool `json:"tools"`
	}
	m.request("tools/list", nil, &list)
	if len(list.Tools) != len(browserTools) {
		t.Fatalf("%d tools listed", len(list.Tools))
	}
	if len(e.tabs()) != 0 {
		t.Fatal("a tab before the first tool call")
	}

	wants(t, m.tool("browser_navigate", map[string]any{"url": site}), `"Shop"`, site)
	snap := m.tool("browser_snapshot", nil)
	wants(t, snap, "Page: Shop", `heading "Shop"`, "text: Welcome to the shop.", `link "Second page"`, `textbox "Name"`, `value "old"`, `combobox "Size"`, `"Small" "Large"`, `button "Greet"`, `clickable "Ask me"`, "has a value")
	for _, secret := range []string{"hunter2", "Hidden words"} {
		if strings.Contains(snap, secret) {
			t.Fatalf("the snapshot shows %q:\n%s", secret, snap)
		}
	}

	m.tool("browser_type", map[string]any{"ref": m.ref(snap, `textbox "Name"`), "text": "Ada"})
	wants(t, m.tool("browser_select", map[string]any{"ref": m.ref(snap, "combobox"), "value": "Large"}), "Large")
	m.tool("browser_click", map[string]any{"ref": m.ref(snap, `button "Greet"`)})
	wants(t, m.tool("browser_snapshot", nil), "Hello Ada in l")
	m.tool("browser_type", map[string]any{"ref": m.ref(snap, `textbox "Name"`), "text": "Bob", "submit": true})
	m.tool("browser_wait", map[string]any{"text": "Hello Bob"})
	wants(t, m.tool("browser_evaluate", map[string]any{"expression": "[innerWidth, innerHeight, navigator.webdriver, /Headless|Electron/.test(navigator.userAgent), document.visibilityState, document.hasFocus()]"}), `[1440,900,false,false,"visible",true]`)

	wants(t, m.tool("browser_click", map[string]any{"ref": m.ref(snap, "Ask me")}), "confirm dialog", "Sure?")
	if text, failed := m.try("browser_snapshot", nil); !failed || !strings.Contains(text, "browser_dialog") {
		t.Fatalf("a snapshot behind a dialog: %s", text)
	}
	m.tool("browser_dialog", map[string]any{"accept": true})
	wants(t, m.tool("browser_snapshot", nil), "text: yes")
	wants(t, m.tool("browser_console", nil), "log: asked")

	wants(t, m.tool("browser_click", map[string]any{"ref": m.ref(snap, "Second page")}), `"Second"`)
	wants(t, m.tool("browser_back", nil), `"Shop"`)
	if text, failed := m.try("browser_click", map[string]any{"ref": "e999"}); !failed || !strings.Contains(text, "new browser_snapshot") {
		t.Fatalf("a click on a missing ref: %s", text)
	}
	if shot := m.tool("browser_screenshot", nil); !strings.HasPrefix(shot, "image/jpeg /9j/") {
		t.Fatalf("screenshot: %.40s", shot)
	}

	// A window the page opens takes the tab over until it closes.
	snap = m.tool("browser_snapshot", nil)
	wants(t, m.tool("browser_click", map[string]any{"ref": m.ref(snap, "Open a window")}), `"Popup"`)
	snap = m.tool("browser_snapshot", nil)
	m.tool("browser_click", map[string]any{"ref": m.ref(snap, "Close me")})
	wants(t, m.tool("browser_snapshot", nil), "Page: Shop")

	if tabs := e.tabs(); len(tabs) != 1 || tabs[0].ID != id || tabs[0].Title != "Shop" {
		t.Fatalf("tabs: %+v", tabs)
	}

	// kk restarts on every redeploy; the browser and the page stay.
	m.tool("browser_evaluate", map[string]any{"expression": "window.kept = 42"})
	e.stop()
	e.start()
	wants(t, m.tool("browser_evaluate", map[string]any{"expression": "window.kept"}), "42")
	if tabs := e.tabs(); len(tabs) != 1 || tabs[0].ID != id {
		t.Fatalf("tabs after a restart: %+v", tabs)
	}

	other := e.mcp("nobody")
	if text, failed := other.try("browser_snapshot", nil); !failed {
		t.Fatalf("a tab for no conversation: %s", text)
	}
	e.mustKK("close", id)
	for end := time.Now().Add(5 * time.Second); len(e.tabs()) != 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the tab outlived its conversation")
		}
	}
}

// Every agent is started with kk's MCP server for the tab of its own conversation.
func TestBrowserToolsReachAgents(t *testing.T) {
	e := newEnv(t)
	for _, harness := range []string{"claude", "codex", "cursor"} {
		id := e.mustKK("new", harness, "-C", e.work, "hello")
		e.waitFor("the start of "+harness, id, func(c convView) bool { return c.Status != statusStarting })
		data, _ := os.ReadFile(filepath.Join(e.fake, "argv.log"))
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		var argv []string
		json.Unmarshal([]byte(lines[len(lines)-1]), &argv)
		line := strings.Join(argv, " ")
		switch harness {
		case "claude":
			wants(t, line, `--mcp-config {"mcpServers":{"kk":{"args":["mcp","`+id+`"],"command":"`+kkBin+`"}}}`)
		case "codex":
			wants(t, line, `-c mcp_servers.kk.command="`+kkBin+`" -c mcp_servers.kk.args=["mcp","`+id+`"]`)
		case "cursor":
			plugin, _ := os.ReadFile(filepath.Join(e.home, "hooks", "cursor", "mcp.json"))
			wants(t, string(plugin), `"command": "`+kkBin+`"`, `"${env:KK_CONVERSATION}"`)
		}
	}
}

func close2(a, b float64) bool { return a-b < 1.5 && b-a < 1.5 }

// The Browser view of a chat in the app shows the session's tab itself: the page lies over the stage, as large as the
// stage, and goes away while something covers the stage or the view is left.
func TestBrowserInChat(t *testing.T) {
	e, site := browserEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	m := e.mcp(id)
	m.tool("browser_navigate", map[string]any{"url": site})
	remote := func(expression string) string {
		t.Helper()
		return m.tool("browser_evaluate", map[string]any{"expression": expression})
	}
	until := func(expression, want string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			got := remote(expression)
			if got == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s is %s, want %s", expression, got, want)
			}
		}
	}
	until(`[innerWidth, innerHeight].join()`, `"1440,900"`)

	p := e.appPage()
	p.eval(`localStorage.setItem("kk.conductor", "hidden"); location.reload()`, nil)
	time.Sleep(500 * time.Millisecond)
	p.until(`document.querySelector("nav.tabs")`)
	p.openSession(id)
	if at := e.placed(id); at != nil {
		t.Fatalf("the page is shown before its view: %+v", at)
	}
	p.click(`[...document.querySelectorAll(".panels button")].find((b) => b.textContent.trim() === "Browser")`)
	p.until(`document.querySelector(".browser-bar input")?.value.startsWith("http://127.0.0.1")`)
	p.until(`document.querySelector(".conversation .prompt textarea")`)
	// overStage waits until the page lies exactly over the stage, and returns the stage.
	overStage := func() (stage struct{ X, Y, Width, Height float64 }) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			p.eval(`(() => { const r = document.querySelector(".browser-stage").getBoundingClientRect(); return { x: r.x, y: r.y, width: r.width, height: r.height } })()`, &stage)
			at := e.placed(id)
			if at != nil && close2(at.X, stage.X) && close2(at.Y, stage.Y) && close2(at.Width, stage.Width) && close2(at.Height, stage.Height) {
				return stage
			}
			if time.Now().After(end) {
				t.Fatalf("the page lies at %+v, the stage at %+v", at, stage)
			}
		}
	}
	gone := func(why string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); e.placed(id) != nil; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the page is still shown %s", why)
			}
		}
	}
	stage := overStage()
	if stage.Width < 300 || stage.Height < 300 {
		t.Fatalf("the stage: %+v", stage)
	}
	// The page is as large as the stage, so one pixel of it is one pixel of the screen.
	until(`[innerWidth, innerHeight].join()`, fmt.Sprintf(`"%.0f,%.0f"`, stage.Width, stage.Height))
	p.shot("browser-chat")

	// A dialog of kk covers the stage, and the page would lie over it.
	p.click(`[...document.querySelectorAll(".sidebar button")].find((b) => b.textContent.trim() === "New session")`)
	p.until(`document.querySelector(".overlay")`)
	gone("under a dialog of kk")
	p.eval(`document.querySelector(".overlay form").dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }))`, nil)
	p.until(`!document.querySelector(".overlay")`)
	overStage()

	// A dialog of the page is answered from kk, above the page.
	remote(`setTimeout(() => document.querySelector("div[onclick]").click(), 0); 1`)
	p.until(`document.querySelector(".browser-dialog")?.textContent.includes("Sure?")`)
	if below := overStage(); below.Y <= stage.Y {
		t.Fatalf("the stage under the dialog: %+v, before %+v", below, stage)
	}
	p.shot("browser-dialog")
	p.click(`[...document.querySelectorAll(".browser-dialog button")].find((b) => b.textContent.trim() === "Cancel")`)
	p.until(`!document.querySelector(".browser-dialog")`)
	until(`document.querySelector("#out").textContent`, `"no"`)

	// The address bar navigates the tab.
	p.eval(`(() => { const i = document.querySelector(".browser-bar input"); i.focus(); const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set; set.call(i, `+fmt.Sprintf("%q", site+"/second")+`); i.dispatchEvent(new Event("input", { bubbles: true })); i.form.requestSubmit() })()`, nil)
	until(`document.title`, `"Second"`)
	p.until(`document.querySelector(".browser-bar input").value.endsWith("/second")`)

	// Back in the chat nobody looks at the page, which takes the size of the settings again.
	p.click(`[...document.querySelectorAll(".panels button")].find((b) => b.textContent.trim() === "Chat")`)
	gone("after its view was left")
	until(`[innerWidth, innerHeight].join()`, `"1440,900"`)
}

// The Browser tab lists the tabs of kk's browser: those of the sessions and the user's own.
func TestBrowserTab(t *testing.T) {
	e, site := browserEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("idle", id, turnEnded)
	e.mustKK("title", id, "Shopping session")
	p := e.openPage(1440, 900)
	p.view("Browser")
	p.until(`document.querySelector(".browser-empty")?.textContent.startsWith("No tabs yet")`)
	p.shot("browser-empty")

	e.mcp(id).tool("browser_navigate", map[string]any{"url": site})
	tiles := `[...document.querySelectorAll(".browser-tabs .tile")].map((t) => t.innerText.replace(/\s+/g, " ").trim()).join("|")`
	p.until(tiles + ` === "Shopping session Shop"`)
	p.until(`document.querySelector(".browser-view .browser-bar input")?.value.startsWith("http://127.0.0.1")`)
	p.click(`[...document.querySelectorAll(".browser-view .sidebar button")].find((b) => b.textContent.trim() === "New tab")`)
	p.until(tiles + `.startsWith("Shopping session Shop|Your tab")`)
	p.until(`document.querySelector(".browser-tabs .tile.on")?.innerText.includes("Your tab")`)
	p.shot("browser-tab")
	if tabs := e.tabs(); len(tabs) != 2 {
		t.Fatalf("tabs: %+v", tabs)
	}
	p.click(`document.querySelector(".browser-tabs .tile.on button[aria-label='Close tab']")`)
	p.until(tiles + ` === "Shopping session Shop"`)
	p.until(`document.querySelector(".browser-tabs .tile.on")?.innerText.includes("Shopping session")`)
}
