package main

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// reviewMax is the largest file the review shows.
const reviewMax = 2 << 20

type reviewEntry struct {
	Path string `json:"path"`
	// Status is modified, added or deleted, and empty for a file that did not change.
	Status string `json:"status,omitempty"`
}

type reviewChoice struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// reviewView is the whole project of a conversation with what changed between the two sides of a comparison.
type reviewView struct {
	Root     string         `json:"root"`
	Compare  string         `json:"compare"`
	Compares []reviewChoice `json:"compares"`
	Files    []reviewEntry  `json:"files"`
}

// reviewFile holds both sides of one file. A side is nil when the file is not there.
type reviewFile struct {
	Old    *string `json:"old"`
	New    *string `json:"new"`
	Binary bool    `json:"binary"`
	Large  bool    `json:"large"`
}

// sides are the two versions a review compares: a commit, and a commit or the files on disk when head is empty.
type sides struct {
	root, base, head string
}

// gitOut runs git in dir and returns its output as it is.
func gitOut(dir string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
}

// inRepo reports whether dir exists and lies in a git checkout. It reads files, because the list asks for every conversation.
func inRepo(dir string) bool {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return false
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
		dir = filepath.Dir(dir)
	}
}

func repoRoot(c Conversation) (string, error) {
	if !inRepo(c.Dir) {
		return "", fail(409, "%s is not in a git repository, so there is nothing to review", c.Dir)
	}
	root, err := git(c.Dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fail(409, "%s is not in a git repository, so there is nothing to review", c.Dir)
	}
	return root, nil
}

// ref returns the local or the remote branch of that name, whichever exists.
func branchRef(root, name string) string {
	for _, ref := range []string{"refs/heads/" + name, "refs/remotes/origin/" + name} {
		if _, err := git(root, "rev-parse", "--verify", "-q", ref+"^{commit}"); err == nil {
			return ref
		}
	}
	return ""
}

// newestBase is the newest of the commits head shares with the branches of these names, local and remote. A branch
// that head is on itself says nothing about where its work started.
func newestBase(root, head string, names []string) string {
	on, _ := git(root, "symbolic-ref", "-q", "HEAD")
	best := ""
	for _, name := range names {
		for _, ref := range []string{"refs/heads/" + name, "refs/remotes/origin/" + name} {
			if ref == on && head == "HEAD" {
				continue
			}
			mb, err := git(root, "merge-base", head, ref)
			if err != nil {
				continue
			}
			if _, err := git(root, "merge-base", "--is-ancestor", best, mb); best == "" || err == nil {
				best = mb
			}
		}
	}
	return best
}

// forkPoint is the commit where the work at head left the project's main line: the default branch, and the bases of
// the session's pull requests that are not pull requests of its own, as in a stack.
func forkPoint(root, head string, prs []PullRequest) string {
	names := []string{}
	for _, p := range prs {
		own := slices.ContainsFunc(prs, func(o PullRequest) bool { return !o.Mention && o.Branch == p.Base })
		if !p.Mention && p.Base != "" && !own {
			names = append(names, p.Base)
		}
	}
	if remote, err := git(root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		names = append(names, strings.TrimPrefix(remote, "origin/"))
	}
	return newestBase(root, head, append(names, "main", "master", "trunk"))
}

// compares lists what a conversation's review can compare: everything it changed, what is not committed, and each pull
// request it works on whose branch is in the repository.
func compares(root string, c Conversation) []reviewChoice {
	out := []reviewChoice{{"all", "Everything this session changed"}, {"uncommitted", "Not committed yet"}}
	for _, p := range c.PRs {
		if !p.Mention && p.Branch != "" && branchRef(root, p.Branch) != "" {
			out = append(out, reviewChoice{"pr:" + strconv.Itoa(p.Number), strings.TrimSpace("#" + strconv.Itoa(p.Number) + " " + p.Title)})
		}
	}
	return out
}

func (s *Server) reviewSides(r *http.Request) (Conversation, sides, string, error) {
	c, err := s.conv(r)
	if err != nil {
		return c, sides{}, "", err
	}
	root, err := repoRoot(c)
	if err != nil {
		return c, sides{}, "", err
	}
	key := cmpOr(r.URL.Query().Get("compare"), "all")
	sd := sides{root: root}
	switch {
	case key == "uncommitted":
		sd.base = "HEAD"
	case key == "all":
		if sd.base = forkPoint(root, "HEAD", c.PRs); sd.base == "" {
			sd.base = "HEAD"
		}
	default:
		i := slices.IndexFunc(c.PRs, func(p PullRequest) bool { return "pr:"+strconv.Itoa(p.Number) == key && !p.Mention })
		if i < 0 || branchRef(root, c.PRs[i].Branch) == "" {
			return c, sd, key, fail(400, "the session has no pull request %s with a branch in %s", strings.TrimPrefix(key, "pr:"), root)
		}
		sd.head = branchRef(root, c.PRs[i].Branch)
		if c.PRs[i].Base != "" {
			sd.base = newestBase(root, sd.head, []string{c.PRs[i].Base})
		}
		if sd.base == "" {
			sd.base = forkPoint(root, sd.head, nil)
		}
		if sd.base == "" {
			return c, sd, key, fail(409, "the base of pull request %s is not in %s", strings.TrimPrefix(key, "pr:"), root)
		}
	}
	if _, err := git(root, "rev-parse", "--verify", "-q", sd.base+"^{commit}"); err != nil {
		return c, sd, key, fail(409, "%s has no commit yet", root)
	}
	return c, sd, key, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// inside reports whether a file lies in root once every link on its way is followed.
func inside(root, file string) bool {
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return false
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return false
	}
	rel, err := filepath.Rel(root, real)
	return err == nil && filepath.IsLocal(rel)
}

