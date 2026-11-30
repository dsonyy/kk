package main

import (
	"strings"
	"testing"
)

func TestUserTitleWins(t *testing.T) {
	e := newCoordinatorEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("automatic title", id, func(c convView) bool { return turnEnded(c) && c.Title == "Title: hello" })

	e.mustKK("title", id, " Tasky", "refactor ")
	if c := e.conv(id); c.Title != "Tasky refactor" {
		t.Fatalf("title after kk title: %q", c.Title)
	}
	if ls := e.mustKK("ls"); !strings.Contains(ls, "Tasky refactor") {
		t.Fatalf("kk ls:\n%s", ls)
	}

	e.mustKK("send", id, "more", "work", "to", "do")
	e.waitFor("answer", id, func(c convView) bool { return turnEnded(c) && hasEvent(c, kindAssistant, "echo: more work to do") })
	e.mustKK("send", id, "/rename", "TASKY")
	e.mustKK("send", id, "after", "the", "rename")
	c := e.waitFor("answer after the rename", id, func(c convView) bool { return turnEnded(c) && hasEvent(c, kindAssistant, "echo: after the rename") })
	if c.Title != "Tasky refactor" {
		t.Fatalf("an automatic title replaced the user's: %q", c.Title)
	}

	e.stop()
	e.start()
	if c := e.conv(id); c.Title != "Tasky refactor" {
		t.Fatalf("title after a restart: %q", c.Title)
	}

	e.mustKK("title", id)
	if c := e.conv(id); c.Title != "TASKY" {
		t.Fatalf("an empty title did not bring back the automatic one: %q", c.Title)
	}

	if out, err := e.kk("title", coordinatorID, "Boss"); err == nil || !strings.Contains(out, "konduktor") {
		t.Fatalf("kk title of a konduktor: %v %s", err, out)
	}
	if out, err := e.kk("title", "nope", "x"); err == nil {
		t.Fatalf("kk title of a missing conversation: %s", out)
	}
}
