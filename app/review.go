package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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
	// Changes are the places where the two sides differ, in the order of the files.
	Changes []reviewChange `json:"changes"`
}

// reviewChange is one run of lines that differs between the two sides of a file. Its id stays the same while its
// lines do, wherever they move in the file.
type reviewChange struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	OldLine  int    `json:"old_line"`
	OldCount int    `json:"old_count"`
	NewLine  int    `json:"new_line"`
	NewCount int    `json:"new_count"`
	// Added and Deleted count the lines that differ; the counts above also hold the unchanged lines inside the change.
	Added   int `json:"added"`
	Deleted int `json:"deleted"`
	// Text is the first line of the change with something on it, and Quote the lines of the side it is read on.
	Text  string `json:"text"`
	Quote string `json:"quote"`
}

// reviewFile holds both sides of one file. A side is nil when the file is not there.
type reviewFile struct {
	Old    *string `json:"old"`
	New    *string `json:"new"`
	Binary bool    `json:"binary"`
	Large  bool    `json:"large"`
	// Changes are the changes of this file as it is read now. The list of the whole review is older when the agent
	// has worked on the file since.
	Changes []reviewChange `json:"changes"`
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
// request it works on.
func compares(root string, c Conversation) []reviewChoice {
	out := []reviewChoice{{"all", "Everything this session changed"}, {"uncommitted", "Not committed yet"}}
	for _, p := range c.PRs {
		if !p.Mention {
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
		if i < 0 {
			return c, sd, key, fail(400, "This session has no pull request %s.", strings.TrimPrefix(key, "pr:"))
		}
		if sd, err = s.prSides(root, c.PRs[i]); err != nil {
			return c, sd, key, err
		}
	}
	if _, err := git(root, "rev-parse", "--verify", "-q", sd.base+"^{commit}"); err != nil {
		return c, sd, key, fail(409, "%s has no commit yet", root)
	}
	return c, sd, key, nil
}

// prSides are the two commits of a pull request: its last one, and where it started.
func (s *Server) prSides(root string, p PullRequest) (sides, error) {
	sd := sides{root: root}
	var err error
	if sd.head, err = s.prHead(root, p); err != nil {
		return sd, err
	}
	// A branch moves: the review is of the commit it is on now.
	if sd.head, err = git(root, "rev-parse", "--verify", "-q", sd.head+"^{commit}"); err != nil {
		return sd, fail(409, "The changes of pull request #%d cannot be shown here: its last commit is not in this repository.", p.Number)
	}
	// The commit GitHub names as the base tells where the pull request started, also after it was merged.
	if has(root, p.BaseOid) {
		sd.base, _ = git(root, "merge-base", p.BaseOid, sd.head)
	}
	if sd.base == "" && p.Base != "" {
		sd.base = newestBase(root, sd.head, []string{p.Base})
	}
	if sd.base == "" {
		sd.base = forkPoint(root, sd.head, nil)
	}
	if sd.base == "" {
		return sd, fail(409, "The changes of pull request #%d cannot be shown here: the branch it goes into, %s, is not in this repository.", p.Number, p.Base)
	}
	return sd, nil
}

// reviewed is what a comparison of two commits changed, kept so that opening it again asks git nothing.
type reviewed struct {
	sides
	paths   []string
	status  map[string]string
	changes []reviewChange
}

// reviewOf lists the files of a comparison and what changed in them. One of two commits is kept per conversation and
// comparison until either commit moves; the files on disk are read each time.
func (s *Server) reviewOf(id, key string, sd sides, changes bool) ([]string, map[string]string, []reviewChange, error) {
	if sd.head != "" {
		s.mu.Lock()
		got, ok := s.reviewCache[id+" "+key]
		s.mu.Unlock()
		if ok && got.sides == sd {
			return got.paths, got.status, got.changes, nil
		}
	}
	paths, status, err := reviewPaths(sd)
	if err != nil {
		return nil, nil, nil, err
	}
	var list []reviewChange
	if changes || sd.head != "" {
		list = reviewChanges(sd, paths, status)
	}
	if sd.head != "" {
		s.mu.Lock()
		s.reviewCache[id+" "+key] = reviewed{sd, paths, status, list}
		s.mu.Unlock()
	}
	return paths, status, list, nil
}

// warmReviews reads ahead the review of each pull request a conversation works on, so that opening it from its row
// waits for nothing: the last commit is fetched from GitHub when the repository lacks it, and git compares the two.
func (s *Server) warmReviews(id string) {
	c, ok := s.store.get(id)
	if !ok {
		return
	}
	root, err := repoRoot(c)
	if err != nil {
		return
	}
	for _, p := range c.PRs {
		if p.Mention {
			continue
		}
		if sd, err := s.prSides(root, p); err == nil {
			s.reviewOf(id, "pr:"+strconv.Itoa(p.Number), sd, true)
		}
	}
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
	paths, status, changes, err := s.reviewOf(c.ID, key, sd, true)
	if err != nil {
		return nil, err
	}
	v := reviewView{Root: sd.root, Compare: key, Compares: compares(sd.root, c), Files: make([]reviewEntry, 0, len(paths)), Changes: changes}
	for _, p := range paths {
		v.Files = append(v.Files, reviewEntry{p, status[p]})
	}
	return v, nil
}

// handleReviewFile returns both sides of one file of a review.
func (s *Server) handleReviewFile(r *http.Request) (any, error) {
	c, sd, key, err := s.reviewSides(r)
	if err != nil {
		return nil, err
	}
	// Only a file the tree lists is served: nothing git ignores, nothing of .git and nothing outside the project.
	path := r.URL.Query().Get("path")
	paths, status, _, err := s.reviewOf(c.ID, key, sd, false)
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
	f := reviewFile{Changes: reviewChanges(sd, []string{path}, status)}
	if f.Changes == nil {
		f.Changes = []reviewChange{}
	}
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

var hunkHead = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// reviewChanges lists the changes of a comparison in these files, file by file in their order. A file git does not track is
// one change, and so is a file whose lines git does not compare.
func reviewChanges(sd sides, paths []string, status map[string]string) []reviewChange {
	// Changed lines with at most 5 unchanged lines between them are one change, which holds those lines too.
	args := []string{"-c", "core.quotePath=false", "diff", "-U0", "--inter-hunk-context=5", "--no-renames", "--no-color", "--no-ext-diff", sd.base}
	if sd.head != "" {
		args = append(args, sd.head)
	}
	// The changes of one file are asked for alone, with its content.
	if len(paths) == 1 {
		args = append(args, "--", paths[0])
	}
	out, _ := gitOut(sd.root, args...)
	byPath := map[string][]reviewChange{}
	var path string
	var cur *reviewChange
	// old and new are the lines of each side, oldSide and newSide the same with the unchanged lines between them.
	var old, new, oldSide, newSide []string
	done := func() {
		if cur == nil {
			return
		}
		lines, side := new, newSide
		if len(lines) == 0 {
			lines, side = old, oldSide
		}
		cur.Added, cur.Deleted = len(new), len(old)
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				cur.Text = firstLine(l, 120)
				break
			}
		}
		if cur.Quote = strings.Join(side, "\n"); len(cur.Quote) > quoteMax {
			cur.Quote = strings.ToValidUTF8(cur.Quote[:quoteMax], "")
		}
		sum := sha1.Sum([]byte(cur.Path + "\x00" + strings.Join(old, "\n") + "\x00" + strings.Join(new, "\n")))
		cur.ID = hex.EncodeToString(sum[:6])
		byPath[cur.Path] = append(byPath[cur.Path], *cur)
		cur, old, new, oldSide, newSide = nil, nil, nil, nil, nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			done()
			path = ""
		case cur == nil && strings.HasPrefix(line, "--- a/"):
			path = strings.TrimRight(strings.TrimPrefix(line, "--- a/"), "\t")
		case cur == nil && strings.HasPrefix(line, "+++ b/"):
			path = strings.TrimRight(strings.TrimPrefix(line, "+++ b/"), "\t")
		case strings.HasPrefix(line, "@@ "):
			done()
			if m := hunkHead.FindStringSubmatch(line); m != nil && path != "" {
				n := func(s string, def int) int {
					if s == "" {
						return def
					}
					v, _ := strconv.Atoi(s)
					return v
				}
				cur = &reviewChange{Path: path, OldLine: n(m[1], 0), OldCount: n(m[2], 1), NewLine: n(m[3], 0), NewCount: n(m[4], 1)}
			}
		case cur != nil && strings.HasPrefix(line, "-"):
			old = append(old, line[1:])
			oldSide = append(oldSide, line[1:])
		case cur != nil && strings.HasPrefix(line, "+"):
			new = append(new, line[1:])
			newSide = append(newSide, line[1:])
		case cur != nil && strings.HasPrefix(line, " "):
			oldSide = append(oldSide, line[1:])
			newSide = append(newSide, line[1:])
		}
	}
	done()
	var all []reviewChange
	for _, p := range paths {
		if list, ok := byPath[p]; ok {
			all = append(all, list...)
			continue
		}
		if status[p] == "" {
			continue
		}
		// git gave no lines for it: a file it does not track, or one it does not compare, such as a picture.
		ch := reviewChange{Path: p, Text: status[p] + " file"}
		if data, err := os.ReadFile(filepath.Join(sd.root, p)); sd.head == "" && status[p] == "added" && err == nil && len(data) <= reviewMax && bytes.IndexByte(data, 0) < 0 {
			lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			ch.NewLine, ch.NewCount, ch.Added = 1, len(lines), len(lines)
			for _, l := range lines {
				if strings.TrimSpace(l) != "" {
					ch.Text = firstLine(l, 120)
					break
				}
			}
			if ch.Quote = string(data); len(ch.Quote) > quoteMax {
				ch.Quote = strings.ToValidUTF8(ch.Quote[:quoteMax], "")
			}
		}
		sum := sha1.Sum([]byte(p + "\x00" + status[p] + "\x00" + ch.Quote))
		ch.ID = hex.EncodeToString(sum[:6])
		all = append(all, ch)
	}
	return all
}

