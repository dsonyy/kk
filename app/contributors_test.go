package main

import (
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func contributors(t *testing.T, dir string) contribReply {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err := handleContributors(httptest.NewRequest("GET", "/api/contributors?dir="+url.QueryEscape(dir), nil))
		if err != nil {
			t.Fatal(err)
		}
		r := v.(contribReply)
		contribs.Lock()
		busy := false
		for _, repo := range contribs.repos {
			busy = busy || repo.busy
		}
		contribs.Unlock()
		if !r.Git || r.Ready && !busy {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("contributors not ready: %+v", r)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestContributors(t *testing.T) {
	dir := t.TempDir()
	run := func(env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(name, email, date, file, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run(nil, "add", "-A")
		who := []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_AUTHOR_DATE=" + date + "T12:00:00", "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
		run(who, "commit", "-q", "-m", file)
	}
	if r := contributors(t, dir); r.Git {
		t.Fatalf("a directory outside git: %+v", r)
	}
	run(nil, "init", "-q", "-b", "trunk")
	run(nil, "config", "user.name", "Me")
	run(nil, "config", "user.email", "me@example.com")
	if r := contributors(t, dir); !r.Git || !r.Ready || r.Branch != "trunk" || len(r.People) != 0 {
		t.Fatalf("a repository without commits: %+v", r)
	}

	commit("Ann", "ann@work.com", "2026-01-05", "a.txt", "1\n2\n3\n")
	commit("Ann", "ann@home.com", "2026-01-05", "b.txt", "1\n")
	commit("Ann B", "ann@home.com", "2026-02-10", "a.txt", "1\n")
	commit("Bob", "bob@example.com", "2026-02-11", "package-lock.json", "1\n2\n")
	commit("Bob", "bob@example.com", "2026-02-11", "ui/__snapshots__/x.snap", "1\n2\n")
	commit("dependabot[bot]", "49699333+dependabot[bot]@users.noreply.github.com", "2026-02-12", "go.sum", "x\n")
	commit("Someone", "me@example.com", "2026-03-01", "c.txt", "1\n2\n")
	run(nil, "checkout", "-q", "-b", "side", "HEAD~1")
	commit("Bob", "bob@example.com", "2026-03-02", "d.txt", "1\n")
	run(nil, "checkout", "-q", "trunk")
	run([]string{"GIT_AUTHOR_NAME=Bob", "GIT_AUTHOR_EMAIL=bob@example.com", "GIT_COMMITTER_NAME=Bob", "GIT_COMMITTER_EMAIL=bob@example.com"}, "merge", "-q", "--no-ff", "-m", "merge", "side")

	people := map[string]contribPerson{}
	for _, p := range contributors(t, dir).People {
		people[p.Name] = p
	}
	if len(people) != 4 {
		t.Fatalf("people: %+v", people)
	}
	ann := people["Ann"]
	if ann.Me || ann.Bot || ann.Days["2026-01-05"] != (contribCount{2, 4, 0}) || ann.Days["2026-02-10"] != (contribCount{1, 0, 2}) {
		t.Fatalf("Ann, joined by email and by name: %+v", ann)
	}
	if bob := people["Bob"]; len(bob.Days) != 2 || bob.Days["2026-02-11"] != (contribCount{2, 0, 0}) || bob.Days["2026-03-02"] != (contribCount{1, 1, 0}) {
		t.Fatalf("Bob, without the merge, the lock file and the snapshot: %+v", bob)
	}
	if !people["dependabot[bot]"].Bot {
		t.Fatalf("bot: %+v", people)
	}
	if me := people["Someone"]; !me.Me || me.Days["2026-03-01"] != (contribCount{1, 2, 0}) {
		t.Fatalf("me, by email: %+v", me)
	}

	commit("Me", "other@example.com", "2026-03-05", "e.txt", "1\n")
	people = map[string]contribPerson{}
	for _, p := range contributors(t, dir).People {
		people[p.Name] = p
	}
	me := people["Someone"]
	if me.Name == "" {
		me = people["Me"]
	}
	if len(people) != 4 || !me.Me || me.Days["2026-03-05"] != (contribCount{1, 1, 0}) || len(people["Bob"].Days) != 2 {
		t.Fatalf("a new commit counted on top, me by name joined with me by email: %+v", people)
	}

	os.WriteFile(filepath.Join(dir, ".mailmap"), []byte("Ann <ann@work.com> Bob <bob@example.com>\n"), 0o644)
	run(nil, "add", ".mailmap")
	run(nil, "commit", "-q", "-m", "mailmap")
	people = map[string]contribPerson{}
	for _, p := range contributors(t, dir).People {
		people[p.Name] = p
	}
	if _, ok := people["Bob"]; ok || people["Ann"].Days["2026-03-02"][0] != 1 {
		t.Fatalf(".mailmap: %+v", people)
	}
}

func TestContributorCharts(t *testing.T) {
	e := newEnv(t)
	e.dirSessions()
	alpha := filepath.Join(e.work, "alpha")
	for _, args := range [][]string{
		{"init", "-q", "-b", "trunk"},
		{"config", "user.email", "me@example.com"},
		{"-c", "user.name=Ann", "-c", "user.email=ann@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
		{"-c", "user.name=Me", "commit", "-q", "--allow-empty", "-m", "second"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", alpha}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	p := e.openPage(1200, 900)
	p.until(`document.querySelectorAll("nav.tabs .dirs .tab").length === 3`)
	p.view("Stats")
	p.dirTab("alpha")
	p.until(`document.querySelector(".chart-lines polyline.me")`)
	if got := p.texts(".stats-card:has(.chart-lines) .chart-legend span"); !slices.Equal(got, []string{"Ann", "Me (you)"}) {
		t.Fatalf("legend of commits over time: %q", got)
	}
	if got := p.texts(".chart-row.mine .chart-row-label"); !slices.Equal(got, []string{"Me (you)"}) {
		t.Fatalf("my row of lines changed: %q", got)
	}
	p.shot("contributors")
	p.dirTab("beta")
	p.until(`document.querySelector(".stats-head p")?.textContent.includes("1 session")`)
	if got := p.texts(".stats-card h2"); slices.Contains(got, "Lines changed by person") {
		t.Fatalf("a directory outside git shows contributors: %q", got)
	}
}
