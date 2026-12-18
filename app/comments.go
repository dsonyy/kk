package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

// ReviewMessage is one message of a comment thread: the user's, the review agent's ("review") or the reviewed
// session's ("session").
type ReviewMessage struct {
	From string    `yaml:"from" json:"from"`
	Text yamlText  `yaml:"text" json:"text"`
	Time time.Time `yaml:"time" json:"time"`
}

// ReviewThread is a comment on a place in a file of a session's project, with the answers to it.
type ReviewThread struct {
	ID   string `yaml:"id" json:"id"`
	Path string `yaml:"path" json:"path"`
	// Side is "old" for the version before and "new" for the version after.
	Side string `yaml:"side" json:"side"`
	Line int    `yaml:"line" json:"line"`
	End  int    `yaml:"end" json:"end"`
	// Quote is the text the user selected, by which the place is found again once the file changed.
	Quote   yamlText `yaml:"quote,omitempty" json:"quote"`
	Compare string   `yaml:"compare,omitempty" json:"compare"`
	// Change is the change of the review this thread is feedback on, when it is.
	Change   string          `yaml:"change,omitempty" json:"change,omitempty"`
	Resolved bool            `yaml:"resolved,omitempty" json:"resolved"`
	Messages []ReviewMessage `yaml:"messages" json:"messages"`
}

// yamlText is a text that yaml writes in double quotes when it spans lines and starts with a space, a tab or a line
// break. yaml.Marshal writes such a text as a block, which in an item of a list its own reader cannot read back (see
// fixIndicators).
type yamlText string

func (t yamlText) MarshalYAML() (any, error) {
	if !strings.Contains(string(t), "\n") || !strings.ContainsAny(string(t[:1]), " \t\n") {
		return string(t), nil
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: string(t)}, nil
}

const (
	fromUser    = "user"
	fromReview  = "review"
	fromSession = "session"
	// quoteMax is how much of a selection a thread keeps.
	quoteMax = 4000
)

// reviews keeps the comment threads of every session, each session's in reviews/<id>.yaml of the kk home.
type reviews struct {
	dir string
	mu  sync.Mutex
	// threads holds the sessions read so far, and rev counts the changes of each since kk started.
	threads map[string][]ReviewThread
	// approved holds the changes of each session the user marked as good, by the id of the change.
	approved map[string][]string
	rev      map[string]int
	// base keeps the change numbers of this run apart from those of the run before, which a page may still hold.
	base int
	// broken holds the sessions whose file cannot be read, which no change may overwrite.
	broken map[string]bool
}

func newReviews(home string) *reviews {
	return &reviews{dir: filepath.Join(home, "reviews"), threads: map[string][]ReviewThread{}, approved: map[string][]string{}, rev: map[string]int{}, base: int(time.Now().Unix()), broken: map[string]bool{}}
}

// load returns the threads of a session. The caller holds mu.
func (rv *reviews) load(id string) []ReviewThread {
	if list, ok := rv.threads[id]; ok {
		return list
	}
	var file struct {
		Threads  []ReviewThread `yaml:"threads"`
		Approved []string       `yaml:"approved"`
	}
	if data, err := os.ReadFile(filepath.Join(rv.dir, id+".yaml")); err == nil && yaml.Unmarshal(fixIndicators(data), &file) != nil {
		log.Printf("reviews of %s cannot be read", id)
		rv.broken[id] = true
	}
	rv.threads[id], rv.approved[id] = file.Threads, file.Approved
	return file.Threads
}

// blockHeader is a line that starts a block of text, with the column of its key in group 1 and its indentation
// indicator, if any, in group 2.
var blockHeader = regexp.MustCompile(`^( *(?:- )?)[^ #][^:]*: [|>]([1-9]?)[+-]?$`)

