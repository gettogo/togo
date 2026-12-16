package approval

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/rpc"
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

// swapTmux shows another screen at the first capture once k keys went
// out: the screen changed right before key k+1.
type swapTmux struct {
	*typedTmux
	k       int
	other   string
	swapped bool
}

func (s *swapTmux) CapturePane(ctx context.Context, tgt string) (string, error) {
	s.mu.Lock()
	if !s.swapped && len(s.sent) == s.k {
		s.swapped = true
		s.screen = s.other
	}
	s.mu.Unlock()
	return s.typedTmux.CapturePane(ctx, tgt)
}

// The screen turns into something else right before each key in turn,
// Enter included, on both roads: that key does not go, and once one went
// the answer is a doubt.
func TestASwappedScreenBeforeEachKeyStopsIt(t *testing.T) {
	omp := recordedScreen(t, "omp/v19/o1")
	moved := cursorOn(omp, "❯ ", []string{"Approve", "Approve bash for this session", "Deny"}, "Approve bash for this session")
	cases := []struct {
		road, screen, answer string
		react                func([]string) (string, error)
		keys                 int
	}{
		{"version 1", omp, "option:2", func(k []string) (string, error) {
			if k[0] == "Down" {
				return moved, nil
			}
			return "", nil
		}, 2},
		{"workspace", omp, "2", func(k []string) (string, error) {
			if k[0] == "Down" {
				return moved, nil
			}
			return "", nil
		}, 2},
	}
	for _, c := range cases {
		for k := 0; k < c.keys; k++ {
			tm := &swapTmux{typedTmux: &typedTmux{screen: c.screen}, k: k, other: "$ "}
			tm.react = c.react
			p, _ := detect.Detect(c.screen)
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			st.PromptSeen(context.Background(), typedSession, p)
			id := st.Pending(typedSession)[0].RequestID
			var doubt, done bool
			if c.road == "version 1" {
				err := st.Answer(context.Background(), id, c.answer, wire.ByPhone)
				done = err == nil
				var ce *api.CodeError
				doubt = errors.As(err, &ce) && ce.Code == rpc.CodeRefused
			} else {
				n, _ := strconv.Atoi(c.answer)
				end, _ := st.AnswerTyped(context.Background(), typed(id, n))
				done, doubt = end == TypedTaken, end == TypedDoubt
			}
			if done || len(tm.keys()) != k || doubt != (k > 0) {
				t.Fatalf("%s %s, screen swapped before key %d: typed %v doubt %v keys %q", c.road, c.answer, k+1, done, doubt, tm.keys())
			}
		}
	}
}

// failAfter wraps a pane whose k-th call after the first key fails.
type failAfter struct {
	Tmux
	mu       sync.Mutex
	keyed    bool
	k, calls int
}

func (f *failAfter) fail() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.keyed {
		return false
	}
	f.calls++
	return f.calls == f.k
}

func (f *failAfter) CapturePane(ctx context.Context, tgt string) (string, error) {
	if f.fail() {
		return "", errors.New("tmux went away")
	}
	return f.Tmux.CapturePane(ctx, tgt)
}

func (f *failAfter) SendKeys(ctx context.Context, tgt string, lit bool, keys ...string) error {
	if f.fail() {
		return errors.New("tmux went away")
	}
	f.mu.Lock()
	f.keyed = true
	f.mu.Unlock()
	return f.Tmux.SendKeys(ctx, tgt, lit, keys...)
}

// The question drivers the same way: each tmux call after the first key
// fails in turn, a read as much as a key, and the answer ends in doubt,
// never as taken, whatever a wait made of the failed read.
func TestEveryFailureAfterTheFirstKeyOfAQuestionIsADoubt(t *testing.T) {
	fastAsk(t)
	drivers := map[string]func(Tmux) error{
		"claude question": func(tm Tmux) error {
			return New(Config{Tmux: tm, Pub: &fakePub{}}).AnswerAsk(context.Background(), sess,
				[]AskAnswer{{Prompt: "Which color?", Labels: []string{"Blue"}}})
		},
		"selection list": func(tm Tmux) error {
			return New(Config{Tmux: tm, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess,
				[]AskAnswer{{Prompt: "Which color?", Labels: []string{"Blue"}}})
		},
		"form": func(tm Tmux) error {
			return New(Config{Tmux: tm, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess,
				[]AskAnswer{{Prompt: "Which color should the button be?", Labels: []string{"Blue"}}, {Prompt: "Button text", Keep: true}})
		},
	}
	panes := map[string]func() Tmux{
		"claude question": func() Tmux { return newSim(simQ{"Which color?", false, []string{"Red", "Blue"}}) },
		"selection list":  func() Tmux { return newChoiceSim(simQ{"Which color?", false, []string{"Red", "Blue"}}) },
		"form":            func() Tmux { return colorFormKept() },
	}
	for name, answer := range drivers {
		for k := 1; ; k++ {
			f := &failAfter{Tmux: panes[name](), k: k}
			err := answer(f)
			if err == nil {
				if k < 2 {
					t.Fatalf("%s: only %d calls after the first key", name, k-1)
				}
				break
			}
			var de *DoubtError
			if !errors.As(err, &de) {
				t.Fatalf("%s, call %d after the first key fails: %v, want a doubt", name, k, err)
			}
			if k > 500 {
				t.Fatalf("%s: never ends", name)
			}
		}
	}
}
