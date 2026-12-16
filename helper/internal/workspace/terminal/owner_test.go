package terminal

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

// A conversation taken up in another terminal belongs to that terminal's
// session: the record and the binding name it, not the one it left.
func TestAConversationResumedElsewhereMovesWithIt(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	id := ConversationID(host, "s1", "n")
	r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
	r.flush()
	if read(t, r.st).convs[id].Availability != "ended" {
		t.Fatal("the first terminal's agent did not end")
	}
	r.session("s2", "codex", "/w", 5)
	publishCodex(r, "s2", "n", 0, question("q", "turn"))
	c := read(t, r.st).convs[id]
	b, _ := r.term.Bind(t.Context(), id)
	if b.SessionID != "s2" || c.SessionID != "s2" || b.Incarnation.PID != 5 {
		t.Fatalf("record names session %s, binding %s with pid %d", c.SessionID, b.SessionID, b.Incarnation.PID)
	}
}

// After a restart that found the first conversation by its name, a new
// chat not named yet is a conversation of its own.
func TestANewChatAfterARestartIsNotTheFirstOne(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "", 0)
	publishCodex(r, "s1", "first", 0)
	r.close()
	r = newRig(t, dir, Options{})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "first", 0)
	publishCodex(r, "s1", "", 1, question("q", "turn"))
	if st := read(t, r.st); len(st.convs) != 2 {
		t.Fatalf("%d conversations, want the first and the new chat", len(st.convs))
	}
}

// A chat named late with a name an older conversation has keeps its
// open question, under the same id, in that older conversation, and the
// provisional one points there.
func TestALateNameAlreadyTakenKeepsTheOpenQuestion(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	old := ConversationID(host, "s1", "n")
	r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
	r.flush()
	r.close()
	l := &live{}
	q := question("q", "turn")
	l.set(true, engine.Waiting{Session: "s2", Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	r = newRig(t, dir, Options{Waiting: l.waiting})
	defer r.close()
	r.session("s2", "codex", "/w", 5)
	publishCodex(r, "s2", "", 0, q)
	first := openIn(read(t, r.st))
	if len(first) != 1 {
		t.Fatalf("open %v", first)
	}
	l.set(true, engine.Waiting{Session: "s2", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	publishCodex(r, "s2", "n", 0, q)
	now := openIn(read(t, r.st))
	into, err := r.st.Current(t.Context(), ConversationID(host, "s2", ""))
	if err != nil || into != old || len(now) != 1 || now[0] != first[0] {
		t.Fatalf("provisional points to the older one: %v (%v); open %v, was %v", into == old, err, now, first)
	}
}

// After a restart the chat shows blank before the agent names it. Named
// as another chat, it is a conversation of its own with all its entries,
// offers what it can, and the first conversation stays as it was; named
// as the first one, it simply goes on there.
func TestABlankChatAfterARestartIsPlacedByItsName(t *testing.T) {
	for _, tc := range []struct {
		name, native string
		convs        int
	}{{"another name", "second", 2}, {"the same name", "first", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			opt := Options{Describe: describe("pi", false)}
			r := newRig(t, dir, opt)
			r.session("s1", "pi", "/w", 4)
			pub := func(native string, items ...harness.Item) {
				r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: native, Named: native != "", Mapped: true,
					Status: &harness.StatusBlock{Model: "m"}, Items: items})
				r.flush()
			}
			pub("")
			pub("first", harness.Item{ID: "old", Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "old"}})
			base := ConversationID(host, "s1", "")
			r.close()
			r = newRig(t, dir, opt)
			defer func() { r.close() }()
			r.session("s1", "pi", "/w", 4)
			pub("", harness.Item{ID: "blank", Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "blank"}})
			if b, err := r.term.Bind(t.Context(), base); err == nil && b.Complete {
				t.Fatalf("a blank chat is bound as the first conversation: %+v", b)
			}
			if got := len(read(t, r.st).messages[base]); got != 1 {
				t.Fatalf("%d entries written under the first conversation while the chat was blank", got)
			}
			pub(tc.native, harness.Item{ID: "new", Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "new"}})
			id, err := r.st.ConversationByNative(t.Context(), "pi", tc.native, "s1")
			if err != nil {
				t.Fatal(err)
			}
			var send bool
			for deadline := time.Now().Add(5 * time.Second); !send && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				r.flush()
				send = slices.Contains(read(t, r.st).convs[id].Actions, "send")
			}
			st := read(t, r.st)
			live := 0
			for _, c := range st.convs {
				if c.SupersededBy == "" {
					live++
				}
			}
			if live != tc.convs || !send || len(st.messages[id]) < 2 {
				t.Fatalf("%d conversations, send offered %v, %d entries in %s", live, send, len(st.messages[id]), tc.native)
			}
			if first, err := r.st.ConversationByNative(t.Context(), "pi", "first", "s1"); err != nil || first != base {
				t.Fatalf("the first conversation lost its name: %q %v", first, err)
			}
		})
	}
}

