// Package terminal makes every terminal session a person already has a
// conversation in the workspace store. It watches what the harness engine
// publishes, so the store holds the same reading of the agent the chat
// shows, and it only reads: nothing here types, answers or stops anything.
//
// Writing to the store happens on one goroutine of its own, in short
// readings, so the engine and the version 1 chat never wait for it.
package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Store is the part of the workspace store this package writes to.
type Store interface {
	HostID() string
	RecordReading(ctx context.Context, r store.Reading) error
	Sources(ctx context.Context, conversationID string) ([]store.SourceState, error)
}

// Options are the services a Terminal reads from. Nil functions leave out
// what they would tell.
type Options struct {
	// ProjectChanged updates the session roster. It must not block the worker.
	ProjectChanged func(id string, run int, project wire.SessionProject)
	// Starts says which start of a session id is current and tells the
	// worker when starts end. Nil means one of its own.
	Starts *starts.Registry
	// SourceEnd checks whether the live source can be marked now. The
	// writer still takes its own fresh mark under the target lease.
	SourceEnd func(ctx context.Context, sessionID string) error
	// WorkspaceAction reports which actions the dispatcher serves.
	// Only sessions it can write to enter the writer roster.
	WorkspaceAction   func(agent, adapter, action string) bool
	RequirePiWriter   bool // legacy Pi-only option
	OpenCodeLaunchEnd func(context.Context, string, engine.PromptProcess) error
	// PiLaunchFile is the in-memory candidate for the first conversation.
	// PiLaunchEnd checks the missing-file boundary against the live process.
	PiLaunchFile func(sessionID string) string
	PiLaunchEnd  func(context.Context, string, engine.PiProcess) error
	// Describe is the engine's description of a session's adapter.
	Describe func(ctx context.Context, session string) (harness.Descriptor, error)
	// Resolve looks a session up: its folder, name and status.
	Resolve func(ctx context.Context, session string) (session.Session, error)
	// Incarnation identifies the agent process running in the session.
	Incarnation func(ctx context.Context, session string) (Incarnation, error)
	// Approval is what the approval store holds for a request.
	Approval func(session, requestID string) (wire.Approval, bool)
	// Ended is the decision and the choice Togo's own answer to an
	// approval took, when it did; "" when not known.
	Ended func(requestID string) (decision, choice string)
	// Pending is what the approval store holds open for a session: the
	// truth about approvals, which the engine's items only add detail to;
	// false when it cannot be read.
	Pending func(session string) ([]wire.Approval, bool)
	// Waiting is what a session waits on a person for now, as the engine
	// and the approval store know it; false when that cannot be told.
	Waiting func(session string) (engine.Waiting, bool)
	// Sessions lists the sessions Togo manages now, so what each waits on
	// is read at the start and on every tick, also for one that published
	// nothing yet.
	Sessions func(ctx context.Context) ([]string, error)
	// Tick is how often every session's waiting set is read again
	// without an event asking for it.
	Tick time.Duration
	Logf func(format string, args ...any)
	// Page bounds the entries one reading writes; MaxPending the entries
	// of one conversation waiting to be written; MaxInbox the items
	// published and not yet taken in.
	Page, MaxPending, MaxInbox int
	// Retry is the wait after the store could not be written.
	Retry time.Duration
	// CloseGrace is how long a request the session no longer waits on
	// stays open in the record for the item that says how it ended.
	CloseGrace time.Duration
}

// Terminal feeds the store from the engine.
type Terminal struct {
	changes changeQueue
	opt     Options
	feed    string

	mu     sync.Mutex
	inbox  []event
	inboxN int
	// lost counts, by session, entries not taken in because the worker
	// was too far behind; the worker logs them, never the publisher.
	lost map[string]int
	st   Store
	// waiting counts, by session, the entries taken in and not written
	// yet, as the worker last counted them (Backlog).
	waiting map[string]int
	// online is what Online gives; changed is closed when it, or a
	// binding's readiness, may have changed.
	writers  map[Ready]*Writer
	online   []Ready
	changed  chan struct{}
	wake     chan struct{}
	calls    chan func()
	stopping bool

	// Only the worker touches these.
	sessions map[string]*sessionState
	convs    map[string]*conv
	// turns hands out the order conversations are written in; restarts
	// counts the sources begun again after a lost answer.
	turns    uint64
	restarts int
	// wait is when the worker should look again without being woken;
	// listed, whether every session was marked since the last tick;
	// opened, what approvals asked when they opened, by request.
	opened map[string]wire.Approval
	wait   time.Duration
	listed bool

	projectRevision uint64
	cancel          context.CancelFunc
	done            chan struct{}
}

