package terminal

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// oneOnline is the store, checked after every reading for a session with
// more than one conversation online.
type oneOnline struct {
	*store.Store
	mu    sync.Mutex
	twice []string
}

func (o *oneOnline) RecordReading(ctx context.Context, r store.Reading) error {
	if err := o.Store.RecordReading(ctx, r); err != nil {
		return err
	}
	if on, err := o.OnlineOf(ctx, "s1"); err == nil && len(on) > 1 {
		o.mu.Lock()
		o.twice = append(o.twice, on[0].ID+" "+on[1].ID)
		o.mu.Unlock()
	}
	return nil
}

func (o *oneOnline) seen() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.twice
}

// conversationsOf lists the session's conversations, superseded ones left
// out.
func conversationsOf(t *testing.T, r *rig) map[string]string {
	t.Helper()
	out := map[string]string{}
	for id, c := range read(t, r.st).convs {
		if c.SessionID == "s1" && c.SupersededBy == "" {
			out[id] = c.Availability
		}
	}
	return out
}

// The helper is killed while its chat waits on a question, and started
// again. The agent asks again before the engine has read its records, so
// what the session waits on names no chat yet: the question goes on in
// the one conversation the store has online for the session, and no
// second one is made, not even for a moment. Records that then name
// another chat, a /new while no helper ran, move it there; the session
// never has two conversations online.
func TestARestartAskedBeforeTheChatIsReadIsOneConversation(t *testing.T) {
	for name, renamed := range map[string]bool{"same chat": false, "a new chat meanwhile": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			l, items := liveTurn()
			r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
			r.session("s1", "codex", "/w", 4)
			publishCodex(r, "s1", "n", 0, items...)
			r.close()

			again := question("q2", "turn-1")
			l.set(true, engine.Waiting{Session: "s1", Requests: []engine.WaitingRequest{{ID: "q2", Item: again}}})
			r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
			defer r.close()
			spy := &oneOnline{Store: r.st}
			r.term.Attach(spy)
			r.session("s1", "codex", "/w", 4)
			ahead(r)
			first := ConversationID(host, "s1", "n")
			if got := conversationsOf(t, r); len(got) != 1 || got[first] != "online" {
				t.Fatalf("before the records are read: %v, want only %s online", got, first)
			}
			chat := "n"
			if renamed {
				chat = "n2"
			}
			l.set(true, engine.Waiting{Session: "s1", Conversation: chat, Named: true, Requests: []engine.WaitingRequest{{ID: "q2", Item: again}}})
			publishCodex(r, "s1", chat, 0, items[0], again)
			want := ConversationID(host, "s1", chat)
			got := conversationsOf(t, r)
			if got[want] != "online" || renamed && (len(got) != 2 || got[first] != "offline") || !renamed && len(got) != 1 {
				t.Fatalf("once the records are read: %v, want %s online", got, want)
			}
			if twice := spy.seen(); len(twice) > 0 {
				t.Fatalf("two conversations online at once: %v", twice)
			}
		})
	}
}

// The same with Claude's shape: the chat is named by the session first,
// then by its records, and the agent asks again through an approval the
// approval store holds, of a new id.
func TestARestartAskedByApprovalIsOneConversation(t *testing.T) {
	dir := t.TempDir()
	var asked atomic.Bool
	pending := func(string) ([]wire.Approval, bool) {
		if !asked.Load() {
			return nil, true
		}
		return []wire.Approval{{RequestID: "a2", Agent: "claude", Title: "Permission", CreatedAt: t0}}, true
	}
	l := &live{ok: true, w: engine.Waiting{Session: "s1"}}
	user := harness.Item{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}
	pub := func(r *rig, named bool, items ...harness.Item) {
		r.term.Published(engine.Published{Session: "s1", Adapter: "claude", Conversation: "n", Named: named, Mapped: true, Items: items})
		r.flush()
	}
	r := newRig(t, dir, Options{Waiting: l.waiting, Pending: pending, SourceEnd: atEnd})
	r.session("s1", "claude", "/w", 4)
	pub(r, false)
	pub(r, true, user)
	r.close()

	asked.Store(true)
	r = newRig(t, dir, Options{Waiting: l.waiting, Pending: pending, SourceEnd: atEnd})
	defer r.close()
	spy := &oneOnline{Store: r.st}
	r.term.Attach(spy)
	r.session("s1", "claude", "/w", 4)
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "claude", Cwd: "/w", Status: "running", Managed: true})
	r.flush()
	before := conversationsOf(t, r)
	pub(r, false)
	pub(r, true, user)
	after := conversationsOf(t, r)
	if twice := spy.seen(); len(twice) > 0 || len(before) != 1 || len(after) != 1 {
		t.Fatalf("two conversations online at once %v; before the records %v, after %v", twice, before, after)
	}
}

// After a restart the chat is not named yet while what the agent waits on
// changes: the question asked again, then the next one, then none. The
// one conversation shows, after each read, exactly what the agent waits
// on, and still once the records name the chat.
func TestAQuestionChangedBeforeTheChatIsNamed(t *testing.T) {
	dir := t.TempDir()
	l, items := liveTurn()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	r.close()

	// A request no longer waited on is closed after a short grace.
	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, CloseGrace: time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	waits := func(step string, named bool, ids ...string) {
		t.Helper()
		w := engine.Waiting{Session: "s1"}
		if named {
			w.Conversation, w.Named = "n", true
		}
		for _, id := range ids {
			w.Requests = append(w.Requests, engine.WaitingRequest{ID: id, Item: question(id, "turn-1")})
		}
		l.set(true, w)
		var got []string
		for range 3 {
			if named {
				publishCodex(r, "s1", "n", 0)
			} else {
				ahead(r)
			}
			time.Sleep(5 * time.Millisecond)
			open, err := r.st.OpenRequests(t.Context(), "s1")
			if err != nil {
				t.Fatal(err)
			}
			got = got[:0]
			for _, o := range open {
				got = append(got, o.Native)
			}
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("%s: the record has %v open, the agent waits on %v", step, got, ids)
		}
		if n := len(conversationsOf(t, r)); n != 1 {
			t.Fatalf("%s: %d conversations", step, n)
		}
	}
	waits("asked again", false, "q2")
	waits("the next question", false, "q3")
	waits("none", false)
	waits("named", true)
}
