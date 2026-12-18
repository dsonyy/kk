package main

import (
	"html"
	"strings"
)

// kk tags are small XML elements with the prefix kk: inside a message (docs/tags.md). kk wraps the messages it types into
// an agent in one, and the web app draws them. Trust comes from the channel: text that someone else wrote and kk passes
// on goes through neutral, so it cannot close kk's tag or forge a notification, an answer or another sender.

var neutralizer = strings.NewReplacer("<kk:", "&lt;kk:", "</kk:", "&lt;/kk:")

// neutral makes the kk tags in text plain text, for the agent and for the web app alike.
func neutral(text string) string { return neutralizer.Replace(text) }

// kkTag wraps body, which must already be neutral where others wrote it, in the kk tag name with attributes given as
// name and value pairs.
func kkTag(name, body string, attrs ...string) string {
	var b strings.Builder
	b.WriteString("<kk:" + name)
	for i := 0; i+1 < len(attrs); i += 2 {
		if attrs[i+1] != "" {
			b.WriteString(" " + attrs[i] + `="` + html.EscapeString(attrs[i+1]) + `"`)
		}
	}
	b.WriteString(">\n" + strings.TrimRight(body, "\n") + "\n</kk:" + name + ">")
	return b.String()
}
