package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// mcpTool is a browser tool as an agent sees it over MCP.
type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type toolContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

func browserTool(name, description string, required []string, props map[string]any) mcpTool {
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return mcpTool{name, description, schema}
}

func prop(kind, description string) map[string]any {
	return map[string]any{"type": kind, "description": description}
}

var refProp = prop("string", "An element's ref from the latest browser_snapshot, such as e12")

// browserTools are the tools of `kk mcp`. They drive the calling session's own tab of kk's browser.
var browserTools = []mcpTool{
	browserTool("browser_navigate", "Open a URL in your browser tab. The tab is yours alone, lives in kk's browser with the user's sign-ins, and the user can watch and use it.", []string{"url"},
		map[string]any{"url": prop("string", "The address to open")}),
	browserTool("browser_back", "Go back one page in your browser tab's history.", nil, map[string]any{}),
	browserTool("browser_forward", "Go forward one page in your browser tab's history.", nil, map[string]any{}),
	browserTool("browser_reload", "Reload the page in your browser tab.", nil, map[string]any{}),
	browserTool("browser_snapshot", "Read the page in your browser tab as a text outline: headings, text, and every link, button and field with a ref to pass to the other browser tools. Refs stay valid until the page navigates.", nil, map[string]any{}),
	browserTool("browser_click", "Click an element by its ref, or a point of the page by x and y.", nil,
		map[string]any{"ref": refProp, "x": prop("number", "Horizontal position in the viewport, in CSS pixels"), "y": prop("number", "Vertical position in the viewport, in CSS pixels"), "double": prop("boolean", "Double click")}),
	browserTool("browser_type", "Type text into a field. With a ref the field is focused first and its content replaced; without one the text goes to whatever has the focus.", []string{"text"},
		map[string]any{"ref": refProp, "text": prop("string", "The text to type"), "clear": prop("boolean", "Replace what the field holds. Default true with a ref."), "submit": prop("boolean", "Press Enter afterwards")}),
	browserTool("browser_press", "Press a key or a shortcut in your browser tab, such as Enter, Escape, ArrowDown, Tab or Control+A.", []string{"key"},
		map[string]any{"key": prop("string", "The key, with modifiers joined by +")}),
	browserTool("browser_select", "Choose an option of a select element.", []string{"ref", "value"},
		map[string]any{"ref": refProp, "value": prop("string", "The option's text or value")}),
	browserTool("browser_scroll", "Scroll the page, or the scrollable area under an element, by a number of pixels.", []string{"dy"},
		map[string]any{"ref": refProp, "dy": prop("number", "Pixels down, negative for up"), "dx": prop("number", "Pixels right, negative for left")}),
	browserTool("browser_screenshot", "Take a picture of what your browser tab shows. Prefer browser_snapshot to read or to find elements.", nil,
		map[string]any{"full": prop("boolean", "The whole page instead of the viewport")}),
	browserTool("browser_evaluate", "Run a JavaScript expression in the page and return its value as JSON.", []string{"expression"},
		map[string]any{"expression": prop("string", "The expression; a promise is awaited")}),
	browserTool("browser_console", "Read the page's console messages and uncaught errors since the last call.", nil, map[string]any{}),
	browserTool("browser_wait", "Wait for a text to appear on the page, or for a number of seconds.", nil,
		map[string]any{"text": prop("string", "Wait until the page shows this text"), "seconds": prop("number", "How long to wait, at most 30. Default 10 with a text.")}),
	browserTool("browser_dialog", "Answer the alert, confirm or prompt dialog the page opened. The page is blocked until then.", []string{"accept"},
		map[string]any{"accept": prop("boolean", "OK or Cancel"), "text": prop("string", "The answer to a prompt")}),
}

// handleTool runs a browser tool for a session. What goes wrong inside the tool is an answer for the agent, not a
// failed request.
func (s *Server) handleTool(r *http.Request) (any, error) {
	var in struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	failed := func(err error) (any, error) {
		return toolResult{Content: []toolContent{{Type: "text", Text: err.Error()}}, IsError: true}, nil
	}
	tab, err := s.tabFor(r, true)
	if err != nil {
		return failed(err)
	}
	log.Printf("browser tab %s: %s", tab.ID, clip(in.Name, 40))
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	content, err := s.browser.tool(ctx, tab, in.Name, in.Arguments)
	if err != nil {
		return failed(err)
	}
	return toolResult{Content: content}, nil
}

