package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// putSettings saves a partial settings body and returns the server's view of the result.
func (e *env) putSettings(body map[string]any) settingsView {
	e.t.Helper()
	data, _ := json.Marshal(body)
	out, err := exec.Command("curl", "-s", "-f", "-X", "PUT", "--unix-socket", filepath.Join(e.home, "kk.sock"), "-d", string(data), "http://kk/api/settings").Output()
	if err != nil {
		e.t.Fatalf("saving settings: %v %s", err, out)
	}
	var v settingsView
	json.Unmarshal(out, &v)
	return v
}

// starts returns the argv of every start of the fake program, in order.
func (e *env) starts(program string) [][]string {
	data, _ := os.ReadFile(filepath.Join(e.fake, "argv.log"))
	var out [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var argv []string
		if json.Unmarshal([]byte(line), &argv) == nil && argv[0] == program {
			out = append(out, argv[1:])
		}
	}
	return out
}

func TestOnlyKonduktorCompacts(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	want := coordinatorID + " compact-off=\n"
	for _, h := range []string{"claude", "codex", "cursor"} {
		id := e.mustKK("new", h, "-C", e.work, "hi "+h)
		e.waitFor("answer", id, turnEnded)
		want += id + " compact-off=1\n"
	}
	var got string
	data, _ := os.ReadFile(filepath.Join(e.fake, "env.log"))
	for _, line := range strings.SplitAfter(string(data), "\n") {
		if !strings.HasPrefix(line, " ") {
			got += line
		}
	}
	if got != want {
		t.Fatalf("automatic compaction per session:\n%s\nwant:\n%s", got, want)
	}
}

