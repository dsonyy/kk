package main

import (
	"bufio"
	"cmp"
	"log"
	"maps"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// contribCount is what one author did on one day: commits, lines added and lines deleted.
type contribCount [3]int

type contribAuthor struct{ name, email string }

// contribHistory adds up the commits of a branch by author as git prints them after .mailmap, and by local day.
type contribHistory struct {
	head, mailmap string
	days          map[contribAuthor]map[string]contribCount
}

type contribRepo struct {
	contribHistory
	busy bool
}

var contribs = struct {
	sync.Mutex
	repos map[string]*contribRepo
}{repos: map[string]*contribRepo{}}

// notCounted matches the paths whose lines the diff leaves out: lock files, generated files and snapshots.
var notCounted = regexp.MustCompile(`(?i)(^|/)(package-lock\.json|npm-shrinkwrap\.json|yarn\.lock|pnpm-lock\.yaml|bun\.lockb?|go\.sum|[^/]*\.lock)$|\.snap$|(^|/)__snapshots__/|(^|/)(generated|__generated__)/|\.(generated|gen)\.[a-z]+$|\.min\.(js|css)$|\.map$|\.pb\.go$|_pb2\.py$`)

var botName = regexp.MustCompile(`(?i)\[bot\]|^(dependabot|renovate|github-actions|greenkeeper|snyk-bot)\b`)

type contribPerson struct {
	Name string                  `json:"name"`
	Me   bool                    `json:"me,omitempty"`
	Bot  bool                    `json:"bot,omitempty"`
	Days map[string]contribCount `json:"days"`
}

type contribReply struct {
	Git    bool            `json:"git"`
	Branch string          `json:"branch"`
	Ready  bool            `json:"ready"`
	People []contribPerson `json:"people"`
}

// handleContributors answers from what was counted before and counts the branch again in the background when it moved,
// so the request itself only asks git for the head.
func handleContributors(r *http.Request) (any, error) {
	out := contribReply{People: []contribPerson{}}
	dir, err := expandDir(r.URL.Query().Get("dir"))
	if err != nil {
		return out, nil
	}
	common, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return out, nil
	}
	out.Git = true
	ref, err := git(dir, "symbolic-ref", "-q", "refs/remotes/origin/HEAD")
	out.Branch = strings.TrimPrefix(ref, "refs/remotes/origin/")
	if err != nil {
		ref = "HEAD"
		out.Branch, _ = git(dir, "symbolic-ref", "-q", "--short", "HEAD")
	}
	head, err := git(dir, "rev-parse", "-q", "--verify", ref+"^{commit}")
	if err != nil {
		out.Ready = true
		return out, nil
	}
	contribs.Lock()
	repo := contribs.repos[common]
	if repo == nil {
		repo = &contribRepo{}
		contribs.repos[common] = repo
	}
	if repo.head != head && !repo.busy {
		repo.busy = true
		go countContributors(common, dir, repo.contribHistory, head)
	}
	have := repo.contribHistory
	contribs.Unlock()
	if have.head == "" {
		return out, nil
	}
	config, _ := git(dir, "config", "--get-regexp", `^user\.(name|email)$`)
	me := map[string]string{}
	for _, line := range strings.Split(config, "\n") {
		k, v, _ := strings.Cut(line, " ")
		me[k] = v
	}
	out.Ready, out.People = true, have.people(me["user.name"], me["user.email"])
	return out, nil
}

func countContributors(key, dir string, from contribHistory, head string) {
	start := time.Now()
	next, err := from.count(dir, head)
	contribs.Lock()
	repo := contribs.repos[key]
	repo.busy = false
	if err == nil {
		repo.contribHistory = next
	}
	contribs.Unlock()
	if err != nil {
		log.Printf("contributors: counting %s failed: %v", key, err)
		return
	}
	log.Printf("contributors: counted %s up to %.12s in %s", key, head, time.Since(start).Round(time.Millisecond))
}

