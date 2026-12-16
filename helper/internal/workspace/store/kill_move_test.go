package store

import "testing"

// A move of a request killed at any step leaves it whole in one run or the
// other. The answer waiting for it is withdrawn either way: by the move, or,
// never sent, by the restart.
func TestARequestMoveKilledAtAnyStepIsWholeOrNotAtAll(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, point := range []string{"proof.source", "move.request", "proof.records", "commit", "committed"} {
		dir := t.TempDir()
		s := must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		f.read(t, 10, Reading{})
		q := openRequest(t, f, "q1")
		f.read(t, 9, Reading{})
		answer(t, s, "a1", q, "once")
		s.Close()
		runChild(t, dir, "move", point, "", 0)
		s = must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		consistent(t, s)
		var native, state string
		var n int
		s.read.QueryRow(`SELECT u.native, q.state FROM request q JOIN run u ON u.id = q.run WHERE q.id = ?`, q).Scan(&native, &state)
		s.read.QueryRow(`SELECT COUNT(*) FROM request`).Scan(&n)
		a1, why := receipt(t, s, "a1")
		moved := point == "committed"
		switch {
		case n != 1:
			t.Fatalf("%s: %d requests", point, n)
		case moved && (native != "q1-run" || state != "open" || a1 != "withdrawn" || why != "request_changed"):
			t.Fatalf("%s: moved request in %s, %s, answer %s %s", point, native, state, a1, why)
		case !moved && (native != "u1" || state != "open" || a1 != "withdrawn" || why != "not_sent"):
			t.Fatalf("%s: unmoved request in %s, %s, answer %s %s", point, native, state, a1, why)
		}
		s.Close()
	}
}

// A merge killed at any step leaves both conversations as they were or
// the merge whole.
func TestAMergeKilledAtAnyStepIsWholeOrNotAtAll(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, point := range []string{"merge.moved", "commit", "committed"} {
		dir := t.TempDir()
		s := must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		named(t, s, "c0", "real", "g0")
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		f.read(t, 10, Reading{})
		q := openRequest(t, f, "q1")
		f.read(t, 9, Reading{})
		send(t, s, "k1", "go")
		s.Close()
		runChild(t, dir, "merge", point, "", 0)
		s = must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		consistent(t, s)
		var superseded, request, effect, message string
		s.read.QueryRow(`SELECT superseded_by FROM conversation WHERE id = 'c1'`).Scan(&superseded)
		s.read.QueryRow(`SELECT conversation FROM request WHERE id = ?`, q).Scan(&request)
		s.read.QueryRow(`SELECT conversation FROM effect WHERE command = 'k1'`).Scan(&effect)
		s.read.QueryRow(`SELECT m.conversation FROM message m JOIN command c ON c.message = m.id WHERE c.id = 'k1'`).Scan(&message)
		want := "c1"
		if point == "committed" {
			want = "c0"
		}
		if (superseded != "") != (want == "c0") || request != want || effect != want || message != want {
			t.Fatalf("%s: superseded by %q, request in %s, work in %s, message in %s", point, superseded, request, effect, message)
		}
		s.Close()
	}
}
