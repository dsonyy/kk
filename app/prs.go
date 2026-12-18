package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// PullRequest is a pull request a conversation's agent works on, or one it only names.
type PullRequest struct {
	URL    string `yaml:"url" json:"url"`
	Repo   string `yaml:"repo" json:"repo"`
	Number int    `yaml:"number" json:"number"`
	Title  string `yaml:"title,omitempty" json:"title"`
	// State is open, draft, merged or closed, and empty until GitHub was asked.
	State  string `yaml:"state,omitempty" json:"state"`
	Branch string `yaml:"branch,omitempty" json:"branch,omitempty"`
	Base   string `yaml:"base,omitempty" json:"base,omitempty"`
	// HeadOid and BaseOid are the commits GitHub names as the pull request's last one and as the one of its base, by
	// which its changes are found once its branch is gone.
	HeadOid string `yaml:"head_oid,omitempty" json:"-"`
	BaseOid string `yaml:"base_oid,omitempty" json:"-"`
	// Additions, Deletions and Files are the size of its change as GitHub counts it. Files is 0 until GitHub was asked.
	Additions int `yaml:"additions,omitempty" json:"additions"`
	Deletions int `yaml:"deletions,omitempty" json:"deletions"`
	Files     int `yaml:"files,omitempty" json:"files"`
	// Mention marks a pull request the agent named or looked at without changing it.
	Mention bool `yaml:"mention,omitempty" json:"mention"`
	// Reported marks a pull request the agent told kk about with kk pr. What kk reads elsewhere leaves it as the agent said.
	Reported bool `yaml:"reported,omitempty" json:"-"`
}

var (
	prURL = regexp.MustCompile(`https://github\.com/([\w.-]+/[\w.-]+)/pull/(\d+)`)
	// ghPR finds a pull request command of the GitHub CLI, with the number or the link it names as its first argument.
	ghPR = regexp.MustCompile(`\bgh\s+pr\s+(\w+)(?:\s+(?:(\d+)\b|(https://github\.com/\S+)))?`)
	// otherRepo finds the flag that points the GitHub CLI at a repository other than the one of the directory.
	otherRepo = regexp.MustCompile(`\s(-R|--repo)[\s=]`)
	shellTool = regexp.MustCompile(`(?i)bash|shell`)
	// pushed finds the branches in the output of git push.
	pushed = regexp.MustCompile(`(?m)^[ +*!=-].*\s\S+ -> (\S+)$`)
	// prWork are the commands that change a pull request. Every other one only reads it.
	prWork = []string{"create", "edit", "ready", "merge"}
)

// prRefs reads the pull requests an event names: their links, "#N" for a number given to the GitHub CLI and "branch:B"
// for a pushed branch, each with whether the agent works on it. A list of pull requests in an output names none.
func prRefs(e Event) map[string]bool {
	refs := map[string]bool{}
	switch e.Kind {
	case kindUser, kindAssistant:
		for _, u := range prURL.FindAllString(e.Text, -1) {
			refs[u] = false
		}
	case kindTool:
		// Other tools carry text that only looks like a command, such as a file an agent edits.
		if !shellTool.MatchString(e.Tool) {
			break
		}
		cmd := e.Input + "\n" + e.Detail
		numbers := !otherRepo.MatchString(cmd)
		for _, m := range ghPR.FindAllStringSubmatchIndex(cmd, -1) {
			verb := cmd[m[2]:m[3]]
			works := slices.Contains(prWork, verb)
			if m[4] >= 0 && numbers {
				ref := "#" + cmd[m[4]:m[5]]
				refs[ref] = refs[ref] || works
			}
			if m[6] >= 0 {
				if u := prURL.FindString(cmd[m[6]:m[7]]); u != "" {
					refs[u] = refs[u] || works
				}
			}
			if verb == "create" {
				// gh pr create prints the link of the new pull request on a line of its own.
				for _, line := range strings.Split(e.Output, "\n") {
					if _, ok := newPR(strings.TrimSpace(line)); ok {
						refs[strings.TrimSpace(line)] = true
					}
				}
			}
		}
		if strings.Contains(cmd, "git push") {
			for _, m := range pushed.FindAllStringSubmatch(e.Output, -1) {
				refs["branch:"+m[1]] = true
			}
		}
	}
	return refs
}

// notePRs keeps the pull requests an event names. One the agent works on stays that.
func (t *Tail) notePRs(e Event) {
	for ref, works := range prRefs(e) {
		t.PRs[ref] = t.PRs[ref] || works
	}
}

func newPR(url string) (PullRequest, bool) {
	m := prURL.FindStringSubmatch(url)
	if m == nil || m[0] != url {
		return PullRequest{}, false
	}
	n, _ := strconv.Atoi(m[2])
	return PullRequest{URL: url, Repo: m[1], Number: n}, true
}

