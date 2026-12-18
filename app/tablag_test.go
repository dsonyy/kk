package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// watch opens the view of a tab the way the small preview of the web client does and counts the pictures it gets.
func (e *env) watch(id string) (*websocket.Conn, *int) {
	e.t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, err := client.Get(e.url)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	ws, _, err := websocket.Dial(context.Background(), "ws://"+e.addr+"/api/browser/"+id+"/view?width=416", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		e.t.Fatal(err)
	}
	ws.SetReadLimit(-1)
	e.t.Cleanup(func() { ws.CloseNow() })
	frames := new(int)
	go func() {
		for {
			typ, _, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				*frames++
			}
		}
	}()
	return ws, frames
}

// A page of the browser is as quick as one in Chrome: it draws at the rate of the screen and takes the mouse at
// once, also while kk's own page covers it and other tabs are open.
func TestBrowserPageIsQuick(t *testing.T) {
	e, site := browserEnv(t, true)
	var ids []string
	for i := 0; i < 3; i++ {
		id := e.mustKK("new", "claude", "-C", e.work, fmt.Sprint("hello ", i))
		e.mcp(id).tool("browser_navigate", map[string]any{"url": site})
		ids = append(ids, id)
	}
	m := e.mcp(ids[0])
	m.tool("browser_evaluate", map[string]any{"expression": `window.draws = 0; (function tick() { window.draws++; requestAnimationFrame(tick) })(); 1`})
	time.Sleep(2 * time.Second)
	var draws float64
	json.Unmarshal([]byte(m.tool("browser_evaluate", map[string]any{"expression": "window.draws"})), &draws)
	snap := m.tool("browser_snapshot", nil)
	start := time.Now()
	m.tool("browser_click", map[string]any{"ref": m.ref(snap, `textbox "Name"`)})
	click := time.Since(start)
	t.Logf("the page drew %.0f times a second, a click took %v", draws/2, click)
	if draws/2 < 45 {
		t.Errorf("the page drew %.0f times a second", draws/2)
	}
	if click > 500*time.Millisecond {
		t.Errorf("a click took %v", click)
	}
}

// A new tab of the user is there at once, with its picture.
func TestBrowserNewTabIsPrompt(t *testing.T) {
	e, _ := browserEnv(t, true)
	// The first tab starts Chrome, which takes its time once.
	e.post("/api/browser", nil)
	for round := 0; round < 3; round++ {
		time.Sleep(2 * time.Second)
		start := time.Now()
		_, body := e.post("/api/browser", nil)
		var tab tabView
		json.Unmarshal([]byte(body), &tab)
		opened := time.Since(start)
		_, frames := e.watch(tab.ID)
		for *frames == 0 && time.Since(start) < 20*time.Second {
			time.Sleep(5 * time.Millisecond)
		}
		t.Logf("tab opened in %v, first picture after %v", opened, time.Since(start))
		if d := time.Since(start); d > 600*time.Millisecond {
			t.Errorf("a new tab took %v to show", d)
		}
	}
}

// An address typed into the bar of a new tab opens the page.
func TestBrowserAddressBarOfNewTab(t *testing.T) {
	e, site := browserEnv(t)
	e.post("/api/browser", nil)
	time.Sleep(3 * time.Second)
	p := e.openPage(1440, 900)
	p.view("Browser")
	p.click(`[...document.querySelectorAll(".browser-view .sidebar button")].find((b) => b.textContent.trim() === "New tab")`)
	p.until(`document.querySelectorAll(".browser-tabs .tile").length === 2 && document.querySelector(".browser-bar input").value === "about:blank"`)
	p.tap(`document.querySelector(".browser-bar input")`)
	for _, r := range strings.TrimPrefix(site, "http://") + "/second" {
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": string(r), "text": string(r)})
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": string(r)})
	}
	var typed string
	p.eval(`document.querySelector(".browser-bar input").value`, &typed)
	t.Logf("typed %q", typed)
	p.press("Enter", 13, "\r")
	p.until(`document.querySelector(".browser-bar input").value.endsWith("/second")`)
	p.until(`document.querySelector(".browser-tabs .tile.on").innerText.includes("Second")`)
}

