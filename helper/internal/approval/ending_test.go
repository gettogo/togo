package approval

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

func openDeploy(t *testing.T, st *Store, sid string) (wire.Approval, <-chan string) {
	t.Helper()
	return st.OpenAsk(context.Background(), wire.AskParams{SessionID: &sid, Title: "Run the tests?",
		Options: []string{"Allow", "Deny"}, Approve: "Allow", Deny: "Deny"})
}

// The asker taking the reply is the acknowledgement, and the approval
// keeps what was chosen; the version 1 answer is what it always was.
func TestAnAskTakenByItsAskerIsAcknowledged(t *testing.T) {
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	a, asked := openDeploy(t, st, "s_endtaken1")
	got := make(chan string, 1)
	go func() { got <- <-asked }()
	taken, err := st.AnswerTaken(context.Background(), a.RequestID, "option:2", wire.ByPhone)
	if err != nil || !taken {
		t.Fatalf("taken %v, %v", taken, err)
	}
	if label := <-got; label != "Deny" {
		t.Fatalf("asker got %q", label)
	}
	if e, ok := st.Ended(a.RequestID); !ok || e != (Ending{Resolution: wire.ResolutionPhone, Decision: "denied", Choice: "2"}) {
		t.Fatalf("ended %+v %v", e, ok)
	}
}

// An asker that gave up the moment the reply came did not take it: the
// reply decided nothing, though the approval closes as version 1 always
// closed it.
func TestAnAskWhoseAskerGaveUpIsNotAcknowledged(t *testing.T) {
	old := handOverWait
	handOverWait = 20 * time.Millisecond
	t.Cleanup(func() { handOverWait = old })
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub})
	a, _ := openDeploy(t, st, "s_endgaveup")
	taken, err := st.AnswerTaken(context.Background(), a.RequestID, "option:1", wire.ByPhone)
	if err != nil || taken {
		t.Fatalf("taken %v, %v", taken, err)
	}
	if c := pub.closed(); len(c) != 1 || c[0] != wire.ResolutionPhone {
		t.Fatalf("closed %v", c)
	}
	if e, ok := st.Ended(a.RequestID); !ok || e.Decision != "" || e.Choice != "" {
		t.Fatalf("ended %+v %v", e, ok)
	}
}

// An approval closed at the desk, or still pending, says no choice.
func TestOnlyTheAnswerFromHereNamesAChoice(t *testing.T) {
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	a, _ := openDeploy(t, st, "s_enddesk01")
	if _, ok := st.Ended(a.RequestID); ok {
		t.Fatal("a pending approval has ended")
	}
	if w, ok := st.Waiting(a.RequestID); !ok || w.RequestID != a.RequestID {
		t.Fatalf("waiting %+v %v", w, ok)
	}
	st.CloseDesk(a.RequestID)
	if e, ok := st.Ended(a.RequestID); !ok || e != (Ending{Resolution: wire.ResolutionDesk}) {
		t.Fatalf("ended %+v %v", e, ok)
	}
}

// A question hook takes the answers, or, when it timed out at that very
// moment, was waiting but took nothing.
func TestAQuestionHookTakingTheAnswersIsAcknowledged(t *testing.T) {
	old := handOverWait
	handOverWait = 50 * time.Millisecond
	t.Cleanup(func() { handOverWait = old })
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	prompts := []string{"Which branch?"}
	done := make(chan map[string]string, 1)
	go func() {
		a, _ := st.WaitQuestion(context.Background(), "s_endhook01", prompts)
		done <- a
	}()
	for !st.QuestionWaiting("s_endhook01") {
		time.Sleep(time.Millisecond)
	}
	if waiting, taken := st.AnswerQuestionTaken("s_endhook01", prompts, map[string]string{"Which branch?": "main"}); !waiting || !taken {
		t.Fatalf("waiting %v, taken %v", waiting, taken)
	}
	if a := <-done; a["Which branch?"] != "main" {
		t.Fatalf("hook got %v", a)
	}

	// A hook still listed that has stopped listening: it timed out and
	// has not yet taken the lock to remove itself.
	st.mu.Lock()
	st.nextWait++
	st.questions[st.nextWait] = &questionWait{session: "s_endhook02", prompts: prompts, ch: make(chan map[string]string, 1)}
	st.mu.Unlock()
	if waiting, taken := st.AnswerQuestionTaken("s_endhook02", prompts, map[string]string{"Which branch?": "main"}); !waiting || taken {
		t.Fatalf("waiting %v, taken %v", waiting, taken)
	}
}

