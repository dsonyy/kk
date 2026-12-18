package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const formMessage = `Pick one:

<kk:form id="plan" title="Merge order">
<kk:choice name="order" label="Which goes first?"><kk:option value="review">Review layout</kk:option><kk:option value="queue">Queue tab</kk:option></kk:choice>
<kk:checkboxes name="parts" label="Which parts?" default="web"><kk:option value="web">Web</kk:option><kk:option value="app">Server</kk:option></kk:checkboxes>
<kk:dropdown name="when" label="When?"><kk:option value="now">Now</kk:option><kk:option value="later">Later</kk:option></kk:dropdown>
<kk:text name="note" label="Anything else?" optional="true"/>
<kk:textarea name="why" label="Why?" optional="true"/>
<kk:number name="count" label="How many?" default="2"/>
<kk:confirm name="go" label="Merge now?"/>
</kk:form>

See <kk:file path="app/server.go" line="12"/>, <kk:pr url="https://github.com/o/r/pull/7"/> and <kk:unknown x="1"/>, and ` + "`<kk:file path=\"code\"/>`" + `.`

func TestFormsInChat(t *testing.T) {
	e := newCoordinatorEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, formMessage)
	e.waitFor("answer", id, turnEnded)
	k := e.startKonduktor(e.work, formMessage)
	e.waitFor("the konduktor's answer", k, turnEnded)

	p := e.openPage(1400, 1000)
	p.click(fmt.Sprintf(`[...document.querySelectorAll("nav.tabs .dirs > div")].find((d) => d.title.startsWith(%q))`, e.work))
	p.click(fmt.Sprintf(`document.querySelector(".tile[data-chain='%s']")`, id))
	form := `document.querySelector(".panels .msg.assistant .kk-form")`
	p.until(form)
	p.until(`document.querySelector(".side-panel .msg.assistant .kk-form")`)
	p.eval(`document.head.insertAdjacentHTML("beforeend", "<style>* { animation: none !important; }</style>")`, nil)

	var look struct {
		UserForms, Fields                      int
		UserText, Text, File, Pr, Code, Button string
		Disabled                               bool
	}
	p.eval(`(() => {
		const msg = document.querySelector(".panels .msg.assistant"), user = document.querySelector(".panels .msg.user")
		const f = msg.querySelector(".kk-form"), b = f.querySelector("button.primary")
		return { userForms: user.querySelectorAll(".kk-form").length, userText: user.textContent, text: msg.textContent,
			fields: f.querySelectorAll(".field").length, file: msg.querySelector(".kk-file")?.textContent ?? "",
			pr: msg.querySelector(".kk-pr")?.textContent ?? "", code: msg.querySelector("code")?.textContent ?? "",
			button: b.textContent, disabled: b.disabled }
	})()`, &look)
	if look.UserForms != 0 || !strings.Contains(look.UserText, `<kk:form id="plan"`) {
		t.Errorf("the user's own message draws a form: %+v", look)
	}
	if look.Fields != 7 || look.File != "app/server.go:12" || look.Pr != "#7" || look.Code != `<kk:file path="code"/>` || !strings.Contains(look.Text, `<kk:unknown x="1"/>`) {
		t.Errorf("the agent's message: %+v", look)
	}
	if look.Button != "Answer" || !look.Disabled {
		t.Errorf("before the required fields are filled the button is %q, disabled %v", look.Button, look.Disabled)
	}
	p.shot("form-asked")

	option := func(label string) string {
		return fmt.Sprintf(`[...document.querySelectorAll(".panels .msg.assistant .kk-form label.check")].find((l) => l.textContent === %q)`, label)
	}
	p.click(option("Queue tab"))
	p.click(option("Yes"))
	p.eval(`(() => { const s = document.querySelector(".panels .msg.assistant .kk-form select"); s.value = "later"; s.dispatchEvent(new Event("change", { bubbles: true })) })()`, nil)
	p.eval(`document.querySelector(".panels .msg.assistant .kk-form input[type=text]").focus()`, nil)
	p.call("Input.insertText", map[string]any{"text": "ship it & <go>"})
	p.click(form + `.querySelector("button.primary:not(:disabled)")`)

	want := "<kk:answer form=\"plan\">\n<kk:value name=\"order\">queue</kk:value>\n<kk:value name=\"parts\">web</kk:value>\n<kk:value name=\"when\">later</kk:value>\n<kk:value name=\"note\">ship it &amp; &lt;go&gt;</kk:value>\n<kk:value name=\"count\">2</kk:value>\n<kk:value name=\"go\">yes</kk:value>\n</kk:answer>"
	e.waitFor("the answer", id, func(c convView) bool { return hasEvent(c, kindUser, want) && turnEnded(c) })
	answered := `document.querySelectorAll(".panels .msg.kk.mine .kk-form")`
	p.until(answered + `.length === 1`)
	checked := func(scope string) (got []string) {
		p.eval(fmt.Sprintf(`[...%s.querySelectorAll("label.check")].filter((l) => l.querySelector("input").checked).map((l) => l.textContent)`, scope), &got)
		return got
	}
	if got := checked(answered + `[0]`); !slices.Equal(got, []string{"Queue tab", "Web", "Yes"}) {
		t.Errorf("the answer shows %v", got)
	}
	var shown struct {
		Head, Note string
		Off        bool
	}
	p.eval(answered+`[0] && (() => { const f = `+answered+`[0]; return { head: f.querySelector(".kk-head").textContent, note: f.querySelector("input[type=text]").value, off: [...f.querySelectorAll("input, select, textarea")].every((i) => i.disabled) } })()`, &shown)
	if shown.Head != "Your answer: Merge order" || shown.Note != "ship it & <go>" || !shown.Off {
		t.Errorf("the answer: %+v", shown)
	}
	p.until(form + `.querySelector("button.primary").textContent === "Answer again"`)
	if got := checked(form); !slices.Equal(got, []string{"Queue tab", "Web", "Yes"}) {
		t.Errorf("the answered form shows %v", got)
	}
	p.eval(form+`.scrollIntoView()`, nil)
	p.shot("form-answered")
	p.eval(answered+`[0].scrollIntoView()`, nil)
	p.shot("form-answer")

	// An old form takes a new answer, which the form shows from then on.
	p.click(option("Review layout"))
	p.click(form + `.querySelector("button.primary:not(:disabled)")`)
	p.until(answered + `.length === 2`)
	p.until(form + `.querySelector("input[type=radio]").checked`)

	// A quote of the agent's message goes into the reply box as a tag, and shows as a quote.
	p.eval(`(() => { const t = document.querySelector(".panels .msg.assistant .md p"); t.scrollIntoView(); const r = document.createRange(); r.selectNodeContents(t); getSelection().removeAllRanges(); getSelection().addRange(r) })()`, nil)
	p.click(`[...document.querySelectorAll(".quote-bar button")].find((b) => b.ariaLabel === "Quote")`)
	var reply string
	p.eval(`document.querySelector(".panels .composer textarea").value`, &reply)
	if !strings.HasPrefix(reply, `<kk:quote time="`) || !strings.Contains(reply, "\necho: Pick one:\n</kk:quote>") {
		t.Fatalf("the quote in the reply box: %q", reply)
	}
	e.mustKK("send", id, reply+"this one")
	p.until(`document.querySelector(".panels .msg.user .kk-quote")`)
	p.eval(`document.querySelector(".panels .msg.user .kk-quote").scrollIntoView()`, nil)
	p.shot("form-quote")
}
