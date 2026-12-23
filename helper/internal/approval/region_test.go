package approval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

func recordedScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A prompt that names no subject but shows what it asks about above or
// below its question: the same fingerprint for another command, change
// or path. A version 1 answer types nothing into the other one, and the
// watcher shows it as a new request.
func TestAVersionOneAnswerNeedsWhatAPromptShows(t *testing.T) {
	for _, c := range []struct{ name, from, to string }{
		{"auggie/real-perm-80", "   echo hello", "   rm -rf ~/work"},
		{"auggie/real-perm-80", "   echo hello", "   echo  hello"},
		{"droid/real-permission-create-80x24", "│        1   hi ", "│        1   bye"},
		// Claude Code: the same first line, other lines after it.
		{"claude/wrapped/y31", " │  aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa cc", " │  aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa dd"},
	} {
		first := recordedScreen(t, c.name)
		second := strings.Replace(first, c.from, c.to, 1)
		if second == first {
			t.Fatalf("%s: the recorded screen changed", c.name)
		}
		p, ok := detect.Detect(first)
		q, _ := detect.Detect(second)
		if !ok || p.Fingerprint != q.Fingerprint {
			t.Fatalf("%s: the fingerprints differ already", c.name)
		}
		tm := &typedTmux{screen: first}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		st.PromptSeen(context.Background(), typedSession, p)
		a := st.Pending(typedSession)[0]
		tm.show(second)
		answer := "option:1"
		if a.Withheld() {
			answer = wire.DecisionDeny
		}
		err := st.Answer(context.Background(), a.RequestID, answer, wire.ByPhone)
		wantKeys(t, tm.keys())
		wantConflict(t, err, wire.ConflictPromptGone, "")

		st = New(Config{Tmux: &typedTmux{screen: first}, Pub: &fakePub{}})
		st.PromptSeen(context.Background(), typedSession, p)
		old := st.Pending(typedSession)[0]
		st.PromptSeen(context.Background(), typedSession, q)
		now := st.Pending(typedSession)
		if len(now) != 1 || now[0].RequestID == old.RequestID {
			t.Fatalf("%s: still the old request %+v", c.name, now)
		}
		if e, ok := st.Ended(old.RequestID); !ok || e.Resolution != wire.ResolutionGone {
			t.Fatalf("%s: the old request ended %+v", c.name, e)
		}
	}
}
