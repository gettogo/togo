package terminal

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// hubPub hands the approval store's events to the Terminal, as the hub does.
type hubPub struct{ term func() *Terminal }

func (p hubPub) Publish(kind string, id *string, payload any) {
	if t := p.term(); t != nil {
		t.Observe(wire.Event{Kind: kind, SessionID: id, Payload: payload})
	}
}

// noPane is a tmux with no panes: the approval store finds no screen.
type noPane struct{}

func (noPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (noPane) CapturePane(context.Context, string) (string, error)      { return "", nil }
func (noPane) SendKeys(context.Context, string, bool, ...string) error  { return nil }
func (noPane) PasteText(context.Context, string, string) error          { return nil }

// What the approval store holds as pending is in the record, also when
// the engine made no item for it (a session it does not serve) and when
// nothing to choose is known: then it can only be answered in the
// terminal, and the record says so.
func TestPendingApprovalsWithoutAnItem(t *testing.T) {
	var w *rig
	ap := approval.New(approval.Config{Tmux: noPane{}, Pub: hubPub{func() *Terminal {
		if w == nil {
			return nil
		}
		return w.term
	}}, TTL: time.Minute})
	w = newRig(t, t.TempDir(), Options{
		Pending: func(s string) ([]wire.Approval, bool) { return ap.Pending(s), true },
		Waiting: func(string) (engine.Waiting, bool) { return engine.Waiting{}, false },
	})
	defer w.close()
	w.session("s1", "shell", "/p", 10)
	id := "s1"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	with, _ := ap.OpenAsk(ctx, wire.AskParams{SessionID: &id, Title: "Allow make test", Options: []string{"Yes", "No"}, TimeoutSec: 60})
	bare, _ := ap.OpenAsk(ctx, wire.AskParams{SessionID: &id, Title: "Allow a sign-in", TimeoutSec: 60})
	var open map[string]string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		w.flush()
		open = map[string]string{}
		for _, q := range read(t, w.st).requests {
			open[q.Question] = q.Choices[0].ID
		}
		if len(open) == 2 {
			break
		}
	}
	if len(open) != 2 || open["Allow a sign-in"] != terminalChoice {
		t.Fatalf("open %v", open)
	}
	b, err := w.term.Bind(context.Background(), ConversationID(host, "s1", ""))
	if err != nil || !strings.Contains(b.Unanswerable[bare.RequestID], "terminal") || b.Unanswerable[with.RequestID] != "" {
		t.Fatalf("binding %+v %v", b, err)
	}
	ap.ClosePhone(with.RequestID)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if len(openIn(read(t, w.st))) == 1 {
			return
		}
		w.flush()
	}
	t.Fatalf("still open: %d", len(openIn(read(t, w.st))))
}

// The note that the agent shows a dialog only the terminal can answer is
// a message in the record.
func TestDialogNoticeIsRecorded(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/p", 10)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c", Named: true, Mapped: true,
		Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c", Named: true, Notice: true,
		Items: []harness.Item{{ID: "dialog-1", Kind: harness.KindNotice, At: t0, Notice: &harness.NoticeBody{Level: "warning",
			Code: harness.NoticeFallback, Text: "Pi shows a dialog: answer it in the terminal."}}}})
	r.flush()
	ms := read(t, r.st).messages[ConversationID(host, "s1", "c")]
	if len(ms) != 2 || ms[1].Item == nil || ms[1].Item.Notice == nil {
		t.Fatalf("%d messages", len(ms))
	}
}

// An approval that opens and closes before anyone reads it as pending is
// still in the record, once, ended as it ended.
func TestShortLivedApprovalIsRecorded(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{Waiting: func(string) (engine.Waiting, bool) {
		return engine.Waiting{Session: "s1", Conversation: "c", Named: true}, true
	}})
	defer r.close()
	r.session("s1", "claude", "/p", 10)
	id := "s1"
	a := wire.Approval{RequestID: "r1", SessionID: &id, Title: "Allow it", Options: []wire.Option{{N: 1, Label: "Yes"}}}
	r.term.Observe(wire.Event{Kind: wire.EventApprovalOpen, SessionID: &id, Payload: wire.ApprovalOpenEvent{Approval: a}})
	r.term.Published(engine.Published{Session: "s1", Adapter: "claude", Conversation: "c", Named: true, Approvals: true,
		Items: []harness.Item{{ID: "approval-r1", TurnID: "t1", Kind: harness.KindApproval, At: t0,
			Approval: &harness.ApprovalBody{RequestID: "r1", Resolved: wire.ResolutionExpired}}}})
	r.flush()
	ms := read(t, r.st).messages[ConversationID(host, "s1", "c")]
	if len(ms) != 1 || ms[0].RequestID == "" {
		t.Fatalf("%d messages for a short-lived approval", len(ms))
	}
}
