package dispatch

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// unprovenSend sends "one" to an agent that takes it and has yet to write it
// down. The returned call writes it down with its reply, as the agent does.
func unprovenSend(t *testing.T) (*rig, *flakyRoster, *Service, *Lane, func()) {
	t.Helper()
	r, f, s, l := waitRig(t)
	write := r.Term.OnSubmit
	r.Term.OnSubmit = nil
	sendNow(t, s, "one", "one")
	for end := time.Now().Add(5 * time.Second); len(r.Term.Submitted()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the first send was not typed")
		}
	}
	return r, f, s, l, func() {
		r.Term.OnSubmit = write
		write("one")
	}
}

// second sends "two" now through one of the two ways in and says whether
// it was refused as busy.
func second(t *testing.T, s *Service, l *Lane, way string) (refused bool) {
	t.Helper()
	if way == "phone" {
		_, _, err := l.Submit(t.Context(), "owner", "two", "now", "two")
		if err != nil && !errors.Is(err, harness.ErrBusy) {
			t.Fatal(err)
		}
		return err != nil
	}
	send := store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "two"}}
	got, err := s.Command(t.Context(), "owner", "two", send)
	if err != nil || got.State == "refused" && got.Reason != busy && got.Reason != "busy" {
		t.Fatal(got, err)
	}
	return got.State == "refused"
}

// The reply is written and over while the reader is in the longest pause
// between two looks. A prompt sent at that moment goes, by either way in,
// and only once the first is proved.
func TestNowSendRightAfterAReplyGoesWhileTheReaderPauses(t *testing.T) {
	for _, way := range []string{"phone", "workspace"} {
		t.Run(way, func(t *testing.T) {
			r, _, s, l, write := unprovenSend(t)
			time.Sleep(2 * time.Second) // Past the short pauses.
			write()
			if second(t, s, l, way) {
				t.Fatal("refused after the reply ended")
			}
			if got, err := r.db.ReadReceipt(t.Context(), "one"); err != nil || got.State != "applied" {
				t.Error("let go before the first was proved", got, err)
			}
			r.waitStatus(t, "two", "applied")
			if got := r.Term.Submitted(); !slices.Equal(got, []string{"one", "two"}) {
				t.Fatal(got)
			}
		})
	}
}

// What the gate is for: with the first prompt still in the lane, a send is
// refused while a turn runs, while a question is open, while neither can
// be told, and when the agent did anything during the wait. The prompt
// before it being proved in the same moment does not change that.
func TestNowSendIsStillRefusedWhileTheLaneSettles(t *testing.T) {
	run := func(b *Binding) { b.ActiveRun = "turn"; b.Events++ }
	ask := func(b *Binding) { b.OpenRequests = []string{"question"}; b.Events++ }
	for _, c := range []struct {
		name   string
		during bool
		change func(*Binding)
	}{
		{"turn running", false, run},
		{"question open", false, ask},
		{"waits unknown", false, func(b *Binding) { b.Unsure = true }},
		{"turn begins", true, run},
		{"question opens", true, ask},
		{"turn came and went", true, func(b *Binding) { b.Events += 2 }},
		{"agent relaunched", true, func(b *Binding) { b.Incarnation.PID++ }},
	} {
		for _, way := range []string{"phone", "workspace"} {
			t.Run(c.name+"/"+way, func(t *testing.T) {
				r, f, s, l, write := unprovenSend(t)
				b := r.bind.b
				c.change(&b)
				if c.during {
					time.AfterFunc(300*time.Millisecond, func() { f.set(b); write() })
				} else {
					f.set(b)
					write()
				}
				began := time.Now()
				switch way {
				case "phone":
					if _, _, err := l.Submit(t.Context(), "owner", "two", "now", "two"); err == nil {
						t.Error("accepted")
					}
				default:
					send := store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "two"}}
					if got, err := s.Command(t.Context(), "owner", "two", send); err != nil || got.State != "refused" {
						t.Error("accepted", got, err)
					}
				}
				if took := time.Since(began); !c.during && took > time.Second {
					t.Error("a settled no took", took)
				}
				time.Sleep(700 * time.Millisecond)
				if got := r.Term.Submitted(); !slices.Equal(got, []string{"one"}) {
					t.Fatal("typed", got)
				}
			})
		}
	}
}