type toolArgs struct {
	URL        string   `json:"url"`
	Ref        string   `json:"ref"`
	X          *float64 `json:"x"`
	Y          *float64 `json:"y"`
	Double     bool     `json:"double"`
	Text       string   `json:"text"`
	Clear      *bool    `json:"clear"`
	Submit     bool     `json:"submit"`
	Key        string   `json:"key"`
	Value      string   `json:"value"`
	DX         float64  `json:"dx"`
	DY         float64  `json:"dy"`
	Full       bool     `json:"full"`
	Expression string   `json:"expression"`
	Seconds    float64  `json:"seconds"`
	Accept     bool     `json:"accept"`
}

func (b *Browser) tool(ctx context.Context, tab *Tab, name string, raw json.RawMessage) ([]toolContent, error) {
	var a toolArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %v", err)
		}
	}
	c, session, err := b.top(tab)
	if err != nil {
		return nil, err
	}
	text := func(format string, args ...any) ([]toolContent, error) {
		return []toolContent{{Type: "text", Text: fmt.Sprintf(format, args...)}}, nil
	}
	// done reports an action together with where it left the tab, which may be a new page or a window it opened.
	done := func(what string) ([]toolContent, error) {
		b.settle(ctx, tab)
		return text("%s %s", what, b.where(ctx, tab))
	}
	call := func(method string, params any) error { return b.act(ctx, tab, c, session, method, params) }
	if d := b.dialog(tab); d != nil && name != "browser_dialog" {
		return nil, fmt.Errorf("The page shows a %s dialog and is blocked until it is answered: %q. Answer it with browser_dialog.", d.Type, d.Message)
	}
	switch name {
	case "browser_navigate":
		var nav struct {
			ErrorText string `json:"errorText"`
		}
		if err := c.call(ctx, session, "Page.navigate", map[string]any{"url": address(a.URL)}, &nav); err != nil {
			return nil, err
		}
		if nav.ErrorText != "" {
			return nil, fmt.Errorf("could not open the page: %s", nav.ErrorText)
		}
		return done("Opened.")
	case "browser_back", "browser_forward":
		if !history(ctx, c, session, name == "browser_back") {
			return nil, errors.New("the history has no such page")
		}
		return done("Done.")
	case "browser_reload":
		if err := call("Page.reload", nil); err != nil {
			return nil, err
		}
		return done("Reloaded.")
	case "browser_snapshot":
		var out string
		if err := evaluate(ctx, c, session, snapshotJS, &out); err != nil {
			return nil, err
		}
		return text("%s", out)
	case "browser_click":
		at, err := b.point(ctx, c, session, a)
		if err != nil {
			return nil, err
		}
		if at == nil {
			return nil, errors.New("give a ref, or x and y")
		}
		clicks := 1
		if a.Double {
			clicks = 2
		}
		call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": at.X, "y": at.Y})
		for n := 1; n <= clicks; n++ {
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				if err := call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": at.X, "y": at.Y, "button": "left", "clickCount": n}); err != nil {
					return nil, err
				}
			}
		}
		return done("Clicked.")
	case "browser_type":
		if a.Ref != "" {
			var r struct{ Error string }
			if err := evaluate(ctx, c, session, js(focusJS, a.Ref, a.Clear == nil || *a.Clear), &r); err != nil {
				return nil, err
			}
			if r.Error != "" {
				return nil, errors.New(r.Error)
			}
		}
		if err := call("Input.insertText", map[string]any{"text": a.Text}); err != nil {
			return nil, err
		}
		if a.Submit {
			if err := pressKey(call, "Enter"); err != nil {
				return nil, err
			}
		}
		return done("Typed.")
	case "browser_press":
		if err := pressKey(call, a.Key); err != nil {
			return nil, err
		}
		return done("Pressed.")
	case "browser_select":
		var r struct{ Error, Chosen string }
		if err := evaluate(ctx, c, session, js(selectJS, a.Ref, a.Value), &r); err != nil {
			return nil, err
		}
		if r.Error != "" {
			return nil, errors.New(r.Error)
		}
		return text("Chose %q.", r.Chosen)
	case "browser_scroll":
		at, err := b.point(ctx, c, session, a)
		if err != nil {
			return nil, err
		}
		if at == nil {
			width, height := b.size()
			at = &point{float64(width) / 2, float64(height) / 2}
		}
		if err := call("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": at.X, "y": at.Y, "deltaX": a.DX, "deltaY": a.DY}); err != nil {
			return nil, err
		}
		time.Sleep(300 * time.Millisecond)
		var pos []float64
		if err := evaluate(ctx, c, session, `[Math.round(scrollY), document.documentElement.scrollHeight]`, &pos); err != nil || len(pos) != 2 {
			return text("Scrolled.")
		}
		return text("Scrolled. The page is at %.0f of %.0f pixels.", pos[0], pos[1])
	case "browser_screenshot":
		var shot struct {
			Data string `json:"data"`
		}
		// A dense screen draws several pixels per CSS pixel; the agent gets one, which is what its x and y count in.
		measure := `[innerWidth, innerHeight, devicePixelRatio]`
		if a.Full {
			measure = `[document.documentElement.scrollWidth, document.documentElement.scrollHeight, devicePixelRatio]`
		}
		var size []float64
		if err := evaluate(ctx, c, session, measure, &size); err != nil || len(size) != 3 {
			return nil, errors.New("could not measure the page")
		}
		clip := map[string]any{"x": 0, "y": 0, "width": size[0], "height": min(size[1], 12000), "scale": 1 / size[2]}
		if !a.Full {
			var at []float64
			if evaluate(ctx, c, session, `[scrollX, scrollY]`, &at) == nil && len(at) == 2 {
				clip["x"], clip["y"] = at[0], at[1]
			}
		}
		if err := c.call(ctx, session, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 80, "captureBeyondViewport": true, "clip": clip}, &shot); err != nil {
			return nil, err
		}
		return []toolContent{{Type: "image", Data: shot.Data, MimeType: "image/jpeg"}}, nil
	case "browser_evaluate":
		var out json.RawMessage
		if err := evaluate(ctx, c, session, a.Expression, &out); err != nil {
			return nil, err
		}
		if len(out) == 0 {
			return text("undefined")
		}
		return text("%s", clip(string(out), 50_000))
	case "browser_console":
		b.mu.Lock()
		lines := tab.console
		tab.console = nil
		b.mu.Unlock()
		if len(lines) == 0 {
			return text("Nothing new in the console.")
		}
		return text("%s", strings.Join(lines, "\n"))
	case "browser_wait":
		seconds := min(a.Seconds, 30)
		if a.Text == "" {
			time.Sleep(time.Duration(seconds * float64(time.Second)))
			return text("Waited.")
		}
		if seconds <= 0 {
			seconds = 10
		}
		for end := time.Now().Add(time.Duration(seconds * float64(time.Second))); ; time.Sleep(250 * time.Millisecond) {
			// The page may have navigated, or a window may have opened on top of it.
			if c, session, err = b.top(tab); err != nil {
				return nil, err
			}
			var found bool
			if evaluate(ctx, c, session, js(`(text) => !!document.body && document.body.innerText.includes(text)`, a.Text), &found); found {
				return text("The page shows it.")
			}
			if time.Now().After(end) {
				return nil, fmt.Errorf("the page did not show %q within %.0f seconds", a.Text, seconds)
			}
		}
	case "browser_dialog":
		if b.dialog(tab) == nil {
			return nil, errors.New("the page shows no dialog")
		}
		if err := b.answer(ctx, tab, c, session, a.Accept, a.Text); err != nil {
			return nil, err
		}
		return done("Answered.")
	}
	return nil, fmt.Errorf("no tool %s", name)
}

