package crush

import "strings"

// title is the conversation's title: the title of the session the chat
// follows now, read from its row each time, so a move made after a lookup
// (Woken, State) never keeps the last session's. A title Crush gives a
// session before it makes one is none: a recorded database holds
// "Untitled Session", and its binary names "New Session" as well.
func (m *db) title() string {
	t := strings.TrimSpace(m.sessions[m.state["harness_session"]].Title)
	if t == "Untitled Session" || t == "New Session" {
		return ""
	}
	return t
}
