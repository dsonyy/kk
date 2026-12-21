package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileTag(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.work, "proj")
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	var lines []string
	for i := 1; i <= 80; i++ {
		lines = append(lines, fmt.Sprintf("// line %d", i))
	}
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"+strings.Join(lines, "\n")+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "sub", "b.txt"), []byte("bee\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "blob"), []byte{1, 0, 2}, 0o644)
	os.WriteFile(filepath.Join(e.work, "secret.txt"), []byte("secret\n"), 0o644)
	os.Symlink(filepath.Join(e.work, "secret.txt"), filepath.Join(dir, "abs-out"))
	os.Symlink("../secret.txt", filepath.Join(dir, "rel-out"))
	os.Symlink("..", filepath.Join(dir, "up"))
	os.Symlink("sub/b.txt", filepath.Join(dir, "in"))

	id := e.mustKK("new", "claude", "-C", dir, `See <kk:file path="main.go" line="60"/>, <kk:file path="nope.go"/> and <kk:pr url="https://github.com/o/r/pull/7"/>.`)
	e.waitFor("the answer", id, turnEnded)

	for path, want := range map[string]string{
		"main.go":                           "// line 60",
		"sub/b.txt":                         "bee",
		"sub/../sub/b.txt":                  "bee",
		"in":                                "bee",
		filepath.Join(dir, "sub", "b.txt"):  "bee",
		"nope.go":                           "File not found",
		"sub":                               "File not found",
		"../secret.txt":                     "File not found",
		"sub/../../secret.txt":              "File not found",
		filepath.Join(e.work, "secret.txt"): "File not found",
		dir + "/../secret.txt":              "File not found",
		"abs-out":                           "File not found",
		"rel-out":                           "File not found",
		"up/secret.txt":                     "File not found",
		"/etc/hosts":                        "File not found",
		"blob":                              "not text",
	} {
		_, body := e.request("GET", "/api/conversations/"+id+"/file?path="+url.QueryEscape(path), nil)
		if !strings.Contains(string(body), want) || strings.Contains(string(body), "secret") {
			t.Errorf("%s: %s", path, body)
		}
	}

	p := e.openPage(1400, 900)
	p.openSession(id)
	badge := `[...document.querySelectorAll(".panels .msg.assistant .kk-file")]`
	p.until(badge + `.length === 2`)
	p.until(`document.querySelector(".panels .msg.assistant .kk-pr")`)
	p.click(badge + `[0]`)
	p.until(`document.querySelector("dialog.viewer[open] .file-view .review-current")`)
	var look struct {
		Bar    string
		Marked string
		Shown  bool
	}
	p.eval(`(() => {
		const d = document.querySelector("dialog.viewer[open]"), mark = d.querySelector(".review-current").getBoundingClientRect(), ed = d.querySelector(".file-view").getBoundingClientRect()
		const line = [...d.querySelectorAll(".view-line")].find((l) => Math.abs(l.getBoundingClientRect().top - mark.top) < 2)
		return { bar: d.querySelector(".viewer-bar").textContent, marked: (line?.textContent ?? "").replace(/\s/g, " "), shown: mark.top > ed.top && mark.bottom < ed.bottom }
	})()`, &look)
	if !strings.Contains(look.Bar, "main.go:60") || !strings.Contains(look.Marked, "// line 59") || !look.Shown {
		t.Errorf("the viewer: %+v", look)
	}
	p.shot("file-shown")
	p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": "Escape", "code": "Escape", "windowsVirtualKeyCode": 27})
	p.until(`!document.querySelector("dialog.viewer[open]")`)

	p.click(badge + `[1]`)
	p.until(`document.getElementById("flash")?.textContent === "File not found: nope.go"`)
	p.shot("file-missing")
	var opened bool
	p.eval(`!!document.querySelector("dialog.viewer[open]")`, &opened)
	if opened {
		t.Error("a missing file opens the viewer")
	}
}
