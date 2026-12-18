package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// firstFrame clicks an element and tells whether the check holds in the first frame drawn after the click.
func (p *page) firstFrame(element, check string) bool {
	p.t.Helper()
	p.until(element)
	p.eval(`window.firstFrame = undefined; `+element+`.click(); requestAnimationFrame(() => (window.firstFrame = !!(`+check+`)))`, nil)
	p.until(`window.firstFrame !== undefined`)
	var ok bool
	p.eval(`window.firstFrame`, &ok)
	return ok
}

// TestTabSwitchesShowContentAtOnce switches directory tabs and views and expects what they showed, or the open sessions of
// a directory not yet visited since the page loaded, in the first frame, without waiting for anything to load.
func TestTabSwitchesShowContentAtOnce(t *testing.T) {
	e := newEnv(t)
	ids := map[string]string{}
	for _, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(e.work, name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("one\n"), 0o644)
		for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-q", "-m", "first"}} {
			if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=kk", "-c", "user.email=kk@example.com"}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("one\ntwo\n"), 0o644)
		ids[name] = e.mustKK("new", "claude", "-C", dir, "Work in "+name)
		e.waitFor(name, ids[name], turnEnded)
	}
	tab := func(name string) string {
		return fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs .tab")].find((a) => a.textContent.trim().endsWith(%q))`, name)
	}
	view := func(name string) string {
		return fmt.Sprintf(`[...document.querySelectorAll(".views button")].find((b) => b.textContent === %q)`, name)
	}
	panel := func(name string) string {
		return fmt.Sprintf(`document.querySelector("#panel-%s .msg.assistant") && !document.querySelector(".panels .placeholder")`, ids[name])
	}

	p := e.openPage(1500, 900)
	p.dirTab("beta")
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, ids["beta"]))
	p.until(panel("beta"))
	p.click(fmt.Sprintf(`document.querySelector("#panel-%s button[aria-label='Pin']")`, ids["beta"]))
	p.dirTab("alpha")
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, ids["alpha"]))
	p.until(panel("alpha"))
	p.click(fmt.Sprintf(`document.querySelector("#panel-%s button[aria-label='Pin']")`, ids["alpha"]))
	// The panels are pinned: an unpinned one closes when a load of it fails, as when the reload cuts it off.
	// A reload forgets every loaded session: beta's open session is read again in the background.
	p.call("Page.reload", map[string]any{})
	p.until(panel("alpha"))
	p.until(fmt.Sprintf(`performance.getEntriesByType("resource").some((r) => r.name.includes("/api/conversations/%s?"))`, ids["beta"]))
	// From here on the server answers after a second, so what a first frame shows was not waited for.
	p.call("Network.enable", nil)
	p.call("Network.emulateNetworkConditions", map[string]any{"offline": false, "latency": 1000, "downloadThroughput": -1, "uploadThroughput": -1})
	if !p.firstFrame(tab("beta"), panel("beta")) {
		t.Error("beta's open session was not on screen in the first frame")
	}
	if !p.firstFrame(tab("alpha"), panel("alpha")) {
		t.Error("alpha's open session was not on screen in the first frame")
	}

	stats := `document.querySelector("main.stats .stats-head")?.offsetParent`
	p.view("Stats")
	p.until(stats)
	p.view("Agents")
	if !p.firstFrame(view("Stats"), stats) {
		t.Error("Stats was not on screen in the first frame when opened again")
	}

	p.view("Agents")
	p.click(fmt.Sprintf(`document.querySelector("#panel-%s .conv-head button[aria-label='Review']")`, ids["alpha"]))
	review := `document.querySelector(".review-tree .file.on")?.offsetParent && document.querySelector(".review-keep:not([hidden]) .review-file .view-line")`
	p.until(review)
	p.dirTab("beta")
	p.until(`document.querySelector(".review-pick")`)
	if !p.firstFrame(tab("alpha"), review) {
		t.Error("alpha's review was not on screen in the first frame when its directory was opened again")
	}
	p.shot("tab-switch-review")
}
