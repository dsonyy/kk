package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// The sidebar shows the sessions that need action the longest waiting first, then the starred ones the oldest first,
// then the others the last active first, and below them the closed ones the last closed first.
func TestSidebarOrder(t *testing.T) {
	e := newEnv(t)
	turn := func(prompt string) string {
		id := e.mustKK("new", "claude", "-C", e.work, prompt)
		e.waitFor("the turn to end", id, turnEnded)
		return id
	}
	ask := func() string {
		id := e.mustKK("new", "claude", "-C", e.work, "ask for permission")
		e.waitFor("attention", id, func(c convView) bool { return c.Attention != "" })
		return id
	}
	closed1, closed2 := turn("first closed"), turn("second closed")
	star1 := turn("first starred")
	ask1 := ask()
	plain1 := turn("first plain")
	star2 := turn("second starred")
	ask2 := ask()
	plain2 := turn("second plain")
	e.mustKK("star", star2)
	e.mustKK("star", star1)
	e.mustKK("close", closed1)
	e.mustKK("close", closed2)

	p := e.openPage(1600, 900)
	p.dirTab(filepath.Base(e.work))
	p.click(`document.querySelector(".sidebar .group:not([open]) summary")`)
	want := strings.Join([]string{ask1, ask2, star1, star2, plain2, plain1, closed2, closed1}, ",")
	p.until(fmt.Sprintf(`[...document.querySelectorAll(".sidebar .tile")].map((t) => t.dataset.chain).join() === %q`, want))
	var sort bool
	p.eval(`[...document.querySelectorAll(".sidebar .filters button")].some((b) => b.textContent.startsWith("Sort"))`, &sort)
	if sort {
		t.Error("the sidebar still offers a sort menu")
	}
	p.shot("sidebar-order")
}
