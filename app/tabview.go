package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// viewer is one web client that watches a tab. It is woken when the tab has a new picture or a new state, and out
// holds what only this viewer asked for.
type viewer struct {
	wake chan struct{}
	out  chan []byte
	// need is how wide this viewer draws the page, in device pixels.
	need int
	// A mouse reports moves and a wheel its turns faster than a page takes them, and a click must not wait behind them.
	// So one of each is with the page at a time, and what comes meanwhile is merged into the next one.
	flowMu           sync.Mutex
	moving, wheeling bool
	move, wheel      map[string]any
}

// viewState is what a viewer shows around the picture.
type viewState struct {
	URL    string     `json:"url"`
	Title  string     `json:"title"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
	Dialog *tabDialog `json:"dialog"`
}

// viewInput is what a viewer sends: the user's mouse and keys for the page, or a command of the toolbar.
type viewInput struct {
	T          string  `json:"t"`
	Type       string  `json:"type"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Button     string  `json:"button"`
	Buttons    int     `json:"buttons"`
	ClickCount int     `json:"clickCount"`
	DeltaX     float64 `json:"deltaX"`
	DeltaY     float64 `json:"deltaY"`
	Modifiers  int     `json:"modifiers"`
	Key        string  `json:"key"`
	Code       string  `json:"code"`
	KeyCode    int     `json:"keyCode"`
	Text       string  `json:"text"`
	URL        string  `json:"url"`
	Accept     bool    `json:"accept"`
	Width      int     `json:"width"`
}

// handleTabView shows a tab to a web client: pictures as binary messages, the state as JSON, and the user's input back.
func (s *Server) handleTabView(w http.ResponseWriter, r *http.Request) {
	b := s.browser
	tab, err := s.tabFor(r)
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
	v := &viewer{wake: make(chan struct{}, 1), out: make(chan []byte, 4)}
	// A viewer that knows how wide it draws the page says so at once, and the picture starts at that width.
	if width, err := strconv.Atoi(r.URL.Query().Get("width")); err == nil {
		v.need = b.need(width)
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
			case data := <-v.out:
				if ws.Write(ctx, websocket.MessageText, data) != nil {
					return
				}
				continue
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
		if err := b.input(ctx, tab, v, in); err != nil {
			return
		}
	}
}

// input passes one message of a viewer to the page. Only a closed tab is an error.
func (b *Browser) input(ctx context.Context, tab *Tab, v *viewer, in viewInput) error {
	c, session, err := b.top(tab)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpTimeout)
	defer cancel()
	switch in.T {
	case "need":
		need := b.need(in.Width)
		b.mu.Lock()
		changed := v.need != need
		v.need = need
		b.mu.Unlock()
		if changed {
			go b.cast(tab, false)
		}
	case "mouse":
		event := map[string]any{"type": in.Type, "x": in.X, "y": in.Y, "button": in.Button, "buttons": in.Buttons,
			"clickCount": in.ClickCount, "deltaX": in.DeltaX, "deltaY": in.DeltaY, "modifiers": in.Modifiers}
		switch in.Type {
		case "mouseMoved":
			v.flow(c, session, &v.moving, &v.move, event, false)
		case "mouseWheel":
			v.flow(c, session, &v.wheeling, &v.wheel, event, true)
		default:
			// The press says where it is, so a move still waiting has nothing to add.
			v.flowMu.Lock()
			v.move = nil
			v.flowMu.Unlock()
			c.post(session, "Input.dispatchMouseEvent", event)
		}
	case "key":
		c.post(session, "Input.dispatchKeyEvent", keyEvent(in.Type, in.Key, in.Code, in.KeyCode, in.Text, in.Modifiers))
	case "text":
		c.post(session, "Input.insertText", map[string]any{"text": in.Text})
	case "copy":
		var text string
		if b.dialog(tab) == nil && evaluate(ctx, c, session, `getSelection().toString()`, &text) == nil && text != "" {
			data, _ := json.Marshal(map[string]string{"copied": text})
			select {
			case v.out <- data:
			default:
			}
		}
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

// need rounds the width a viewer asks for. A step of 160 pixels keeps a resize of the panel from restarting the
// picture all the time.
func (b *Browser) need(width int) int {
	page, _ := b.size()
	return (min(max(width, 320), page*pageScale) + 159) / 160 * 160
}

// flow sends a mouse move or a wheel turn to the page, one at a time: while the page still has the last one, the next
// waits, and a newer one replaces it, or adds its turn to it.
func (v *viewer) flow(c *cdp, session string, busy *bool, waiting *map[string]any, event map[string]any, add bool) {
	v.flowMu.Lock()
	defer v.flowMu.Unlock()
	if *busy {
		if add && *waiting != nil {
			event["deltaX"] = event["deltaX"].(float64) + (*waiting)["deltaX"].(float64)
			event["deltaY"] = event["deltaY"].(float64) + (*waiting)["deltaY"].(float64)
		}
		*waiting = event
		return
	}
	*busy = true
	go func() {
		for event != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			c.call(ctx, session, "Input.dispatchMouseEvent", event, nil)
			cancel()
			v.flowMu.Lock()
			event, *waiting = *waiting, nil
			if event == nil {
				*busy = false
			}
			v.flowMu.Unlock()
		}
	}()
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

// editing maps the keys that, with Ctrl or Cmd, edit text. A headless Chrome has no menu that would turn the
// shortcut into the command, so the command goes with the key.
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
