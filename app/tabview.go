package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/coder/websocket"
)

// viewer is one web client that watches a tab. It is woken when the tab has a new picture or a new state.
type viewer struct {
	wake chan struct{}
	// need is how wide this viewer draws the picture of the page, in device pixels. One that shows the page itself,
	// in the app, needs no picture.
	need int
}

// viewState is what a viewer shows around the picture.
type viewState struct {
	URL    string     `json:"url"`
	Title  string     `json:"title"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
	Dialog *tabDialog `json:"dialog"`
}

// viewInput is what a viewer sends: a command of the toolbar. The mouse and the keys reach the page in the app.
type viewInput struct {
	T      string `json:"t"`
	Text   string `json:"text"`
	URL    string `json:"url"`
	Accept bool   `json:"accept"`
}

// handleTabView shows a tab to a web client: the state as JSON, pictures as binary messages for a client that asks
// for a width, and the commands of the toolbar back.
func (s *Server) handleTabView(w http.ResponseWriter, r *http.Request) {
	b := s.browser
	tab, err := s.tabFor(r, false)
	if err != nil {
		code := http.StatusInternalServerError
		if ae, ok := err.(apiError); ok {
			code = ae.code
		}
		http.Error(w, err.Error(), code)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	v := &viewer{wake: make(chan struct{}, 1)}
	// A step of 160 pixels lets viewers of about one size share a picture.
	if width, err := strconv.Atoi(r.URL.Query().Get("width")); err == nil && width > 0 {
		v.need = (min(width, 3840) + 159) / 160 * 160
	}
	v.wake <- struct{}{}
	b.mu.Lock()
	tab.viewers[v] = true
	b.mu.Unlock()
	log.Printf("browser tab %s watched", tab.ID)
	b.cast(tab, false)
	defer func() {
		b.mu.Lock()
		delete(tab.viewers, v)
		b.mu.Unlock()
		b.cast(tab, false)
	}()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		var sent string
		frames := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-v.wake:
			}
			b.mu.Lock()
			gone := tab.gone
			var state viewState
			var frame []byte
			if !gone {
				p := tab.pages[len(tab.pages)-1]
				state = viewState{URL: p.URL, Title: p.Title, Dialog: tab.dialog}
				if tab.frames != frames {
					frame, frames = tab.frame, tab.frames
				}
			}
			b.mu.Unlock()
			if gone {
				ws.Close(websocket.StatusNormalClosure, "closed")
				return
			}
			state.Width, state.Height = b.size()
			if data, _ := json.Marshal(state); string(data) != sent {
				if ws.Write(ctx, websocket.MessageText, data) != nil {
					return
				}
				sent = string(data)
			}
			if frame != nil && ws.Write(ctx, websocket.MessageBinary, frame) != nil {
				return
			}
		}
	}()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var in viewInput
		if json.Unmarshal(data, &in) != nil {
			continue
		}
		if err := b.input(ctx, tab, in); err != nil {
			return
		}
	}
}

// input passes one message of a viewer to the page. Only a closed tab is an error.
func (b *Browser) input(ctx context.Context, tab *Tab, in viewInput) error {
	c, session, err := b.top(tab)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpTimeout)
	defer cancel()
	switch in.T {
	case "navigate":
		c.call(ctx, session, "Page.navigate", map[string]any{"url": address(in.URL)}, nil)
	case "back", "forward":
		history(ctx, c, session, in.T == "back")
	case "reload":
		c.call(ctx, session, "Page.reload", nil, nil)
	case "dialog":
		b.answer(ctx, tab, c, session, in.Accept, in.Text)
	}
	return nil
}

// address completes what a person types into an address bar.
func address(text string) string {
	text = strings.TrimSpace(text)
	if strings.Contains(text, "://") || strings.HasPrefix(text, "about:") || strings.HasPrefix(text, "data:") {
		return text
	}
	if strings.HasPrefix(text, "localhost") || strings.HasPrefix(text, "127.0.0.1") {
		return "http://" + text
	}
	return "https://" + text
}

// history goes one page back or forward and says whether there was one.
func history(ctx context.Context, c *cdp, session string, back bool) bool {
	var h struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if c.call(ctx, session, "Page.getNavigationHistory", nil, &h) != nil {
		return false
	}
	i := h.CurrentIndex + 1
	if back {
		i = h.CurrentIndex - 1
	}
	if i < 0 || i >= len(h.Entries) {
		return false
	}
	return c.call(ctx, session, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil) == nil
}

// The modifier bits of the DevTools protocol.
const (
	modAlt = 1 << iota
	modCtrl
	modMeta
	modShift
)

// editing maps the keys that, with Ctrl or Cmd, edit text. A key sent over the DevTools protocol passes no menu that
// would turn the shortcut into the command, so the command goes with the key.
var editing = map[string]string{"a": "selectAll", "c": "copy", "v": "paste", "x": "cut", "z": "undo", "y": "redo"}

// keyEvent builds a key event of the DevTools protocol. A key with text types it; any other is a raw key.
func keyEvent(kind, key, code string, keyCode int, text string, modifiers int) map[string]any {
	e := map[string]any{"type": kind, "key": key, "code": code, "windowsVirtualKeyCode": keyCode, "nativeVirtualKeyCode": keyCode, "modifiers": modifiers}
	if kind != "keyDown" {
		return e
	}
	if command, ok := editing[strings.ToLower(key)]; ok && modifiers&(modCtrl|modMeta) != 0 {
		if command == "undo" && modifiers&modShift != 0 {
			command = "redo"
		}
		e["commands"] = []string{command}
	}
	if text == "" {
		e["type"] = "rawKeyDown"
	} else {
		e["text"] = text
	}
	return e
}
