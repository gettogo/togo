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

func TestWaitingSendAfterRelaunch(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		want     error
	}{
		{"same conversation", "s_retirer004", nil},
		{"new conversation", "s_retirer005", errNotSent},
		{"late move", "s_retirer010", errNotSent},
		{"bare launch", "s_retirer011", errNotSent},
		{"different thread", "s_retirer009", errNotSent},
		{"new owner", "s_retirer006", errNotSent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &seqPane{}
			id := tc.id
			e := statusEngine(t, id, p, &atomic.Value{}, func(c *Config) { c.Log = &Log{} })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			old, err := e.served(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			old.mu.Lock()
			old.conv = "current"
			old.mu.Unlock()
			unlock := LockTyping(id)
			done := make(chan error, 1)
			go func() {
				_, err := e.Send(ctx, harness.SendRequest{Session: id, Text: "after the switch", Mode: harness.SendNow})
				done <- err
			}()
			for {
				targets.Lock()
				waiting := targets.byID[id].users == 2
				targets.Unlock()
				if waiting {
					break
				}
				select {
				case <-ctx.Done():
					unlock()
					t.Fatal("prompt never waited for the writer")
				case <-time.After(time.Millisecond):
				}
			}
			if tc.name != "bare launch" {
				e.noteRelaunch(id, []string{"fake", "resume", "current"})
			}
			if tc.name == "new owner" {
				e.Unload(id)
			} else {
				e.restart(id)
			}
			next, err := e.served(ctx, id)
			if err != nil {
				unlock()
				t.Fatal(err)
			}
			if tc.name == "different thread" {
				next.mu.Lock()
				next.conv = "other"
				next.mu.Unlock()
			}
			if tc.name == "new conversation" {
				next.mu.Lock()
				next.startOverLocked("")
				next.mu.Unlock()
			}
			if tc.name == "late move" {
				moveBeforeFirstKey(t, ctx, next, unlock, done)
			} else {
				unlock()
			}
			if err := <-done; err != tc.want {
				t.Errorf("send = %v, want %v", err, tc.want)
			}
			_, typed := p.snapshot()
			if tc.want == nil {
				if len(typed) != 1 || typed[0] != "after the switch" {
					t.Errorf("typed %q", typed)
				}
				old.mu.Lock()
				defer old.mu.Unlock()
				if len(old.phone) != 0 {
					t.Error("retired endpoint recorded the send")
				}
			} else if len(typed) > 0 {
				t.Errorf("sent to another target: %q", typed)
			}
		})
	}
}

// Let Send choose the replacement endpoint, then have its first record
// name a different conversation while the pane is still unavailable.
func moveBeforeFirstKey(t *testing.T, ctx context.Context, next *sess, unlock func(), done <-chan error) {
	t.Helper()
	id := next.id
	_, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		unlock()
		t.Fatal(err)
	}
	defer release()
	unlock()
	for {
		next.mu.Lock()
		pending := len(next.phone) > 0
		if pending {
			next.mappers["fake.events"] = &replay{state: map[string]string{StateConversation: "other"}}
			if !next.movedLocked() {
				next.mu.Unlock()
				t.Fatal("first record did not detect move")
			}
			next.startOverLocked("fake.events")
		}
		next.mu.Unlock()
		if pending {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("send did not reach the pane")
		case err := <-done:
			t.Fatalf("send returned before the move: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
}

type relaunchPane struct {
	seqPane
	onType func(int) error
}

func (p *relaunchPane) Type(ctx context.Context, id, text string, submit, paste bool) error {
	_, typed := p.snapshot()
	if err := p.onType(len(typed)); err != nil {
		return err
	}
	return p.seqPane.Type(ctx, id, text, submit, paste)
}

func TestRelaunchDuringImagePrompt(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		at       int
	}{
		{"between pastes", "s_retirer007", 0},
		{"inside typist", "s_retirer008", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			id := tc.id
			p := &relaunchPane{}
			e := statusEngine(t, id, p, &atomic.Value{})
			p.onType = func(n int) error {
				if n == tc.at {
					e.restart(id)
					if n > 0 {
						return errNotSent
					}
				}
				return nil
			}
			_, err := e.Send(context.Background(), harness.SendRequest{Session: id, Text: "describe", Images: []string{"/tmp/cat.png"}, Mode: harness.SendNow})
			if err != errMoved {
				t.Errorf("after the first paste got %v, want %v", err, errMoved)
			}
			if _, typed := p.snapshot(); len(typed) != 1 || typed[0] != "/tmp/cat.png " {
				t.Errorf("typed %q", typed)
			}
		})
	}
}
