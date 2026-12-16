package terminal

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// world is what an agent, its engine and the approval store say, in a
// form a test can change step by step: one session at a time serves the
// agent, whose chat has a name or not yet, questions and approvals.
type world struct {
	mu        sync.Mutex
	engineOK  bool
	storeOK   bool
	current   string // the session serving the agent
	pid       int
	native    string
	gen       uint64
	chat      string // which chat this is, for the test's own bookkeeping
	history   string // how far the engine has read the chat's history
	justRead  bool   // the last step said the history is read
	questions map[string]harness.Item
	approvals map[string]wire.Approval
	linked    map[string]string // approval to the question it stands for
	ended     map[string]bool   // sessions whose agent ended
}

func (w *world) waiting(s string) (engine.Waiting, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.engineOK || s != w.current {
		return engine.Waiting{}, false
	}
	out := engine.Waiting{Session: s, Conversation: w.native, Named: w.native != "", Generation: w.gen}
	for id, q := range w.questions {
		out.Requests = append(out.Requests, engine.WaitingRequest{ID: id, Item: q})
	}
	for id, a := range w.approvals {
		if _, ok := w.linked[id]; ok {
			out.Linked = append(out.Linked, id)
			continue
		}
		a := a
		out.Requests = append(out.Requests, engine.WaitingRequest{ID: id, Approval: &a,
			Item: harness.Item{ID: "approval-" + id, Kind: harness.KindApproval, At: t0, Approval: &harness.ApprovalBody{RequestID: id}}})
	}
	return out, true
}

func (w *world) pending(s string) ([]wire.Approval, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.storeOK {
		return nil, false
	}
	var out []wire.Approval
	if s == w.current {
		for _, a := range w.approvals {
			out = append(out, a)
		}
	}
	return out, true
}

func (w *world) approval(s, id string) (wire.Approval, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	a, ok := w.approvals[id]
	return a, ok && s == w.current
}

// expected is what the record must hold open: each question once, each
// approval once unless a question stands for it, with its choices.
func (w *world) expected() (all, approvals map[string]string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	all, approvals = map[string]string{}, map[string]string{}
	for _, q := range w.questions {
		all[q.Question.Questions[0].Prompt] = ""
	}
	for id, a := range w.approvals {
		if _, ok := w.linked[id]; ok {
			continue
		}
		var labels []string
		for _, o := range a.Options {
			labels = append(labels, o.Label)
		}
		all[a.Title], approvals[a.Title] = strings.Join(labels, ","), strings.Join(labels, ",")
	}
	return all, approvals
}

// Random short sequences against the reader, with the agent's engine and
// approval store played by the test: what is open in the record is what
// the agent waits on, once each, with the choices it offers, under one
// id for as long as one agent process waits on it, and a conversation
// is served by the session that shows it, through late names, names
// already taken, restarts, resumes in another terminal, renewals and
// spells where the engine or the approval store cannot be read.
func TestModelSequencesKeepTheRecordInLine(t *testing.T) {
	// The race detector makes each step several times slower.
	sequences := 80
	if raceOn {
		sequences = 8
	}
	for seq := 0; seq < sequences; seq++ {
		runModel(t, int64(seq), 10)
	}
}

