package main

import (
	"fmt"
	"strings"
	"testing"
)

// longTable is a table wider and longer than any page, after a small one.
func longTable() string {
	var b strings.Builder
	b.WriteString("Two tables.\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n|")
	for c := range 20 {
		fmt.Fprintf(&b, " Column %d |", c)
	}
	b.WriteString("\n|" + strings.Repeat("---|", 20) + "\n")
	for r := range 40 {
		b.WriteString("|")
		for c := range 20 {
			fmt.Fprintf(&b, " r%dc%d-value |", r, c)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TestTableViewer opens a table of a message large, the way a diagram opens: it fills the page, scrolls both ways under
// a header that stays, steps to the other table of the message with the arrows and closes with Escape.
func TestTableViewer(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, longTable())
	e.waitFor("answer", id, turnEnded)

	p := e.openPage(1400, 900)
	p.call("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs > div")].find((d) => d.title.startsWith(%q))`, e.work))
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	msg := fmt.Sprintf(`document.getElementById("panel-%s").querySelector(".msg.assistant")`, id)
	p.until(msg + `?.querySelectorAll(".table-frame table").length === 2`)
	p.eval(msg+`.querySelectorAll(".table-frame")[0].scrollIntoView({ block: "start" })`, nil)
	p.shot("table-in-chat")
	p.eval(msg+`.querySelectorAll(".table-frame")[1].scrollIntoView({ block: "end" })`, nil)
	p.shot("table-in-chat-end")

	p.tap(msg + `.querySelectorAll(".table-frame")[1].querySelector('button[aria-label="Open"]')`)
	const viewer = `document.querySelector("dialog.table-viewer[open]")`
	p.until(viewer + `?.querySelector(".viewer-steps").textContent.includes("2 / 2")`)
	box := viewer + `.querySelector(".table-scroll")`
	var got struct{ W, Vw, Moved, Head, Top float64 }
	p.eval(`(() => {
		const box = `+box+`, head = box.querySelector("th")
		const before = head.getBoundingClientRect().top
		box.scrollTo(400, 400)
		return { w: box.getBoundingClientRect().width, vw: innerWidth, moved: box.scrollLeft, head: head.getBoundingClientRect().top - before, top: box.querySelector("tbody td").getBoundingClientRect().top - before }
	})()`, &got)
	if got.W < got.Vw*0.9 || got.Moved == 0 || got.Head != 0 || got.Top > -300 {
		t.Fatalf("%+v, want the table across the page, scrolled both ways under a header that stays", got)
	}
	p.shot("table-viewer")
	p.press("ArrowLeft", 37, "")
	p.until(viewer + `.querySelector(".viewer-steps").textContent.includes("1 / 2") && ` + box + `.querySelectorAll("th").length === 2 && !` + box + `.querySelector(".col-resize")`)
	p.press("Escape", 27, "")
	p.until(`!document.querySelector("dialog.table-viewer")`)
}