// fixIndicators makes the comments readable that kk wrote before yamlText. Every text block of them is in an item of a
// list, where yaml.Marshal wrote the text two columns right of the key. A text that starts with a space got the
// indentation indicator 4, which the reader counts from the key, so it found no text or lost its leading spaces. A text
// that starts with a tab got none, and the reader takes the tab for indentation.
func fixIndicators(data []byte) []byte {
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		m := blockHeader.FindStringSubmatchIndex(lines[i])
		if m == nil {
			continue
		}
		key := m[3] - m[2]
		if m[5] > m[4] {
			lines[i] = lines[i][:m[4]] + "2" + lines[i][m[5]:]
		} else if i+1 < len(lines) {
			text := strings.TrimLeft(lines[i+1], " ")
			if at := len(lines[i+1]) - len(text); at > key && strings.HasPrefix(text, "\t") {
				lines[i] = lines[i][:m[4]] + strconv.Itoa(at-key) + lines[i][m[4]:]
			}
		}
		for i+1 < len(lines) && (strings.TrimSpace(lines[i+1]) == "" || len(lines[i+1])-len(strings.TrimLeft(lines[i+1], " ")) > key) {
			i++
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// save writes the threads and the approved changes of a session. The caller holds mu.
func (rv *reviews) save(id string, list []ReviewThread, approved []string) error {
	if rv.broken[id] {
		return fail(500, "the comments of %s in %s cannot be read, so nothing is added to them", id, rv.dir)
	}
	out := map[string]any{"threads": list}
	if len(approved) > 0 {
		out["approved"] = approved
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(rv.dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(rv.dir, id+".yaml.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(rv.dir, id+".yaml")); err != nil {
		return err
	}
	rv.threads[id], rv.approved[id] = list, approved
	rv.rev[id]++
	return nil
}

// approvals returns the ids of the changes of a session the user marked as good.
func (rv *reviews) approvals(id string) []string {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	rv.load(id)
	return append([]string{}, rv.approved[id]...)
}

// approve marks a change of a session as good, or takes the mark back.
func (rv *reviews) approve(id, change string, on bool) error {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	list := rv.load(id)
	approved := slices.DeleteFunc(slices.Clone(rv.approved[id]), func(c string) bool { return c == change })
	if on {
		approved = append(approved, change)
	}
	return rv.save(id, list, approved)
}

func (rv *reviews) list(id string) []ReviewThread {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	return slices.Clone(rv.load(id))
}

// state is the number of threads of a session that are not resolved, and a number that changes with every change.
func (rv *reviews) state(id string) (open, rev int) {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	for _, t := range rv.load(id) {
		if !t.Resolved {
			open++
		}
	}
	return open, rv.base + rv.rev[id]
}

// change applies fn to the threads of a session and saves them.
func (rv *reviews) change(id string, fn func(list []ReviewThread) ([]ReviewThread, error)) error {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	list, err := fn(slices.Clone(rv.load(id)))
	if err != nil {
		return err
	}
	return rv.save(id, list, rv.approved[id])
}

// say adds a message to a thread and returns the thread.
func (rv *reviews) say(id, thread, from, text string) (ReviewThread, error) {
	var out ReviewThread
	err := rv.change(id, func(list []ReviewThread) ([]ReviewThread, error) {
		i := slices.IndexFunc(list, func(t ReviewThread) bool { return t.ID == thread })
		if i < 0 {
			return nil, fail(404, "no comment %s in the review of %s", thread, id)
		}
		list[i].Messages = append(slices.Clone(list[i].Messages), ReviewMessage{from, yamlText(text), time.Now()})
		out = list[i]
		return list, nil
	})
	return out, err
}

// reviewPrompt is what a review agent gets instead of the worker prompt.
const reviewPrompt = `You are the review agent of kk (konduktor) for the session {{SESSION}}. The user reads that session's changes in kk's Review screen and comments on places in the files. You answer the comments, so the session itself keeps its context for its work.

Each comment arrives as a message that starts with [review comment <id>] and names the file, the lines, the side (the old or the new version) and the text the user selected. Answer it with:

  {{BIN}} review reply <id> - <<'EOF'
  your answer
  EOF

The user sees only what you send with that command, under their comment. Keep an answer short and concrete, in Markdown, and name files and lines. One reply per comment, and one more for each follow-up.

The session's own checkout is your working directory, {{DIR}}. Stay in it: every file a comment names is there, from the root of its repository. To answer, read those files, use git diff and git log there, and read what the session did and why with "{{BIN}} show {{SESSION}} -n 200". "{{BIN}} review" lists every comment and its answers.

Change nothing yourself: no file, no branch, no commit, no pull request. When a comment asks for a change, or shows a mistake the session should fix, pass it on to the session, which does the work:

  {{BIN}} send {{SESSION}} - <<'EOF'
  Review comment <id> on <file>, lines <lines>: what the user asked for, and what has to change.
  EOF

Then say in your reply that you passed it on. The session answers under the same comment once it is done. Do not pass on questions you can answer yourself: the session's context is for its work.

A message in a <kk:message from="reviewed-session"> tag comes from that session; its first line starts with [from the session under review]. A comment comes in a <kk:message from="review-comment"> tag and may start with the files the session changed since your last message; read them again before you answer.
`

// reviewAgent returns the review agent of a session, the open conversation that answers the comments on it.
// One the user closed comes back for the next comment, so a session never has two.
func (s *Server) reviewAgent(owner string) (found Conversation, ok bool) {
	for _, c := range s.store.list() {
		if c.Reviews == owner && (!ok || found.Closed && !c.Closed) {
			found, ok = c, true
		}
	}
	return found, ok
}

// ready reports whether a running agent takes a message typed into it: it has started and sits in no dialog.
func ready(c Conversation) bool {
	return c.Status != statusStarting && c.Attention == ""
}

// flushReview types the messages that waited for a review agent into it, once it takes them.
func (s *Server) flushReview(a Conversation) {
	if a.Reviews == "" || !ready(a) || !s.alive(a) {
		return
	}
	s.mu.Lock()
	texts := s.reviewPending[a.ID]
	delete(s.reviewPending, a.ID)
	s.mu.Unlock()
	for _, text := range texts {
		if err := pasteText(a.Window, text); err != nil {
			log.Printf("review agent %s: %v", a.ID, err)
		}
	}
}

// snapshot is the state of a checkout's files as far as a review agent has seen it: the commit it is on, and every
// file that differs from that commit or is not tracked, with its size and time.
type snapshot struct {
	root, head string
	dirty      map[string]string
}

// snap reads the state of the checkout dir lies in. It only reads: git takes no lock and writes nothing, so it does
// not get in the way of an agent that works there.
func snap(dir string) snapshot {
	root, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return snapshot{}
	}
	sn := snapshot{root: root, dirty: map[string]string{}}
	sn.head, _ = git(root, "rev-parse", "HEAD")
	cmd := exec.Command("git", "-C", root, "status", "--porcelain", "-z", "--untracked-files=all", "--no-renames")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, _ := cmd.Output()
	for _, entry := range zList(out) {
		if len(entry) < 4 {
			continue
		}
		path, sig := entry[3:], "gone"
		if st, err := os.Lstat(filepath.Join(root, path)); err == nil {
			sig = fmt.Sprintf("%d %d", st.Size(), st.ModTime().UnixNano())
		}
		sn.dirty[path] = sig
	}
	return sn
}

// changedSince names the files that differ between two snapshots of a checkout, from its root.
func changedSince(was, now snapshot) []string {
	if was.head == "" || now.head == "" || was.root != now.root {
		return nil
	}
	var files []string
	if was.head != now.head {
		out, _ := gitOut(now.root, "diff", "--name-only", "--no-renames", "-z", was.head, now.head)
		files = zList(out)
	}
	for path, sig := range now.dirty {
		if was.dirty[path] != sig {
			files = append(files, path)
		}
	}
	// A file that no longer differs from its commit was put back, unless a new commit took it in.
	for path := range was.dirty {
		if _, still := now.dirty[path]; !still && was.head == now.head {
			files = append(files, path)
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
}

// sinceLast is the line that tells a review agent which files its session changed since the agent's last message. It
// goes before the next comment, so the agent spends no turn on it.
func (s *Server) sinceLast(owner Conversation, agent string) string {
	now := snap(owner.Dir)
	s.mu.Lock()
	was := s.reviewSeen[agent]
	s.reviewSeen[agent] = now
	s.mu.Unlock()
	files := changedSince(was, now)
	if len(files) == 0 {
		return ""
	}
	more := ""
	if len(files) > 20 {
		more = fmt.Sprintf(" and %d more", len(files)-20)
		files = files[:20]
	}
	return fmt.Sprintf("[kk] Since your last message the session under review changed: %s%s.\n\n", strings.Join(files, ", "), more)
}

// tellReviewAgent gives the review agent of a session a message. It starts the agent with the first comment, and
// resumes one that exited or that kk put to sleep.
func (s *Server) tellReviewAgent(owner Conversation, thread, text string) error {
	// Two first comments start one review agent.
	s.starting.Lock()
	defer s.starting.Unlock()
	a, found := s.reviewAgent(owner.ID)
	if found {
		text = s.sinceLast(owner, a.ID) + text
	}
	text = kkTag("message", text, "from", "review-comment", "id", thread)
	if found && !a.Closed && s.alive(a) {
		if ready(a) {
			return pasteText(a.Window, text)
		}
		// A message typed into an agent that still starts or sits in a dialog is lost, so it waits for the next tick.
		s.mu.Lock()
		s.reviewPending[a.ID] = append(s.reviewPending[a.ID], text)
		s.mu.Unlock()
		return nil
	}
	if found {
		log.Printf("review agent %s of %s resumes", a.ID, owner.ID)
		resume := s.canResume(a)
		if !resume {
			a.Prompt = text
		}
		return s.launch(&a, resume, text)
	}
	cfg := s.cfg()
	h, ok := findHarness(cfg.ReviewHarness)
	if !ok {
		return fail(400, "the review agent's program %q in Settings is unknown", cfg.ReviewHarness)
	}
	model := cfg.ReviewModel
	if !slices.Contains(h.Models, model) {
		model = h.Models[0]
	}
	now := time.Now()
	a = Conversation{
		ID: newID(), Harness: h.Name, Model: model, Dir: owner.Dir, Repo: owner.Repo, Prompt: text, Reviews: owner.ID,
		Title: "Review of " + owner.shownTitle(), Name: "Review of " + owner.shownTitle(), Created: now, Seen: now,
	}
	log.Printf("review agent %s of %s starts", a.ID, owner.ID)
	s.sinceLast(owner, a.ID)
	return s.launch(&a, false, "")
}

// commentText is the message a review agent gets for a comment, or for a follow-up on a thread.
func (s *Server) commentText(t ReviewThread, text string, first bool) string {
	var b strings.Builder
	if !first {
		fmt.Fprintf(&b, "[review comment %s] follow-up from the user:\n\n%s\n", t.ID, text)
	} else {
		lines := fmt.Sprintf("line %d", t.Line)
		if t.End > t.Line {
			lines = fmt.Sprintf("lines %d-%d", t.Line, t.End)
		}
		side := map[string]string{"old": "the old version", "new": "the new version"}[t.Side]
		fmt.Fprintf(&b, "[review comment %s] %s, %s of %s\n", t.ID, t.Path, lines, side)
		if t.Quote != "" {
			fmt.Fprintf(&b, "\nThe user selected:\n\n%s\n", "> "+strings.ReplaceAll(strings.TrimRight(string(t.Quote), "\n"), "\n", "\n> "))
		}
		if t.Change != "" {
			fmt.Fprintf(&b, "\nThis is the user's feedback on that whole change:\n\n%s\n", text)
		} else {
			fmt.Fprintf(&b, "\nThe user's comment:\n\n%s\n", text)
		}
	}
	fmt.Fprintf(&b, "\nAnswer with: %s review reply %s -", s.bin, t.ID)
	// The text is typed into a terminal, where a control character would be a key.
	return neutral(strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, b.String()))
}

// reviewed returns the conversation a request's review belongs to: a session that is no konduktor and no review agent.
func (s *Server) reviewed(r *http.Request) (Conversation, error) {
	c, err := s.conv(r)
	if err != nil {
		return c, err
	}
	if c.Role != "" || c.Reviews != "" {
		return c, fail(400, "%s is no session with a review of its own", c.ID)
	}
	return c, nil
}

func (s *Server) handleThreads(r *http.Request) (any, error) {
	c, err := s.reviewed(r)
	if err != nil {
		return nil, err
	}
	return s.reviews.list(c.ID), nil
}

// handleComment starts a thread with the user's comment and gives it to the session's review agent.
func (s *Server) handleComment(r *http.Request) (any, error) {
	c, err := s.reviewed(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		ReviewThread
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, fail(400, "the comment is empty")
	}
	if in.Path == "" || in.Line < 1 || in.Side != "old" && in.Side != "new" {
		return nil, fail(400, "a comment needs a file, a line and a side")
	}
	if _, err := repoRoot(c); err != nil {
		return nil, err
	}
	t := ReviewThread{ID: newID(), Path: in.Path, Side: in.Side, Line: in.Line, End: max(in.Line, in.End), Compare: in.Compare, Change: in.Change, Messages: []ReviewMessage{{fromUser, yamlText(text), time.Now()}}}
	if t.Quote = in.Quote; len(t.Quote) > quoteMax {
		t.Quote = yamlText(strings.ToValidUTF8(string(t.Quote[:quoteMax]), ""))
	}
	if err := s.reviews.change(c.ID, func(list []ReviewThread) ([]ReviewThread, error) { return append(list, t), nil }); err != nil {
		return nil, err
	}
	log.Printf("review comment %s on %s", t.ID, c.ID)
	s.publish(c.ID)
	return s.told(t, s.tellReviewAgent(c, t.ID, s.commentText(t, text, true))), nil
}

// threadView is a thread as a request that changed it answers, with why the review agent did not get the message.
type threadView struct {
	ReviewThread
	Warning string `json:"warning,omitempty"`
}

func (s *Server) told(t ReviewThread, err error) threadView {
	if err != nil {
		log.Printf("review comment %s: %v", t.ID, err)
		return threadView{t, fmt.Sprintf("The comment is saved, but the review agent did not get it: %v. Reply on the thread to send it again.", err)}
	}
	return threadView{t, ""}
}

// handleThreadMessage adds the user's follow-up to a thread and gives it to the review agent.
func (s *Server) handleThreadMessage(r *http.Request) (any, error) {
	c, err := s.reviewed(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, fail(400, "the message is empty")
	}
	t, err := s.reviews.say(c.ID, r.PathValue("thread"), fromUser, text)
	if err != nil {
		return nil, err
	}
	s.publish(c.ID)
	// A thread no agent has answered yet may never have reached one, so the agent gets all of it.
	if !slices.ContainsFunc(t.Messages, func(m ReviewMessage) bool { return m.From != fromUser }) {
		var said []string
		for _, m := range t.Messages {
			said = append(said, string(m.Text))
		}
		return s.told(t, s.tellReviewAgent(c, t.ID, s.commentText(t, strings.Join(said, "\n\n"), true))), nil
	}
	return s.told(t, s.tellReviewAgent(c, t.ID, s.commentText(t, text, false))), nil
}

func (s *Server) handleApprovals(r *http.Request) (any, error) {
	c, err := s.reviewed(r)
	if err != nil {
		return nil, err
	}
	return s.reviews.approvals(c.ID), nil
}

// handleApprove marks a change as good for the user, or takes the mark back.
func (s *Server) handleApprove(r *http.Request) (any, error) {
	c, err := s.reviewed(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Approved bool `json:"approved"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.reviews.approve(c.ID, r.PathValue("change"), in.Approved); err != nil {
		return nil, err
	}
	s.publish(c.ID)
	return map[string]bool{"ok": true}, nil
}

func (s *Server) handleResolveThread(r *http.Request) (any, error) {
	c, err := s.reviewed(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Resolved bool `json:"resolved"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	err = s.reviews.change(c.ID, func(list []ReviewThread) ([]ReviewThread, error) {
		i := slices.IndexFunc(list, func(t ReviewThread) bool { return t.ID == r.PathValue("thread") })
		if i < 0 {
			return nil, fail(404, "no comment %s", r.PathValue("thread"))
		}
		list[i].Resolved = in.Resolved
		return list, nil
	})
	if err != nil {
		return nil, err
	}
	s.publish(c.ID)
	return map[string]bool{"ok": true}, nil
}

// agentReview finds the review an agent takes part in: the one of the session it reviews, or its own. It returns the
// reviewed session and the name the agent writes under.
func (s *Server) agentReview(r *http.Request) (Conversation, string, error) {
	caller, ok := s.store.get(r.Header.Get(agentHeader))
	if !ok {
		return caller, "", fail(400, "kk review works inside a kk session: in a review agent, or in the session under review")
	}
	if caller.Reviews == "" {
		return caller, fromSession, nil
	}
	owner, ok := s.store.get(caller.Reviews)
	if !ok {
		return owner, "", fail(404, "the session %s under review is gone", caller.Reviews)
	}
	return owner, fromReview, nil
}

// handleAgentThreads lists the threads of the review the calling agent takes part in.
func (s *Server) handleAgentThreads(r *http.Request) (any, error) {
	owner, _, err := s.agentReview(r)
	if err != nil {
		return nil, err
	}
	return s.reviews.list(owner.ID), nil
}

// handleAgentReply puts an agent's answer under a comment.
func (s *Server) handleAgentReply(r *http.Request) (any, error) {
	owner, from, err := s.agentReview(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Thread string `json:"thread"`
		Text   string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, fail(400, "the reply is empty")
	}
	if _, err := s.reviews.say(owner.ID, in.Thread, from, neutral(text)); err != nil {
		return nil, err
	}
	log.Printf("review reply on %s of %s by the %s", in.Thread, owner.ID, from)
	s.publish(owner.ID)
	return map[string]bool{"ok": true}, nil
}
