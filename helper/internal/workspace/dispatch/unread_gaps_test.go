package dispatch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func (r *rig) neverCalledUnsent(t *testing.T) {
	t.Helper()
	for _, it := range r.Read().Items {
		if it.Notice != nil && strings.Contains(it.Notice.Text, "Not sent") {
			t.Fatal("a prompt that went was called not sent:", it.Notice.Text)
		}
	}
}

// waitSettled waits until the lane is free of a prompt in doubt.
func (r *rig) waitSettled(t *testing.T) {
	t.Helper()
	for until := time.Now().Add(15 * time.Second); r.lane.held(t.Context()); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the record never settled it")
		}
	}
}

// Enter at the desk, and then more typing there, before this helper looks
// again. Whatever the line shows by then, the prompt went.
func TestDeskEntersThePromptAndTypesOn(t *testing.T) {
	for _, c := range []struct {
		name, typed string
		before      bool // before the text was ever seen on the line
		late        bool // the agent writes it down later
	}{
		{name: "something else", typed: "other", late: true},
		{name: "a word that holds it", typed: "examine", late: true},
		{name: "a word that holds it, recorded at once", typed: "examine"},
		{name: "the very same words, recorded at once", typed: "mine"},
		{name: "before the first look", before: true, late: true},
		{name: "before the first look with new text", before: true, typed: "new draft", late: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			write := r.Term.OnSubmit
			if c.late {
				r.Term.OnSubmit = nil
			}
			pressed := false
			desk := func() {
				if pressed || r.Term.Line() != "mine" {
					return
				}
				pressed = true
				if err := r.Term.Keys(ctx, r.ID, "Enter"); err != nil {
					t.Error(err)
				}
				if c.typed != "" {
					if err := r.Term.TypeKeys(ctx, r.ID, c.typed); err != nil {
						t.Error(err)
					}
				}
				if c.typed == "mine" {
					r.waitWorking(t)
				}
			}
			if c.typed == "mine" {
				r.holdRecords(t, `"role":"assistant"`)
			}
			if c.before {
				r.Term.OnPaste = func(string) { desk() }
			} else {
				r.bind.check = desk
			}
			rec, _, err := r.lane.Submit(ctx, "u", "x", "now", "mine")
			if !pressed {
				t.Fatal("the desk never pressed Enter")
			}
			if c.late {
				if !errors.Is(err, ErrUncertain) || rec.State != "uncertain" {
					t.Fatal(rec.State, rec.Reason, err)
				}
				if _, _, err := r.lane.Submit(ctx, "u", "retry", "now", "mine"); !errors.Is(err, ErrUncertain) {
					t.Fatal("a retry went while in doubt:", err)
				}
				write("mine")
				r.waitSettled(t)
			} else if err != nil {
				t.Fatal(rec.State, rec.Reason, err)
			}
			r.wantReceipt(t, "x", "applied", "")
			r.neverCalledUnsent(t)
			if !slices.Equal(r.Term.Submitted(), []string{"mine"}) || r.enters() != 1 || len(r.Term.Pasted()) != 1 {
				t.Fatal(r.Term.Log())
			}
		})
	}
}

// inDoubt queues a prompt, delivers it and lets the desk clear the line.
func (r *rig) inDoubt(t *testing.T, id, text string) {
	t.Helper()
	ctx := t.Context()
	r.bind.b.ActiveRun = "busy"
	if _, _, err := r.lane.Submit(ctx, "u", id, "queue", text); err != nil {
		t.Fatal(err)
	}
	r.bind.b.ActiveRun = ""
	r.bind.check = func() {
		if r.Term.Line() == text {
			r.bind.check = nil
			r.deskClears()
		}
	}
	if err := r.lane.Step(ctx); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
}

func TestPromptInDoubtComesBackWhole(t *testing.T) {
	r := newRig(t, false, nil)
	const end, secret = "the-very-end", "ghp_0123456789abcdefghijABCDEFGHIJ012345"
	// The secret lies across the 200th character.
	tail := " " + strings.Repeat("words ", 300) + end
	r.inDoubt(t, "x", strings.Repeat("w", 180)+" "+secret+tail)
	got := r.notice(t, uncertainText)
	if !strings.HasSuffix(got, tail) || strings.Contains(got, secret[:12]) {
		t.Fatalf("%d characters came back: %.260q", len(got), got)
	}
}

// Another prompt behind one in doubt is told of that one, not of itself.
func TestPromptBehindOneInDoubtIsToldSo(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.inDoubt(t, "x", "mine")
	s := r.serveLane(t)
	for _, mode := range []string{"now", "queue"} {
		_, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: mode, Text: "another"})
		var told *harness.FallbackError
		if !errors.As(err, &told) || told.Detail != earlierText {
			t.Fatal(mode, err)
		}
		got, err := s.Command(ctx, "u", "ws-"+mode, store.Send{ConversationID: "chat", Generation: "g", Mode: mode, Content: &store.Content{Text: "another"}})
		if err != nil || got.State != "refused" || got.Reason != earlierText {
			t.Fatal(mode, got, err)
		}
	}
	if len(r.Term.Pasted()) != 1 {
		t.Fatal(r.Term.Pasted())
	}
}

