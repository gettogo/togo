package omp

import "github.com/gettogo/togo/helper/internal/harness"

// titles follows the conversation's own title. omp writes a file's title
// record before its header (testdata/session.jsonl): on a /resume from A
// to B, B's title is read while the chat is still on A. Such a title is
// held for the conversation the next header names, so it is neither told
// of A nor lost for B.
type titles struct {
	head string // the file of the main conversation's last header
	// early is a title read in a file before that file's header, and
	// earlyFile its file; held says there is one.
	early, earlyFile string
	held             bool
}

// titleRecord takes a title record of the main conversation's file (or a
// file read without feed names): the conversation's title when its file's
// header was read, else held for the header to come.
func (s *session) titleRecord(file, title string) {
	if title == "" {
		return
	}
	if file != s.titles.head || s.state["harness_session"] == "" {
		s.titles.early, s.titles.earlyFile, s.titles.held = title, file, true
		return
	}
	s.state["title"] = title
	s.titles.held = false
}

// titleAtHeader sets the title at a main conversation's header: another
// conversation starts without the last one's, then takes the one held for
// its file, and the one the header itself gives. The held title is kept
// for a fresh mapper that maps the header again (Carry).
func (s *session) titleAtHeader(id, file, own string) {
	if prev := s.state["harness_session"]; id != "" && prev != "" && id != prev {
		delete(s.state, "title")
	}
	s.titles.head = file
	if s.titles.held && s.titles.earlyFile == file {
		s.state["title"] = s.titles.early
	}
	if own != "" {
		s.state["title"] = own
	}
}

// Carry gives the fresh mapper of the conversation the chat moved to the
// title held for the header that moved it (harness.Carrier). Nothing of
// the conversation left is carried.
func (s *session) Carry(next harness.Mapper) {
	n, ok := next.(*session)
	if !ok || n == s {
		return
	}
	s.mu.Lock()
	t := s.titles
	s.mu.Unlock()
	if !t.held || t.earlyFile != t.head {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.titles.early, n.titles.earlyFile, n.titles.held = t.early, t.earlyFile, true
}