func runModel(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	dir := t.TempDir()
	w := &world{engineOK: true, storeOK: true, current: "s1", pid: 10, chat: "chat0", history: engine.HistoryComplete, questions: map[string]harness.Item{},
		approvals: map[string]wire.Approval{}, linked: map[string]string{}, ended: map[string]bool{}}
	opts := Options{Waiting: w.waiting, Pending: w.pending, Approval: w.approval, CloseGrace: 10 * time.Millisecond}
	r := newRig(t, dir, opts)
	defer func() { r.close() }()
	r.session("s1", "codex", "/w", w.pid)
	var log []string
	fail := func(format string, args ...any) {
		t.Helper()
		b, _ := r.term.Bind(t.Context(), ConversationID(host, "s1", ""))
		r.mu.Lock()
		t.Logf("binding %+v logs %v", b, r.logs)
		r.mu.Unlock()
		t.Fatalf("seed %d after %s: %s", seed, strings.Join(log, ", "), fmt.Sprintf(format, args...))
	}
	publish := func(items ...harness.Item) {
		w.mu.Lock()
		p := engine.Published{Session: w.current, Adapter: "codex", Conversation: w.native, Named: w.native != "",
			Generation: w.gen, Mapped: true, Status: &harness.StatusBlock{Model: "m"}, Items: items, History: w.history}
		w.mu.Unlock()
		r.term.Published(p)
	}
	tick := func() {
		w.mu.Lock()
		s := w.current
		w.mu.Unlock()
		r.term.SessionChanged(session.Session{ID: s, Agent: "codex", Cwd: "/w", Status: "running", Managed: true})
	}
	n, names := 0, map[string]string{} // names of ended chats, by name the chat it belonged to
	ids := map[string]string{}
	chatConv := map[string]string{}
	publish()
	for step := 0; step < steps; step++ {
		w.mu.Lock()
		w.engineOK, w.storeOK, w.justRead = true, true, false
		w.mu.Unlock()
		n++
		var name string
		newProcess := false
		switch rng.Intn(16) {
		case 0, 1:
			name = "question"
			q := question(fmt.Sprint("q", n), "turn")
			q.Question.Questions[0].Prompt = fmt.Sprint("Q", n)
			w.mu.Lock()
			w.questions[q.ID] = q
			w.mu.Unlock()
			if rng.Intn(3) > 0 {
				publish(q)
			} else {
				name = "question older than the log"
			}
		case 2:
			name = "question answered"
			w.mu.Lock()
			for id, q := range w.questions {
				delete(w.questions, id)
				for a, owner := range w.linked {
					if owner == id {
						delete(w.linked, a)
						delete(w.approvals, a)
					}
				}
				q.Question.Answered = map[string][]string{"0": {"x"}}
				w.mu.Unlock()
				publish(q)
				w.mu.Lock()
				break
			}
			w.mu.Unlock()
		case 3:
			name = "approval"
			w.mu.Lock()
			w.approvals[fmt.Sprint("a", n)] = wire.Approval{RequestID: fmt.Sprint("a", n), Title: fmt.Sprint("A", n), Agent: "codex",
				Source: wire.SourceHook, CreatedAt: t0, Options: []wire.Option{{N: 1, Label: "Yes"}, {N: 2, Label: "No"}}}
			w.mu.Unlock()
		case 4:
			name = "approval closed"
			w.mu.Lock()
			for id := range w.approvals {
				if _, ok := w.linked[id]; !ok {
					delete(w.approvals, id)
					break
				}
			}
			w.mu.Unlock()
		case 5:
			name = "approval renewed"
			w.mu.Lock()
			for id, a := range w.approvals {
				if _, ok := w.linked[id]; !ok {
					a.Options = []wire.Option{{N: 1, Label: fmt.Sprint("Allow ", n)}, {N: 2, Label: "Deny"}}
					w.approvals[id] = a
					break
				}
			}
			w.mu.Unlock()
		case 6:
			name = "question with its approval"
			q := question(fmt.Sprint("q", n), "turn")
			q.Question.Questions[0].Prompt = fmt.Sprint("Q", n)
			w.mu.Lock()
			w.questions[q.ID] = q
			a := fmt.Sprint("a", n)
			w.approvals[a] = wire.Approval{RequestID: a, Title: fmt.Sprint("Q", n), Agent: "codex", Source: wire.SourceAsk, CreatedAt: t0, AllowText: true}
			w.linked[a] = q.ID
			w.mu.Unlock()
			publish(q)
		case 7:
			name = "engine cannot be read"
			if rng.Intn(2) == 0 {
				name = "approval store cannot be read"
			}
		case 8:
			w.mu.Lock()
			if w.native == "" {
				name = "named"
				w.native = fmt.Sprint("n", n)
				if len(names) > 0 && rng.Intn(2) == 0 {
					// A name an ended chat had: the same conversation.
					var taken []string
					for k := range names {
						taken = append(taken, k)
					}
					sort.Strings(taken)
					w.native = taken[rng.Intn(len(taken))]
					name = "named as an older chat"
					w.chat = names[w.native]
				}
			} else {
				name = "/new"
				names[w.native] = w.chat
				w.gen++
				w.native, w.chat = "", fmt.Sprint("chat", n)
				w.questions, w.approvals, w.linked = map[string]harness.Item{}, map[string]wire.Approval{}, map[string]string{}
			}
			w.mu.Unlock()
			publish()
		case 9:
			name = "helper restarted"
			r.close()
			r = newRig(t, dir, opts)
			w.mu.Lock()
			r.session(w.current, "codex", "/w", w.pid)
			w.mu.Unlock()
			publish()
		case 10:
			w.mu.Lock()
			if w.native == "" {
				w.mu.Unlock()
				name = "tick"
				break
			}
			name = "resumed in another terminal"
			newProcess = true
			old := w.current
			w.ended[old] = true
			w.current, w.pid = fmt.Sprint("s", n), w.pid+1
			w.questions, w.approvals, w.linked = map[string]harness.Item{}, map[string]wire.Approval{}, map[string]string{}
			names[w.native] = w.chat
			w.mu.Unlock()
			r.term.SessionChanged(session.Session{ID: old, Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
			r.session(w.current, "codex", "/w", w.pid)
			publish()
		case 12, 13:
			// After a restart the chat shows blank before the agent names
			// it: a new chat with another name, or the same one.
			w.mu.Lock()
			named := w.native != ""
			was := w.native
			w.mu.Unlock()
			if !named {
				name = "tick"
				break
			}
			same := rng.Intn(2) == 0
			r.close()
			r = newRig(t, dir, opts)
			w.mu.Lock()
			r.session(w.current, "codex", "/w", w.pid)
			w.native = ""
			if !same {
				names[was] = w.chat
				w.chat = fmt.Sprint("chat", n)
				w.questions, w.approvals, w.linked = map[string]harness.Item{}, map[string]wire.Approval{}, map[string]string{}
			}
			w.mu.Unlock()
			publish()
			tick()
			modelAgrees(t, r, w, fail, ids, chatConv, false)
			w.mu.Lock()
			if same {
				name = "restart, blank, the same name"
				w.native = was
			} else {
				name = "restart, blank, another name"
				w.native = fmt.Sprint("n", n)
			}
			w.mu.Unlock()
			publish()
		case 11:
			name = "long history"
			var later []harness.Item
			for i := 0; i < 700; i++ {
				later = append(later, harness.Item{ID: fmt.Sprint("m", n, "-", i), Kind: harness.KindAssistant, At: t0,
					Assistant: &harness.TextBody{Text: "later"}})
			}
			publish(later...)
		case 14:
			// The engine reads the chat's past again: its old entries
			// arrive while the history is loading, requests or not.
			name = "still loading"
			w.mu.Lock()
			w.history = engine.HistoryLoading
			w.mu.Unlock()
			var past []harness.Item
			for i := 0; i < 40; i++ {
				past = append(past, harness.Item{ID: fmt.Sprint("p", n, "-", i), Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "before"}})
			}
			publish(past...)
		case 15:
			name = "history read"
			w.mu.Lock()
			w.history, w.justRead = engine.HistoryComplete, true
			w.mu.Unlock()
			publish()
		}
		log = append(log, name)
		switch name {
		case "engine cannot be read":
			w.mu.Lock()
			w.engineOK = false
			w.mu.Unlock()
		case "approval store cannot be read":
			w.mu.Lock()
			w.storeOK = false
			w.mu.Unlock()
		}
		tick()
		modelAgrees(t, r, w, fail, ids, chatConv, newProcess)
	}
}

// modelAgrees waits until the record holds open what the world says, then
// checks ids and owners.
func modelAgrees(t *testing.T, r *rig, w *world, fail func(string, ...any), ids, chatConv map[string]string, newProcess bool) {
	t.Helper()
	w.mu.Lock()
	engineOK, storeOK := w.engineOK, w.storeOK
	w.mu.Unlock()
	want, wantApprovals := w.expected()
	var got map[string]string
	var st state
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.flush()
		st = read(t, r.st)
		got = map[string]string{}
		doubled := ""
		for _, q := range st.requests {
			if q.State != "open" {
				continue
			}
			var labels []string
			for _, c := range q.Choices {
				labels = append(labels, c.Label)
			}
			if _, twice := got[q.Question]; twice {
				doubled = q.Question
			}
			if q.Action.Kind == "question" {
				got[q.Question] = ""
			} else {
				got[q.Question] = strings.Join(labels, ",")
			}
		}
		ok := doubled == ""
		switch {
		case engineOK && storeOK:
			ok = ok && fmt.Sprint(got) == fmt.Sprint(want)
		case storeOK:
			// Questions stay as they were; approvals follow the store.
			for title, labels := range wantApprovals {
				ok = ok && got[title] == labels
			}
			for title := range want {
				_, has := got[title]
				ok = ok && has
			}
		default:
			for title := range want {
				_, has := got[title]
				ok = ok && has
			}
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			fail("record has %v open (doubled %q), the agent waits on %v", got, doubled, want)
		}
	}
	// While the engine reads the chat's past, the conversation the session
	// shows never says it is complete; once read, it does.
	w.mu.Lock()
	history, session, justRead := w.history, w.current, w.justRead
	w.mu.Unlock()
	shown := r.shown(session)
	for c := st.convs[shown]; c != nil && c.SupersededBy != ""; c = st.convs[shown] {
		shown = c.SupersededBy // the store writes what is read of it there
	}
	if shown != "" && st.convs[shown] != nil {
		switch got := st.convs[shown].History; {
		case history == engine.HistoryLoading && got == engine.HistoryComplete:
			fail("conversation %s says complete while its history is loading", shown)
		case justRead && got != history:
			fail("conversation %s says %q once its history was read", shown, got)
		}
	}
	// One id per request for as long as one agent process waits on it,
	// whatever conversation it ends up in.
	now := map[string]string{}
	for _, q := range st.requests {
		if q.State == "open" {
			now[q.Question] = q.ID
		}
	}
	if !newProcess {
		for title, id := range now {
			if was, ok := ids[title]; ok && was != id {
				fail("%s is open as %s, was %s", title, id, was)
			}
		}
	}
	for k := range ids {
		delete(ids, k)
	}
	for k, v := range now {
		ids[k] = v
	}
	// Online conversations are served by a session whose agent runs, and
	// a chat's requests are in one conversation, another chat's in another.
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range st.convs {
		if c.SupersededBy == "" && c.Availability == "online" && w.ended[c.SessionID] {
			fail("conversation %s is online under %s, whose agent ended", c.ID, c.SessionID)
		}
	}
	var convs []string
	for _, q := range st.requests {
		if q.State == "open" && slices.ContainsFunc(slices.Collect(maps.Values(w.questions)), func(it harness.Item) bool {
			return it.Question.Questions[0].Prompt == q.Question
		}) {
			convs = append(convs, q.ConversationID)
		}
	}
	for _, id := range convs {
		if other, ok := chatConv[id]; ok && other != w.chat {
			fail("conversation %s holds %s's question and %s's", id, other, w.chat)
		}
		chatConv[id] = w.chat
	}
}
