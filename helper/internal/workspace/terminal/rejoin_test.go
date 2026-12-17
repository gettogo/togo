package terminal

import (
	"context"
	"testing"
	"time"
)

// One chat is live in two sessions at once, by a resume in another
// terminal or a process that ended and reported again: the record and the
// worker agree on which conversation each session shows.
func oneChatInTwoSessions(t *testing.T) {
	for _, which := range []string{"twins", "split", "splitRestart"} {
		t.Run(which, func(t *testing.T) {
			dir := t.TempDir()
			open := func() *rig {
				r := newRig(t, dir, Options{SourceEnd: atEnd, Retry: time.Millisecond * 20})
				r.session("s1", "codex", "/w", 4)
				r.session("s2", "codex", "/w", 6)
				r.session("s3", "codex", "/w", 7)
				return r
			}
			r := open()
			defer func() { r.close() }()
			check := func(s, n string) {
				t.Helper()
				on, err := r.st.OnlineOf(context.Background(), s)
				id := r.shown(s)
				t.Logf("under %s wanted %q, worker %s store %v", s, n, id, on)
				if err != nil || len(on) != 1 || on[0].ID != id || on[0].Native != n {
					t.Errorf("under %s wanted %q store and worker together, err %v", s, n, err)
				}
			}
			publishCodex(r, "s1", "A", 0)
			if which == "twins" {
				publishCodex(r, "s2", "A", 0)
				publishCodex(r, "s1", "B", 1)
				check("s2", "A")
				publishCodex(r, "s1", "A", 2)
				check("s2", "A")
				check("s1", "A")
				return
			}
			publishCodex(r, "s1", "B", 1)
			publishCodex(r, "s2", "A", 0)
			publishCodex(r, "s2", "C", 1)
			if which == "splitRestart" {
				r.close()
				r = open()
			}
			publishCodex(r, "s1", "A", 2)
			check("s1", "A")
			publishCodex(r, "s1", "B", 3)
			publishCodex(r, "s3", "A", 0)
			publishCodex(r, "s3", "D", 1)
			publishCodex(r, "s1", "A", 4)
			check("s1", "A")
		})
	}
}
func TestOneChatLiveInTwoSessions(t *testing.T) {
	oneChatInTwoSessions(t)
	for _, which := range []string{"again", "new", "late"} {
		t.Run(which, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd, Retry: 20 * time.Millisecond})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.session("s2", "codex", "/w", 6)
			publishCodex(r, "s1", "A", 0)
			publishCodex(r, "s2", "A", 0)
			publishCodex(r, "s2", "B", 1)
			if which == "again" {
				publishCodex(r, "s2", "A", 2)
				publishCodex(r, "s2", "B", 3)
				publishCodex(r, "s2", "A", 4)
			} else {
				r.term.Attach(nil)
				r.session("s2", "codex", "/w", 9)
				r.term.AgentRelaunched("s2")
				post(r, "s2", "A")
				if which == "late" {
					post(r, "s2", "D")
				}
				r.term.Attach(r.st)
				r.flush()
			}
			for _, s := range []string{"s1", "s2"} {
				on, _ := r.st.OnlineOf(context.Background(), s)
				id := r.shown(s)
				b, err := r.term.Bind(context.Background(), id)
				if len(on) != 1 || on[0].ID != id || b.SessionID != s || err != nil {
					t.Errorf("%s store %v worker %s bound to %s (err %v)", s, on, id, b.SessionID, err)
				}
			}
		})
	}
}
