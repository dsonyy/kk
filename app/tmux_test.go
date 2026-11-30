package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// An agent and the konduktor that kk started on the default tmux server, before it had a server of its own, keep running
// when the new kk starts. kk gets its own server once the default one ends, and leaves a session kk that tmux-resurrect
// restored on the default server to the user.
func TestAdoptDefaultServer(t *testing.T) {
	t.Setenv("TMUX_TMPDIR", mustTemp(t))
	e := newSerialEnv(t, "KK_TMUX=default", "KK_COORDINATOR=1")
	t.Cleanup(func() {
		killTmux(t, "default")
		killTmux(t, "kk-own")
	})
	tm := func(args ...string) string {
		out, _ := exec.Command("tmux", append([]string{"-f", "/dev/null"}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle && c.Title == "konduktor" })
	id := e.mustKK("new", "claude", "-C", e.work, "hello")
	e.waitFor("answer", id, turnEnded)
	panes := tm("-L", "default", "list-panes", "-a", "-F", "#{window_id} #{pane_pid}")

	e.stop()
	e.vars = append(e.vars, "KK_TMUX=kk-own")
	e.start()
	if !sameFile(socketPath("default"), socketPath("kk-own")) {
		t.Fatal("kk's socket does not lead to the default server")
	}
	if now := tm("-L", "kk-own", "list-panes", "-a", "-F", "#{window_id} #{pane_pid}"); now != panes {
		t.Fatalf("panes after the restart:\n%s\nbefore:\n%s", now, panes)
	}
	e.mustKK("send", id, "again")
	e.waitFor("the second answer", id, func(c convView) bool { return turnEnded(c) && hasEvent(c, kindUser, "again") })
	if c := e.conv(coordinatorID); c.Status != statusIdle {
		t.Fatalf("konduktor after the restart: %s", c.Status)
	}
	e.stop()
	e.start()
	e.waitFor("idle after a second restart", id, turnEnded)

	e.stop()
	killTmux(t, "default")
	tm("-L", "default", "new-session", "-d", "-s", tmuxSession)
	for range 4 {
		tm("-L", "default", "new-window", "-d", "-t", tmuxSession+":")
	}
	restored := tm("-L", "default", "list-windows", "-a", "-F", "#{window_id}")
	e.start()
	e.waitFor("konduktor on kk's own server", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	if sameFile(socketPath("default"), socketPath("kk-own")) {
		t.Fatal("kk took the default server with a restored session kk")
	}
	if now := tm("-L", "default", "list-windows", "-a", "-F", "#{window_id}"); now != restored {
		t.Fatalf("the default server's windows: %s, want %s", now, restored)
	}
	e.waitFor("the agent of the ended default server gone", id, func(c convView) bool { return c.Status == statusExited })
}

func mustTemp(t *testing.T) string {
	dir, err := os.MkdirTemp("/tmp", "kkm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func sameFile(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}
