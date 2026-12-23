package dispatch

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// phoneSend sends as the phone does and returns the words it is told.
func (r *rig) phoneSend(t *testing.T, text string) (told string) {
	t.Helper()
	_, err := r.Engine.Send(t.Context(), harness.SendRequest{Session: r.ID, Mode: "queue", Text: text})
	if err == nil {
		return ""
	}
	var words *harness.FallbackError
	if !errors.As(err, &words) {
		t.Fatal("no words for the phone:", err)
	}
	return words.Detail
}

// phoneGoes keeps sending until the prompt goes. Until then it is told why.
func (r *rig) phoneGoes(t *testing.T, text, why string, within time.Duration) {
	t.Helper()
	began := time.Now()
	for {
		told := r.phoneSend(t, text)
		if told == "" {
			t.Logf("taken after %v", time.Since(began).Round(100*time.Millisecond))
			break
		}
		if told != why {
			t.Fatalf("told %q", told)
		}
		if time.Since(began) > within {
			t.Fatal("still held back after", within)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Taken into the queue, it goes at the next look, as the lane's own
	// drain does.
	for !slices.Contains(r.Term.Submitted(), text) {
		if err := r.lane.Step(t.Context()); err != nil && !errors.Is(err, harness.ErrBusy) || time.Since(began) > within+5*time.Second {
			t.Fatal("taken and never typed", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// The desk changes the text before Enter, so no record may ever match it.
// Nobody touches the workspace: a later prompt from the phone goes all the
// same, and the one in doubt is never sent again by itself.
func TestDoubtEndsWithoutADecision(t *testing.T) {
	for _, c := range []string{"edited and sent", "deleted", "deleted before the first turn", "left there", "handed back"} {
		t.Run(c, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, c == "deleted before the first turn", nil)
			const quiet = 600 * time.Millisecond
			r.lane.quiet = quiet
			r.bind.check = func() {
				if r.Term.Line() != "mine" {
					return
				}
				r.bind.check = nil
				if strings.HasPrefix(c, "deleted") || c == "handed back" {
					r.deskClears()
				} else if err := r.Term.TypeKeys(ctx, r.ID, " and more"); err != nil {
					t.Error(err)
				}
			}
			rec, _, err := r.lane.Submit(ctx, "u", "x", "now", "mine")
			if !errors.Is(err, ErrUncertain) || rec.State != "uncertain" {
				t.Fatal(rec.State, err)
			}
			r.notice(t, uncertainText)
			var want []string
			why := earlierText
			switch c {
			case "edited and sent":
				if told := r.phoneSend(t, "next"); told != engine.LeftoverText {
					t.Fatal(told)
				}
				if err := r.Term.Keys(ctx, r.ID, "Enter"); err != nil {
					t.Fatal(err)
				}
				want = append(want, "mine and more")
			case "left there":
				// However long it stays, the phone is told what to do.
				for until := time.Now().Add(4 * quiet); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
					if told := r.phoneSend(t, "next"); told != engine.LeftoverText {
						t.Fatal(told)
					}
				}
				if r.Term.Line() != "mine and more" || len(r.Term.Pasted()) != 1 {
					t.Fatal(r.Term.Log())
				}
				r.deskClears()
			case "handed back":
				// The new lane finds the doubt in the store.
				r.lane.Handback()
				lane, err := attach(ctx, true, r.Engine, r.db, r.bind, "chat", quiet)
				if err != nil {
					t.Fatal(err)
				}
				defer lane.Handback()
				r.lane = lane
			}
			r.phoneGoes(t, "next", why, 10*time.Second)
			want = append(want, "next")
			if current, err := r.db.ReadReceipt(ctx, "x"); err != nil || current != rec {
				t.Fatalf("quiet changed the receipt: %+v -> %+v, %v", rec, current, err)
			}
			r.notice(t, store.Unconfirmed)
			// The same words again are a new prompt, proven on its own.
			for until := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				rec, _, err := r.lane.Submit(ctx, "u", "same", "now", "mine")
				if err == nil && rec.State == "applied" {
					break
				}
				if err != nil && !errors.Is(err, harness.ErrBusy) || time.Now().After(until) {
					t.Fatal(rec.State, rec.Reason, err)
				}
			}
			want = append(want, "mine")
			if !slices.Equal(r.Term.Submitted(), want) {
				t.Fatal(r.Term.Submitted())
			}
		})
	}
}

// A command has no record to look for, and a lane attached later finds
// only what the store kept.
func TestDoubtOverACommandEndsAfterAHandback(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	const quiet = 600 * time.Millisecond
	r.inDoubt(t, "x", "/help")
	r.lane.Handback()
	lane, err := attach(ctx, true, r.Engine, r.db, r.bind, "chat", quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer lane.Handback()
	r.lane = lane
	r.phoneGoes(t, "next", earlierText, 10*time.Second)
}

// While the agent does anything at all the doubt stays: it may be at work
// on that very prompt.
func TestDoubtStaysWhileTheAgentIsBusy(t *testing.T) {
	r := newRig(t, false, nil)
	r.lane.quiet = 200 * time.Millisecond
	r.inDoubt(t, "x", "mine")
	r.SetHubStatus("working")
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if told := r.phoneSend(t, "next"); told != earlierText {
			t.Fatal(told)
		}
	}
	r.SetHubStatus("idle")
	r.phoneGoes(t, "next", earlierText, 10*time.Second)
}

// While the last look waits for the writer, a desk turn writes a new
// record and ends. This is a new quiet interval, not the end of the old one.
func TestDoubtChecksTheSameQuietInterval(t *testing.T) {
	r := newRig(t, false, nil)
	ctx := t.Context()
	r.inDoubt(t, "x", "mine")
	pending, err := r.db.PendingPrompts(ctx, "chat")
	if err != nil || len(pending) != 1 {
		t.Fatal(err, len(pending))
	}
	look := r.lane.readerOf(pending[0])
	if look == nil {
		t.Fatal("missing reader")
	}
	d := doubted{command: "x", effect: look.work.EffectID, reader: look}
	_, first := r.lane.quietNow(ctx, d)
	if first == "" {
		t.Fatal("not quiet")
	}
	r.Term.OnSubmit("desk")
	r.waitTurnEnd(t, "desk")
	_, last := r.lane.quietNow(ctx, d)
	if last == "" || first == last {
		t.Fatal("expected a new quiet state", first, last)
	}
	if r.lane.giveUpDoubt(d, first) || !r.lane.held(ctx) {
		t.Fatal("released on the old quiet interval")
	}
	if !r.lane.giveUpDoubt(d, last) || r.lane.held(ctx) {
		t.Fatal("still held after the new quiet interval")
	}
}

// An old reader saw the first receipt still unresolved, but by the time
// it finishes looking, the user has already asked for another attempt.
func TestLateDoubtDoesNotWithdrawARetry(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	s := r.serveLane(t)
	r.inDoubt(t, "x", "mine")
	r.lane.writing.Lock()
	defer r.lane.writing.Unlock()
	pending, err := r.db.PendingPrompts(ctx, "chat")
	if err != nil || len(pending) != 1 {
		t.Fatal(err, len(pending))
	}
	look := r.lane.readerOf(pending[0])
	if look == nil {
		t.Fatal("missing reader")
	}
	prior, err := r.db.ReadReceipt(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Command(ctx, "u", "again", store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: "x", ReceiptRev: prior.Rev, Decision: "send_again"})
	if err != nil || again.State != "accepted" || r.lane.held(ctx) {
		t.Fatal(again, err)
	}
	_, _ = r.lane.doubt(ctx, *look, true)
	if p := r.lane.lookup(again.MessageID); p == nil || p.command != "again" {
		t.Fatal("the old reader withdrew the new attempt")
	}
}