// serveLane gives workspace commands to the rig's own lane.
func (r *rig) serveLane(t *testing.T) *Service {
	t.Helper()
	f := &testRoster{}
	f.set(r.bind.b)
	s := Start(t.Context(), r.db, r.Engine, f, f)
	t.Cleanup(s.Close)
	_, cancel := context.WithCancel(t.Context())
	s.mu.Lock()
	s.lanes["chat"] = &entry{Ready: f.Online()[0], cancel: cancel, since: time.Now(), lane: r.lane}
	s.mu.Unlock()
	return s
}

// The person sends a prompt again the moment the store calls it in doubt.
// It is the same message and a new attempt: the first one's end must not
// take it away.
func TestSentAgainTheMomentItIsInDoubt(t *testing.T) {
	ctx := t.Context()
	c := new(cut)
	r := newRig(t, false, c.wrap)
	s := r.serveLane(t)
	message := ""
	c.recorded = func(outcome store.Outcome) {
		if outcome != store.Ambiguous {
			return
		}
		c.recorded = nil
		select {
		case <-r.lane.wake:
		default:
		}
		prior, err := r.db.ReadReceipt(ctx, "x")
		if err != nil {
			t.Error(err)
			return
		}
		again, err := s.Command(ctx, "u", "again", store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: "x", ReceiptRev: prior.Rev, Decision: "send_again"})
		if err != nil || again.State != "accepted" {
			t.Error(again, err)
			return
		}
		message = again.MessageID
		<-r.lane.wake // the service tried it, and this lane is still writing
	}
	r.inDoubt(t, "x", "mine")
	if message == "" {
		t.Fatal("never sent again")
	}
	shown := false
	for _, it := range r.Read().Items {
		if it.ID == message && it.User != nil {
			shown = it.User.Queued && !it.User.Withdrawn
		}
	}
	if p := r.lane.lookup(message); p == nil || p.command != "again" || !shown {
		t.Fatal("the second attempt was taken away", p, shown)
	}
	// It goes once. Both attempts began at the same place in the record, so
	// that one line cannot say which of them it was.
	if err := r.lane.Step(ctx); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	r.wantReceipt(t, "again", "uncertain", "possible_duplicate")
	if !slices.Equal(r.Term.Submitted(), []string{"mine"}) || r.enters() != 1 {
		t.Fatal(r.Term.Log())
	}
}

// The turn was read, though the chat shows no start of it, or no longer
// holds the prompt.
func TestReadTurnCountsWithoutItsItems(t *testing.T) {
	for name, turn := range map[string]sessiongen.Turn{"refused by the provider": {Error: true}, "dropped from a small log": {Tools: 6, Say: 14}} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := openCodeRigOf(t, new(cut), 6)
			r.lane.patience = 5 * time.Second
			reply := r.Term.OnSubmit
			r.Term.OnSubmit = func(text string) {
				turn.Prompt = text
				if err := r.log.Append(turn); err != nil {
					t.Error(err)
				}
			}
			if _, _, err := r.lane.Submit(ctx, "u", "one", "now", "first"); err != nil {
				t.Fatal(err)
			}
			r.waitStatus(t, "one", "applied")
			end := func() bool {
				for _, it := range r.Read().Items {
					if turn.Error && it.Notice != nil && it.Notice.Reason != "" || !turn.Error && it.ID == r.log.Truth.Last {
						return true
					}
				}
				return false
			}
			for until := time.Now().Add(20 * time.Second); !end(); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(until) {
					t.Fatal("the end of the first turn never showed")
				}
			}
			r.Term.OnSubmit = reply
			r.bind.b.ActiveRun = "busy"
			if _, _, err := r.lane.Submit(ctx, "u", "two", "queue", "second"); err != nil {
				t.Fatal(err)
			}
			r.bind.b.ActiveRun = ""
			if err := r.lane.Step(ctx); err != nil {
				t.Fatal(err)
			}
			r.waitStatus(t, "two", "applied")
			if !slices.Equal(r.Term.Submitted(), []string{"first", "second"}) {
				t.Fatal(r.Term.Submitted())
			}
		})
	}
}

// What ran in the conversation the agent left holds nothing in the next.
func TestHoldEndsWithItsConversation(t *testing.T) {
	ctx := t.Context()
	r := openCodeRig(t, new(cut))
	if _, _, err := r.lane.Submit(ctx, "u", "one", "now", "first"); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "one", "applied")
	old := r.bind.b.Native
	if err := r.log.Append(sessiongen.Turn{New: true, Prompt: "typed in a new chat", Say: 5}); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(20 * time.Second); r.bind.b.Native == old; time.Sleep(10 * time.Millisecond) {
		if end, err := r.Engine.SourceEnd(ctx, r.ID); err == nil {
			r.bind.b.Native = end.Conversation
		}
		if time.Now().After(until) {
			t.Fatal("the chat never moved")
		}
	}
	r.waitSeen(t, "typed in a new chat")
	r.waitWork(t, false)
	r.lane.Handback()
	lane, err := Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
	if err != nil {
		t.Fatal(err)
	}
	defer lane.Handback()
	if rec, _, err := lane.Submit(ctx, "u", "two", "queue", "second"); err != nil {
		t.Fatal(rec, err)
	}
	r.waitStatus(t, "two", "applied")
}

// A look begun in the old conversation can finish late.
func TestLateProofOfAnotherConversationKeepsTheHold(t *testing.T) {
	r := newRig(t, false, nil)
	r.holdRecords(t, `"first"`)
	queueTwo(t, r)
	r.wantHeld(t)
	r.lane.target.Proved(source.PromptIntake{ID: "x", Native: "another", Position: 1, Identity: "another"})
	r.wantHeld(t)
}