// count returns h moved on to head. It reads only the new commits when head follows on from h.
func (h contribHistory) count(dir, head string) (contribHistory, error) {
	rng := head
	mailmap, _ := git(dir, "rev-parse", "-q", "--verify", head+":.mailmap")
	next := contribHistory{head: head, mailmap: mailmap, days: map[contribAuthor]map[string]contribCount{}}
	if h.head != "" && h.mailmap == mailmap {
		if _, err := git(dir, "merge-base", "--is-ancestor", h.head, head); err == nil {
			rng = h.head + ".." + head
			for a, d := range h.days {
				next.days[a] = maps.Clone(d)
			}
		}
	}
	cmd := exec.Command("git", "-C", dir, "-c", "core.quotepath=off", "log", rng, "--no-merges", "--numstat", "--format=%x00%at%x09%aN%x09%aE")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return h, err
	}
	if err := cmd.Start(); err != nil {
		return h, err
	}
	var days map[string]contribCount
	var day string
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for lines.Scan() {
		line := lines.Text()
		if rest, ok := strings.CutPrefix(line, "\x00"); ok {
			f := strings.SplitN(rest, "\t", 3)
			if len(f) < 3 {
				continue
			}
			at, _ := strconv.ParseInt(f[0], 10, 64)
			a := contribAuthor{f[1], f[2]}
			if next.days[a] == nil {
				next.days[a] = map[string]contribCount{}
			}
			days, day = next.days[a], time.Unix(at, 0).Format(time.DateOnly)
			c := days[day]
			c[0]++
			days[day] = c
			continue
		}
		f := strings.SplitN(line, "\t", 3)
		if days == nil || len(f) < 3 || notCounted.MatchString(f[2]) {
			continue
		}
		added, err1 := strconv.Atoi(f[0])
		deleted, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		c := days[day]
		c[1] += added
		c[2] += deleted
		days[day] = c
	}
	if err := cmd.Wait(); err != nil {
		return h, err
	}
	return next, nil
}

// people joins the authors that share an email or a name into one person, named by the name with the most commits. Every
// author with my name or email is me.
func (h contribHistory) people(myName, myEmail string) []contribPerson {
	authors := slices.SortedFunc(maps.Keys(h.days), func(a, b contribAuthor) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.email, b.email))
	})
	root := map[string]string{}
	var find func(string) string
	find = func(k string) string {
		if p, ok := root[k]; ok && p != k {
			p = find(p)
			root[k] = p
			return p
		}
		root[k] = k
		return k
	}
	isMe := func(a contribAuthor) bool {
		return (myEmail != "" && strings.EqualFold(a.email, myEmail)) || (myName != "" && a.name == myName)
	}
	for _, a := range authors {
		root[find("n:"+a.name)] = find("e:" + strings.ToLower(a.email))
		if isMe(a) {
			root[find("e:"+strings.ToLower(a.email))] = find("me")
		}
	}
	groups := map[string][]contribAuthor{}
	for _, a := range authors {
		g := find("e:" + strings.ToLower(a.email))
		groups[g] = append(groups[g], a)
	}
	commits := func(a contribAuthor) (n int) {
		for _, c := range h.days[a] {
			n += c[0]
		}
		return n
	}
	out := []contribPerson{}
	for _, list := range groups {
		p := contribPerson{Name: slices.MaxFunc(list, func(a, b contribAuthor) int { return cmp.Compare(commits(a), commits(b)) }).name, Days: map[string]contribCount{}}
		for _, a := range list {
			p.Me = p.Me || isMe(a)
			p.Bot = p.Bot || botName.MatchString(a.name) || botName.MatchString(a.email)
			for d, c := range h.days[a] {
				t := p.Days[d]
				for i := range t {
					t[i] += c[i]
				}
				p.Days[d] = t
			}
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b contribPerson) int { return cmp.Compare(a.Name, b.Name) })
	return out
}
