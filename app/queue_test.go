package main

import (
	"fmt"
	"testing"
	"time"
)

// The Queue shows one session at a time, the one that has waited for the user the longest; answering it or skipping it
// brings the next, and with nothing left it offers to ask the konduktor or to start an agent.
func TestQueueShowsOneWaitingSessionAtATime(t *testing.T) {
	e := newEnv(t)
	older := e.mustKK("new", "claude", "-C", e.work, "older")
	e.waitFor("answer", older, turnEnded)
	time.Sleep(20 * time.Millisecond)
	newer := e.mustKK("new", "claude", "-C", e.work, "newer")
	e.waitFor("answer", newer, turnEnded)
	p := e.openPage(1400, 900)
	p.click(`[...document.querySelectorAll(".views .tab")].find((b) => b.textContent === "Queue")`)
	shows := func(id string) string {
		return fmt.Sprintf(`document.querySelector(".queue-item:not(.leave) #panel-%s") && document.querySelectorAll(".queue-item:not(.leave)").length === 1`, id)
	}
	p.until(shows(older))
	p.click(`document.querySelector(".queue-bar button")`)
	p.until(shows(newer))
	p.click(`document.querySelector(".queue-bar button")`)
	p.until(shows(older))

	answer := func(id, text string) {
		box := fmt.Sprintf(`document.querySelector("#panel-%s .composer textarea")`, id)
		p.click(box)
		p.eval(box+`.focus()`, nil)
		p.call("Input.insertText", map[string]any{"text": text})
		p.press("Enter", 13, "\r")
	}
	answer(older, "slow one")
	p.until(shows(newer))
	answer(newer, "slow two")
	p.until(`document.querySelector(".queue-idle")`)

	p.click(`document.querySelector(".queue-idle textarea")`)
	p.eval(`document.querySelector(".queue-idle textarea").focus()`, nil)
	p.call("Input.insertText", map[string]any{"text": "third"})
	p.press("Enter", 13, "\r")
	var third string
	for end := time.Now().Add(10 * time.Second); third == "" && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		for _, c := range e.list() {
			if c.Title == "third" || c.Prompt == "third" {
				third = c.ID
			}
		}
	}
	if third == "" {
		t.Fatal("the prompt in the empty queue started no agent")
	}
	p.until(shows(third))
}