// After a restart the session shows another conversation than the one it
// was recorded on. That one is no longer online, keeps what it was, and is
// taken up under its own id when it is resumed in another terminal.
func TestTheConversationLeftAcrossARestartGoesOffline(t *testing.T) {
	for _, tc := range []struct {
		name          string
		blank, atOnce bool
	}{{"blank first", true, false}, {"named at once", false, false}, {"resumed in the same moment", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			opt := Options{Describe: describe("pi", false)}
			r := newRig(t, dir, opt)
			r.session("s1", "pi", "/w", 4)
			tell := func(session, native string) {
				r.term.Published(engine.Published{Session: session, Adapter: "pi", Conversation: native, Named: native != "", Mapped: true,
					Status: &harness.StatusBlock{Model: "m"}, Items: []harness.Item{{ID: "in " + native, Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: native}}}})
			}
			pub := func(session, native string) {
				tell(session, native)
				r.flush()
			}
			// The one left is not the session's first conversation.
			pub("s1", "zero")
			pub("s1", "first")
			first, err := r.st.ConversationByNative(t.Context(), "pi", "first", "s1")
			if err != nil {
				t.Fatal(err)
			}
			before := read(t, r.st).convs[first]
			r.close()

			r = newRig(t, dir, opt)
			defer func() { r.close() }()
			r.session("s1", "pi", "/w", 4)
			if tc.atOnce {
				r.session("s2", "pi", "/w", 7)
				// Held until both have arrived: neither is written between.
				held, both := make(chan struct{}), make(chan struct{})
				if err := r.term.ask(t.Context(), func() { close(held); <-both }); err != nil {
					t.Fatal(err)
				}
				<-held
				tell("s1", "second")
				tell("s2", "first")
				close(both)
				r.flush()
				st := read(t, r.st)
				if got := st.convs[first]; got.SessionID != "s2" || got.Availability != "online" || len(st.convs) != 3 {
					t.Fatalf("session %s, %s, %d conversations", got.SessionID, got.Availability, len(st.convs))
				}
				return
			}
			if tc.blank {
				pub("s1", "")
			}
			pub("s1", "second")
			after := read(t, r.st).convs[first]
			if after.Availability != "offline" || len(after.Actions) != 0 {
				t.Fatalf("the conversation left is %s and offers %v", after.Availability, after.Actions)
			}
			if after.Title != before.Title || after.Agent != before.Agent || after.ProjectID != before.ProjectID {
				t.Fatalf("the conversation left changed: %+v, was %+v", after, before)
			}
			r.session("s2", "pi", "/w", 7)
			pub("s2", "first")
			st := read(t, r.st)
			if got := st.convs[first]; got.SessionID != "s2" || got.Availability != "online" || len(st.convs) != 3 {
				t.Fatalf("resumed in another terminal: session %s, %s, %d conversations", got.SessionID, got.Availability, len(st.convs))
			}
		})
	}
}

// The agent names its chat while no helper runs, or the helper is killed
// before the name is written. The chat stays the conversation it was, with
// its open question. In another process it may be another chat: that one
// is a conversation of its own.
func TestAChatNamedWhileNoHelperRanKeepsItsConversation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		blank      bool
		pid, convs int
		// listed: the session is listed, and shown before the engine
		// serves it; the engine then names the chat in a later generation.
		listed bool
	}{{"the same process", false, 4, 1, false}, {"another process", false, 5, 2, false},
		{"the same process, blank first", true, 4, 1, false}, {"another process, blank first", true, 5, 2, false},
		{"the same process, listed", false, 4, 1, true}, {"another process, listed", false, 5, 2, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			l := &live{}
			opt := Options{Describe: describe("pi", false), Waiting: l.waiting}
			if tc.listed {
				opt.Sessions = func(context.Context) ([]string, error) { return []string{"s1"}, nil }
			}
			r := newRig(t, dir, opt)
			r.session("s1", "pi", "/w", 4)
			var gen uint64
			pub := func(native string) {
				l.set(true, engine.Waiting{Conversation: native, Named: native != "", Generation: gen, Requests: []engine.WaitingRequest{{ID: "q", Item: question("q", "turn")}}})
				r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: native, Named: native != "", Mapped: true, Generation: gen,
					Status: &harness.StatusBlock{Model: "m"}, Items: []harness.Item{{ID: "a", Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "a"}}, question("q", "turn")}})
				r.flush()
			}
			pub("")
			base := ConversationID(host, "s1", "")
			before := read(t, r.st)
			asked := openIn(before)
			r.close()
			if tc.listed {
				// Not served yet: what the session waits on cannot be told.
				l.set(false, engine.Waiting{})
				gen = 1
			}
			r = newRig(t, dir, opt)
			defer func() { r.close() }()
			r.session("s1", "pi", "/w", tc.pid)
			r.flush()
			if tc.blank {
				pub("")
			}
			pub("first")
			st := read(t, r.st)
			if open := openIn(st); len(asked) != 1 || len(open) != 1 || tc.convs == 1 && open[0] != asked[0] {
				t.Fatalf("open before %v, after %v", asked, open)
			}
			id, err := r.st.ConversationByNative(t.Context(), "pi", "first", "s1")
			if err != nil || len(st.convs) != tc.convs || (id == base) != (tc.convs == 1) || st.convs[id].Availability != "online" || len(st.messages[id]) != len(before.messages[base]) {
				t.Fatalf("%d conversations, the same one %v, %s, %d entries, %v", len(st.convs), id == base, st.convs[id].Availability, len(st.messages[id]), err)
			}
		})
	}
}