// Until the asker took the reply, the approval names no choice, though it
// is closed: a closing read meanwhile cannot claim one. Version 1 returns
// at once all the same.
func TestNoChoiceIsNamedBeforeTheReplyIsTaken(t *testing.T) {
	for _, workspace := range []bool{true, false} {
		st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
		a, asked := openDeploy(t, st, "s_endbefore")
		done := make(chan bool, 1)
		start := time.Now()
		go func() {
			if workspace {
				taken, _ := st.AnswerTaken(context.Background(), a.RequestID, "option:1", wire.ByPhone)
				done <- taken
				return
			}
			_ = st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone)
			done <- false
		}()
		for {
			if e, ok := st.Ended(a.RequestID); ok {
				if e.Decision != "" || e.Choice != "" {
					t.Fatalf("closed with %+v before the reply was taken", e)
				}
				break
			}
			time.Sleep(time.Millisecond)
		}
		if !workspace {
			<-done
			if time.Since(start) > time.Second {
				t.Fatal("version 1 waited for the asker")
			}
		}
		time.Sleep(20 * time.Millisecond)
		if e, _ := st.Ended(a.RequestID); e.Decision != "" {
			t.Fatalf("closed with %+v before the reply was taken", e)
		}
		if got := <-asked; got != "Allow" {
			t.Fatalf("asker got %q", got)
		}
		if workspace && !<-done {
			t.Fatal("not taken")
		}
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if e, _ := st.Ended(a.RequestID); e.Decision == "allowed" && e.Choice == "1" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the taken reply's choice was not kept")
			}
		}
	}
}

// A typed answer proves no choice: the approval closes without one.
func TestATypedAnswerNamesNoChoice(t *testing.T) {
	st, _, p, a := openOnStub(t)
	if err := st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	p.waitKeys(t, "1")
	if e, ok := st.Ended(a.RequestID); !ok || e != (Ending{Resolution: wire.ResolutionPhone}) {
		t.Fatalf("ended %+v %v", e, ok)
	}
}

// A hook that named its ask takes only that ask's answer; one that did not
// takes it only alone and waiting since before the question was seen.
func TestAnAnswerGoesOnlyToTheHookOfItsAsk(t *testing.T) {
	prompts := []string{"Which branch?"}
	answers := map[string]string{"Which branch?": "main"}
	wait := func(st *Store, tool string) <-chan map[string]string {
		got := make(chan map[string]string, 1)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		st.mu.Lock()
		before := len(st.questions)
		st.mu.Unlock()
		go func() {
			a, _ := st.WaitQuestionFor(ctx, "s_endident1", prompts, tool)
			got <- a
		}()
		for {
			st.mu.Lock()
			n := len(st.questions)
			st.mu.Unlock()
			if n > before {
				return got
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, c := range []struct {
		name       string
		tools      []string
		seenAfter  bool
		handed     bool
		otherWaits bool
	}{
		{"named for it", []string{"toolu_A"}, false, true, false},
		{"named for another", []string{"toolu_B"}, false, false, true},
		{"unnamed, waiting before it was seen", []string{""}, true, true, false},
		{"unnamed, waiting since after", []string{""}, false, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
			for _, tool := range c.tools {
				wait(st, tool)
			}
			seen := time.Now().Add(-time.Hour)
			if c.seenAfter {
				seen = time.Now().Add(time.Hour)
			}
			waiting, _, other := st.AnswerQuestionFor("s_endident1", "toolu_A", seen, prompts, answers, false)
			if waiting != c.handed || other != c.otherWaits {
				t.Fatalf("handed %v other %v", waiting, other)
			}
		})
	}
}