// act sends input to a page. Chrome answers only once the page handled it, which a page does not do while a dialog
// it opened in its handler is up, nor always once a window it opened took its place. Either ends the wait.
func (b *Browser) act(ctx context.Context, tab *Tab, c *cdp, session, method string, params any) error {
	done := make(chan error, 1)
	go func() { done <- c.call(ctx, session, method, params, nil) }()
	for {
		select {
		case err := <-done:
			return err
		case <-time.After(50 * time.Millisecond):
			b.mu.Lock()
			moved := tab.dialog != nil || tab.opening > 0 || tab.gone || len(tab.pages) == 0 || tab.pages[len(tab.pages)-1].Session != session
			b.mu.Unlock()
			if moved {
				return nil
			}
		}
	}
}

// answer closes the dialog of a page. Chrome's own word that it closed comes a moment later, and whoever acts next
// must not find the dialog still there.
func (b *Browser) answer(ctx context.Context, tab *Tab, c *cdp, session string, accept bool, text string) error {
	if err := c.call(ctx, session, "Page.handleJavaScriptDialog", map[string]any{"accept": accept, "promptText": text}, nil); err != nil {
		return err
	}
	b.mu.Lock()
	tab.dialog = nil
	tab.wake()
	b.mu.Unlock()
	return nil
}

