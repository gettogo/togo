package opencode

import (
	"regexp"
	"strings"
)

// defaultTitle is the title OpenCode and Kilo give a session until they
// make one from the work: "New session - " or "Child session - " and the
// time it was made, as OpenCode's own isDefaultTitle reads it (a recorded
// Kilo session, testdata/kilo/offline.jsonl, holds one). It is no title.
var defaultTitle = regexp.MustCompile(`^(?:New session - |Child session - )\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// ownTitle is a session's title as the conversation's own, "" for the
// default one.
func ownTitle(title string) string {
	title = strings.TrimSpace(title)
	if defaultTitle.MatchString(title) {
		return ""
	}
	return title
}

// renamed takes a 2.x session's title from session.created or
// session.renamed. Only the main session's is the conversation's title
// (state "title"); a child's names its agent item.
func (e *Events2) renamed(d ev2) {
	if d.SessionID != "" && d.SessionID == e.main {
		e.state["title"] = ownTitle(d.Title)
	}
}
