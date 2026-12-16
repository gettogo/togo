package approval

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// An answer from the phone waits while another answer to the same session
// is under way, whichever way that one goes, and sends nothing if it gives
// up first. Once the lock is free it answers as it always has.
func TestAnAnswerWaitsForTheSessionsAnswerLock(t *testing.T) {
	for _, source := range []string{wire.SourceAsk, wire.SourceScreen} {
		t.Run(source, func(t *testing.T) {
			sid := "s_alock" + source[:3] + "xx"
			f := &fakeTmux{screen: menu}
			st := New(Config{Tmux: f, Pub: &fakePub{}})
			var a wire.Approval
			var asked <-chan string
			if source == wire.SourceAsk {
				a, asked = st.OpenAsk(context.Background(), wire.AskParams{SessionID: &sid, Title: "Deploy?", Options: []string{"staging", "prod"}})
			} else {
				pr, _ := detect.Detect(menu)
				st.PromptSeen(context.Background(), sid, pr)
				a = st.Pending(sid)[0]
			}
			_, release, err := panelock.AcquireAnswers(context.Background(), sid)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			if err := st.Answer(ctx, a.RequestID, "option:1", wire.ByPhone); !errors.Is(err, panelock.ErrBusy) {
				t.Fatalf("answer while another was under way: %v, want ErrBusy", err)
			}
			if len(st.Pending(sid)) != 1 || len(f.sent) != 0 {
				t.Fatalf("pending %v, keys %v: the answer that gave up did something", st.Pending(sid), f.sent)
			}
			if asked != nil {
				select {
				case got := <-asked:
					t.Fatalf("the ask received %q from an answer that gave up", got)
				default:
				}
			}
			release()
			if source == wire.SourceAsk {
				if err := st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone); err != nil {
					t.Fatal(err)
				}
				if got := <-asked; got != "staging" {
					t.Fatalf("ask received %q", got)
				}
			}
		})
	}
}

// Two answers to one ask: the first wins, the second gets the conflict
// version 1 has always given, answered from the phone.
func TestTheSecondAnswerToAnAskConflictsAsBefore(t *testing.T) {
	sid := "s_alocksecnd"
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	a, asked := st.OpenAsk(context.Background(), wire.AskParams{SessionID: &sid, Title: "Deploy?", Options: []string{"staging", "prod"}})
	if err := st.Answer(context.Background(), a.RequestID, "option:2", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantConflict(t, st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone), wire.ConflictAnswered, wire.ByPhone)
	if got := <-asked; got != "prod" {
		t.Fatalf("ask received %q", got)
	}
}
