package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// alerts follows the event stream of the server and passes on its notifications.
func (e *env) alerts() <-chan alert {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://kk/api/events", nil)
	client := &http.Client{Transport: &http.Transport{Dial: func(_, _ string) (net.Conn, error) { return net.Dial("unix", filepath.Join(e.home, "kk.sock")) }}}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make(chan alert, 16)
	go func() {
		defer resp.Body.Close()
		lines := bufio.NewScanner(resp.Body)
		named := false
		for lines.Scan() {
			line := lines.Text()
			if line == "event: notification" {
				named = true
			} else if data, ok := strings.CutPrefix(line, "data: "); ok && named {
				var a alert
				json.Unmarshal([]byte(data), &a)
				out <- a
				named = false
			}
		}
	}()
	return out
}

func quiet(t *testing.T, alerts <-chan alert, d time.Duration) {
	t.Helper()
	select {
	case a := <-alerts:
		t.Fatalf("unexpected notification: %+v", a)
	case <-time.After(d):
	}
}

func TestNotificationWhenTurnEnds(t *testing.T) {
	e := newEnv(t)
	alerts := e.alerts()
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	select {
	case a := <-alerts:
		c := e.conv(id)
		if a.Conversation != id || a.Kind != "message" || a.Text != "echo: hello" || a.Konduktor || a.ID == "" || !strings.HasPrefix(c.Title, a.Title) {
			t.Fatalf("notification %+v for %+v", a, c.Conversation)
		}
		var first, second struct{ Won bool }
		_, out := e.request("POST", "/api/notifications/"+a.ID+"/claim", nil)
		json.Unmarshal(out, &first)
		_, out = e.request("POST", "/api/notifications/"+a.ID+"/claim", nil)
		json.Unmarshal(out, &second)
		if !first.Won || second.Won {
			t.Fatalf("claims: first %v, second %v", first.Won, second.Won)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no notification when the turn ended")
	}
	quiet(t, alerts, 3*time.Second)

	e.stop()
	e.start()
	alerts = e.alerts()
	quiet(t, alerts, 3*time.Second)

	e.post("/api/conversations/"+id+"/send", map[string]string{"text": "ask for permission"})
	select {
	case a := <-alerts:
		if a.Conversation != id || a.Kind != "attention" || a.Text == "" {
			t.Fatalf("notification %+v", a)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no notification when the agent asked for permission")
	}

	e.request("PUT", "/api/settings", strings.NewReader(`{"notifications":false}`))
	e.mustKK("new", "claude", "-C", e.work, "quiet please")
	quiet(t, alerts, 4*time.Second)
}

// fakeNotifications grants the page notifications and records them instead of showing them. The page stays focused
// while the test drives it from the background.
func (p *page) fakeNotifications() {
	p.t.Helper()
	p.call("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	p.eval(`window.shown = []; window.Notification = class {
		static permission = "granted";
		constructor(title, options) { Object.assign(this, options, { title }); shown.push(this); }
		close() {}
	}`, nil)
}

func (p *page) shown() (list []struct{ Title, Body, Icon, Tag string }) {
	p.t.Helper()
	p.eval(`shown.map((n) => ({ title: n.title, body: n.body, icon: n.icon, tag: n.tag }))`, &list)
	return list
}

func TestNotificationsInBrowser(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("turn end", id, turnEnded)
	p := e.openPage(1400, 900)
	other := e.openPage(1400, 900)
	p.fakeNotifications()
	other.fakeNotifications()
	e.post("/api/conversations/"+id+"/send", map[string]string{"text": "hello"})
	for end := time.Now().Add(10 * time.Second); len(p.shown())+len(other.shown()) == 0 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
	}
	time.Sleep(2 * time.Second)
	got := append(p.shown(), other.shown()...)
	if len(got) != 1 || got[0].Body != "echo: hello" || got[0].Icon != "/kk.svg" || got[0].Title == "" || got[0].Title == "Untitled" {
		t.Fatalf("notifications in both pages: %+v", got)
	}
	clicker := p
	if len(p.shown()) == 0 {
		clicker = other
	}
	clicker.eval(`shown[0].onclick()`, nil)
	clicker.until(fmt.Sprintf(`location.hash.startsWith("#agents/") && location.hash.includes(%q) && document.getElementById("panel-%s")`, id, id))

	e.post("/api/conversations/"+id+"/send", map[string]string{"text": "again"})
	e.waitFor("second answer", id, func(c convView) bool { return turnEnded(c) && hasEvent(c, kindAssistant, "echo: again") })
	time.Sleep(3 * time.Second)
	if n := len(p.shown()) + len(other.shown()); n != 1 {
		t.Fatalf("%d notifications while the session is open in a focused page, want only the first", n)
	}

	other.eval(`location.hash = "settings//"`, nil)
	other.until(`!document.getElementById("panel-` + id + `")`)
	other.eval(`dispatchEvent(new CustomEvent("kk:open", { detail: "`+id+`" }))`, nil)
	other.until(`location.hash.startsWith("#agents/") && document.getElementById("panel-` + id + `")`)

	// A click on a notification that started the app arrives before the page has loaded its sessions.
	other.eval(`location.hash = "settings//"`, nil)
	other.call("Page.enable", nil)
	other.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": `addEventListener("DOMContentLoaded", () => dispatchEvent(new CustomEvent("kk:open", { detail: "` + id + `" })))`})
	other.call("Page.reload", nil)
	other.until(`location.hash.startsWith("#agents/") && document.getElementById("panel-` + id + `")`)
}

func TestNotificationsFromKonduktors(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	alerts := e.alerts()
	e.mustKK("send", coordinatorID, "status please")
	select {
	case a := <-alerts:
		if a.Conversation != coordinatorID || !a.Konduktor || a.Kind != "message" || a.Text != "echo: status please" {
			t.Fatalf("notification %+v", a)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no notification when the konduktor answered")
	}
	p := e.openPage(1400, 900)
	p.click(`document.querySelector("nav.tabs .konduktor-toggle")`)
	p.until(`!document.querySelector(".side-panel").getClientRects().length`)
	p.eval(`dispatchEvent(new CustomEvent("kk:open", { detail: "coordinator" }))`, nil)
	p.until(`document.querySelector(".side-panel").getClientRects().length && document.querySelector(".side-panel .conversation .msg.assistant")`)

	id := e.asKonduktor("new", "claude", "-C", e.work, "work for the konduktor")
	e.waitFor("turn end", id, turnEnded)
	for end := time.After(4 * time.Second); ; {
		select {
		case a := <-alerts:
			if a.Conversation == id {
				t.Fatalf("notification for a session that waits for the konduktor: %+v", a)
			}
			continue
		case <-end:
		}
		break
	}
}
