package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// An agent's message is drawn from Markdown with raw HTML in it, and its text can come from a web page the agent read.
// What it draws must not send a request to kk with the user's cookie, on its own or on a click.
func TestMarkupInMessagesSendsNothing(t *testing.T) {
	e := newEnv(t)
	body := fmt.Sprintf(`{"harness":"claude","dir":%q,"prompt":"injected","x":"`, e.work)
	message := "Looks fine.\n\n" +
		`<form method="post" enctype="text/plain" action="/api/conversations"><input type="hidden" name='` + body + `' value='"}'><button>Approve</button></form>` +
		`<button form="x" formaction="/api/conversations" formmethod="post">Go</button><select><option>a</option></select><textarea>t</textarea>` +
		`<a href="#top" ping="/api/conversations">ping</a><div style="position:fixed;inset:0">overlay</div>` +
		"\n\n- [ ] a task\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"
	id := e.mustKK("new", "claude", "-C", e.work, message)
	e.waitFor("answer", id, turnEnded)
	before := len(strings.Split(strings.TrimSpace(e.mustKK("ls")), "\n"))

	p := e.openPage(1400, 900)
	p.openSession(id)
	p.until(`document.querySelector(".msg.assistant .md table")`)
	var left []string
	p.eval(`[...document.querySelectorAll(".feed .md")].flatMap((md) => [...md.querySelectorAll("form, button:not([aria-label]), select, textarea, [ping], [style*=fixed], input:not([type=checkbox])")].map((e) => e.outerHTML.slice(0, 80)))`, &left)
	if len(left) > 0 {
		t.Errorf("a message draws what can send a request: %q", left)
	}
	var kept struct{ Tasks, Tables int }
	p.eval(`({ tasks: document.querySelectorAll(".msg.assistant .md li > input[type=checkbox]").length, tables: document.querySelectorAll(".msg.assistant .md table").length })`, &kept)
	if kept.Tasks != 1 || kept.Tables != 1 {
		t.Errorf("task boxes and tables are drawn: %+v", kept)
	}
	p.eval(`[...document.querySelectorAll(".feed .md button")].forEach((b) => b.click())`, nil)

	// A form that reaches the page some other way is refused by the server.
	p.eval(fmt.Sprintf(`(() => {
		const f = document.createElement("form")
		f.method = "post"; f.enctype = "text/plain"; f.action = "/api/conversations"; f.target = "sink"
		f.innerHTML = '<input type="hidden">'
		f.firstChild.name = %q; f.firstChild.value = '"}'
		const sink = document.createElement("iframe"); sink.name = "sink"
		document.body.append(sink, f); f.submit()
	})()`, body), nil)
	p.until(`document.querySelector("iframe[name=sink]").contentDocument?.body?.textContent`)
	var refused string
	p.eval(`document.querySelector("iframe[name=sink]").contentDocument.body.textContent`, &refused)
	if !strings.Contains(refused, "refused") {
		t.Errorf("the server took a form's post: %q", refused)
	}
	time.Sleep(time.Second)
	if after := len(strings.Split(strings.TrimSpace(e.mustKK("ls")), "\n")); after != before {
		t.Errorf("a session was started from a message: %d sessions, %d before", after, before)
	}
}