// A session that has a tab shows a small live picture of it at the bottom of the head of its chat. A click on it opens
// the tab over the screen, and the X in its corner closes it again.
func TestBrowserPreviewInChatHead(t *testing.T) {
	e, site := browserEnv(t)
	with := e.mustKK("new", "claude", "-C", e.work, "hello")
	without := e.mustKK("new", "claude", "-C", e.work, "hello again")
	e.waitFor("idle", with, turnEnded)
	e.waitFor("idle", without, turnEnded)
	e.mustKK("title", with, "Shopping session")
	p := e.openPage(1500, 900, `localStorage.setItem("kk.conductor", "hidden")`)
	p.until(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, with))
	p.eval(fmt.Sprintf(`location.hash = "agents/%s/%s,~%s"`, url.PathEscape(e.work), with, without), nil)
	p.until(fmt.Sprintf(`document.querySelector("#panel-%s") && document.querySelector("#panel-%s")`, with, without))
	if n := len(p.texts(".browser-preview")); n != 0 {
		t.Fatalf("%d previews before any tab", n)
	}
	e.mcp(with).tool("browser_navigate", map[string]any{"url": site})
	// The other session's tab is the one the Browser view would show by itself.
	e.mcp(without).tool("browser_navigate", map[string]any{"url": site + "/second"})
	preview := fmt.Sprintf(`document.querySelector("#panel-%s .conv-head .browser-preview canvas")`, with)
	p.until(preview)
	for end := time.Now().Add(10 * time.Second); p.pixels(preview) == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the preview stayed empty")
		}
	}
	var box struct{ Width, Height, Top, Left, Bottom, HeadLeft, HeadBottom, Above, Feed float64 }
	p.eval(fmt.Sprintf(`(() => { const r = %s.getBoundingClientRect(), head = document.querySelector("#panel-%s .conv-head"), h = head.getBoundingClientRect();
		const above = Math.max(...[...head.children].filter((c) => !c.matches(".browser-preview")).map((c) => c.getBoundingClientRect().bottom));
		return { width: r.width, height: r.height, top: r.top, left: r.left, bottom: r.bottom, headLeft: h.left, headBottom: h.bottom, above, feed: document.querySelector("#panel-%s .feed").clientHeight } })()`, preview, with, with), &box)
	if box.Width < 150 || box.Width > 240 || box.Width/box.Height < 1.55 || box.Width/box.Height > 1.65 || box.Top < box.Above || box.Bottom > box.HeadBottom || box.Left > box.HeadLeft+20 || box.Feed < 350 {
		t.Fatalf("the preview: %+v", box)
	}
	p.shot("browser-preview")
	// The picture follows the page.
	before := p.pixels(preview)
	e.mcp(with).tool("browser_evaluate", map[string]any{"expression": `document.body.style.background = "rgb(200, 0, 0)"; 1`})
	for end := time.Now().Add(10 * time.Second); p.pixels(preview) == before; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the preview did not follow the page")
		}
	}
	// A click opens this session's tab over the screen, which keeps its tab and its panels underneath.
	p.tap(fmt.Sprintf(`document.querySelector("#panel-%s .browser-preview")`, with))
	p.until(`document.querySelector(".browser-over .browser-bar input")?.value.startsWith("http://127.0.0.1") && !document.querySelector(".browser-over .browser-bar input").value.endsWith("/second")`)
	var over struct {
		Tab                                            string
		Left, Top, Width, BodyLeft, BodyTop, BodyWidth float64
	}
	p.eval(`(() => { const x = document.querySelector(".browser-over [aria-label='Close the browser']").getBoundingClientRect(), o = document.querySelector(".browser-over").getBoundingClientRect(), b = document.querySelector(".view-body").getBoundingClientRect();
		return { tab: document.querySelector(".views .tab.on").textContent, left: x.left - o.left, top: x.top - o.top, width: o.width, bodyLeft: o.left - b.left, bodyTop: o.top - b.top, bodyWidth: b.width } })()`, &over)
	if over.Tab != "Agents" || over.Left > 20 || over.Top > 20 || over.BodyLeft != 0 || over.BodyTop != 0 || over.Width != over.BodyWidth {
		t.Fatalf("the browser over the screen: %+v", over)
	}
	p.shot("browser-preview-opened")
	p.tap(`document.querySelector(".browser-over [aria-label='Close the browser']")`)
	p.until(fmt.Sprintf(`!document.querySelector(".browser-over") && document.querySelector("#panel-%s .browser-preview canvas") && document.querySelector(".views .tab.on").textContent === "Agents"`, with))
}

// pixels sums up a canvas, to tell whether its picture changed.
func (p *page) pixels(canvas string) (sum float64) {
	p.t.Helper()
	p.eval(fmt.Sprintf(`(() => { const c = %s, d = c.getContext("2d").getImageData(0, 0, c.width, c.height).data; let s = 0; for (let i = 0; i < d.length; i += 97) s += d[i]; return s })()`, canvas), &sum)
	return sum
}
