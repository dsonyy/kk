package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

// Browser is kk's own Chrome, headless and on one profile in the kk home, so every tab shares the user's sign-ins.
// Each conversation has one tab, named by its id; the tabs the user opens are named tab-<random>.
type Browser struct {
	s *Server
	// starting runs one connect and one opening of a tab at a time.
	starting sync.Mutex
	mu       sync.Mutex
	conn     *cdp
	identity identity
	tabs     map[string]*Tab
	// spares are empty pages made ahead of time. Chrome takes seconds to open a window, so a new tab takes one of
	// these and another is made behind it. warming says that they are being made.
	spares  []*tabPage
	warming bool
}

// sparePages is how many tabs can be opened in a row without waiting for Chrome.
const sparePages = 2

// Tab is one tab of the browser. Its pages are a stack: the tab's own page and on top the windows that page opened,
// such as a sign-in popup. The top one is what the agent drives and the user sees.
type Tab struct {
	ID      string
	pages   []*tabPage
	viewers map[*viewer]bool
	// frame is the latest picture of the top page, and frames counts them.
	frame   []byte
	frames  int
	console []string
	dialog  *tabDialog
	gone    bool
	// opening counts the windows the page opened that are not on the stack yet.
	opening int
	// casting is the session whose picture Chrome sends, with the picture's width, and castMu runs one change of it at a time.
	casting string
	castMu  sync.Mutex
}

type tabPage struct {
	Target, Session, URL, Title string
}

type tabDialog struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

const ownTab = "tab-"

// pageScale is how many device pixels a page draws per CSS pixel, so that its picture stays sharp on a dense screen
// and when the user zooms in.
const pageScale = 2

func (b *Browser) size() (int, int) {
	cfg := b.s.cfg()
	return cfg.BrowserWidth, cfg.BrowserHeight
}

const cdpTimeout = 15 * time.Second

func cdpContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), cdpTimeout)
}

// connect returns the connection to the Chrome on kk's profile. When none runs, launch starts one; without it there
// is no connection and no error.
func (b *Browser) connect(launch bool) (*cdp, error) {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c != nil && c.alive() {
		return c, nil
	}
	dir := filepath.Join(b.s.store.dir, "chrome")
	c, err := attachChrome(dir)
	// A Chrome started by an older kk with other flags is replaced, at the cost of its open tabs.
	if err == nil && staleChrome(dir) {
		ctx, cancel := cdpContext()
		c.call(ctx, "", "Browser.close", nil, nil)
		cancel()
		select {
		case <-c.gone:
		case <-time.After(10 * time.Second):
		}
		log.Print("browser restarted for new flags")
		err, launch = errors.New("restarting"), true
		time.Sleep(time.Second)
	}
	if err != nil {
		if !launch {
			return nil, nil
		}
		width, height := b.size()
		if err := launchChrome(dir, width, height); err != nil {
			return nil, err
		}
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if c, err = attachChrome(dir); err == nil {
				break
			}
			if time.Now().After(end) {
				return nil, fail(500, "Chrome did not start: %v", err)
			}
		}
		log.Print("browser started")
	} else {
		log.Print("browser connected")
	}
	ctx, cancel := cdpContext()
	defer cancel()
	id, err := chromeIdentity(ctx, c)
	if err != nil {
		return nil, err
	}
	var open struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	if err := c.call(ctx, "", "Target.getTargets", nil, &open); err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.conn, b.identity, b.tabs, b.spares, b.warming = c, id, map[string]*Tab{}, nil, false
	b.mu.Unlock()
	saved := map[string][]string{}
	if data, err := os.ReadFile(b.path()); err == nil {
		yaml.Unmarshal(data, &saved)
	}
	kept := map[string]bool{}
	for id, targets := range saved {
		tab := &Tab{ID: id, viewers: map[*viewer]bool{}}
		for _, target := range targets {
			if !slices.ContainsFunc(open.TargetInfos, func(t targetInfo) bool { return t.TargetID == target }) {
				continue
			}
			if p, err := b.attach(ctx, c, target); err == nil {
				tab.pages = append(tab.pages, p)
				kept[target] = true
			}
		}
		if len(tab.pages) > 0 {
			b.mu.Lock()
			b.tabs[id] = tab
			b.mu.Unlock()
		}
	}
	// A page no tab knows, such as the one Chrome opens at start, would stay open unseen.
	for _, t := range open.TargetInfos {
		if t.Type == "page" && !kept[t.TargetID] {
			c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.TargetID}, nil)
		}
	}
	if err := c.call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.save()
	b.mu.Unlock()
	go b.listen(c)
	go b.warm(c)
	return c, nil
}