// An idle agent that never wrote the first prompt down: nobody knows
// whether it has it, so the second is refused once the wait is over. The
// same holds when the first is already marked uncertain.
func TestNowSendIsRefusedWhileTheOneBeforeIsUnresolved(t *testing.T) {
	for _, way := range []string{"phone", "workspace"} {
		t.Run(way, func(t *testing.T) {
			r, _, s, l, write := unprovenSend(t)
			began := time.Now()
			if !second(t, s, l, way) {
				t.Error("accepted over an unproved send")
			}
			if took := time.Since(began); took > settlePatience+time.Second {
				t.Error("refused only after", took)
			}
			if got := r.Term.Submitted(); !slices.Equal(got, []string{"one"}) {
				t.Fatal(got)
			}
			write()
			r.waitStatus(t, "one", "applied")
		})
	}
	t.Run("uncertain", func(t *testing.T) {
		r := newRig(t, false, func(l Ledger) Ledger { return &lostPosition{Ledger: l} })
		if _, _, err := r.lane.Submit(t.Context(), "owner", "one", "now", "one"); !errors.Is(err, ErrUncertain) {
			t.Fatal(err)
		}
		if _, _, err := r.lane.Submit(t.Context(), "owner", "two", "now", "two"); !errors.Is(err, ErrUncertain) {
			t.Error("sent over an uncertain one", err)
		}
		if got := r.Term.Submitted(); !slices.Equal(got, []string{"one"}) {
			t.Fatal(got)
		}
	})
}

// The binding is a few entries behind an agent that just finished: it
// still shows the turn, incomplete. The send waits for a complete look
// and goes only if that look shows the agent idle.
func TestNowSendWaitsForTheEndOfATurnStillToBeRead(t *testing.T) {
	for _, ends := range []bool{true, false} {
		for _, way := range []string{"phone", "workspace"} {
			t.Run(map[bool]string{true: "ended/", false: "running/"}[ends]+way, func(t *testing.T) {
				r, f, s, l := waitRig(t)
				late := r.bind.b
				late.Identity, late.ActiveRun, late.Complete, late.Passing = "agent", "turn", false, true
				f.set(late)
				read := r.bind.b
				read.Identity = "agent"
				if !ends {
					read.ActiveRun = "turn"
				}
				time.AfterFunc(200*time.Millisecond, func() { f.set(read) })
				if refused := second(t, s, l, way); refused == ends {
					t.Fatal("refused", refused)
				}
				if ends {
					r.waitStatus(t, "two", "applied")
				} else if got := r.Term.Submitted(); len(got) != 0 {
					t.Fatal("typed into a turn", got)
				}
			})
		}
	}
}

// The helper restarts with the first prompt entered and not proved, or
// proved with the lane yet to let go of it. The reply can also end after
// the restart, while the new lane's reader pauses.
func TestNowSendAfterARestartInTheGap(t *testing.T) {
	for _, at := range []string{"proved", "reply after", "unproved"} {
		t.Run(at, func(t *testing.T) {
			proved := at == "proved"
			r, f, s, _, write := unprovenSend(t)
			if proved {
				write()
				r.waitStatus(t, "one", "applied")
			}
			s.Close()
			s = Start(t.Context(), r.db, r.Engine, f, f)
			t.Cleanup(s.Close)
			l := waitForLane(t, s, "chat")
			if at == "reply after" {
				time.Sleep(2 * time.Second)
				write()
				proved = true
			}
			if refused := second(t, s, l, "workspace"); refused == proved {
				t.Error("refused", refused)
			}
			if !proved {
				if got := r.Term.Submitted(); !slices.Equal(got, []string{"one"}) {
					t.Fatal(got)
				}
				write()
				r.waitStatus(t, "one", "applied")
			}
		})
	}
}