func (b *Browser) dialog(tab *Tab) *tabDialog {
	b.mu.Lock()
	defer b.mu.Unlock()
	return tab.dialog
}

type point struct{ X, Y float64 }

// point resolves where a tool acts: the middle of the element of a ref, scrolled into view, or the given x and y.
func (b *Browser) point(ctx context.Context, c *cdp, session string, a toolArgs) (*point, error) {
	if a.Ref == "" {
		if a.X == nil || a.Y == nil {
			return nil, nil
		}
		return &point{*a.X, *a.Y}, nil
	}
	var r struct {
		point
		Error string
	}
	if err := evaluate(ctx, c, session, js(locateJS, a.Ref), &r); err != nil {
		return nil, err
	}
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	return &r.point, nil
}

// settle waits until the top page of a tab finished loading, for at most ten seconds. An action may have started a
// navigation or opened a window, so it looks at the top page anew each time.
func (b *Browser) settle(ctx context.Context, tab *Tab) {
	time.Sleep(150 * time.Millisecond)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(100 * time.Millisecond) {
		c, session, err := b.top(tab)
		if err != nil || b.dialog(tab) != nil {
			return
		}
		b.mu.Lock()
		opening := tab.opening > 0
		b.mu.Unlock()
		if opening {
			continue
		}
		var state string
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		err = evaluate(short, c, session, `document.readyState`, &state)
		cancel()
		if err == nil && state == "complete" {
			return
		}
	}
}

// where names the page a tab shows now.
func (b *Browser) where(ctx context.Context, tab *Tab) string {
	if d := b.dialog(tab); d != nil {
		return fmt.Sprintf("The page opened a %s dialog: %q. Answer it with browser_dialog.", d.Type, d.Message)
	}
	c, session, err := b.top(tab)
	if err != nil {
		return "The tab closed."
	}
	var at []string
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if evaluate(short, c, session, `[document.title, location.href]`, &at) != nil || len(at) != 2 {
		return "The page is still loading."
	}
	return fmt.Sprintf("The tab shows %q at %s", at[0], at[1])
}

// evaluate runs a JavaScript expression in a page and decodes its value into out.
func evaluate(ctx context.Context, c *cdp, session, expression string, out any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := c.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true, "userGesture": true}, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		return errors.New(strings.TrimSpace(r.Exception.Text + " " + r.Exception.Exception.Description))
	}
	if raw, ok := out.(*json.RawMessage); ok {
		*raw = r.Result.Value
		return nil
	}
	if len(r.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}

// js calls a JavaScript function with arguments from Go.
func js(function string, args ...any) string {
	parts := make([]string, len(args))
	for i, a := range args {
		data, _ := json.Marshal(a)
		parts[i] = string(data)
	}
	return "(" + function + ")(" + strings.Join(parts, ", ") + ")"
}

var namedKeys = map[string]struct {
	key, code string
	keyCode   int
	text      string
}{
	"enter": {"Enter", "Enter", 13, "\r"}, "tab": {"Tab", "Tab", 9, ""}, "escape": {"Escape", "Escape", 27, ""}, "backspace": {"Backspace", "Backspace", 8, ""},
	"delete": {"Delete", "Delete", 46, ""}, "space": {" ", "Space", 32, " "}, "arrowleft": {"ArrowLeft", "ArrowLeft", 37, ""}, "arrowup": {"ArrowUp", "ArrowUp", 38, ""},
	"arrowright": {"ArrowRight", "ArrowRight", 39, ""}, "arrowdown": {"ArrowDown", "ArrowDown", 40, ""}, "home": {"Home", "Home", 36, ""}, "end": {"End", "End", 35, ""},
	"pageup": {"PageUp", "PageUp", 33, ""}, "pagedown": {"PageDown", "PageDown", 34, ""},
}