// has reports whether a commit is in the repository.
func has(root, commit string) bool {
	if commit == "" {
		return false
	}
	_, err := git(root, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// fetchTimeout is how long the last commit of a pull request may take to come from GitHub.
const fetchTimeout = 30 * time.Second

// prHead finds the last commit of a pull request in the repository: its branch while that is there, else the commit
// GitHub names, which is fetched once when the repository does not have it. GitHub keeps it also for a pull request
// that is closed or merged and whose branch is deleted.
func (s *Server) prHead(root string, p PullRequest) (string, error) {
	if ref := branchRef(root, p.Branch); p.Branch != "" && ref != "" {
		return ref, nil
	}
	if has(root, p.HeadOid) {
		return p.HeadOid, nil
	}
	key := root + " " + p.URL
	s.mu.Lock()
	got := s.prHeads[key]
	s.mu.Unlock()
	if has(root, got.commit) {
		return got.commit, nil
	}
	gone := fail(409, "The changes of pull request #%d cannot be shown here: its branch %s is not in this repository, and its commits could not be fetched from GitHub.", p.Number, p.Branch)
	// A fetch that failed is not tried again at once: the tree and every file would each wait for it.
	if time.Since(got.tried) < time.Minute {
		return "", gone
	}
	commit := ""
	if origin, _ := git(root, "remote", "get-url", "origin"); strings.Contains(strings.ToLower(origin), strings.ToLower(p.Repo)) {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		cmd := exec.CommandContext(ctx, "git", "-C", root, "fetch", "-q", "--no-tags", "origin", "refs/pull/"+strconv.Itoa(p.Number)+"/head")
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if cmd.Run() == nil {
			commit, _ = git(root, "rev-parse", "--verify", "-q", "FETCH_HEAD^{commit}")
		}
		cancel()
		log.Printf("fetched pull request %d of %s: %v", p.Number, root, commit != "")
	}
	s.mu.Lock()
	s.prHeads[key] = prHeadTry{commit, time.Now()}
	s.mu.Unlock()
	if commit == "" {
		return "", gone
	}
	return commit, nil
}

// prHeadTry is the last commit of a pull request as it was fetched, and when that was tried.
type prHeadTry struct {
	commit string
	tried  time.Time
}

// handleFile returns the text of a file in the session's directory, for a file tag in the chat. The path is relative to
// that directory or absolute inside it; the file is opened through os.Root, which refuses "..", and links, that lead out.
func (s *Server) handleFile(r *http.Request) (any, error) {
	c, err := s.conv(r)
	if err != nil {
		return nil, err
	}
	notFound := fail(404, "File not found")
	path := r.URL.Query().Get("path")
	if filepath.IsAbs(path) {
		// The directory may be named through a link, such as /tmp for /private/tmp on macOS.
		real, _ := filepath.EvalSymlinks(c.Dir)
		for _, dir := range []string{c.Dir, real} {
			if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
				path = rel
				break
			}
		}
	}
	root, err := os.OpenRoot(c.Dir)
	if err != nil {
		return nil, notFound
	}
	defer root.Close()
	f, err := root.Open(path)
	if err != nil {
		return nil, notFound
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, notFound
	} else if st.Size() > reviewMax {
		return nil, fail(413, "The file is too large to show")
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, notFound
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, fail(415, "The file is not text")
	}
	return map[string]string{"path": path, "text": string(data)}, nil
}
