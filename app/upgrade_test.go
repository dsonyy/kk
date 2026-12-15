package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestInboxRemovedOnUpgrade starts from the state an earlier version with the Inbox left: its Gmail and Slack checks
// running as sessions in the group Inbox, its settings and its state files. The first start removes all of it and
// keeps the user's own session.
func TestInboxRemovedOnUpgrade(t *testing.T) {
	e := newEnv(t)
	sock := strings.TrimPrefix(e.vars[2], "KK_TMUX=")
	own := e.mustKK("new", "claude", "-C", e.work, "keep me")
	checks := map[string]Conversation{}
	for _, source := range []string{"gmail", "slack"} {
		id := e.mustKK("new", "claude", "-C", e.home, "Collect my "+source+" inbox.")
		checks[source] = e.waitFor(source+" check", id, turnEnded).Conversation
	}
	e.waitFor("own session", own, turnEnded)
	e.stop()

	for source, c := range checks {
		path := filepath.Join(e.home, "conversations", c.ID+".yaml")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var saved map[string]any
		yaml.Unmarshal(data, &saved)
		saved["id"], saved["integration"], saved["group"], saved["model"], saved["title"] = "inbox-"+source, source, "Inbox", "sonnet", source+" inbox"
		data, _ = yaml.Marshal(saved)
		os.WriteFile(filepath.Join(e.home, "conversations", "inbox-"+source+".yaml"), data, 0o600)
		os.Remove(path)
		if _, err := os.Stat(c.Transcript); err != nil || filepath.Base(c.Transcript) != c.Session+".jsonl" {
			t.Fatalf("the %s check has no transcript of its own: %v %s", source, err, c.Transcript)
		}
	}
	state := map[string]string{
		"inbox.yaml": "items:\n  - source: gmail\n    id: m1\n    kind: email\n    title: Contract\n    url: https://mail.google.com/m1\n    time: 2026-12-01T10:00:00Z\nsources:\n  gmail:\n    checked: 2026-12-01T10:00:00Z\nstatus:\n  gmail:m1:\n    status: in_progress\n",
		"linear.key": "lin_api_secret",
		"settings.yaml": "start_timeout_seconds: 7\ninbox:\n  gmail:\n    interval_minutes: 15\n    methods:\n      connector: true\n  github:\n    interval_minutes: 5\n    methods:\n      gh: false\n",
	}
	for name, data := range state {
		os.WriteFile(filepath.Join(e.home, name), []byte(data), 0o600)
	}

	e.start()
	for source, c := range checks {
		id := "inbox-" + source
		if resp, _ := e.request("GET", "/api/conversations/"+id, nil); resp.StatusCode != 404 {
			t.Fatalf("%s is still there: %d", id, resp.StatusCode)
		}
		if _, err := os.Stat(filepath.Join(e.home, "conversations", id+".yaml")); !os.IsNotExist(err) {
			t.Fatalf("%s is still saved: %v", id, err)
		}
		if _, err := os.Stat(c.Transcript); !os.IsNotExist(err) {
			t.Fatalf("the transcript of %s is still there: %v", id, err)
		}
		out, _ := exec.Command("tmux", "-L", sock, "list-windows", "-a", "-F", "#{window_id}").Output()
		if slices.Contains(strings.Fields(string(out)), c.Window) {
			t.Fatalf("the window of %s still runs: %s", id, out)
		}
	}
	for _, name := range []string{"inbox.yaml", "linear.key"} {
		if _, err := os.Stat(filepath.Join(e.home, name)); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: %v", name, err)
		}
	}
	if c := e.conv(own); c.ID != own || c.Closed || c.Status != statusIdle {
		t.Fatalf("the user's session changed: %+v", c.Conversation)
	}
	if ls := e.mustKK("ls"); strings.Contains(ls, "inbox") || !strings.Contains(ls, own) {
		t.Fatalf("kk ls after the upgrade:\n%s", ls)
	}
	for _, path := range []string{"/api/inbox", "/api/inbox/linear-key"} {
		if resp, _ := e.request("GET", path, nil); resp.StatusCode == 200 {
			t.Fatalf("%s still answers", path)
		}
	}

	// The old inbox key is ignored and goes with the next save; the other settings stay.
	if v := e.putSettings(map[string]any{}); v.Settings.StartTimeoutSeconds != 7 {
		t.Fatalf("settings after the upgrade: %+v", v.Settings)
	}
	if data, _ := os.ReadFile(settingsPath(e.home)); strings.Contains(string(data), "inbox") || !strings.Contains(string(data), "start_timeout_seconds: 7") {
		t.Fatalf("settings.yaml after a save:\n%s", data)
	}
	logged, _ := os.ReadFile(filepath.Join(e.home, "kk.log"))
	for _, line := range []string{"conversation inbox-gmail of the removed inbox removed", "conversation inbox-slack of the removed inbox removed", "inbox.yaml of the removed inbox removed", "linear.key of the removed inbox removed"} {
		if !strings.Contains(string(logged), line) {
			t.Fatalf("kk.log misses %q:\n%s", line, logged)
		}
	}
}

// Feature groups are gone; a conversation saved with one still loads.
func TestConversationWithGroupLoads(t *testing.T) {
	e := newEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "grouped work")
	e.waitFor("answer", id, turnEnded)
	e.stop()
	path := filepath.Join(e.home, "conversations", id+".yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, append(data, "group: Billing export\n"...), 0o600)
	e.start()
	if c := e.conv(id); c.ID != id || c.Title == "" {
		t.Fatalf("the conversation with a group did not load: %+v", c.Conversation)
	}
	if ls := e.mustKK("ls"); !strings.Contains(ls, id) {
		t.Fatalf("kk ls leaves it out:\n%s", ls)
	}
}