var modifierKeys = map[string]int{"alt": modAlt, "option": modAlt, "control": modCtrl, "ctrl": modCtrl, "meta": modMeta, "cmd": modMeta, "command": modMeta, "shift": modShift}

// pressKey presses and releases a key named the way agents name it, such as Enter or Control+A.
func pressKey(call func(method string, params any) error, combo string) error {
	parts := strings.Split(combo, "+")
	name := parts[len(parts)-1]
	if name == "" && len(parts) > 1 {
		name, parts = "+", parts[:len(parts)-1]
	}
	modifiers := 0
	for _, m := range parts[:len(parts)-1] {
		bit, ok := modifierKeys[strings.ToLower(m)]
		if !ok {
			return fmt.Errorf("unknown modifier %q", m)
		}
		modifiers |= bit
	}
	key, code, keyCode, text := name, "", 0, ""
	if k, ok := namedKeys[strings.ToLower(name)]; ok {
		key, code, keyCode, text = k.key, k.code, k.keyCode, k.text
	} else if r := []rune(name); len(r) == 1 {
		text = name
		switch {
		case unicode.IsLetter(r[0]) && r[0] < 128:
			code, keyCode = "Key"+strings.ToUpper(name), int(unicode.ToUpper(r[0]))
			if modifiers&modShift != 0 {
				key, text = strings.ToUpper(name), strings.ToUpper(name)
			}
		case unicode.IsDigit(r[0]):
			code, keyCode = "Digit"+name, int(r[0])
		}
	} else if n := 0; len(name) > 1 && (name[0] == 'F' || name[0] == 'f') {
		if _, err := fmt.Sscanf(name[1:], "%d", &n); err != nil || n < 1 || n > 12 {
			return fmt.Errorf("unknown key %q", name)
		}
		key, code, keyCode = fmt.Sprintf("F%d", n), fmt.Sprintf("F%d", n), 111+n
	} else {
		return fmt.Errorf("unknown key %q", name)
	}
	if modifiers&(modCtrl|modMeta|modAlt) != 0 {
		text = ""
	}
	if err := call("Input.dispatchKeyEvent", keyEvent("keyDown", key, code, keyCode, text, modifiers)); err != nil {
		return err
	}
	return call("Input.dispatchKeyEvent", keyEvent("keyUp", key, code, keyCode, "", modifiers))
}

// The scripts below run in the page. window.__kk maps the refs of a snapshot to their elements, weakly, until the
// page navigates.

const elementJS = `
  const kk = window.__kk, held = kk && kk.refs.get(ref), el = held && held.deref();
  if (!el || !el.isConnected) return { error: "No element " + ref + " on this page any more. Take a new browser_snapshot." };`

const locateJS = `(ref) => {` + elementJS + `
  el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
  const rects = el.getClientRects(), r = rects.length ? rects[0] : el.getBoundingClientRect();
  if (!r.width && !r.height) return { error: "Element " + ref + " has no size, so it cannot be clicked." };
  let x = r.x + r.width / 2, y = r.y + r.height / 2;
  for (let w = el.ownerDocument.defaultView; w.frameElement; w = w.parent) {
    const f = w.frameElement.getBoundingClientRect();
    x += f.x + w.frameElement.clientLeft;
    y += f.y + w.frameElement.clientTop;
  }
  return { x, y };
}`

const focusJS = `(ref, clear) => {` + elementJS + `
  el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
  el.focus();
  if (!clear) return {};
  if (typeof el.select === "function") el.select();
  else {
    const range = el.ownerDocument.createRange(), selection = el.ownerDocument.defaultView.getSelection();
    range.selectNodeContents(el);
    selection.removeAllRanges();
    selection.addRange(range);
  }
  el.ownerDocument.execCommand("delete");
  return {};
}`

const selectJS = `(ref, value) => {` + elementJS + `
  if (el.tagName !== "SELECT") return { error: "Element " + ref + " is not a select. Click it instead." };
  const options = Array.from(el.options), o = options.find((o) => o.value === value || o.text.trim() === value);
  if (!o) return { error: "No option " + JSON.stringify(value) + ". Options: " + options.map((o) => JSON.stringify(o.text.trim())).join(", ") };
  el.value = o.value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
  return { chosen: o.text.trim() };
}`

