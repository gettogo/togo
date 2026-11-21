package push

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// askBase is the store's clock; askAdvance moves it on, in seconds, so a
// renewal's expiry differs from the first. Tests using it do not run in
// parallel.
var (
	askBase    = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	askAdvance atomic.Int64
	askLast    atomic.Pointer[Message]
)

type askTmux struct{}

func (askTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (askTmux) CapturePane(context.Context, string) (string, error)      { return "", nil }
func (askTmux) SendKeys(context.Context, string, bool, ...string) error  { return nil }
func (askTmux) PasteText(context.Context, string, string) error          { return nil }

type askPub struct{ opens atomic.Int32 }

func (p *askPub) Publish(kind string, _ *string, _ any) {
	if kind == wire.EventApprovalOpen {
		p.opens.Add(1)
	}
}

// askReminders wires a real approvals store (short lifetime, real timers)
// to a Reminders on a manual clock, for an ask the engine offered for an
// agent's question that stays open until open is cleared. The store counts
// lifetimes; the reminder's delay is counted in them, so "10 minutes" is
// one lifetime and "30 minutes" is three.
func askReminders(t *testing.T) (st *approval.Store, pub *askPub, rem *Reminders, id string, open *atomic.Bool, sent *atomic.Int32, timers *[]func()) {
	t.Helper()
	pub = &askPub{}
	st = approval.New(approval.Config{Tmux: askTmux{}, Pub: pub, TTL: 40 * time.Millisecond,
		Clock: func() time.Time { return askBase.Add(time.Duration(askAdvance.Load()) * time.Second) }})
	askAdvance.Store(0)
	sid := "s_abcdefghij"
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{SessionID: &sid, Title: "Which color?", Options: []string{"Red", "Blue"}})
	id = a.RequestID
	open, sent, timers = &atomic.Bool{}, &atomic.Int32{}, new([]func())
	open.Store(true)
	st.KeepOpen(id, open.Load)
	rem = &Reminders{
		After: func() time.Duration { return 10 * time.Minute },
		Pending: func(r string) bool {
			for _, p := range st.Pending("") {
				if p.RequestID == r {
					return true
				}
			}
			return false
		},
		Expiry: func(r string) (time.Time, bool) {
			for _, p := range st.Pending("") {
				if p.RequestID == r && p.ExpiresAt != nil {
					return *p.ExpiresAt, true
				}
			}
			return time.Time{}, false
		},
		Deliver: func(_ context.Context, m Message) { askLast.Store(&m); sent.Add(1) },
		AfterFunc: func(_ time.Duration, fn func()) func() bool {
			*timers = append(*timers, fn)
			return func() bool { return true }
		},
	}
	rem.Schedule(Message{Plaintext: wire.PushPlaintext{Kind: wire.PushNeedsYou, RequestID: id, SessionID: &sid}})
	return
}

func waitOpens(t *testing.T, pub *askPub, n int32) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); pub.opens.Load() < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the ask was announced %d times, want %d", pub.opens.Load(), n)
		}
	}
}

// A question that still waits is reminded about at 10 and at 30 minutes,
// though the ask the push carries outlives its own lifetime of 10 minutes
// to get there. The reminder timer is armed after the ask's lifetime
// timer, so it runs just after the lifetime ends: it must find the ask
// pending.
func TestReminderFiresForAnAgentQuestionPastItsLifetime(t *testing.T) {
	for name, lifetimes := range map[string]int32{"10 minutes": 2, "30 minutes": 4} {
		t.Run(name, func(t *testing.T) {
			_, pub, _, _, _, sent, timers := askReminders(t)
			// The lifetimes the delay spans have ended, the last of them just now.
			waitOpens(t, pub, lifetimes)
			if len(*timers) != 1 {
				t.Fatalf("armed %d reminders", len(*timers))
			}
			(*timers)[0]()
			if sent.Load() != 1 {
				t.Fatalf("%d reminders delivered after %s, want 1", sent.Load(), name)
			}
		})
	}
}

// Once the question was answered no reminder is sent.
func TestNoReminderOnceTheQuestionWasAnswered(t *testing.T) {
	st, pub, _, id, _, sent, timers := askReminders(t)
	waitOpens(t, pub, 3)
	st.CloseDesk(id)
	(*timers)[0]()
	if sent.Load() != 0 {
		t.Fatalf("%d reminders delivered for an answered question", sent.Load())
	}
}

// A question no longer open lets its ask expire, and no reminder follows.
func TestNoReminderOnceTheQuestionIsNoLongerOpen(t *testing.T) {
	st, pub, _, id, open, sent, timers := askReminders(t)
	waitOpens(t, pub, 2)
	open.Store(false)
	for deadline := time.Now().Add(30 * time.Second); len(st.Pending("")) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the ask %s never expired", id)
		}
	}
	(*timers)[0]()
	if sent.Load() != 0 {
		t.Fatalf("%d reminders delivered for a closed ask", sent.Load())
	}
}

// The reminder carries the request's current expiry. The push that opened
// it carried the first one, long past by the time of the reminder.
func TestReminderCarriesTheRenewedExpiryOfAnAsk(t *testing.T) {
	_, pub, _, _, _, sent, timers := askReminders(t)
	first := askBase.Unix()
	askAdvance.Store(600) // the first lifetime ends: the renewal stamps this clock
	waitOpens(t, pub, 2)
	(*timers)[0]()
	m := askLast.Load()
	if sent.Load() != 1 || m == nil {
		t.Fatalf("%d reminders delivered", sent.Load())
	}
	if want := first + 600; m.Plaintext.Expires != want {
		t.Fatalf("the reminder expires at %d, want the renewed %d", m.Plaintext.Expires, want)
	}
}

// A renewed screen or hook approval is the same to a reminder: whatever
// the approvals report as its expiry now goes out, and nothing reported
// keeps the time of the first push.
func TestReminderCarriesTheRenewedExpiryOfAnApproval(t *testing.T) {
	for name, tc := range map[string]struct {
		now  func() (time.Time, bool)
		want int64
	}{
		"renewed":   {func() (time.Time, bool) { return time.Unix(1793707200+1200, 0), true }, 1793707200 + 1200},
		"not known": {func() (time.Time, bool) { return time.Time{}, false }, 1793707200 + 600},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRemindEnv(t)
			r.rem.Expiry = func(string) (time.Time, bool) { return tc.now() }
			ev := approvalOpen("r_abcdefghij")
			exp := time.Unix(1793707200+600, 0)
			open := ev.Payload.(wire.ApprovalOpenEvent)
			open.Approval.ExpiresAt = &exp
			ev.Payload = open
			r.handle(ev)
			r.fire()
			got := r.relay.received()
			if len(got) != 2 {
				t.Fatalf("relay got %d", len(got))
			}
			first, rem := r.open(t, got[0].Ciphertext, r.phones[0].id), r.open(t, got[1].Ciphertext, r.phones[0].id)
			if first.Expires != 1793707200+600 || rem.Expires != tc.want {
				t.Fatalf("first expires %d, reminder %d, want %d", first.Expires, rem.Expires, tc.want)
			}
		})
	}
}
