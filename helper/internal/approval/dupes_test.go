package approval

import (
	"context"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

const twoYes = "Do you want to proceed?\n❯ 1. Yes\n  2. Yes\n  3. No\n"

// Two choices with the same words: the one picked by number gets its own
// key, by version 1 and the workspace.
func TestTheChoicePickedOfTwoWithTheSameWords(t *testing.T) {
	p, ok := detect.Detect(twoYes)
	if !ok || len(p.Options) != 3 {
		t.Fatalf("detected %v %+v", ok, p.Options)
	}
	for _, workspace := range []bool{false, true} {
		tm := &typedTmux{screen: twoYes}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		st.PromptSeen(context.Background(), typedSession, p)
		a := st.Pending(typedSession)[0]
		if workspace {
			if end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, 2)); end != TypedTaken {
				t.Fatalf("workspace: %v %q", end, why)
			}
		} else if err := st.Answer(context.Background(), a.RequestID, "option:2", wire.ByPhone); err != nil {
			t.Fatal(err)
		}
		if got := tm.keys(); len(got) != 1 || !slices.Equal(got[0], p.Keys[2]) {
			t.Fatalf("chose 2, typed %q (keys of 2: %q)", got, p.Keys[2])
		}
	}
}

// A one-tap approve with two approving choices of the same words does
// not say which: nothing is typed.
func TestAnApproveThatDoesNotSayWhichOfTwoTypesNothing(t *testing.T) {
	p, _ := detect.Detect(twoYes)
	tm := &typedTmux{screen: twoYes}
	st := New(Config{Tmux: tm, Pub: &fakePub{}})
	st.PromptSeen(context.Background(), typedSession, p)
	a := st.Pending(typedSession)[0]
	if a.Options[0].Role != wire.RoleApprove || a.Options[1].Role != wire.RoleApprove {
		t.Skipf("roles %+v", a.Options)
	}
	if err := st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone); err == nil {
		t.Fatal("an approve that does not say which was typed")
	}
	wantKeys(t, tm.keys())
}
