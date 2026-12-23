package approval

import (
	"errors"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

func unansweredPane(screen string) *typedTmux {
	return &typedTmux{screen: screen, react: func([]string) (string, error) {
		return screen, errors.New("confirmation lost")
	}}
}

func openInDoubt(t *testing.T, st *Store, session string) string {
	t.Helper()
	_, _, p := ompApproval(t)
	st.PromptSeen(t.Context(), session, p)
	id := st.Pending(session)[0].RequestID
	if end, why := st.AnswerTyped(t.Context(), typed(id, 1)); end != TypedDoubt {
		t.Fatalf("answer did not reach the key: %v %q", end, why)
	}
	return id
}

// Both the expiry timer and a phone tap can notice the renewal first.
// Neither may release an earlier answer when the capture fails.
func TestAnUnreadablePaneKeepsItsDoubtAtRenewal(t *testing.T) {
	for _, by := range []string{"timer", "phone"} {
		t.Run(by, func(t *testing.T) {
			screen, _, _ := ompApproval(t)
			tm := &failTmux{typedTmux: unansweredPane(screen), k: 1}
			clock := &stepClock{t: fixedClock()}
			st := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Clock: clock.now, TTL: time.Hour, Path: keptPath(t)})
			id := openInDoubt(t, st, typedSession)
			clock.add(time.Hour)
			if by == "timer" {
				st.expire(id, 0)
			} else {
				wantUnconfirmed(t, st.Answer(t.Context(), id, "option:1", wire.ByPhone))
			}
			if end, why := st.AnswerTyped(t.Context(), typed(id, 1)); end != TypedNone || why != TypedInDoubt {
				t.Fatalf("retry after a missed read: %v %q", end, why)
			}
			wantKeys(t, tm.keys(), []string{"Enter"})

			tm.show("the agent has moved on")
			clock.add(time.Hour)
			st.expire(id, 1)
			if _, ok := st.Waiting(id); ok {
				t.Fatal("approval survived its dialog")
			}
		})
	}
}

// The first complete list proves which sessions left while the helper
// was down. A new session may already have appeared after that list.
func TestFirstListClearsOnlyVanishedRestoredScreenDoubts(t *testing.T) {
	screen, _, _ := ompApproval(t)
	cfg := Config{Tmux: unansweredPane(screen), Pub: &fakePub{}, Path: keptPath(t)}
	before := kept(t, cfg)
	gone := openInDoubt(t, before, "s_gone")
	live := openInDoubt(t, before, typedSession)
	before.Flush()

	after := kept(t, cfg)
	fresh := openInDoubt(t, after, "s_fresh")
	after.PruneQuestionMarks(map[string]bool{typedSession: true})
	if end, ok := after.Ended(gone); !ok || end.Resolution != wire.ResolutionGone {
		t.Fatalf("lost session ended as %+v", end)
	}
	for _, id := range []string{live, fresh} {
		if end, why := after.AnswerTyped(t.Context(), typed(id, 1)); end != TypedNone || why != TypedInDoubt {
			t.Errorf("request %q lost its doubt: %v %q", id, end, why)
		}
	}
}
