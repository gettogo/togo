package goose

import "strings"

// title is the conversation's title: the name of the session the chat
// follows now, read from its row each time, so a move made after a lookup
// (Woken, State) never keeps the last session's. "CLI Session", the name
// Goose's CLI gives a session until it names it, is none.
func (m *db) title() string {
	n := strings.TrimSpace(m.sessions[m.state["harness_session"]].Name)
	if n == "CLI Session" {
		return ""
	}
	return n
}
