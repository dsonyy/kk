package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// watch opens the view of a tab the way the web client does and counts the pictures it gets.
func (e *env) watch(id string) (*websocket.Conn, *int) {
	e.t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, err := client.Get(e.url)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	ws, _, err := websocket.Dial(context.Background(), "ws://"+e.addr+"/api/browser/"+id+"/view", &websocket.DialOptions{HTTPClient: client})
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

// A click of the user reaches the page at once, also after the mouse moved a lot and while other tabs are open.
func TestBrowserInputIsPrompt(t *testing.T) {
	e, site := browserEnv(t)
	var ids []string
	for i := 0; i < 3; i++ {
		id := e.mustKK("new", "claude", "-C", e.work, fmt.Sprint("hello ", i))
		e.mcp(id).tool("browser_navigate", map[string]any{"url": site})
		ids = append(ids, id)
	}
	// Chrome stops drawing a page it takes for covered by another window, and each tab is a window.
	time.Sleep(3 * time.Second)
	for _, id := range ids {
		if got := e.mcp(id).tool("browser_evaluate", map[string]any{"expression": "document.visibilityState"}); got != `"visible"` {
			t.Errorf("the page of tab %s is %s", id, got)
		}
	}
	m := e.mcp(ids[0])
	ws, frames := e.watch(ids[0])
	send := func(v map[string]any) {
		data, _ := json.Marshal(v)
		if err := ws.Write(context.Background(), websocket.MessageText, data); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Second)
	var at []float64
	json.Unmarshal([]byte(m.tool("browser_evaluate", map[string]any{"expression": `(() => { const r = document.querySelector('input[name="name"]').getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2] })()`})), &at)
	m.tool("browser_evaluate", map[string]any{"expression": `window.moves = 0; addEventListener("mousemove", () => window.moves++); addEventListener("mousedown", () => window.downAt = performance.now()); 1`})
	start := time.Now()
	for i := 0; i < 200; i++ {
		send(map[string]any{"t": "mouse", "type": "mouseMoved", "x": 300 + float64(i), "y": 400, "button": "none"})
		time.Sleep(8 * time.Millisecond)
	}
	sent := time.Since(start)
	send(map[string]any{"t": "mouse", "type": "mousePressed", "x": at[0], "y": at[1], "button": "left", "buttons": 1, "clickCount": 1})
	send(map[string]any{"t": "mouse", "type": "mouseReleased", "x": at[0], "y": at[1], "button": "left", "clickCount": 1})
	clicked := time.Now()
	for m.tool("browser_evaluate", map[string]any{"expression": `document.activeElement.name || ""`}) != `"name"` {
		if time.Since(clicked) > 30*time.Second {
			t.Fatal("the click never reached the page")
		}
		time.Sleep(20 * time.Millisecond)
	}
	lag := time.Since(clicked)
	before := *frames
	send(map[string]any{"t": "text", "text": "typed"})
	typedAt := time.Now()
	for *frames == before && time.Since(typedAt) < 10*time.Second {
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("200 moves sent in %v, click registered %v later, moves seen %s, picture of typed text after %v, frames %d", sent, lag, m.tool("browser_evaluate", map[string]any{"expression": "window.moves"}), time.Since(typedAt), *frames)
	if lag > 500*time.Millisecond {
		t.Fatalf("the click took %v to reach the page", lag)
	}
	if d := time.Since(typedAt); d > 500*time.Millisecond {
		t.Fatalf("the picture of the typed text took %v", d)
	}
}

// A new tab of the user is there at once, with its picture.
func TestBrowserNewTabIsPrompt(t *testing.T) {
	e, _ := browserEnv(t)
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
		if d := time.Since(start); d > 300*time.Millisecond {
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