// sortPRs puts the pull requests an agent works on before the ones it mentions, each by number.
func sortPRs(list []PullRequest) {
	slices.SortStableFunc(list, func(a, b PullRequest) int {
		if a.Mention != b.Mention {
			return map[bool]int{true: 1, false: -1}[a.Mention]
		}
		return a.Number - b.Number
	})
}

// addPR puts a pull request on the conversation's list, or updates the one there, and reports whether anything changed.
// A pull request the agent works on never turns into a mention, and the agent's own word stays.
func (c *Conversation) addPR(p PullRequest) bool {
	i := slices.IndexFunc(c.PRs, func(o PullRequest) bool { return o.URL == p.URL })
	if i < 0 {
		// The stored conversation shares the slice with this copy.
		c.PRs = append(slices.Clone(c.PRs), p)
		sortPRs(c.PRs)
		return true
	}
	old := c.PRs[i]
	switch {
	case p.Reported:
	case old.Reported:
		p.Mention, p.Reported = old.Mention, true
	default:
		p.Mention = old.Mention && p.Mention
	}
	if p.State == "" {
		p.Title, p.State, p.Branch, p.Base, p.HeadOid, p.BaseOid = old.Title, old.State, old.Branch, old.Base, old.HeadOid, old.BaseOid
		p.Additions, p.Deletions, p.Files = old.Additions, old.Deletions, old.Files
	}
	if p == old {
		return false
	}
	c.PRs = slices.Clone(c.PRs)
	c.PRs[i] = p
	sortPRs(c.PRs)
	return true
}

const ghFields = "number,title,url,state,isDraft,headRefName,baseRefName,headRefOid,baseRefOid,additions,deletions,changedFiles"

type ghPull struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	State   string `json:"state"`
	IsDraft bool   `json:"isDraft"`
	Head    string `json:"headRefName"`
	Base    string `json:"baseRefName"`
	HeadOid string `json:"headRefOid"`
	BaseOid string `json:"baseRefOid"`
	Add     int    `json:"additions"`
	Del     int    `json:"deletions"`
	Files   int    `json:"changedFiles"`
}

func (g ghPull) pr(mention bool) (PullRequest, bool) {
	p, ok := newPR(g.URL)
	if !ok {
		return p, false
	}
	p.Title, p.State, p.Branch, p.Base, p.Mention = g.Title, strings.ToLower(g.State), g.Head, g.Base, mention
	p.HeadOid, p.BaseOid, p.Additions, p.Deletions, p.Files = g.HeadOid, g.BaseOid, g.Add, g.Del, g.Files
	if g.IsDraft && p.State == "open" {
		p.State = "draft"
	}
	return p, true
}