type event struct {
	pub *engine.Published
	// lost counts the batch's entries not taken in (Published).
	lost       int
	session    *session.Session
	removed    string
	removedRun int
	relaunched string
	// approvals: the approval store changed a request of approvalSession,
	// or of an unnamed session when empty.
	approvals       bool
	approvalSession string
	// opened is what an approval asked when it opened, kept for the item
	// that closes it after the approval store forgot it.
	opened *wire.Approval
}

// New starts a Terminal. It takes what the engine publishes from now on
// and writes it once a store is attached.
func New(opt Options) *Terminal {
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	if opt.Page <= 0 {
		opt.Page = 200
	}
	if opt.MaxPending <= 0 {
		opt.MaxPending = 25000
	}
	if opt.MaxInbox <= 0 {
		opt.MaxInbox = 100000
	}
	if opt.Retry <= 0 {
		opt.Retry = 2 * time.Second
	}
	if opt.CloseGrace <= 0 {
		opt.CloseGrace = time.Second
	}
	if opt.Tick <= 0 {
		opt.Tick = 30 * time.Second
	}
	if opt.Starts == nil {
		opt.Starts = starts.New()
	}
	b := make([]byte, 6)
	rand.Read(b)
	ctx, cancel := context.WithCancel(context.Background())
	t := &Terminal{opt: opt, feed: "chat." + hex.EncodeToString(b), wake: make(chan struct{}, 1),
		calls: make(chan func()), changed: make(chan struct{}), waiting: map[string]int{}, opened: map[string]wire.Approval{}, sessions: map[string]*sessionState{}, convs: map[string]*conv{},
		cancel: cancel, done: make(chan struct{})}
	opt.Starts.Own(t.startEnded)
	t.changes.start(ctx)
	go t.run(ctx)
	return t
}

var _ engine.Observer = (*Terminal)(nil)

// Published takes a batch the engine published. It runs under the
// session's lock in the engine, so it only copies the batch and returns.
// The engine's own notes are left out: they are not the agent's, and
// their ids would not be the same after a restart.
func (t *Terminal) Published(p engine.Published) {
	switch {
	case p.Approvals:
		// The approval store's own items: each a request with an id of
		// its own. Anything else in the batch is the engine's.
		var kept []harness.Item
		for _, it := range p.Items {
			if it.Kind == harness.KindApproval {
				kept = append(kept, it)
			}
		}
		p.Items, p.Status = kept, nil
	case p.Notice:
		// The engine's note that a dialog only the terminal can answer is
		// up: a person waits on it. It is published once, when it shows,
		// so a restart does not show it twice.
	case !p.Mapped:
		p.Items = nil
	}
	if len(p.Items) == 0 && p.Status == nil && p.History == "" && ((p.Title == "" && !p.TitleGone) || p.Conversation == "") {
		return
	}
	// The engine may change what the items point to once its lock is
	// released. What is not taken in, because it could not be recorded, is
	// counted with its batch, so the gap is charged to the conversation
	// the batch is placed in.
	lost := 0
	_, err := json.Marshal(struct {
		Items  []harness.Item
		Status *harness.StatusBlock
	}{p.Items, p.Status})
	if err != nil {
		lost, p.Items, p.Status = len(p.Items), nil, nil
	}
	p.Items, p.Status = harness.Clone(p.Items), harness.Clone(p.Status)
	p.Native = maps.Clone(p.Native)
	t.mu.Lock()
	if t.stopping {
		t.mu.Unlock()
		return
	}
	if t.inboxN+len(p.Items) > t.opt.MaxInbox {
		// Only what asks for a person is kept when the worker is this far
		// behind; the worker logs the loss.
		kept := p.Items[:0]
		for _, it := range p.Items {
			if it.Kind == harness.KindApproval || it.Kind == harness.KindQuestion || it.Kind == harness.KindTurn {
				kept = append(kept, it)
			}
		}
		lost += len(p.Items) - len(kept)
		p.Items = kept
	}
	t.countLost(p.Session, lost)
	t.inbox = append(t.inbox, event{pub: &p, lost: lost})
	t.inboxN += len(p.Items)
	t.mu.Unlock()
	t.poke()
}

// countLost notes entries not taken in. Callers hold t.mu.
func (t *Terminal) countLost(session string, n int) {
	if n <= 0 {
		return
	}
	if t.lost == nil {
		t.lost = map[string]int{}
	}
	t.lost[session] += n
}

// logLost logs what was not taken in, from the worker. Worker only.
func (t *Terminal) logLost() {
	t.mu.Lock()
	lost := t.lost
	t.lost = nil
	t.mu.Unlock()
	for session, n := range lost {
		t.opt.Logf("terminal: %s: %d entries were not taken in; the workspace is behind", session, n)
	}
}

// SessionChanged takes the hub's word on a session: its name, folder and
// whether the agent still runs.
func (t *Terminal) SessionChanged(s session.Session) {
	t.push(event{session: &s})
}