const snapshotJS = `(() => {
  const kk = (window.__kk = window.__kk || { n: 0, refs: new Map(), ids: new WeakMap() });
  const LIMIT = 50000;
  const SKIP = new Set(["SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "HEAD", "META", "LINK", "BR", "WBR"]);
  const GROUPS = { NAV: "navigation", MAIN: "main", HEADER: "header", FOOTER: "footer", ASIDE: "aside", FORM: "form", DIALOG: "dialog", LI: "item", TR: "row", TABLE: "table" };
  const GROUP_ROLES = new Set(["dialog", "alertdialog", "alert", "navigation", "main", "form", "search", "menu", "listbox", "tablist", "toolbar", "row"]);
  const ACTIVE = new Set(["button", "link", "checkbox", "radio", "tab", "menuitem", "menuitemcheckbox", "menuitemradio", "option", "switch", "combobox", "textbox", "searchbox", "slider", "spinbutton", "treeitem"]);
  const lines = [];
  let size = 0, cut = false, joinable = false;
  const clean = (s, n) => {
    s = (s || "").replace(/\s+/g, " ").trim();
    return s.length > n ? s.slice(0, n) + "..." : s;
  };
  const quote = (s) => JSON.stringify(s);
  const style = (el) => el.ownerDocument.defaultView.getComputedStyle(el);
  const emit = (depth, text) => {
    joinable = false;
    if (cut) return;
    if (size > LIMIT) return void (cut = true);
    lines.push("  ".repeat(depth) + "- " + text);
    size += text.length + depth * 2 + 3;
  };
  const say = (depth, text) => {
    if (cut || !text) return;
    if (joinable) {
      lines[lines.length - 1] += " " + text;
      size += text.length + 1;
      return;
    }
    emit(depth, "text: " + text);
    joinable = true;
  };
  const role = (el) => {
    const explicit = (el.getAttribute("role") || "").split(" ")[0];
    if (explicit) return explicit;
    switch (el.tagName) {
      case "A": return el.hasAttribute("href") ? "link" : "";
      case "BUTTON": case "SUMMARY": return "button";
      case "SELECT": return "combobox";
      case "TEXTAREA": return "textbox";
      case "INPUT": {
        const t = el.type;
        if (t === "hidden") return "";
        if (t === "checkbox" || t === "radio") return t;
        if (t === "button" || t === "submit" || t === "reset" || t === "image" || t === "file") return "button";
        return t === "range" ? "slider" : "textbox";
      }
    }
    return el.isContentEditable && !(el.parentElement && el.parentElement.isContentEditable) ? "textbox" : "";
  };
  const clickable = (el, cs) =>
    el.hasAttribute("onclick") || (el.hasAttribute("tabindex") && el.tabIndex >= 0) || (cs.cursor === "pointer" && !(el.parentElement && style(el.parentElement).cursor === "pointer"));
  const label = (el) => {
    const aria = el.getAttribute("aria-label");
    if (aria) return aria;
    const by = el.getAttribute("aria-labelledby");
    if (by) {
      const text = by.split(/\s+/).map((id) => (el.ownerDocument.getElementById(id) || {}).textContent || "").join(" ");
      if (text.trim()) return text;
    }
    if (el.tagName === "INPUT" && ["submit", "button", "reset"].includes(el.type)) return el.value || el.type;
    if (el.labels && el.labels.length) return el.labels[0].innerText;
    if (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT") return el.placeholder || el.title || el.name || "";
    return el.innerText || el.getAttribute("title") || (el.querySelector("img[alt]") || {}).alt || (el.querySelector("svg title") || {}).textContent || "";
  };
  const details = (el, r) => {
    const out = [];
    if (el.tagName === "A") {
      const href = el.getAttribute("href");
      if (href && !href.startsWith("javascript:")) out.push("to " + clean(href, 120));
    }
    if (el.tagName === "INPUT" || el.tagName === "TEXTAREA") {
      if (el.type === "checkbox" || el.type === "radio") el.checked && out.push("checked");
      else if (el.type === "password") el.value && out.push("has a value");
      else if (r === "textbox" || r === "slider") {
        if (el.tagName === "INPUT" && el.type !== "text") out.push("type " + el.type);
        if (el.value) out.push("value " + quote(clean(el.value, 200)));
      }
    }
    if (el.tagName === "SELECT") {
      const chosen = el.selectedOptions[0];
      out.push("value " + quote(chosen ? clean(chosen.text, 80) : ""));
      out.push("options " + Array.from(el.options).slice(0, 30).map((o) => quote(clean(o.text, 60))).join(" "));
    }
    if (el.getAttribute("aria-checked") === "true") out.push("checked");
    if (el.getAttribute("aria-selected") === "true") out.push("selected");
    if (el.hasAttribute("aria-expanded")) out.push(el.getAttribute("aria-expanded") === "true" ? "expanded" : "collapsed");
    if (el.disabled || el.getAttribute("aria-disabled") === "true") out.push("disabled");
    return out.length ? " (" + out.join(", ") + ")" : "";
  };
  const ref = (el) => {
    let r = kk.ids.get(el);
    if (!r) {
      r = "e" + ++kk.n;
      kk.ids.set(el, r);
      kk.refs.set(r, new WeakRef(el));
    }
    return r;
  };
  const kids = (node) => {
    if (node.shadowRoot) return node.shadowRoot.childNodes;
    if (node.tagName === "SLOT") {
      const assigned = node.assignedNodes({ flatten: true });
      if (assigned.length) return assigned;
    }
    return node.childNodes;
  };
  const walk = (node, depth, named) => {
    for (const child of kids(node)) {
      if (cut) return;
      if (child.nodeType === 3) {
        if (!named) say(depth, clean(child.nodeValue, 500));
        continue;
      }
      if (child.nodeType !== 1 || SKIP.has(child.tagName)) continue;
      const el = child, tag = el.tagName;
      if (el.namespaceURI === "http://www.w3.org/2000/svg" || el.hidden || el.getAttribute("aria-hidden") === "true") continue;
      const cs = style(el);
      if (cs.display === "none" || cs.visibility === "hidden") continue;
      const block = !cs.display.startsWith("inline") && cs.display !== "contents";
      if (block) joinable = false;
      if (tag === "IFRAME" || tag === "FRAME") {
        let doc = null;
        try {
          doc = el.contentDocument;
        } catch (e) {}
        if (doc && doc.body) {
          emit(depth, "frame:");
          walk(doc.body, depth + 1, false);
        } else emit(depth, "frame of another site, not readable: " + clean(el.src, 120));
        joinable = false;
        continue;
      }
      const r = role(el);
      if (ACTIVE.has(r) || clickable(el, cs)) {
        emit(depth, (ACTIVE.has(r) ? r : "clickable") + " " + quote(clean(label(el), 100)) + " [ref=" + ref(el) + "]" + details(el, r));
        if (tag !== "SELECT" && tag !== "TEXTAREA") walk(el, depth + 1, true);
        joinable = false;
        continue;
      }
      if (/^H[1-6]$/.test(tag) || r === "heading") {
        if (!named) emit(depth, "heading " + quote(clean(el.innerText, 200)));
        walk(el, depth + 1, true);
        joinable = false;
        continue;
      }
      if (tag === "IMG") {
        if (el.alt && !named) emit(depth, "image " + quote(clean(el.alt, 100)));
        continue;
      }
      if (tag === "CANVAS" || tag === "VIDEO" || tag === "AUDIO") {
        if (!named) emit(depth, tag.toLowerCase());
        continue;
      }
      const group = GROUP_ROLES.has(r) ? r : GROUPS[tag];
      if (group && !named) {
        const at = lines.length, name = el.getAttribute("aria-label");
        emit(depth, group + (name ? " " + quote(clean(name, 80)) : "") + ":");
        walk(el, depth + 1, named);
        if (lines.length === at + 1 && !cut) lines.pop();
        joinable = false;
        continue;
      }
      walk(el, depth, named);
      if (block) joinable = false;
    }
  };
  walk(document.body || document.documentElement, 0, false);
  const head = "Page: " + document.title + "\nURL: " + location.href + "\nViewport: " + innerWidth + "x" + innerHeight + ", scrolled to " + Math.round(scrollY) + " of " + document.documentElement.scrollHeight + " pixels\n\n";
  return head + (lines.join("\n") || "(the page is empty)") + (cut ? "\n\n(cut at " + LIMIT + " characters; read the rest with browser_evaluate)" : "");
})()`
