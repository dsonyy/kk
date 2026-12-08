package main

import (
	"maps"
	"testing"
)

func TestPullRequestRefs(t *testing.T) {
	link := "https://github.com/acme/app/pull/5"
	for _, tc := range []struct {
		name string
		e    Event
		want map[string]bool
	}{
		{"a link in a message", Event{Kind: kindAssistant, Text: "see " + link + "/files"}, map[string]bool{link: false}},
		{"a command that changes one", Event{Kind: kindTool, Tool: "Bash", Input: "gh pr merge 5 --squash"}, map[string]bool{"#5": true}},
		{"a command that reads one by its link", Event{Kind: kindTool, Tool: "Shell", Input: "gh pr diff " + link}, map[string]bool{link: false}},
		{"a link in the text of a new one", Event{Kind: kindTool, Tool: "Bash", Input: `gh pr create --body "follows ` + link + `"`, Output: "Creating pull request\nhttps://github.com/acme/app/pull/6\n"}, map[string]bool{"https://github.com/acme/app/pull/6": true}},
		{"a number in another repository", Event{Kind: kindTool, Tool: "Bash", Input: "gh pr view 5 --repo other/repo"}, map[string]bool{}},
		{"an edit of a file that names a command", Event{Kind: kindTool, Tool: "Edit", Input: "docs.md", Detail: "run gh pr merge 5"}, map[string]bool{}},
		{"a list of pull requests", Event{Kind: kindTool, Tool: "Bash", Input: "gh pr list", Output: link}, map[string]bool{}},
		{"a push", Event{Kind: kindTool, Tool: "Bash", Input: "git push -u origin export", Output: "To github.com:acme/app.git\n * [new branch]      export -> export\nbranch 'export' set up to track 'origin/export'.\n"}, map[string]bool{"branch:export": true}},
	} {
		if got := prRefs(tc.e); !maps.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