// gh runs the GitHub CLI in dir and decodes its JSON answer. A directory that is gone still lets it answer about a link.
func gh(dir string, out any, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	if _, err := os.Stat(dir); err == nil {
		cmd.Dir = dir
	}
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// ghView asks GitHub for one pull request, by its link or by its number in the repository of dir.
func ghView(dir, ref string) (ghPull, error) {
	var g ghPull
	return g, gh(dir, &g, "pr", "view", ref, "--json", ghFields)
}

// ghBranch asks GitHub for the pull requests of a branch of the repository of dir.
func ghBranch(dir, branch string) []ghPull {
	var list []ghPull
	gh(dir, &list, "pr", "list", "--head", branch, "--state", "all", "--json", ghFields, "--limit", "5")
	return list
}

func prInterval() time.Duration { return envDuration("KK_PR_INTERVAL", time.Minute) }

const ghTimeout = 20 * time.Second

// prCalls caps the questions one refresh asks GitHub.
const prCalls = 30

// queuePRs asks for a refresh of a conversation's pull requests. One asked for within the interval of the last waits
// for the interval to pass.
func (s *Server) queuePRs(id string) {
	s.mu.Lock()
	wait := prInterval() - time.Since(s.prAsked[id])
	later := wait > 0
	if !later {
		s.prAsked[id] = time.Now()
	} else if !s.prLater[id] {
		s.prLater[id] = true
		time.AfterFunc(wait, func() {
			s.mu.Lock()
			delete(s.prLater, id)
			s.mu.Unlock()
			s.queuePRs(id)
		})
	}
	s.mu.Unlock()
	if later {
		return
	}
	select {
	case s.prWork <- id:
	default:
	}
}

func (s *Server) prLoop() {
	for id := range s.prWork {
		if c, ok := s.store.get(id); ok && c.Role == "" {
			s.refreshPRs(c)
			s.warmReviews(id)
		}
	}
}

// refreshPRs asks GitHub about the pull requests of a conversation: the one of its branch, the ones its transcript names
// by number or by a pushed branch, and the state of those that can still change.
func (s *Server) refreshPRs(c Conversation) {
	if _, err := exec.LookPath("gh"); err != nil {
		return
	}
	s.mu.Lock()
	refs := map[string]bool{}
	for ref, works := range s.prRefs[c.ID] {
		refs[ref] = works
	}
	s.mu.Unlock()
	var found []PullRequest
	asked := map[string]bool{}
	calls := 0
	add := func(g ghPull, mention bool) {
		if p, ok := g.pr(mention); ok {
			found = append(found, p)
			asked[p.URL] = true
		}
	}
	// Only a worktree is a session's own checkout: the branch of a shared one may be another session's.
	own := ""
	if inWorktree(c) {
		if own, _ = git(c.Dir, "branch", "--show-current"); own != "" {
			refs["branch:"+own] = true
		}
	}
	resolved := []string{}
	for ref, works := range refs {
		if calls++; calls > prCalls {
			break
		}
		if branch, ok := strings.CutPrefix(ref, "branch:"); ok {
			for _, g := range ghBranch(c.Dir, branch) {
				// A branch many pushes go to, such as main, has old pull requests of its own.
				if branch == own || g.State == "OPEN" {
					add(g, false)
				}
			}
		} else if g, err := ghView(c.Dir, strings.TrimPrefix(ref, "#")); err == nil {
			add(g, !works)
			resolved = append(resolved, ref)
		}
	}
	for _, p := range c.PRs {
		// One that is done no longer changes, once GitHub gave its size.
		if asked[p.URL] || (p.State == "merged" || p.State == "closed") && p.Files > 0 {
			continue
		}
		if calls++; calls > prCalls {
			break
		}
		if g, err := ghView(c.Dir, p.URL); err == nil {
			// GitHub answers with the link a moved repository has now. The list keeps the one it has.
			g.URL = p.URL
			add(g, p.Mention)
		}
	}
	s.mu.Lock()
	// A number is settled once GitHub named its pull request. A branch gets its pull request later.
	for _, ref := range resolved {
		// The agent may have started to work on it while GitHub answered.
		if s.prRefs[c.ID][ref] == refs[ref] {
			delete(s.prRefs[c.ID], ref)
		}
	}
	s.mu.Unlock()
	if _, changed := s.store.update(c.ID, func(c *Conversation) bool {
		changed := false
		for _, p := range found {
			changed = c.addPR(p) || changed
		}
		return changed
	}); changed {
		log.Printf("pull requests %s: %d", c.ID, len(found))
		s.publish(c.ID)
	}
}

// takePRs takes the pull requests a transcript names into its conversation: a link goes on the list at once, a number
// or a branch waits for the refresh this asks for.
func (s *Server) takePRs(id string, refs map[string]bool) {
	ask := false
	s.mu.Lock()
	for ref, works := range refs {
		if _, link := newPR(ref); link {
			continue
		}
		if s.prRefs[id] == nil {
			s.prRefs[id] = map[string]bool{}
		}
		if seen, ok := s.prSeen[id+" "+ref]; !ok || works && !seen {
			s.prRefs[id][ref], s.prSeen[id+" "+ref] = works, works
			ask = true
		}
	}
	s.mu.Unlock()
	if _, changed := s.store.update(id, func(c *Conversation) bool {
		changed := false
		for ref, works := range refs {
			if p, link := newPR(ref); link {
				p.Mention = !works
				changed = c.addPR(p) || changed
			}
		}
		return changed
	}); changed {
		ask = true
		s.publish(id)
	}
	if ask {
		s.queuePRs(id)
	}
}

// handleReportPR adds a pull request the agent of a conversation names with kk pr.
func (s *Server) handleReportPR(r *http.Request) (any, error) {
	c, err := s.conv(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Ref     string `json:"ref"`
		Mention bool   `json:"mention"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if c.Role != "" {
		return nil, fail(400, "a konduktor has no pull requests")
	}
	p, ok := newPR(prURL.FindString(in.Ref))
	if !ok {
		if _, err := strconv.Atoi(in.Ref); err != nil {
			return nil, fail(400, "%q is no pull request: give its link or its number", in.Ref)
		}
		g, err := ghView(c.Dir, in.Ref)
		if err != nil {
			return nil, fail(400, "gh found no pull request %s in %s (%v), give its link", in.Ref, c.Dir, err)
		}
		if p, ok = g.pr(false); !ok {
			return nil, fail(400, "pull request %s has no link on github.com", in.Ref)
		}
	}
	p.Mention, p.Reported = in.Mention, true
	c, changed := s.store.update(c.ID, func(c *Conversation) bool { return c.addPR(p) })
	if changed {
		log.Printf("pull request reported %s", c.ID)
		s.publish(c.ID)
	}
	s.mu.Lock()
	delete(s.prAsked, c.ID)
	s.mu.Unlock()
	s.queuePRs(c.ID)
	return c.PRs, nil
}
