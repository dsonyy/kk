package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// linksMessage holds a link in every place an answer has them, each to its own path of site.
func linksMessage(site string) (string, []string) {
	text := strings.ReplaceAll(`1. **Ashby:** [Referrals](SITE/item) -> Add Referral.
2. **Slack:** a workflow.

**Note:** [new guide](SITE/paragraph) and SITE/bare in a paragraph.

> Jobs are at SITE/quote for now.

| Place | Link |
| --- | --- |
| one | [cell](SITE/cell) |
| two | SITE/table |

<a href="SITE/html">html</a> [bad](javascript:document.title='bad')`, "SITE", site)
	return text, []string{"item", "paragraph", "bare", "quote", "cell", "table", "html"}
}

func TestChatLinksOpenNewTabs(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	site := "http://" + freeAddr()
	text, paths := linksMessage(site)
	e.mustKK("send", coordinatorID, text)
	e.waitFor("konduktor answer", coordinatorID, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: "+text) })

	p := e.openPage(1800, 1400)
	opened := func(url string) (n int) {
		var targets struct{ TargetInfos []struct{ Type, URL string } }
		json.Unmarshal(p.call("Target.getTargets", nil), &targets)
		for _, target := range targets.TargetInfos {
			if target.Type == "page" && target.URL == url {
				n++
			}
		}
		return n
	}
	p.eval(`window.kept = true`, nil)
	for n, panel := range []string{".side-panel", ""} {
		if n == 1 {
			id := e.mustKK("new", "claude", "-C", e.work, text)
			e.waitFor("answer", id, turnEnded)
			p.openSession(id)
			panel = "#panel-" + id
		}
		message := fmt.Sprintf(`document.querySelector("%s .msg.assistant .md")`, panel)
		p.until(message)
		time.Sleep(500 * time.Millisecond)
		for _, path := range paths {
			p.call("Page.bringToFront", nil)
			p.tap(fmt.Sprintf(`%s.querySelector("a[href='%s/%s']")`, message, site, path))
			for end := time.Now().Add(5 * time.Second); opened(site+"/"+path) != n+1; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("a click on the %s link in %s opened no tab", path, panel)
				}
			}
			p.until(`window.kept`)
		}
		var unsafe int
		p.eval(message+`.querySelectorAll("a[href^='javascript']").length`, &unsafe)
		if unsafe != 0 {
			t.Fatal("a javascript: link was drawn")
		}
	}
}

// macOS gives a link to any running copy of the default browser, also to a headless one, where nobody sees the page.
func TestAppOpensLinksInTheUsersBrowser(t *testing.T) {
	e, site := browserEnv(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "links")
	browser := filepath.Join(bin, "Browser.app")
	os.WriteFile(filepath.Join(bin, "open"), []byte("#!/bin/sh\necho \"open $*\" >>\"$KK_TEST_LINKS\"\n"), 0o755)
	hook, _ := filepath.Abs("testdata/links.js")
	file := filepath.Join(e.home, "desktop.yaml")
	var desktop map[string][]string
	data, _ := os.ReadFile(file)
	yaml.Unmarshal(data, &desktop)
	command := desktop["command"]
	last := len(command) - 1
	command = append([]string{"env", "KK_TEST_LINKS=" + log, "KK_TEST_BROWSER=" + browser, "PATH=" + bin + ":" + os.Getenv("PATH")}, append(command[1:last:last], "-r", hook, command[last])...)
	data, _ = yaml.Marshal(map[string][]string{"command": command})
	os.WriteFile(file, data, 0o600)

	text, paths := linksMessage(site)
	id := e.mustKK("new", "claude", "-C", e.work, text)
	e.waitFor("answer", id, turnEnded)
	e.mcp(id).tool("browser_navigate", map[string]any{"url": site})
	p := e.appPage()
	p.openSession(id)
	message := `document.querySelector(".feed .msg.assistant .md")`
	p.until(message)
	// Chromium drops the input of a page that just loaded.
	p.eval(`addEventListener("mousemove", () => (window.moved = true)), 0`, nil)
	for moved := false; !moved; p.eval(`!!window.moved`, &moved) {
		p.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": 500, "y": 500})
		time.Sleep(100 * time.Millisecond)
	}
	click := func(path, want string) {
		t.Helper()
		os.Remove(log)
		p.tap(fmt.Sprintf(`%s.querySelector("a[href='%s/%s']")`, message, site, path))
		var got []byte
		for end := time.Now().Add(5 * time.Second); len(got) == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			got, _ = os.ReadFile(log)
		}
		if string(got) != want+site+"/"+path+"\n" {
			t.Fatalf("a click on the %s link: %q", path, got)
		}
	}
	for _, path := range paths {
		click(path, "system ")
	}
	if runtime.GOOS != "darwin" {
		return
	}
	headless := exec.Command("sleep", "60")
	headless.Args[0] = browser + "/Contents/MacOS/Browser --headless=new"
	if err := headless.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		headless.Process.Kill()
		headless.Wait()
	})
	click("item", "open -na "+browser+" --args ")
}
