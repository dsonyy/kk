package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// browserEnv is a kk whose browser is a Chrome of the test's own, closed when the test ends.
func browserEnv(t *testing.T) (*env, string) {
	if chromePath() == "" {
		t.Skip("needs Chrome")
	}
	e := newEnv(t, "KK_CHROME_FLAGS=--use-mock-keychain --password-store=basic "+os.Getenv("KK_TEST_CHROME_FLAGS"))
	t.Cleanup(func() {
		if c, err := attachChrome(filepath.Join(e.home, "chrome")); err == nil {
			ctx, cancel := cdpContext()
			c.call(ctx, "", "Browser.close", nil, nil)
			cancel()
			<-c.gone
			// Chrome's helpers write into the profile for a moment after it.
			for end := time.Now().Add(10 * time.Second); os.RemoveAll(filepath.Join(e.home, "chrome")) != nil && time.Now().Before(end); {
				time.Sleep(100 * time.Millisecond)
			}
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
	wants(t, m.tool("browser_evaluate", map[string]any{"expression": "[innerWidth, innerHeight, navigator.webdriver, /Headless/.test(navigator.userAgent)]"}), "[1440,900,false,false]")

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

// canvasBox is where the picture of the page lies in kk's window.
type canvasBox struct{ X, Y, Width, Height, StageX, StageY, StageWidth, StageHeight float64 }

func (p *page) canvas() (box canvasBox) {
	p.t.Helper()
	p.eval(`(() => { const c = document.querySelector(".browser-stage canvas").getBoundingClientRect(), s = document.querySelector(".browser-stage"), r = s.getBoundingClientRect(); return { x: c.x, y: c.y, width: c.width, height: c.height, stageX: r.x + s.clientLeft, stageY: r.y + s.clientTop, stageWidth: s.clientWidth, stageHeight: s.clientHeight } })()`, &box)
	return box
}

// mouse presses and releases the left button at a point of the remote page, through its picture in kk.
func (p *page) clickRemote(x, y float64) {
	p.t.Helper()
	box := p.canvas()
	at := map[string]any{"x": box.X + x*box.Width/1440, "y": box.Y + y*box.Height/900, "button": "left", "clickCount": 1}
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		at["type"] = kind
		p.call("Input.dispatchMouseEvent", at)
	}
}

func close2(a, b float64) bool { return a-b < 1.5 && b-a < 1.5 }

// The Browser view of a chat shows the session's tab at the page's own size, scaled into the panel, and the user's
// mouse and keys reach the page.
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
	center := func(selector string) (x, y float64) {
		t.Helper()
		var at []float64
		json.Unmarshal([]byte(remote(fmt.Sprintf(`(() => { const r = document.querySelector(%q).getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2] })()`, selector))), &at)
		return at[0], at[1]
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

	p := e.openPage(1100, 900, `localStorage.setItem("kk.conductor", "hidden")`)
	p.openSession(id)
	p.click(`[...document.querySelectorAll(".panels button")].find((b) => b.textContent.trim() === "Browser")`)
	p.until(`document.querySelector(".browser-stage canvas")?.width > 300 && document.querySelector(".browser-stage canvas").style.width === "1440px" && document.querySelector(".browser-bar input").value.startsWith("http://127.0.0.1")`)
	p.until(`document.querySelector(".conversation .prompt textarea")`)
	p.until(`document.querySelector(".browser-stage canvas").getBoundingClientRect().width < 1000`)
	fit := p.canvas()
	if fit.Width > fit.StageWidth+0.5 || fit.Height > fit.StageHeight+0.5 || !close2(fit.Width/fit.Height*900, 1440) || !close2(fit.Width, fit.StageWidth) {
		t.Fatalf("the fitted page: %+v", fit)
	}
	p.shot("browser-chat")

	x, y := center(`input[name="name"]`)
	p.clickRemote(x, y)
	until(`document.activeElement.name`, `"name"`)
	p.press("Z", 90, "Z")
	p.press(" ", 32, " ")
	p.press("q", 81, "q")
	until(`document.querySelector('input[name="name"]').value`, `"oldZ q"`)
	// A letter typed into the page is not one of kk's keyboard shortcuts.
	var on string
	p.eval(`[...document.querySelectorAll(".panels .modes button.on")].map((b) => b.textContent.trim()).join()`, &on)
	if on != "Browser" {
		t.Fatalf("after typing, the panel shows %q", on)
	}
	x, y = center("form button")
	p.clickRemote(x, y)
	until(`document.querySelector("#out").textContent`, `"Hello oldZ q in s"`)

	// The page keeps its size when the panel gets small; its picture shrinks with the panel.
	p.resize(700, 700)
	p.until(`document.querySelector(".browser-stage canvas").getBoundingClientRect().width < 500`)
	small := p.canvas()
	if !close2(small.Width, small.StageWidth) || !close2(small.Width/small.Height*900, 1440) {
		t.Fatalf("the page in a small panel: %+v", small)
	}
	until(`[innerWidth, innerHeight].join()`, `"1440,900"`)
	p.shot("browser-chat-small")

	p.click(`[...document.querySelectorAll(".browser-zoom button")].find((b) => b.title === "Show the page at its real size")`)
	p.until(`Math.round(document.querySelector(".browser-stage canvas").getBoundingClientRect().width) === 1440`)
	full := p.canvas()
	if !close2(full.Height, 900) || full.X+full.Width < small.X+small.StageWidth-1 {
		t.Fatalf("the page at its real size: %+v", full)
	}
	// Space with a drag moves the page inside the panel and types no space into it.
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": " ", "code": "Space", "windowsVirtualKeyCode": 32})
	midX, midY := small.StageX+small.StageWidth/2, small.StageY+small.StageHeight/2
	drag := map[string]any{"x": midX, "y": midY, "button": "left", "buttons": 1, "clickCount": 1, "type": "mousePressed"}
	p.call("Input.dispatchMouseEvent", drag)
	drag["type"], drag["x"] = "mouseMoved", midX-120
	p.call("Input.dispatchMouseEvent", drag)
	drag["type"] = "mouseReleased"
	p.call("Input.dispatchMouseEvent", drag)
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": " ", "code": "Space", "windowsVirtualKeyCode": 32})
	p.until(fmt.Sprintf(`Math.abs(document.querySelector(".browser-stage canvas").getBoundingClientRect().x - %f) < 1.5`, full.X-120))
	p.shot("browser-chat-zoomed")
	// The wheel with Ctrl zooms around the pointer; without it, it scrolls the page.
	p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": midX, "y": midY, "deltaX": 0, "deltaY": 60, "modifiers": 2})
	p.until(`document.querySelector(".browser-stage canvas").getBoundingClientRect().width < 1000`)
	if zoomed := p.canvas(); !close2(zoomed.Width/zoomed.Height*900, 1440) {
		t.Fatalf("the zoomed page: %+v", zoomed)
	}
	p.click(`[...document.querySelectorAll(".browser-zoom button")].find((b) => b.textContent.trim() === "Fit")`)
	p.until(fmt.Sprintf(`Math.abs(document.querySelector(".browser-stage canvas").getBoundingClientRect().width - %f) < 1.5`, small.Width))
	until(`document.querySelector('input[name="name"]').value`, `"oldZ q"`)

	// A dialog of the page is answered from kk.
	p.resize(1100, 900)
	x, y = center(`div[onclick]`)
	p.until(`document.querySelector(".browser-stage canvas").getBoundingClientRect().width > 500`)
	p.clickRemote(x, y)
	p.until(`document.querySelector(".browser-dialog")?.textContent.includes("Sure?")`)
	p.shot("browser-dialog")
	p.click(`[...document.querySelectorAll(".browser-dialog button")].find((b) => b.textContent.trim() === "Cancel")`)
	p.until(`!document.querySelector(".browser-dialog")`)
	until(`document.querySelector("#out").textContent`, `"no"`)

	// The address bar navigates the tab.
	p.eval(`(() => { const i = document.querySelector(".browser-bar input"); i.focus(); const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set; set.call(i, `+fmt.Sprintf("%q", site+"/second")+`); i.dispatchEvent(new Event("input", { bubbles: true })); i.form.requestSubmit() })()`, nil)
	until(`document.title`, `"Second"`)
	p.until(`document.querySelector(".browser-bar input").value.endsWith("/second")`)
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
	p.until(`document.querySelector(".browser-stage canvas")?.width > 300 && document.querySelector(".browser-stage canvas").style.width === "1440px"`)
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
