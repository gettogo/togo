package approval

import (
	"context"
	"errors"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// failTmux is typedTmux whose k-th call after the first key fails, a
// capture or a send alike.
type failTmux struct {
	*typedTmux
	k, calls int
}

func (f *failTmux) next() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		return false
	}
	f.calls++
	return f.calls == f.k
}

func (f *failTmux) CapturePane(ctx context.Context, tgt string) (string, error) {
	if f.next() {
		return "", errors.New("tmux went away")
	}
	return f.typedTmux.CapturePane(ctx, tgt)
}

func (f *failTmux) SendKeys(ctx context.Context, tgt string, lit bool, keys ...string) error {
	if f.next() {
		return errors.New("tmux went away")
	}
	return f.typedTmux.SendKeys(ctx, tgt, lit, keys...)
}

// From the first key on, every way out but the dialog seen gone is a
// doubt: each tmux call after it fails in turn, on both roads, and the
// other road then types nothing.
func TestEveryFailureAfterTheFirstKeyIsADoubt(t *testing.T) {
	screen := recordedScreen(t, "omp/v19/o1")
	moved := cursorOn(screen, "❯ ", []string{"Approve", "Approve bash for this session", "Deny"}, "Approve bash for this session")
	for _, road := range []string{"version 1", "workspace"} {
		for k := 1; ; k++ {
			tm := &failTmux{typedTmux: &typedTmux{screen: screen}, k: k}
			tm.react = func(keys []string) (string, error) {
				if keys[0] == "Down" {
					return moved, nil
				}
				return "", nil
			}
			p, _ := detect.Detect(screen)
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			st.PromptSeen(context.Background(), typedSession, p)
			id := st.Pending(typedSession)[0].RequestID
			var doubt bool
			if road == "version 1" {
				err := st.Answer(context.Background(), id, "option:2", wire.ByPhone)
				doubt = err != nil
				if doubt {
					wantUnconfirmed(t, err)
				}
			} else {
				end, _ := st.AnswerTyped(context.Background(), typed(id, 2))
				doubt = end != TypedTaken
				if doubt && end != TypedDoubt {
					t.Fatalf("%s, call %d fails: %v", road, k, end)
				}
			}
			if !doubt {
				if k < 4 {
					t.Fatalf("%s: only %d calls after the first key", road, k-1)
				}
				break
			}
			before := len(tm.keys())
			if road == "version 1" {
				st.AnswerTyped(context.Background(), typed(id, 1))
			} else {
				_ = st.Answer(context.Background(), id, "option:1", wire.ByPhone)
			}
			if len(tm.keys()) != before {
				t.Fatalf("%s, call %d failed: typed again %q", road, k, tm.keys())
			}
		}
	}
}