// zList splits the NUL separated output of git.
func zList(out []byte) []string {
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
}

var reviewStatus = map[string]string{"A": "added", "D": "deleted"}

// reviewPaths lists every file of the project, the ones git ignores left out, each with what the comparison changed.
func reviewPaths(sd sides) ([]string, map[string]string, error) {
	status := map[string]string{}
	var paths []string
	diff := []string{"diff", "--name-status", "--no-renames", "-z", sd.base}
	if sd.head != "" {
		out, err := gitOut(sd.root, "ls-tree", "-r", "-z", "--name-only", sd.head)
		if err != nil {
			return nil, nil, fail(500, "git cannot list %s", sd.head)
		}
		paths = zList(out)
		diff = append(diff, sd.head)
	} else {
		out, err := gitOut(sd.root, "ls-files", "-z", "-co", "--exclude-standard")
		if err != nil {
			return nil, nil, fail(500, "git cannot list %s", sd.root)
		}
		paths = zList(out)
		untracked, _ := gitOut(sd.root, "ls-files", "-z", "-o", "--exclude-standard")
		for _, p := range zList(untracked) {
			status[p] = "added"
		}
	}
	out, err := gitOut(sd.root, diff...)
	if err != nil {
		return nil, nil, fail(500, "git cannot compare with %s", sd.base)
	}
	changed := zList(out)
	for i := 0; i+1 < len(changed); i += 2 {
		st, ok := reviewStatus[changed[i][:1]]
		if !ok {
			st = "modified"
		}
		status[changed[i+1]] = st
	}
	for p, st := range status {
		if st == "deleted" {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	// git names a repository nested in the project, such as a worktree, as a folder. It is no file of this project.
	paths = slices.DeleteFunc(slices.Compact(paths), func(p string) bool { return strings.HasSuffix(p, "/") })
	return paths, status, nil
}

func (s *Server) handleReview(r *http.Request) (any, error) {
	c, sd, key, err := s.reviewSides(r)
	if err != nil {
		return nil, err
	}
	paths, status, err := reviewPaths(sd)
	if err != nil {
		return nil, err
	}
	v := reviewView{Root: sd.root, Compare: key, Compares: compares(sd.root, c), Files: make([]reviewEntry, 0, len(paths))}
	for _, p := range paths {
		v.Files = append(v.Files, reviewEntry{p, status[p]})
	}
	return v, nil
}

// handleReviewFile returns both sides of one file of a review.
func (s *Server) handleReviewFile(r *http.Request) (any, error) {
	_, sd, _, err := s.reviewSides(r)
	if err != nil {
		return nil, err
	}
	// Only a file the tree lists is served: nothing git ignores, nothing of .git and nothing outside the project.
	path := r.URL.Query().Get("path")
	paths, _, err := reviewPaths(sd)
	if err != nil {
		return nil, err
	}
	if _, listed := slices.BinarySearch(paths, path); !listed {
		return nil, fail(404, "%q is no file of the project", path)
	}
	at := func(rev string) ([]byte, bool) {
		if _, err := gitOut(sd.root, "cat-file", "-e", rev+":"+path); err != nil {
			return nil, false
		}
		size, _ := gitOut(sd.root, "cat-file", "-s", rev+":"+path)
		if n, _ := strconv.Atoi(strings.TrimSpace(string(size))); n > reviewMax {
			return make([]byte, reviewMax+1), true
		}
		data, err := gitOut(sd.root, "show", rev+":"+path)
		return data, err == nil
	}
	old, hasOld := at(sd.base)
	var cur []byte
	var hasNew bool
	if sd.head != "" {
		cur, hasNew = at(sd.head)
	} else if st, err := os.Lstat(filepath.Join(sd.root, path)); err == nil && st.Mode()&os.ModeSymlink != 0 {
		// A link shows where it points, as git keeps it. Its target is not read.
		target, _ := os.Readlink(filepath.Join(sd.root, path))
		cur, hasNew = []byte(target), true
	} else if err == nil && st.Mode().IsRegular() && inside(sd.root, filepath.Join(sd.root, path)) {
		if hasNew = true; st.Size() > reviewMax {
			cur = make([]byte, reviewMax+1)
		} else if cur, err = os.ReadFile(filepath.Join(sd.root, path)); err != nil {
			return nil, fail(500, "cannot read %s", path)
		}
	}
	if !hasOld && !hasNew {
		return nil, fail(404, "no file %s on either side", path)
	}
	f := reviewFile{}
	switch {
	case len(old) > reviewMax || len(cur) > reviewMax:
		f.Large = true
	case bytes.IndexByte(old, 0) >= 0 || bytes.IndexByte(cur, 0) >= 0:
		f.Binary = true
	default:
		if hasOld {
			text := string(old)
			f.Old = &text
		}
		if hasNew {
			text := string(cur)
			f.New = &text
		}
	}
	return f, nil
}
