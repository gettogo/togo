package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Observe the actual write, including the context handed to SessionTypist.
// A nested acquisition must succeed, but another writer must be excluded.
type dispatchPane struct {
	seqPane
	t           *testing.T
	refuseFirst atomic.Bool
	// withholdFirst types the first prompt and presses no Enter, as the
	// typist does when the screen does not show what it typed.
	withholdFirst atomic.Bool
}

func (p *dispatchPane) Type(ctx context.Context, id, text string, submit, paste bool) error {
	if _, release, ok := panelock.TryAcquire(context.Background(), id); ok {
		release()
		p.t.Error("another writer could take the pane during a prompt")
	}
	if _, release, ok := panelock.TryAcquire(ctx, id); !ok {
		p.t.Error("the typist lost the pane lease")
	} else {
		release()
	}
	if p.refuseFirst.Swap(false) {
		return errors.New("refused before typing")
	}
	if p.withholdFirst.Swap(false) {
		_ = p.seqPane.Type(ctx, id, text, false, paste)
		return &harness.FallbackError{Reason: "source", Typed: true, Detail: "The text was typed, but the screen shows a dialog, so Enter was not pressed. Check the terminal."}
	}
	return p.seqPane.Type(ctx, id, text, submit, paste)
}

// Stage a queue without launching the asynchronous drain. Each typeNext
// below represents one attempt after the idle wait.
func stagePrompt(s *sess, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	it := s.newUserItemLocked(text, nil, true)
	s.queue = append(s.queue, queued{item: it})
	s.publishLocked([]harness.Item{it}, nil)
	return it.ID
}