func TestKonduktorPrompt(t *testing.T) {
	e := newEnv(t, "KK_COORDINATOR=1")
	e.waitFor("konduktor start", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	// A konduktor has its own prompt and never gets the worker prompt, the default included.
	if first := strings.Join(e.starts("claude")[0], " "); strings.Contains(first, "--append-system-prompt ") || strings.Contains(first, "docs/agents.md") {
		t.Fatalf("the konduktor got the worker prompt: %s", first)
	}
	file := filepath.Join(e.home, "konduktors", coordinatorID+".md")
	// The section about the konduktors follows the editable base and overrides it where they differ.
	read := func() string {
		data, _ := os.ReadFile(file)
		base, section, ok := strings.Cut(string(data), "\n## Konduktors\n")
		if !ok || !strings.Contains(section, "This section overrides the text above") {
			t.Fatalf("prompt file without the section about the konduktors:\n%s", data)
		}
		return base
	}
	root := filepath.Dir(e.home)
	filled := func(text string) string {
		return strings.NewReplacer("{{BIN}}", kkBin, "{{HOME}}", e.home, "{{SOURCE}}", root).Replace(text)
	}

	v := e.putSettings(map[string]any{"coordinator_prompt": "# Mine\n\nRun {{BIN}}, state in {{HOME}}, source in {{SOURCE}}.", "worker_prompt": "Worker rules."})
	if v.Defaults["coordinator_prompt"] != coordinatorPrompt || v.Placeholders["{{HOME}}"] != e.home || v.Settings.WorkerPrompt != "Worker rules." {
		t.Fatalf("settings view: %+v", v)
	}
	want := "# Mine\n\nRun " + kkBin + ", state in " + e.home + ", source in " + root + "."
	if got := read(); got != want {
		t.Fatalf("prompt file:\n%s\nwant:\n%s", got, want)
	}
	if n := strings.Count(e.mustKK("screen", coordinatorID), "fake claude started"); n != 1 {
		t.Fatalf("saving restarted the konduktor: %d starts", n)
	}

	// The next start reads the edited prompt, and the worker prompt is not the konduktor's.
	e.mustKK("stop", coordinatorID)
	e.waitFor("konduktor stop", coordinatorID, func(c convView) bool { return c.Status == statusExited })
	e.stop()
	e.start()
	e.waitFor("konduktor restart", coordinatorID, func(c convView) bool { return c.Status == statusIdle })
	starts := e.starts("claude")
	last := starts[len(starts)-1]
	if p, _ := argOf(last, "--append-system-prompt-file"); p != file || strings.Contains(strings.Join(last, " "), "Worker rules.") || read() != want {
		t.Fatalf("konduktor start: %v\n%s", last, read())
	}

	// Empty, blank and the default text itself all mean the default, so it keeps following the built-in one.
	for _, text := range []string{"", "  \n", coordinatorPrompt + "\n"} {
		e.putSettings(map[string]any{"coordinator_prompt": "edited"})
		if v := e.putSettings(map[string]any{"coordinator_prompt": text}); v.Settings.CoordinatorPrompt != "" || read() != filled(coordinatorPrompt) {
			t.Fatalf("%q did not reset to the default: %q\n%s", text, v.Settings.CoordinatorPrompt, read())
		}
	}
	// The default tells the konduktor to name sessions to the user by title, as badges the web app renders.
	if !strings.Contains(read(), "name it by its title as a link to session:<id>, for example [Billing export](session:3fa2b1c0)") {
		t.Fatalf("the default prompt does not describe session badges:\n%s", read())
	}
	if !strings.Contains(read(), "as a fenced code block in Mermaid") {
		t.Fatalf("the default prompt does not ask for diagrams:\n%s", read())
	}
	if data, _ := os.ReadFile(settingsPath(e.home)); strings.Contains(string(data), "coordinator_prompt") {
		t.Fatalf("settings.yaml keeps the default:\n%s", data)
	}
}

func TestWorkerPrompt(t *testing.T) {
	e := newEnv(t)
	// given returns the worker prompt the last start of each harness got, and the id of its session.
	given := func(text string) (ids, prompts []string) {
		for _, h := range []string{"claude", "codex", "cursor"} {
			id := e.mustKK("new", h, "-C", e.work, "hi "+h+" "+text)
			e.waitFor("answer", id, turnEnded)
			ids = append(ids, id)
		}
		claude := e.starts("claude")
		p, _ := argOf(claude[len(claude)-1], "--append-system-prompt")
		prompts = append(prompts, p)
		codex := e.starts("codex")
		p = ""
		for _, a := range codex[len(codex)-1] {
			if q, ok := strings.CutPrefix(a, "developer_instructions="); ok {
				p, _ = strconv.Unquote(q)
			}
		}
		prompts = append(prompts, p)
		// kk also runs cursor-agent to list its models.
		cursor := e.starts("cursor-agent")
		p, _ = argOf(cursor[len(cursor)-1], "--")
		p, _ = strings.CutPrefix(p, "<kk_worker>\n")
		p, _ = strings.CutSuffix(p, "\n</kk_worker>\n\nhi cursor "+text)
		return ids, append(prompts, p)
	}

	// The default points to the docs about kk with this kk's paths, and does not carry the docs themselves.
	root := filepath.Dir(e.home)
	def := strings.TrimSpace(strings.NewReplacer("{{BIN}}", kkBin, "{{HOME}}", e.home, "{{SOURCE}}", root).Replace(workerPrompt))
	for _, part := range []string{kkBin + " help - ", root + "/docs/agents.md - ", root + "/AGENTS.md - ", "State is in " + e.home + ", read-only.", "as a fenced code block in Mermaid"} {
		if !strings.Contains(def, part) || strings.Contains(def, "{{") {
			t.Fatalf("the default worker prompt lacks %q:\n%s", part, def)
		}
	}
	if _, err := os.Stat(filepath.Join("..", "docs", "agents.md")); err != nil {
		t.Fatalf("the default worker prompt points to a missing file: %v", err)
	}
	if _, got := given("default"); !slices.Equal(got, []string{def, def, def}) {
		t.Fatalf("worker prompts with the default:\n%q\nwant:\n%q", got, def)
	}

	// The user's own text wins, with the same placeholders filled.
	worker := "Work in small commits.\nSay \"done\" at the end. Docs in {{SOURCE}}."
	if v := e.putSettings(map[string]any{"worker_prompt": worker}); v.Settings.WorkerPrompt != worker || v.Defaults["worker_prompt"] != workerPrompt {
		t.Fatalf("settings view: %+v", v)
	}
	filled := strings.ReplaceAll(worker, "{{SOURCE}}", root)
	ids, got := given("mine")
	if !slices.Equal(got, []string{filled, filled, filled}) {
		t.Fatalf("worker prompts with the user's text: %q", got)
	}
	claude, cursor := ids[0], ids[2]
	if c := e.conv(cursor); c.Title != "hi cursor mine" || c.Prompt != "hi cursor mine" {
		t.Fatalf("the worker prompt went into the session's own prompt: %q %q", c.Title, c.Prompt)
	}
	// Cursor gets it inside its first message, which the conversation shows without it.
	c := e.waitFor("answer", cursor, func(c convView) bool { return hasEvent(c, kindAssistant, "echo: hi cursor mine") })
	for _, ev := range c.Events {
		if ev.Kind == kindUser && ev.Text != "hi cursor mine" {
			t.Fatalf("cursor shows the worker prompt as the user's: %q", ev.Text)
		}
	}

	// A resumed Claude Code session gets the system prompt again, since Claude Code does not keep it.
	e.mustKK("stop", claude)
	e.waitFor("stop", claude, func(c convView) bool { return c.Status == statusExited })
	e.mustKK("resume", claude)
	e.waitFor("resume", claude, func(c convView) bool { return c.Status == statusIdle })
	last := e.starts("claude")[2]
	if p, _ := argOf(last, "--append-system-prompt"); p != filled || !slices.Contains(last, "--resume") {
		t.Fatalf("claude resume: %v", last)
	}

	// Back to the default: an unchanged default is stored as nothing, so a better default reaches the user.
	if v := e.putSettings(map[string]any{"worker_prompt": workerPrompt}); v.Settings.WorkerPrompt != "" {
		t.Fatalf("the default was stored as the user's text: %q", v.Settings.WorkerPrompt)
	}
	if data, _ := os.ReadFile(settingsPath(e.home)); strings.Contains(string(data), "worker_prompt") {
		t.Fatalf("settings.yaml keeps the default:\n%s", data)
	}

	// The worker prompt rides on every launch's command line, which tmux limits.
	big, _ := json.Marshal(map[string]string{"worker_prompt": strings.Repeat("x", workerPromptMax+1)})
	if resp, out := e.request("PUT", "/api/settings", bytes.NewReader(big)); resp.StatusCode != 400 || !strings.Contains(string(out), "at most") {
		t.Fatalf("an oversize worker prompt was saved: %d %s", resp.StatusCode, out)
	}
}

func argOf(argv []string, name string) (string, bool) {
	i := slices.Index(argv, name)
	if i < 0 || i+1 >= len(argv) {
		return "", false
	}
	return argv[i+1], true
}
