package main

import (
	"fmt"
	"slices"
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
	// zoom is how large the drawing is against its size at fit, and where it is. It is drawn at that size, never
	// stretched with a transform, so that it stays sharp.
	type view struct{ S, X float64 }
	p.eval(`window.fitWidth = `+first+`.querySelector("svg").getBoundingClientRect().width`, nil)
	zoom := func() (v view) {
		t.Helper()
		var stretched string
		p.eval(first+`.querySelector(".diagram-canvas").style.transform + getComputedStyle(`+first+`.querySelector("svg")).transform.replace("none", "")`, &stretched)
		if stretched != "" {
			t.Fatalf("the diagram is stretched with %q", stretched)
		}
		p.eval(`(() => { const r = `+first+`.querySelector("svg").getBoundingClientRect(); return { s: Math.round(r.width / fitWidth * 10000) / 10000, x: r.left } })()`, &v)
		return v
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
	fitted := zoom()

	// The wheel alone scrolls the chat past a diagram; with Ctrl it zooms the diagram.
	p.eval(first+`.scrollIntoView({ block: "center" })`, nil)
	var before, after float64
	p.eval(panel+`.querySelector(".feed").scrollTop`, &before)
	wheel(0)
	p.until(fmt.Sprintf(`%s.querySelector(".feed").scrollTop !== %v`, panel, before))
	p.eval(panel+`.querySelector(".feed").scrollTop`, &after)
	if got := zoom(); got != fitted || after >= before {
		t.Fatalf("the wheel alone: %v, scroll %v to %v, want the chat scrolled up and the diagram untouched", got, before, after)
	}
	wheel(2)
	if got := zoom(); got.S <= 1 {
		t.Fatalf("Ctrl with the wheel: %v, want the diagram zoomed in", got)
	}
	p.click(first + `.querySelector('button[aria-label="Fit"]')`)
	p.until(`!` + first + `.querySelector(".diagram-canvas.placed")`)
	if got := zoom(); got != fitted {
		t.Fatalf("after Fit: %v, want %v", got, fitted)
	}

	// The buttons zoom, a drag moves the diagram, and Fit brings it back.
	p.click(first + `.querySelector('button[aria-label="Zoom in"]')`)
	p.click(first + `.querySelector('button[aria-label="Zoom in"]')`)
	if got := zoom(); got.S != 1.5625 {
		t.Fatalf("zoomed in twice: %v", got)
	}
	zoomed := zoom()
	at := center()
	for _, step := range []struct {
		kind string
		dx   float64
	}{{"mousePressed", 0}, {"mouseMoved", 20}, {"mouseMoved", 60}, {"mouseReleased", 60}} {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": step.kind, "x": at.X + step.dx, "y": at.Y, "button": "left", "buttons": 1, "clickCount": 1})
	}
	if got := zoom(); got.S != 1.5625 || got.X != zoomed.X+60 {
		t.Fatalf("dragged: %v, before %v", got, zoomed)
	}
	if p.eval(`!!document.querySelector("dialog.diagram-viewer")`, &fits); fits {
		t.Fatal("a drag opened the viewer")
	}
	p.shot("diagrams-zoomed")
	p.click(first + `.querySelector('button[aria-label="Fit"]')`)
	p.until(`!` + first + `.querySelector(".diagram-canvas.placed")`)
	if got := zoom(); got != fitted {
		t.Fatalf("after Fit: %v, want %v", got, fitted)
	}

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
	p.until(fmt.Sprintf(`%s.querySelector("svg").getBoundingClientRect().width > %v`, viewer, big.W*1.01))
	p.shot("diagrams-viewer")
	p.press("ArrowRight", 39, "")
	p.until(viewer + `.querySelector(".viewer-steps").textContent.includes("2 / 2") && ` + viewer + `.querySelector("svg .actor")`)
	p.press("Escape", 27, "")
	p.until(`!document.querySelector("dialog.diagram-viewer")`)

	// One button lists and counts every diagram of the session that renders, once, newest first.
	mode := panel + `.querySelector('.modes button[aria-label="Diagrams"]')`
	p.until(mode + `?.dataset.count === "2"`)
	p.tap(mode)
	p.until(panel + `.querySelectorAll(".diagrams figure .thumb svg").length === 2`)
	var names []string
	p.eval(`[...`+panel+`.querySelectorAll(".diagrams figure")].map((f) => f.querySelector(".name").textContent)`, &names)
	if !slices.Equal(names, []string{"flowchart LR", "sequenceDiagram"}) {
		t.Fatalf("tiles: %q", names)
	}
	p.eval(`new Promise((done) => setTimeout(done, 300))`, nil)
	p.shot("diagrams-list")
	p.tap(panel + `.querySelectorAll(".diagrams figure")[1].querySelector('button[aria-label="Open"]')`)
	p.until(viewer + `?.querySelector(".viewer-steps").textContent.includes("2 / 2") && ` + viewer + `.querySelector("svg .actor")`)
	// Every arrow head points to a marker inside its own copy of the diagram, which is shown.
	var markers bool
	p.eval(`[...`+viewer+`.querySelectorAll("[marker-end]")].every((l) => `+viewer+`.querySelector(l.getAttribute("marker-end").slice(4, -1)))`, &markers)
	if !markers {
		t.Fatal("an arrow of the viewer points to a marker outside it")
	}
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

const diagramGallery = "Every kind.\n\n```mermaid\ngitGraph\n  commit\n  branch feature\n  commit tag: \"v1\"\n  checkout main\n  merge feature\n```\n\n```mermaid\njourney\n  title A day\n  section Morning\n    Read mail: 3: User\n    Review code: 5: User, Agent\n```\n\n```mermaid\nmindmap\n  root((kk))\n    Server\n      Transcripts\n    Web\n      Diagrams\n```\n\n```mermaid\ntimeline\n  title Releases\n  2025 : first version\n  2026 : diagrams : konduktors\n```\n\n```mermaid\nquadrantChart\n  title Effort and value\n  x-axis Low effort --> High effort\n  y-axis Low value --> High value\n  Diagrams: [0.3, 0.8]\n  Inbox: [0.7, 0.2]\n```\n\n```mermaid\nstateDiagram-v2\n  [*] --> idle\n  idle --> working\n  note right of working: the agent types\n```\n\n```mermaid\nsequenceDiagram\n  User->>+kk: send\n  kk->>+Agent: type\n  Note right of Agent: thinks\n  Agent-->>-kk: line\n  kk-->>-User: shown\n```\n\n```mermaid\ngantt\n  title Plan\n  dateFormat YYYY-MM-DD\n  section Build\n  Done part :done, a, 2026-12-01, 3d\n  Hot part :crit, active, b, after a, 3d\n  Later :c, after b, 3d\n```\n\n```mermaid\nxychart-beta\n  title Tokens\n  x-axis [mon, tue, wed]\n  bar [3, 5, 2]\n  line [2, 4, 3]\n```\n\n```mermaid\nflowchart LR\n  A[Own colours] --> B[Chart colours]\n  classDef hot fill:#f96,stroke:#00f,color:#0a0\n  class A hot\n  style B fill:pink,stroke:#0c3\n```\n"

// TestDiagramColours draws every kind of diagram and finds no colour that is not one of the app's, Mermaid's defaults
// and a diagram's own styles alike, and no time axis with a label twice.
func TestDiagramColours(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, diagramGallery)
	e.waitFor("answer", id, turnEnded)
	p := e.openPage(1400, 900)
	p.openSession(id)
	msg := fmt.Sprintf(`document.getElementById("panel-%s")?.querySelector(".msg.assistant")`, id)
	p.until(msg + `?.querySelectorAll(".diagram svg").length === 10`)
	var report struct {
		Foreign []string
		Twice   []string
	}
	p.eval(`(() => {
		const probe = document.body.appendChild(document.createElement("i")), rgb = (c) => { probe.style.color = ""; probe.style.color = c; return getComputedStyle(probe).color.replace(/^rgba?\(([^,]+),\s*([^,]+),\s*([^,)]+).*$/, "$1,$2,$3") };
		const root = [...document.styleSheets].flatMap((s) => [...s.cssRules]).find((r) => r.selectorText === ":root").style;
		const allowed = new Set([...root].filter((n) => n.startsWith("--")).map((n) => rgb(root.getPropertyValue(n))));
		const foreign = new Set(), twice = [];
		for (const [i, svg] of [...`+msg+`.querySelectorAll(".diagram svg")].entries()) {
			for (const el of [svg, ...svg.querySelectorAll("*")]) {
				const s = getComputedStyle(el);
				for (const prop of ["fill", "stroke", "color", "stop-color"]) {
					const v = s.getPropertyValue(prop);
					if (!v || v === "none" || v.startsWith("url(") || /rgba\([^)]*,\s*0\)$/.test(v)) continue;
					if (!allowed.has(rgb(v))) foreign.add(i + " " + (el.getAttribute("class") || el.tagName) + " " + prop + " " + v);
				}
			}
			const labels = [...svg.querySelectorAll(".grid .tick text")].map((t) => t.textContent);
			if (new Set(labels).size !== labels.length) twice.push(labels.join(" "));
		}
		probe.remove();
		return { foreign: [...foreign], twice };
	})()`, &report)
	var fills []string
	p.eval(`(() => {
		const root = getComputedStyle(document.documentElement), names = Object.fromEntries([1, 2, 3, 4, 5, 6, 7, 8].flatMap((i) => [[root.getPropertyValue("--chart-" + i + "-fill").trim(), "fill " + i], [root.getPropertyValue("--chart-" + i).trim(), "chart " + i]]));
		const probe = document.body.appendChild(document.createElement("i")), hex = (c) => { probe.style.color = c; const [r, g, b] = getComputedStyle(probe).color.match(/\d+/g).map(Number); return "#" + [r, g, b].map((n) => n.toString(16).padStart(2, "0")).join("") };
		const flow = [...`+msg+`.querySelectorAll(".diagram svg")].at(-1);
		const out = [...flow.querySelectorAll(".node")].map((n) => { const s = getComputedStyle(n.querySelector("rect, path, polygon")); return names[hex(s.fill)] + " / " + names[hex(s.stroke)] });
		probe.remove();
		return out;
	})()`, &fills)
	if !slices.Equal(fills, []string{"fill 2 / chart 7", "fill 8 / chart 6"}) {
		t.Fatalf("a diagram's own colours as chart colours: %q", fills)
	}
	p.shot("diagrams-gallery")
	if len(report.Foreign) > 0 || len(report.Twice) > 0 {
		t.Fatalf("colours that are not the app's:\n%s\ntime axes with a label twice: %q", strings.Join(report.Foreign, "\n"), report.Twice)
	}
}
