package main

import (
	"fmt"
	"strings"
	"testing"
)

const diagramMessage = "Three diagrams.\n\n```mermaid\nflowchart LR\n  A[Browser] -->|HTTP request| B(kk server)\n  B --> C{Known session?}\n  C -->|yes| D[Read the transcript of the agent and show every message of it]\n  C -->|no| E[\"<img src=x onerror=alert(1)> Not found\"]\n```\n\nThen a sequence.\n\n```mermaid\nsequenceDiagram\n  User->>kk: send a message\n  kk->>Agent: type it into tmux\n  Agent-->>kk: transcript line\n  Note over kk,Agent: the transcript is the source\n```\n\n```mermaid\nnot a diagram at all\n  x --> ]]]\n```\n"

func TestDiagrams(t *testing.T) {
	e := newCoordinatorEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, diagramMessage)
	e.waitFor("answer", id, turnEnded)
	e.startKonduktor(e.work, diagramMessage)

	p := e.openPage(1400, 900)
	p.call("Browser.grantPermissions", map[string]any{"origin": e.url, "permissions": []string{"clipboardReadWrite", "clipboardSanitizedWrite"}})
	p.call("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs > div")].find((d) => d.title.startsWith(%q))`, e.work))
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	panel := fmt.Sprintf(`document.getElementById("panel-%s")`, id)
	msg := panel + `.querySelector(".msg.assistant")`

	// Both diagrams of the answer render in the session and in the konduktor panel; the broken one stays code, and
	// the HTML in a label never reaches the page.
	for _, part := range []string{msg, `document.querySelector(".side-panel .msg.assistant")`} {
		p.until(part + `?.querySelectorAll(".diagram svg").length === 2`)
		var got struct {
			Code   []string
			Unsafe int
		}
		p.eval(`(() => { const m = `+part+`; return { code: [...m.querySelectorAll("pre > code.language-mermaid")].map((c) => c.textContent.trim()),
			unsafe: m.querySelectorAll(".diagram :is(img, foreignObject, script, [onerror])").length } })()`, &got)
		if len(got.Code) != 1 || !strings.HasPrefix(got.Code[0], "not a diagram") || got.Unsafe != 0 {
			t.Fatalf("%s: %+v, want the broken diagram as code and nothing unsafe", part, got)
		}
	}
	p.shot("diagrams-rendered")

	// A diagram fits the width of the message.
	var fits bool
	p.eval(`[...`+msg+`.querySelectorAll(".diagram")].every((d) => d.querySelector("svg").getBoundingClientRect().right <= d.getBoundingClientRect().right + 0.5 && d.getBoundingClientRect().right <= `+msg+`.getBoundingClientRect().right + 0.5)`, &fits)
	if !fits {
		t.Fatal("a diagram is wider than its message")
	}

	first := msg + `.querySelector(".diagram")`
	transform := func() (s string) {
		t.Helper()
		p.eval(first+`.querySelector(".diagram-canvas").style.transform`, &s)
		return s
	}
	center := func() (at struct{ X, Y float64 }) {
		t.Helper()
		p.eval(`(() => { const r = `+first+`.querySelector(".diagram-stage").getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`, &at)
		return at
	}
	wheel := func(modifiers int) {
		t.Helper()
		at := center()
		p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": at.X, "y": at.Y, "deltaX": 0, "deltaY": -100, "modifiers": modifiers})
		p.eval(`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))`, nil)
	}
	fitted := "translate(0px, 0px) scale(1)"

	// The wheel alone scrolls the chat past a diagram; with Ctrl it zooms the diagram.
	p.eval(first+`.scrollIntoView({ block: "center" })`, nil)
	var before, after float64
	p.eval(panel+`.querySelector(".feed").scrollTop`, &before)
	wheel(0)
	p.until(fmt.Sprintf(`%s.querySelector(".feed").scrollTop !== %v`, panel, before))
	p.eval(panel+`.querySelector(".feed").scrollTop`, &after)
	if got := transform(); got != fitted || after >= before {
		t.Fatalf("the wheel alone: %q, scroll %v to %v, want the chat scrolled up and the diagram untouched", got, before, after)
	}
	wheel(2)
	if got := transform(); got == fitted || !strings.Contains(got, "scale(1.") {
		t.Fatalf("Ctrl with the wheel: %q, want the diagram zoomed in", got)
	}
	p.click(first + `.querySelector('button[aria-label="Fit"]')`)
	p.until(fmt.Sprintf(`%s.querySelector(".diagram-canvas").style.transform === %q`, first, fitted))

	// The buttons zoom, a drag moves the diagram, and Fit brings it back.
	p.click(first + `.querySelector('button[aria-label="Zoom in"]')`)
	p.click(first + `.querySelector('button[aria-label="Zoom in"]')`)
	if got := transform(); !strings.HasSuffix(got, "scale(1.5625)") {
		t.Fatalf("zoomed in twice: %q", got)
	}
	zoomed := transform()
	at := center()
	for _, step := range []struct {
		kind string
		dx   float64
	}{{"mousePressed", 0}, {"mouseMoved", 20}, {"mouseMoved", 60}, {"mouseReleased", 60}} {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": step.kind, "x": at.X + step.dx, "y": at.Y, "button": "left", "buttons": 1, "clickCount": 1})
	}
	if got := transform(); got == zoomed || !strings.HasSuffix(got, "scale(1.5625)") {
		t.Fatalf("dragged: %q, before %q", got, zoomed)
	}
	if p.eval(`!!document.querySelector("dialog.diagram-viewer")`, &fits); fits {
		t.Fatal("a drag opened the viewer")
	}
	p.shot("diagrams-zoomed")
	p.click(first + `.querySelector('button[aria-label="Fit"]')`)
	p.until(fmt.Sprintf(`%s.querySelector(".diagram-canvas").style.transform === %q`, first, fitted))

	// The source is one button away and can be copied.
	p.click(first + `.querySelector('button[aria-label="Source"]')`)
	p.until(first + `.querySelector("pre code")?.textContent.startsWith("flowchart LR")`)
	p.shot("diagrams-source")
	p.click(first + `.querySelector('button[aria-label="Copy source"]')`)
	p.until(`document.getElementById("flash")?.textContent === "Source copied."`)
	var copied string
	p.eval(`window.clip = undefined; navigator.clipboard.readText().then((v) => (window.clip = v))`, nil)
	p.until(`window.clip !== undefined`)
	p.eval(`window.clip`, &copied)
	if !strings.HasPrefix(copied, "flowchart LR\n  A[Browser]") {
		t.Fatalf("copied %q", copied)
	}
	p.click(first + `.querySelector('button[aria-label="Source"]')`)
	p.until(first + `.querySelector("svg")`)

	// A click opens the diagram large, where the wheel zooms and the arrows step to the next diagram of the message.
	p.tap(first + `.querySelector(".diagram-stage")`)
	const viewer = `document.querySelector("dialog.diagram-viewer[open]")`
	p.until(viewer + `?.querySelector("svg")`)
	var big struct{ W, H, Vw, Vh float64 }
	p.eval(`(() => { const r = `+viewer+`.querySelector("svg").getBoundingClientRect(); return { w: r.width, h: r.height, vw: innerWidth, vh: innerHeight } })()`, &big)
	if big.W < big.Vw*0.9 && big.H < big.Vh*0.7 {
		t.Fatalf("the viewer shows the diagram at %vx%v in a %vx%v page", big.W, big.H, big.Vw, big.Vh)
	}
	p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": big.Vw / 2, "y": big.Vh / 2, "deltaX": 0, "deltaY": -100})
	p.until(viewer + `.querySelector(".diagram-canvas").style.transform.includes("scale(1.")`)
	p.shot("diagrams-viewer")
	p.press("ArrowRight", 39, "")
	p.until(viewer + `.querySelector(".viewer-steps").textContent.includes("2 / 2") && ` + viewer + `.querySelector("svg .actor")`)
	p.press("Escape", 27, "")
	p.until(`!document.querySelector("dialog.diagram-viewer")`)

	// One button lists every diagram of the session once, newest first, the broken one as its source.
	mode := panel + `.querySelector('.modes button[aria-label="Diagrams"]')`
	p.until(mode + `?.dataset.count === "3"`)
	p.tap(mode)
	p.until(panel + `.querySelectorAll(".diagrams figure .thumb svg").length === 2`)
	var tiles []struct {
		Name   string
		Broken bool
	}
	p.eval(`[...`+panel+`.querySelectorAll(".diagrams figure")].map((f) => ({ name: f.querySelector(".name").textContent, broken: !!f.querySelector(".thumb pre") }))`, &tiles)
	if len(tiles) != 3 || tiles[0].Name != "flowchart LR" || tiles[1].Name != "sequenceDiagram" || !tiles[2].Broken {
		t.Fatalf("tiles: %+v", tiles)
	}
	p.eval(`new Promise((done) => setTimeout(done, 300))`, nil)
	p.shot("diagrams-list")
	p.tap(panel + `.querySelectorAll(".diagrams figure")[1].querySelector('button[aria-label="Open"]')`)
	p.until(viewer + `?.querySelector(".viewer-steps").textContent.includes("2 / 3") && ` + viewer + `.querySelector("svg .actor")`)
	// Every arrow head points to a marker inside its own copy of the diagram, which is shown.
	var markers bool
	p.eval(`[...`+viewer+`.querySelectorAll("[marker-end]")].every((l) => `+viewer+`.querySelector(l.getAttribute("marker-end").slice(4, -1)))`, &markers)
	if !markers {
		t.Fatal("an arrow of the viewer points to a marker outside it")
	}
	p.press("ArrowRight", 39, "")
	p.until(viewer + `.querySelector(".diagram-source code")?.textContent.startsWith("not a diagram")`)
	p.press("Escape", 27, "")

	p.resize(700, 900)
	p.tap(panel + `.querySelector('.modes button[aria-label="Chat"]')`)
	p.eval(first+`.scrollIntoView({ block: "start" })`, nil)
	p.eval(`new Promise((done) => setTimeout(done, 300))`, nil)
	p.shot("diagrams-narrow")
	p.eval(`[...`+msg+`.querySelectorAll(".diagram")].every((d) => d.getBoundingClientRect().right <= `+msg+`.getBoundingClientRect().right + 0.5)`, &fits)
	if !fits {
		t.Fatal("a diagram is wider than its message at 700px")
	}

	// A message that arrives while the page is open shows its diagrams as code while it is revealed, never an error.
	p.resize(1400, 900)
	p.eval(`window.seen = { code: false, error: false }; new MutationObserver(() => {
		const last = [...`+panel+`.querySelectorAll(".msg.assistant")].at(-1);
		if (last?.textContent.includes("second") && last.querySelector("pre > code.language-mermaid") && !last.querySelector(".diagram")) seen.code = true;
		if (document.body.textContent.includes("Syntax error")) seen.error = true;
	}).observe(document.body, { subtree: true, childList: true, characterData: true }), true`, nil)
	e.mustKK("send", id, "second "+diagramMessage)
	p.until(fmt.Sprintf(`[...%s.querySelectorAll(".msg.assistant")].at(-1).textContent.includes("second") && [...%s.querySelectorAll(".msg.assistant")].at(-1).querySelectorAll(".diagram svg").length === 2`, panel, panel))
	var seen struct{ Code, Error bool }
	p.eval(`window.seen`, &seen)
	if !seen.Code || seen.Error {
		t.Fatalf("while the answer was revealed: %+v, want code and no error", seen)
	}

	// The answers of Codex and Cursor CLI draw the same way.
	for _, h := range []string{"codex", "cursor"} {
		other := e.mustKK("new", h, "-C", e.work, diagramMessage)
		e.waitFor("answer", other, turnEnded)
		p.openSession(other)
		p.until(fmt.Sprintf(`document.getElementById("panel-%s")?.querySelectorAll(".msg.assistant .diagram svg").length === 2`, other))
	}
}