// blank opens an empty page in a window of its own, which keeps the page visible to itself: the tabs of one window
// are hidden behind the front one.
func (b *Browser) blank(c *cdp) (*tabPage, error) {
	ctx, cancel := cdpContext()
	defer cancel()
	var t struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "newWindow": true}, &t); err != nil {
		return nil, err
	}
	return b.attach(ctx, c, t.TargetID)
}

// warm makes spare pages until there are enough.
func (b *Browser) warm(c *cdp) {
	b.mu.Lock()
	busy := b.conn != c || b.warming
	b.warming = b.warming || !busy
	b.mu.Unlock()
	if busy {
		return
	}
	for {
		b.mu.Lock()
		enough := b.conn != c || len(b.spares) >= sparePages
		if enough {
			b.warming = false
		}
		b.mu.Unlock()
		if enough {
			return
		}
		p, err := b.blank(c)
		b.mu.Lock()
		if err != nil {
			b.warming = false
		} else if b.conn == c {
			b.spares = append(b.spares, p)
		}
		b.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (b *Browser) path() string { return filepath.Join(b.s.store.dir, "tabs.yaml") }

// save writes which Chrome pages belong to which tab, so a restarted kk finds them again. The caller holds mu.
func (b *Browser) save() {
	out := map[string][]string{}
	for id, tab := range b.tabs {
		for _, p := range tab.pages {
			out[id] = append(out[id], p.Target)
		}
	}
	data, _ := yaml.Marshal(out)
	if err := os.WriteFile(b.path(), data, 0o600); err != nil {
		log.Printf("browser: %v", err)
	}
}

// attach takes control of a page and gives it the size and the identity of every page of kk's browser.
func (b *Browser) attach(ctx context.Context, c *cdp, target string) (*tabPage, error) {
	var a struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &a); err != nil {
		return nil, err
	}
	b.mu.Lock()
	id := b.identity
	b.mu.Unlock()
	width, height := b.size()
	for _, step := range []struct {
		method string
		params any
	}{
		{"Page.enable", nil}, {"Runtime.enable", nil}, {"Emulation.setUserAgentOverride", id},
		{"Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": pageScale, "mobile": false}},
	} {
		if err := c.call(ctx, a.SessionID, step.method, step.params, nil); err != nil {
			return nil, err
		}
	}
	p := &tabPage{Target: target, Session: a.SessionID}
	var info struct {
		TargetInfo struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"targetInfo"`
	}
	if c.call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": target}, &info) == nil {
		p.URL, p.Title = info.TargetInfo.URL, info.TargetInfo.Title
	}
	return p, nil
}

// open returns the tab with this id. With create, a missing one is opened on an empty page.
func (b *Browser) open(id string, create bool) (*Tab, error) {
	b.mu.Lock()
	c, tab := b.conn, b.tabs[id]
	b.mu.Unlock()
	if tab != nil && c != nil && c.alive() {
		return tab, nil
	}
	b.starting.Lock()
	defer b.starting.Unlock()
	c, err := b.connect(true)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	tab = b.tabs[id]
	var p *tabPage
	if tab == nil && create && len(b.spares) > 0 {
		p, b.spares = b.spares[0], b.spares[1:]
	}
	b.mu.Unlock()
	if tab != nil {
		return tab, nil
	}
	if !create {
		return nil, fail(404, "no browser tab %s", id)
	}
	// The next spare waits a moment: Chrome is slow while it opens a window, and this tab is about to be looked at.
	time.AfterFunc(time.Second, func() { b.warm(c) })
	if p == nil {
		if p, err = b.blank(c); err != nil {
			return nil, err
		}
	}
	tab = &Tab{ID: id, pages: []*tabPage{p}, viewers: map[*viewer]bool{}}
	b.mu.Lock()
	b.tabs[id] = tab
	b.save()
	b.mu.Unlock()
	log.Printf("browser tab %s opened", id)
	b.changed()
	return tab, nil
}

// close closes a tab and every window its page opened.
func (b *Browser) close(id string) {
	b.mu.Lock()
	tab, c := b.tabs[id], b.conn
	if tab == nil {
		b.mu.Unlock()
		return
	}
	delete(b.tabs, id)
	tab.gone = true
	tab.wake()
	pages := tab.pages
	b.save()
	b.mu.Unlock()
	ctx, cancel := cdpContext()
	defer cancel()
	for _, p := range pages {
		c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.Target}, nil)
	}
	log.Printf("browser tab %s closed", id)
	b.changed()
}

// forget closes the tab of a closed conversation, without starting Chrome for it.
func (b *Browser) forget(id string) {
	b.mu.Lock()
	connected := b.conn != nil
	b.mu.Unlock()
	if connected {
		b.close(id)
	}
}

// changed tells the web clients that the list of tabs is different.
func (b *Browser) changed() { b.s.send("event: browser\ndata: 1\n\n") }

// top returns the connection and the session of the page a tab shows.
func (b *Browser) top(tab *Tab) (*cdp, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if tab.gone || b.conn == nil || len(tab.pages) == 0 {
		return nil, "", fail(410, "the browser tab was closed")
	}
	return b.conn, tab.pages[len(tab.pages)-1].Session, nil
}

func (t *Tab) wake() {
	for v := range t.viewers {
		select {
		case v.wake <- struct{}{}:
		default:
		}
	}
}

// find returns the tab and the page of a Chrome target or session. The caller holds mu.
func (b *Browser) find(match func(p *tabPage) bool) (*Tab, int) {
	for _, tab := range b.tabs {
		if i := slices.IndexFunc(tab.pages, match); i >= 0 {
			return tab, i
		}
	}
	return nil, -1
}

// listen follows Chrome's events until the connection ends. It never waits for Chrome itself.
func (b *Browser) listen(c *cdp) {
	for e := range c.events {
		b.handle(c, e)
	}
	b.mu.Lock()
	if b.conn == c {
		for _, tab := range b.tabs {
			tab.gone = true
			tab.wake()
		}
		b.conn, b.tabs = nil, map[string]*Tab{}
	}
	b.mu.Unlock()
	log.Print("browser disconnected")
	b.changed()
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Title    string `json:"title"`
	OpenerID string `json:"openerId"`
}

func (b *Browser) handle(c *cdp, e cdpEvent) {
	bySession := func(p *tabPage) bool { return p.Session == e.Session }
	switch e.Method {
	case "Page.screencastFrame":
		var f struct {
			Data      string `json:"data"`
			SessionID int    `json:"sessionId"`
		}
		json.Unmarshal(e.Params, &f)
		go func() {
			ctx, cancel := cdpContext()
			defer cancel()
			c.call(ctx, e.Session, "Page.screencastFrameAck", map[string]any{"sessionId": f.SessionID}, nil)
		}()
		data, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return
		}
		b.mu.Lock()
		if tab, i := b.find(bySession); tab != nil && i == len(tab.pages)-1 {
			tab.frame = data
			tab.frames++
			tab.wake()
		}
		b.mu.Unlock()
	case "Target.targetCreated":
		var t struct {
			TargetInfo targetInfo `json:"targetInfo"`
		}
		json.Unmarshal(e.Params, &t)
		if t.TargetInfo.Type != "page" || t.TargetInfo.OpenerID == "" {
			return
		}
		b.mu.Lock()
		tab, _ := b.find(func(p *tabPage) bool { return p.Target == t.TargetInfo.OpenerID })
		if tab != nil {
			tab.opening++
		}
		b.mu.Unlock()
		if tab == nil {
			return
		}
		go func() {
			ctx, cancel := cdpContext()
			defer cancel()
			p, err := b.attach(ctx, c, t.TargetInfo.TargetID)
			b.mu.Lock()
			tab.opening--
			kept := err == nil && !tab.gone
			if kept {
				tab.pages = append(tab.pages, p)
				b.save()
				tab.wake()
			}
			b.mu.Unlock()
			if kept {
				b.cast(tab, false)
				b.changed()
			} else if err == nil {
				c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.Target}, nil)
			}
		}()
	case "Target.targetDestroyed":
		var t struct {
			TargetID string `json:"targetId"`
		}
		json.Unmarshal(e.Params, &t)
		b.mu.Lock()
		b.spares = slices.DeleteFunc(b.spares, func(p *tabPage) bool { return p.Target == t.TargetID })
		tab, i := b.find(func(p *tabPage) bool { return p.Target == t.TargetID })
		if tab != nil {
			tab.pages = slices.Delete(tab.pages, i, i+1)
			if len(tab.pages) == 0 {
				tab.gone = true
				delete(b.tabs, tab.ID)
			}
			b.save()
			tab.wake()
		}
		b.mu.Unlock()
		if tab != nil {
			go b.cast(tab, false)
			b.changed()
		}
	case "Target.targetInfoChanged":
		var t struct {
			TargetInfo targetInfo `json:"targetInfo"`
		}
		json.Unmarshal(e.Params, &t)
		b.named(t.TargetInfo)
	// Chrome reports a new address by itself, but the title of the loaded page only when asked.
	case "Page.loadEventFired", "Page.domContentEventFired", "Page.navigatedWithinDocument":
		b.mu.Lock()
		tab, i := b.find(bySession)
		var target string
		if tab != nil {
			target = tab.pages[i].Target
		}
		b.mu.Unlock()
		// A picture started while the page was still being replaced by the one it navigated to never arrives. Seen
		// 2026-12-15: a viewer that connected during a navigation got no picture at all, also when the page changed.
		if tab != nil && e.Method == "Page.loadEventFired" {
			go b.cast(tab, true)
		}
		if tab != nil {
			go func() {
				ctx, cancel := cdpContext()
				defer cancel()
				var info struct {
					TargetInfo targetInfo `json:"targetInfo"`
				}
				if c.call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": target}, &info) == nil {
					b.named(info.TargetInfo)
				}
			}()
		}
	case "Runtime.consoleAPICalled":
		var m struct {
			Type string `json:"type"`
			Args []struct {
				Value       json.RawMessage `json:"value"`
				Description string          `json:"description"`
			} `json:"args"`
		}
		json.Unmarshal(e.Params, &m)
		parts := []string{}
		for _, a := range m.Args {
			var text string
			if a.Description != "" {
				text = a.Description
			} else if json.Unmarshal(a.Value, &text) != nil {
				text = string(a.Value)
			}
			parts = append(parts, text)
		}
		b.note(bySession, m.Type+": "+strings.Join(parts, " "))
	case "Runtime.exceptionThrown":
		var m struct {
			Details struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		json.Unmarshal(e.Params, &m)
		b.note(bySession, "exception: "+strings.TrimSpace(m.Details.Text+" "+m.Details.Exception.Description))
	case "Page.javascriptDialogOpening":
		var d tabDialog
		json.Unmarshal(e.Params, &d)
		b.mu.Lock()
		if tab, _ := b.find(bySession); tab != nil {
			tab.dialog = &d
			tab.wake()
		}
		b.mu.Unlock()
	case "Page.javascriptDialogClosed":
		b.mu.Lock()
		if tab, _ := b.find(bySession); tab != nil {
			tab.dialog = nil
			tab.wake()
		}
		b.mu.Unlock()
	}
}

// named keeps the address and the title of a page, and tells who shows them when they changed.
func (b *Browser) named(t targetInfo) {
	b.mu.Lock()
	tab, i := b.find(func(p *tabPage) bool { return p.Target == t.TargetID })
	changed := tab != nil && (tab.pages[i].URL != t.URL || tab.pages[i].Title != t.Title)
	if changed {
		tab.pages[i].URL, tab.pages[i].Title = t.URL, t.Title
		tab.wake()
	}
	b.mu.Unlock()
	if changed {
		b.changed()
	}
}

const consoleKept = 200

// note keeps a line of a page's console for the agent to read.
func (b *Browser) note(match func(p *tabPage) bool, line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if tab, _ := b.find(match); tab != nil {
		tab.console = append(tab.console, clip(line, 2000))
		if len(tab.console) > consoleKept {
			tab.console = tab.console[len(tab.console)-consoleKept:]
		}
	}
}

// cast makes Chrome send the picture of a tab's top page while someone watches the tab, and nothing otherwise. The
// picture is as wide as the widest viewer shows it, in device pixels, so a small panel costs a small picture. With
// again, a picture that is being sent is started anew.
func (b *Browser) cast(tab *Tab, again bool) {
	tab.castMu.Lock()
	defer tab.castMu.Unlock()
	width, height := b.size()
	b.mu.Lock()
	c, session, need := b.conn, "", 0
	if !tab.gone && len(tab.viewers) > 0 && len(tab.pages) > 0 {
		session = tab.pages[len(tab.pages)-1].Session
		for v := range tab.viewers {
			need = max(need, v.need)
		}
		if need == 0 {
			need = width
		}
	}
	want := ""
	if session != "" {
		want = fmt.Sprintf("%s %d", session, need)
	}
	old := tab.casting
	tab.casting = want
	b.mu.Unlock()
	if c == nil || (old == want && !(again && want != "")) {
		return
	}
	ctx, cancel := cdpContext()
	defer cancel()
	if old != "" {
		was, _, _ := strings.Cut(old, " ")
		c.call(ctx, was, "Page.stopScreencast", nil, nil)
	}
	if want == "" {
		return
	}
	b.mu.Lock()
	frames := tab.frames
	b.mu.Unlock()
	c.call(ctx, session, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 80, "maxWidth": need, "maxHeight": need * height / width}, nil)
	// Chrome sends a picture when the page changes, and not always one at the start. A page that stands still would
	// show nothing, so its picture is taken once.
	time.Sleep(100 * time.Millisecond)
	b.mu.Lock()
	missing := tab.frames == frames && tab.casting == want
	b.mu.Unlock()
	if !missing {
		return
	}
	var shot struct {
		Data string `json:"data"`
	}
	clip := map[string]any{"x": 0, "y": 0, "width": width, "height": height, "scale": float64(need) / float64(width) / pageScale}
	if c.call(ctx, session, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 80, "clip": clip}, &shot) != nil {
		return
	}
	if data, err := base64.StdEncoding.DecodeString(shot.Data); err == nil {
		b.mu.Lock()
		if tab.frames == frames && tab.casting == want {
			tab.frame = data
			tab.frames++
			tab.wake()
		}
		b.mu.Unlock()
	}
}

// resize gives every open page the size from the settings.
func (b *Browser) resize() {
	b.mu.Lock()
	c := b.conn
	sessions := []string{}
	for _, tab := range b.tabs {
		for _, p := range tab.pages {
			sessions = append(sessions, p.Session)
		}
		tab.wake()
	}
	b.mu.Unlock()
	if c == nil {
		return
	}
	width, height := b.size()
	ctx, cancel := cdpContext()
	defer cancel()
	for _, session := range sessions {
		c.call(ctx, session, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": pageScale, "mobile": false}, nil)
	}
}

type tabView struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// handleTabs lists the open tabs. It does not start Chrome: a browser nobody used has none.
func (s *Server) handleTabs(*http.Request) (any, error) {
	b := s.browser
	b.mu.Lock()
	connected := b.conn != nil && b.conn.alive()
	b.mu.Unlock()
	if !connected {
		b.starting.Lock()
		_, err := b.connect(false)
		b.starting.Unlock()
		if err != nil {
			return nil, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	tabs := []tabView{}
	for id, tab := range b.tabs {
		p := tab.pages[len(tab.pages)-1]
		tabs = append(tabs, tabView{id, p.URL, p.Title})
	}
	slices.SortFunc(tabs, func(a, b tabView) int { return strings.Compare(a.ID, b.ID) })
	return tabs, nil
}

func (s *Server) handleNewTab(*http.Request) (any, error) {
	raw := make([]byte, 4)
	rand.Read(raw)
	tab, err := s.browser.open(ownTab+hex.EncodeToString(raw), true)
	if err != nil {
		return nil, err
	}
	return tabView{ID: tab.ID, URL: "about:blank"}, nil
}

func (s *Server) handleCloseTab(r *http.Request) (any, error) {
	s.browser.close(r.PathValue("id"))
	return map[string]bool{"ok": true}, nil
}

// tabFor returns the tab of a request: an open one, or a new one for a conversation that has none yet.
func (s *Server) tabFor(r *http.Request) (*Tab, error) {
	id := r.PathValue("id")
	c, ok := s.store.get(id)
	return s.browser.open(id, ok && !c.Closed)
}
