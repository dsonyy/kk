package main

import (
	"fmt"
	"math"
	"net/url"
	"testing"
)

// Each chat column in the Agents view has an edge the user drags to set its width, apart from the other columns. The
// width stays with the session when the page loads again.
func TestChatColumnWidths(t *testing.T) {
	e := newEnv(t)
	ids := []string{e.mustKK("new", "claude", "-C", e.work, "one"), e.mustKK("new", "claude", "-C", e.work, "two"), e.mustKK("new", "claude", "-C", e.work, "three")}
	for _, id := range ids {
		e.waitFor("idle", id, turnEnded)
	}
	p := e.openPage(1500, 900, `localStorage.setItem("kk.conductor", "hidden")`)
	open := func() {
		t.Helper()
		p.until(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, ids[0]))
		p.eval(fmt.Sprintf(`location.hash = "agents/%s/%s,%s,%s"`, url.PathEscape(e.work), ids[0], ids[1], ids[2]), nil)
		for _, id := range ids {
			p.until(fmt.Sprintf(`document.querySelector("#panel-%s .column-resize")`, id))
		}
	}
	widths := func() (w []float64) {
		t.Helper()
		p.eval(fmt.Sprintf(`%q.split(",").map((id) => document.querySelector("#panel-" + id).getBoundingClientRect().width)`, ids[0]+","+ids[1]+","+ids[2]), &w)
		return w
	}
	mouse := func(kind string, x, y float64) {
		t.Helper()
		p.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1})
	}
	drag := func(id string, dx float64) {
		t.Helper()
		var at struct{ X, Y float64 }
		p.eval(fmt.Sprintf(`(() => { const r = document.querySelector("#panel-%s .column-resize").getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + 200 } })()`, id), &at)
		mouse("mousePressed", at.X, at.Y)
		mouse("mouseMoved", at.X+dx/2, at.Y)
		mouse("mouseMoved", at.X+dx, at.Y)
		mouse("mouseReleased", at.X+dx, at.Y)
	}
	near := func(got, want []float64) bool {
		for i := range want {
			if math.Abs(got[i]-want[i]) > 1 {
				return false
			}
		}
		return true
	}

	open()
	before := widths()
	p.shot("columns-before")
	drag(ids[0], 200)
	drag(ids[1], -60)
	want := []float64{before[0] + 200, before[1] - 60, before[2]}
	if got := widths(); !near(got, want) {
		t.Fatalf("widths after dragging %v, want %v", got, want)
	}
	var scrolls bool
	p.eval(`(() => { const r = document.querySelector(".panels"); return r.scrollWidth > r.clientWidth })()`, &scrolls)
	if !scrolls {
		t.Error("the row of columns does not scroll sideways")
	}
	p.shot("columns-dragged")

	p.call("Page.reload", map[string]any{})
	p.until(`document.querySelector("nav.tabs")`)
	open()
	if got := widths(); !near(got, want) {
		t.Fatalf("widths after a reload %v, want %v", got, want)
	}
	p.shot("columns-reloaded")
}