func TestImmediateAndQueuedPromptsCarryThePaneLease(t *testing.T) {
	t.Parallel()
	const id = "s_dispatch01"
	pane := &dispatchPane{t: t}
	e := statusEngine(t, id, pane, &atomic.Value{})
	ctx := context.Background()
	if _, err := e.Send(ctx, harness.SendRequest{Session: id, Text: "first", Mode: harness.SendNow}); err != nil {
		t.Fatal(err)
	}
	s, err := e.served(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	stagePrompt(s, "next")
	if _, err := e.Send(ctx, harness.SendRequest{Session: id, Text: "skip ahead", Mode: harness.SendNow}); !errors.Is(err, harness.ErrBusy) {
		t.Fatalf("send now with a queue on an idle session returned %v", err)
	}
	if !e.typeNext(s) {
		t.Fatal("queued prompt did not go")
	}
	if _, got := pane.snapshot(); len(got) != 2 || got[0] != "first" || got[1] != "next" {
		t.Fatalf("typed %q", got)
	}
}

func TestRefusalBeforeTypingKeepsTheQueueHeadCancellable(t *testing.T) {
	t.Parallel()
	const id = "s_dispatch02"
	pane := &dispatchPane{t: t}
	pane.refuseFirst.Store(true)
	e := statusEngine(t, id, pane, &atomic.Value{})
	ctx := context.Background()
	s, err := e.served(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	first := stagePrompt(s, "first")
	stagePrompt(s, "second")
	if e.typeNext(s) {
		t.Fatal("refused prompt counted as sent")
	}
	s.mu.Lock()
	head := ""
	if len(s.queue) > 0 {
		head = s.queue[0].item.ID
	}
	s.mu.Unlock()
	if head != first {
		t.Fatalf("queue head %q, want %q", head, first)
	}
	res, err := e.Act(ctx, harness.ActionRequest{Session: id, Action: harness.ActionStop, Target: first})
	if err != nil || res.Result != harness.ResultApplied {
		t.Fatalf("cancel after refusal: %+v %v", res, err)
	}
	if !e.typeNext(s) {
		t.Fatal("the next prompt was not sent")
	}
	if _, got := pane.snapshot(); len(got) != 1 || got[0] != "second" {
		t.Fatalf("typed %q", got)
	}
}

// A queued prompt that was typed and got no Enter is in the agent's input
// line. It is not typed again on the next attempt, where it would stand
// twice: it leaves the queue, and the chat says why Enter was not pressed.
func TestQueuedPromptLeftTypedIsNotTypedAgain(t *testing.T) {
	t.Parallel()
	const id = "s_dispatch08"
	pane := &dispatchPane{t: t}
	pane.withholdFirst.Store(true)
	e := statusEngine(t, id, pane, &atomic.Value{})
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	first := stagePrompt(s, "first")
	stagePrompt(s, "second")
	if e.typeNext(s) {
		t.Fatal("a prompt that got no Enter counted as sent")
	}
	if it, ok := e.log.Get(id, first); !ok || it.User == nil || !it.User.Withdrawn {
		t.Fatalf("the prompt is still queued: %+v", it)
	}
	notice, ok := e.log.Get(id, "unsent-"+first)
	if !ok || notice.Notice == nil || !strings.Contains(notice.Notice.Text, "so Enter was not pressed") || !strings.HasSuffix(notice.Notice.Text, "first") {
		t.Fatalf("notice = %+v, want one that says why and carries the prompt", notice)
	}
	if !e.typeNext(s) {
		t.Fatal("the next prompt was not sent")
	}
	if _, got := pane.snapshot(); len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("typed %q, want the first prompt once and then the second", got)
	}
}

func TestQuestionOpeningAfterIdleHoldsTheQueueHead(t *testing.T) {
	t.Parallel()
	const id = "s_dispatch03"
	pane := &seqPane{}
	e := statusEngine(t, id, pane, &atomic.Value{})
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	first := stagePrompt(s, "held")
	if !e.idleNow(s) {
		t.Fatal("expected an idle session")
	}
	q := pickColor()
	s.mu.Lock()
	s.publishLocked([]harness.Item{q}, nil)
	s.mu.Unlock()
	if e.typeNext(s) {
		t.Fatal("sent a queued prompt into an open question")
	}
	if _, got := pane.snapshot(); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
	if queued, sent := e.dropQueued(s, first); !queued || sent {
		t.Fatalf("queue lost its head: queued=%v sent=%v", queued, sent)
	}
}

func TestFullQueueRefusesNewWorkUntilACancellation(t *testing.T) {
	t.Parallel()
	const id = "s_dispatch04"
	var status atomic.Value
	status.Store("working")
	e := statusEngine(t, id, &seqPane{}, &status)
	first := queue(t, e, id, "first")
	for i := 1; i < MaxQueued; i++ {
		queue(t, e, id, fmt.Sprintf("prompt %d", i))
	}
	ctx := context.Background()
	_, err := e.Send(ctx, harness.SendRequest{Session: id, Mode: harness.SendQueue, Text: "overflow"})
	if !errors.Is(err, harness.ErrBusy) {
		t.Fatalf("full queue returned %v", err)
	}
	res, err := e.Act(ctx, harness.ActionRequest{Session: id, Action: harness.ActionStop, Target: first})
	if err != nil || res.Result != harness.ResultApplied {
		t.Fatalf("cancel: %+v %v", res, err)
	}
	queue(t, e, id, "replacement")
}

// The first choice is valid. A missing second request must prevent the
// first answer from travelling too, before any approval call is made.
func TestQuestionChecksEveryTargetBeforeTheFirstAnswer(t *testing.T) {
	t.Parallel()
	const id = "s_dispatch05"
	ap := &fakeApprovals{pending: []wire.Approval{colorAsk}}
	e, s := questionEngine(t, id, ap)
	it := pickColor()
	it.Question.Questions = append(it.Question.Questions, harness.Question{
		ID: "size", Prompt: "Which size?",
		Options: []harness.Choice{{ID: "small", Label: "Small"}, {ID: "large", Label: "Large"}},
	})
	e.log.Append(id, []harness.Item{it})
	res, err := e.answerQuestion(context.Background(), s, it.ID, map[string][]string{"color": {"c2"}, "size": {"small"}})
	if err != nil || res.Result != harness.ResultFailed {
		t.Fatalf("answer: %+v %v", res, err)
	}
	ap.mu.Lock()
	defer ap.mu.Unlock()
	if len(ap.answers) != 0 {
		t.Fatalf("partial answer: %q", ap.answers)
	}
}

type slowDispatchPane struct {
	seqPane
	slow    string
	started chan struct{}
	release chan struct{}
}

func (p *slowDispatchPane) Type(ctx context.Context, id, text string, submit, paste bool) error {
	if id == p.slow {
		close(p.started)
		select {
		case <-p.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return p.seqPane.Type(ctx, id, text, submit, paste)
}

func TestSlowPromptDoesNotHoldAnotherSession(t *testing.T) {
	t.Parallel()
	const slow, fast = "s_dispatch06", "s_dispatch07"
	pane := &slowDispatchPane{slow: slow, started: make(chan struct{}), release: make(chan struct{})}
	e := statusEngine(t, slow, pane, &atomic.Value{}, func(cfg *Config) {
		sessions := cfg.Sessions.(fakeSessions)
		second := sessions[slow]
		second.ID = fast
		sessions[fast] = second
	})
	t.Cleanup(func() { e.Forget(fast) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	send := func(id string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := e.Send(ctx, harness.SendRequest{Session: id, Mode: harness.SendNow, Text: id})
			done <- err
		}()
		return done
	}
	first := send(slow)
	select {
	case <-pane.started:
	case err := <-first:
		t.Fatalf("first send returned before typing: %v", err)
	case <-ctx.Done():
		t.Fatal("first send never reached the pane")
	}
	second := send(fast)
	select {
	case err := <-second:
		if err != nil {
			t.Errorf("second send: %v", err)
		}
	case <-ctx.Done():
		t.Error("second session waited behind the first")
	}
	close(pane.release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, got := pane.snapshot(); len(got) != 2 || got[0] != fast || got[1] != slow {
		t.Fatalf("typed %q", got)
	}
}
