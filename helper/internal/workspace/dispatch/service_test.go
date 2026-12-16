package dispatch

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type testRoster struct {
	mu      sync.Mutex
	row     Binding
	changed chan struct{}
}

func (f *testRoster) set(b Binding) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.row = b
	if f.changed != nil {
		close(f.changed)
	}
	f.changed = make(chan struct{})
}
func (f *testRoster) Bind(ctx context.Context, id string) (Binding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.row.ConversationID != id {
		return Binding{}, ErrUnavailable
	}
	return f.row, nil
}
func (f *testRoster) Writer(Ready, *Writer) func() { return func() {} }
func (f *testRoster) Online() []Ready {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.row
	if b.ConversationID == "" {
		return nil
	}
	return []Ready{{ConversationID: b.ConversationID, SessionID: b.SessionID, Generation: b.Generation, Agent: b.Agent}}
}
func (f *testRoster) Changed() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changed
}

func serveRig(t *testing.T) (*rig, *testRoster, *Service) {
	t.Helper()
	r := newRig(t, false, nil)
	r.lane.Handback()
	f := &testRoster{}
	f.set(Binding{})
	s := Start(t.Context(), r.db, r.Engine, f, f)
	t.Cleanup(s.Close)
	return r, f, s
}

func waitForLane(t *testing.T, s *Service, id string) *Lane {
	t.Helper()
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if l := s.lookup(id); l != nil && l.current() {
			return l
		}
	}
	t.Fatalf("lane for %s never started", id)
	return nil
}

func TestServiceRetiresSessions(t *testing.T) {
	r, f, s := serveRig(t)
	for i := range 100 {
		id := "s_aaaaaaaa" + string('a'+rune(i/20)) + string('a'+rune(i%20))
		info := session.Session{ID: id, Managed: true, Agent: "pi", Name: "test", Cwd: r.Opt.Cwd, Status: "running", Command: []string{"pi"}}
		r.Engine.Observe(wire.Event{Kind: wire.EventSession, SessionID: &id, Payload: wire.SessionEvent{Session: info}})
		if _, err := r.Engine.Describe(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		b := r.bind.b
		b.SessionID, b.ConversationID = id, "chat-"+id
		f.set(b)
		l := waitForLane(t, s, b.ConversationID)
		f.set(Binding{})
		select {
		case <-l.closed:
		case <-time.After(3 * time.Second):
			t.Fatal("lane survived removal", id)
		}
		if l.current() || s.lookup(b.ConversationID) != nil {
			t.Fatal("stale writer", id)
		}
		r.Engine.Forget(id)
	}
	s.Close()
	if len(s.lanes) != 0 {
		t.Fatal("sessions still held")
	}
}

func TestServiceAfterHandback(t *testing.T) {
	r, f, s := serveRig(t)
	f.set(r.bind.b)
	l := waitForLane(t, s, "chat")
	l.Handback()
	next := waitForLane(t, s, "chat")
	if next == l {
		t.Fatal("stale target reused")
	}
	ctx := t.Context()
	send := store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "from workspace"}}
	first, err := s.Command(ctx, "owner", "one", send)
	if err != nil || first.State != "accepted" {
		t.Fatal(first.State, err)
	}
	r.waitStatus(t, "one", "applied")
	f.set(Binding{})
	select {
	case <-next.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("missing handback")
	}
	replay, err := s.Command(ctx, "owner", "one", send)
	if err != nil || replay.State != "applied" {
		t.Fatal(replay.State, err)
	}
	send.Content.Text = "changed"
	if _, err = s.Command(ctx, "owner", "one", send); !errors.Is(err, store.ErrCommandReused) {
		t.Fatal(err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"from workspace"}) {
		t.Fatal("replayed prompt")
	}
}

func TestServiceRefusesUnsupportedWork(t *testing.T) {
	r, f, s := serveRig(t)
	f.set(r.bind.b)
	waitForLane(t, s, "chat")
	ctx := t.Context()
	for id, in := range map[string]store.Intent{
		"attachment": store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "hi", AttachmentIDs: []string{"image"}}},
		"control":    store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "bad\x00text"}},
		"generation": store.Send{ConversationID: "chat", Generation: "old", Mode: "now", Content: &store.Content{Text: "old"}},
		"answer":     store.Answer{ConversationID: "chat", Generation: "g", RunID: "r", RequestID: "q", RequestRev: "1", ChoiceID: "no"},
		"start":      store.Start{ProjectID: "p", Agent: "pi", Route: "terminal"},
	} {
		res, err := s.Command(ctx, "owner", id, in)
		if err != nil || res.State != "refused" || res.Reason == "" {
			t.Fatal(id, res.State, err)
		}
	}
	if work, err := r.db.PendingPrompts(ctx, "chat"); err != nil || len(work) > 0 {
		t.Fatal("unexpected work", err)
	}
	if _, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Text: "phone", Mode: "now"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"phone"}) {
		t.Fatal("legacy input lost")
	}
}

func (s *Service) lookup(id string) *Lane {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.lanes[id]; x != nil && !s.stopped {
		return x.lane
	}
	return nil
}

func TestServiceResolvesUncertainPrompt(t *testing.T) {
	for _, decision := range []string{"arrived", "send_again"} {
		t.Run(decision, func(t *testing.T) {
			r, f, s := serveRig(t)
			ctx := t.Context()
			// The prior helper got as far as Claim. No evidence reader may
			// replay it on its own.
			original, w, err := r.db.Admit(ctx, "owner", "original", store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "again"}}, store.Admission{})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := r.db.Claim(ctx, store.ClaimRequest{EffectID: w.EffectID, Mark: store.Mark{Feed: "earlier", Identity: "previous"}, Correlation: "unknown", Proof: "previous"})
			if err != nil || !claim.Claimed {
				t.Fatal(err)
			}
			if err := r.db.RecordDispatch(ctx, w.EffectID, store.Ambiguous); err != nil {
				t.Fatal(err)
			}
			prior, err := r.db.ReadReceipt(ctx, original.ID)
			if err != nil || prior.State != "uncertain" {
				t.Fatal(prior.State, err)
			}
			f.set(r.bind.b)
			l := waitForLane(t, s, "chat")
			if !l.held(ctx) {
				t.Fatal("no hold before the decision")
			}
			resolve := store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: original.ID, ReceiptRev: prior.Rev, Decision: decision}
			result, err := s.Command(ctx, "owner", "choice", resolve)
			if err != nil || result.MessageID != original.MessageID {
				t.Fatal(result, err)
			}
			r.waitStatus(t, "choice", "applied")
			if l.held(ctx) {
				t.Fatal("still held after the decision")
			}
			if _, err := s.Command(ctx, "owner", "choice", resolve); err != nil {
				t.Fatal(err)
			}
			var want []string
			if decision == "send_again" {
				want = []string{"again"}
			}
			if !slices.Equal(r.Term.Submitted(), want) {
				t.Fatal("unexpected writes", r.Term.Submitted())
			}
		})
	}
}
