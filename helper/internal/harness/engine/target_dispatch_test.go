package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

func TestRetiringATargetDoesNotCreateASecondWriter(t *testing.T) {
	t.Parallel()
	const id = "s_retirer001"
	e := statusEngine(t, id, &seqPane{}, &atomic.Value{})
	release := LockTyping(id)
	e.Unload(id)
	next := typingLock(id)
	if next.TryLock() {
		next.Unlock()
		release()
		t.Fatal("a new binding could write alongside the old writer")
	}
	release()
	if !next.TryLock() {
		t.Fatal("target still held after its writer finished")
	}
	next.Unlock()
}

func TestRetiringAPromptWaitingForThePaneFencesItsWrite(t *testing.T) {
	t.Parallel()
	const id = "s_retirer002"
	p := &seqPane{}
	e := statusEngine(t, id, p, &atomic.Value{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := e.served(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	_, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := e.Send(ctx, harness.SendRequest{Session: id, Text: "old", Mode: harness.SendNow})
		done <- err
	}()
	for {
		s.mu.Lock()
		selected := len(s.phone) > 0
		s.mu.Unlock()
		if selected {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("send returned before selecting a prompt: %v", err)
		case <-ctx.Done():
			t.Fatal("prompt was not selected")
		case <-time.After(time.Millisecond):
		}
	}
	e.Unload(id)
	release()
	if err := <-done; err == nil {
		t.Error("retired send succeeded")
	}
	if _, typed := p.snapshot(); len(typed) > 0 {
		t.Errorf("old owner typed %q", typed)
	}
}

func TestInterruptBypassesTheWriterAndPaneTogether(t *testing.T) {
	t.Parallel()
	const id = "s_retirer003"
	p := &seqPane{}
	e := statusEngine(t, id, p, &atomic.Value{})
	ctx := context.Background()
	s, err := e.served(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	unlock := LockTyping(id)
	defer unlock()
	_, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	done := make(chan error, 1)
	go func() { done <- e.sendKeys(ctx, s, false, "Escape") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("interrupt waited for dispatch")
	}
}

func TestEndpointRestartRetiresASelectedPrompt(t *testing.T) {
	t.Parallel()
	const id = "s_retirer004"
	p := &seqPane{}
	e := statusEngine(t, id, p, &atomic.Value{})
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	old, live := e.selectTarget(context.Background(), s)
	if !live {
		t.Fatal("no owner before restart")
	}
	e.restart(id)
	if _, ok := e.selectTarget(context.Background(), s); ok {
		t.Fatal("retired session selected again")
	}
	replacement, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	next, live := e.selectTarget(context.Background(), replacement)
	if !live {
		t.Fatal("no owner after restart")
	}
	if currentTarget(old, id) || !currentTarget(next, id) {
		t.Fatal("replacement endpoint inherited an old selection")
	}
	if err := e.typePrompt(old, s, "old", nil); err == nil {
		t.Error("retired prompt succeeded")
	}
	if _, typed := p.snapshot(); len(typed) > 0 {
		t.Fatalf("retired endpoint wrote %q", typed)
	}
}
