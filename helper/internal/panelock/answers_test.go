package panelock

import (
	"context"
	"errors"
	"testing"
	"time"
)

// One answer at a time per session, nested calls on the holder's context
// pass, and another session is not held up.
func TestOneAnswerAtATimePerSession(t *testing.T) {
	const id = "s_answerlock1"
	held, release, err := AcquireAnswers(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, inner, err := AcquireAnswers(held, id); err != nil {
		t.Fatal(err)
	} else {
		inner()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := AcquireAnswers(ctx, id); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second answer while one is under way: %v, want ErrBusy", err)
	}
	if _, other, err := AcquireAnswers(context.Background(), "s_answerlock2"); err != nil {
		t.Fatal(err)
	} else {
		other()
	}
	release()
	release()
	_, again, err := AcquireAnswers(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	again()
}

// A prompt holding the pane does not hold an answer back, and an answer
// may still take the pane afterwards when it has keys to type.
func TestAnAnswerIsNotHeldBehindThePane(t *testing.T) {
	const id = "s_answerlock3"
	_, pane, err := Acquire(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	held, release, err := AcquireAnswers(ctx, id)
	if err != nil {
		t.Fatalf("the pane held the answer back: %v", err)
	}
	pane()
	_, typed, err := Acquire(held, id)
	if err != nil {
		t.Fatal(err)
	}
	typed()
	release()
}

// A caller whose context never ends still stops waiting.
func TestTheWaitForTheAnswerLockEndsByItself(t *testing.T) {
	const id = "s_answerlock4"
	old := AnswerWait
	AnswerWait = 30 * time.Millisecond
	defer func() { AnswerWait = old }()
	_, release, err := AcquireAnswers(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err := AcquireAnswers(context.Background(), id); !errors.Is(err, ErrBusy) {
		t.Fatalf("a wait with no deadline: %v, want ErrBusy", err)
	}
}