// AgentRelaunched asks the worker to look up the new process even when
// the agent resumes without changing the chat or its status.
func (t *Terminal) AgentRelaunched(id string) {
	t.push(event{relaunched: id})
}

// SessionRemoved ends the starts of a session id up to run: the session
// was removed from Togo. Its conversations stay, ended.
func (t *Terminal) SessionRemoved(id string, run int) { t.opt.Starts.End(id, run) }

// startEnded takes the end of the starts of id up to run from the registry,
// whose owner the worker is: removed from Togo or started again.
func (t *Terminal) startEnded(id string, run int) {
	t.push(event{removed: id, removedRun: run})
}

// Observe takes the hub's events about sessions.
func (t *Terminal) Observe(ev wire.Event) {
	if t.observeApprovals(ev) || ev.SessionID == nil {
		return
	}
	if p, ok := ev.Payload.(wire.SessionEvent); ok && ev.Kind == wire.EventSession {
		if info, ok := p.Session.(session.Session); ok && info.Managed {
			t.SessionChanged(info)
		}
	}
}

// observeApprovals takes the approval store's opens, renewals and closes:
// each may change what a session waits on.
func (t *Terminal) observeApprovals(ev wire.Event) bool {
	if ev.Kind != wire.EventApprovalOpen && ev.Kind != wire.EventApprovalClosed {
		return false
	}
	session := ""
	if ev.SessionID != nil {
		session = *ev.SessionID
	}
	e := event{approvals: true, approvalSession: session}
	switch p := ev.Payload.(type) {
	case wire.ApprovalOpenEvent:
		a := p.Approval
		e.opened = &a
	case *wire.ApprovalOpenEvent:
		a := p.Approval
		e.opened = &a
	}
	if e.opened != nil {
		e.opened.Options = slices.Clone(e.opened.Options)
	}
	t.push(e)
	return true
}

func (t *Terminal) push(ev event) {
	t.mu.Lock()
	if !t.stopping {
		t.inbox = append(t.inbox, ev)
	}
	t.mu.Unlock()
	t.poke()
}

func (t *Terminal) poke() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// Attach starts writing to s.
func (t *Terminal) Attach(s Store) {
	t.mu.Lock()
	t.st = s
	t.mu.Unlock()
	t.poke()
}

// Close stops the worker. What it did not write yet is read again from the
// agent's records by the next process.
func (t *Terminal) Close() {
	t.mu.Lock()
	t.stopping = true
	t.inbox, t.inboxN = nil, 0
	t.mu.Unlock()
	t.cancel()
	<-t.done
	<-t.changes.done
}

// Flush waits until everything taken in so far is written, or ctx ends.
func (t *Terminal) Flush(ctx context.Context) error {
	for {
		t.mu.Lock()
		quiet := len(t.inbox) == 0 && t.st != nil
		t.mu.Unlock()
		if quiet {
			ch := make(chan bool, 1)
			if t.ask(ctx, func() { ch <- t.allIdle() }) == nil && <-ch {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// Backlog is how many entries the session published that are not written
// yet, taken in or not. A caller reading many histories waits on it, so
// what is read does not pile up in memory ahead of the store.
func (t *Terminal) Backlog(ctx context.Context, session string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st == nil || t.stopping {
		// Nothing is written now: waiting for it would only hold up
		// reading the next history.
		return 0, errNotWriting
	}
	n := t.waiting[session]
	for _, ev := range t.inbox {
		if ev.pub != nil && ev.pub.Session == session {
			n += len(ev.pub.Items)
		}
	}
	return n, nil
}

// noteBacklog counts again, for Backlog, the entries each session's
// conversations hold unwritten. Worker only.
func (t *Terminal) noteBacklog() {
	by := map[string]int{}
	for _, c := range t.convs {
		if n := len(c.pending); n > 0 {
			by[c.session] += n
		}
	}
	for id, s := range t.sessions {
		for _, h := range s.held {
			by[id] += len(h.p.Items)
		}
	}
	t.mu.Lock()
	t.waiting = by
	t.mu.Unlock()
}

// SessionOf names the session that shows the conversation, as this
// process knows it; false when none does.
func (t *Terminal) SessionOf(ctx context.Context, conversationID string) (string, bool) {
	ch := make(chan string, 1)
	if t.ask(ctx, func() {
		id := ""
		if c := t.convs[conversationID]; c != nil {
			id = c.session
		}
		ch <- id
	}) != nil {
		return "", false
	}
	select {
	case id := <-ch:
		return id, id != ""
	case <-ctx.Done():
		return "", false
	}
}

var (
	errStopped    = errors.New("terminal: stopped")
	errNotWriting = errors.New("terminal: no store is attached")
)
