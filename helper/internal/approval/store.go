// Package approval keeps the questions agents are waiting on and answers
// them from the phone in race mode: the agent's own prompt stays live at
// the desk, and a phone answer is typed into the pane only after a fresh
// capture shows the same prompt still on screen. Whichever side answers
// first wins; a late phone answer is refused and types nothing.
package approval

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// DefaultTTL is how long an approval stays answerable from the phone.
const DefaultTTL = 600 * time.Second

// Tmux is the part of *tmux.Client the store uses.
type Tmux interface {
	ListSessions(ctx context.Context) ([]tmux.SessionInfo, error)
	CapturePane(ctx context.Context, target string) (string, error)
	SendKeys(ctx context.Context, target string, literal bool, keys ...string) error
	// PasteText pastes text as one bracketed paste, off the command line.
	PasteText(ctx context.Context, target, text string) error
}

// Config configures a Store.
type Config struct {
	Tmux Tmux
	// Pub receives approval.open and approval.closed. It is called with the
	// store's mutex held, so it must not call back into the store (for
	// example Pending to derive needs_you); hand such work off instead.
	Pub   wire.Publisher
	Clock func() time.Time
	// TTL is how long an approval stays open; zero means DefaultTTL.
	TTL time.Duration
	// NewID returns request ids; nil means wire.NewRequestID.
	NewID func() string
	// Path, when set, is where the open approvals are kept across a
	// helper restart (persist.go): $TOGO_HOME/run/approvals.json.
	Path string
	// Logf logs failures to keep them; nil logs nothing.
	Logf func(format string, args ...any)
	// Starts, when set, tells the store when a start of a session ends:
	// what it left open closes then.
	Starts *starts.Registry
}

// lifecycle is where an approval stands. Closed entries are kept until expiry
// so a late answer learns who won instead of seeing "unknown".
type lifecycle int

const (
	statePending lifecycle = iota
	stateClosed
)

type entry struct {
	a           wire.Approval
	state       lifecycle
	resolution  string // wire.Resolution*, set when closed
	fingerprint string // empty for ask approvals and hooks with no prompt on screen
	ask         chan string
	labels      map[int]string // an ask's option labels as given, by option number
	restored    bool           // opened again from Config.Path after a restart
	// keep is set on an ask the engine offered for an agent's question: at
	// its lifetime the ask is kept while keep reports the question open.
	keep func() bool
	gen  uint64 // lifetime, counted up by each renewal (expiry.go)
	// decision and choice are what Togo's own answer chose, set when it
	// was typed or taken (ending.go).
	decision, choice string
	// hookSubject is what the permission hook asked about; shown is what
	// the prompt this approval answers asks about, as read off the screen
	// (adopt.go).
	hookSubject, shown *wire.Subject
	edit               *wire.FileEdit // the change its dialog draws, as its hook named it
	drawn              string         // what it asks about, as drawn (drawn.go)
	doubt              bool           // keys went out and were not seen taken (typed.go)
	keying             bool           // a key may be on its way; saved as a doubt (keys.go)
	alike              bool           // another announced command or edit draws the same (commands.go)
}

// notAnswerable is Approval.Answerable for a request the phone cannot
// answer yet.
func notAnswerable() *bool { f := false; return &f }

// Store holds approvals. It implements the watch package's PromptSink.
type Store struct {
	cfg Config

	mu      sync.Mutex
	entries map[string]*entry
	// questions are blocking AskUserQuestion hooks waiting for answers.
	questions map[uint64]*questionWait
	marks     []questionMark
	nextWait  uint64
	commands  map[string][]asked // what each agent is about to run (commands.go)
	// pub is Config.Pub without the write that follows each change;
	// saver writes the open approvals off the lock (persist.go).
	pub   wire.Publisher
	saver *saver
}

// New returns an empty Store.
func New(cfg Config) *Store {
	cfg.TTL = cmp.Or(cfg.TTL, DefaultTTL)
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.NewID == nil {
		cfg.NewID = wire.NewRequestID
	}
	s := &Store{cfg: cfg, entries: map[string]*entry{}, questions: map[uint64]*questionWait{}, commands: map[string][]asked{}}
	s.pub = cfg.Pub
	if cfg.Path != "" {
		s.saver = newSaver(s.logf)
		s.cfg.Pub = persistPub{inner: cfg.Pub, s: s}
		s.restore()
	}
	if cfg.Starts != nil {
		cfg.Starts.Own(func(id string, _ int) { s.SessionGone(context.Background(), id) })
	}
	return s
}

// lockFor returns the mutex serialising work on one session's pane.
// Everything that reads a pane and then acts on what it saw (an answer
// typing keys, the watcher closing a prompt) holds it, so a capture, its
// check and the keys sent are one step per pane. It is the pane's one lock
// (panelock), which prompts and harness keys take too.
func (s *Store) lockFor(key string) *panelock.Pane {
	return panelock.For(key)
}

// Pending returns the open approvals, oldest first, for sessionID or for
// every session when sessionID is empty.
func (s *Store) Pending(sessionID string) []wire.Approval {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []wire.Approval{}
	for _, e := range s.entries {
		if e.state != statePending {
			continue
		}
		if sessionID != "" && (e.a.SessionID == nil || *e.a.SessionID != sessionID) {
			continue
		}
		out = append(out, e.a)
	}
	slices.SortFunc(out, func(a, b wire.Approval) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.RequestID, b.RequestID))
	})
	return out
}

// PromptSeen records a prompt the watcher found on a session's screen. The
// same prompt seen again is ignored. A pending approval for an earlier
// prompt is closed as answered at the desk, since its prompt was replaced;
// a hook approval opened before its prompt was drawn adopts this one.
func (s *Store) PromptSeen(ctx context.Context, sessionID string, p detect.Prompt) {
	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	if p.Ask && s.questionWaitingLocked(sessionID) {
		// Claude's question dialog while its AskUserQuestion hook waits
		// for the phone: the same request, answered through the hook. A
		// request opened for an earlier step before the hook waited goes.
		s.closeScreenLocked(sessionID)
		s.mu.Unlock()
		return
	}
	cur := s.pendingForSession(sessionID)
	switch {
	case cur != nil && cur.fingerprint == p.Fingerprint && sameDrawn(cur.drawn, cur.a.Command, cur.a.Agent, p.Snippet, p):
		if cur.restored && cur.a.Snippet == "" && p.Snippet != "" {
			// Read again from the screen: the snippet is not kept on disk.
			cur.a.Snippet = p.Snippet
			s.takeCommandLocked(cur)
			s.cfg.Pub.Publish(wire.EventApprovalOpen, cur.a.SessionID, openEvent(cur))
		}
		s.mu.Unlock()
		return
	case cur != nil && cur.fingerprint == "" && cur.a.Source == wire.SourceHook && hookOwns(cur.hookSubject, cur.a.Agent, p.Subject):
		cur.fingerprint, cur.shown, cur.drawn = p.Fingerprint, p.Subject, detect.Drawn(p.Snippet, p)
		cur.a.Options = p.Options
		cur.a.Snippet = p.Snippet
		cur.a.Answerable = nil
		if p.ReadOnly {
			cur.a.Answerable = notAnswerable()
		}
		if cur.a.Subject == nil {
			withSubject(&cur.a, p.Subject)
		}
		s.takeCommandLocked(cur)
		s.cfg.Pub.Publish(wire.EventApprovalOpen, cur.a.SessionID, openEvent(cur))
		s.mu.Unlock()
		return
	case cur != nil:
		s.closeLocked(cur, replacedBy(cur, p))
	}
	s.mu.Unlock()
	a := s.base(ctx, sessionID, wire.SourceScreen)
	a.Title, a.Detail, a.Snippet, a.Options = p.Title, p.Detail, p.Snippet, p.Options
	if p.SignIn != nil {
		in := *p.SignIn
		a.SignIn = &in
		a.AllowText = in.Secret
	}
	if p.TextKeys != nil {
		a.AllowText = true // typed words: a reason, a form field
	}
	if p.ReadOnly {
		a.Answerable = notAnswerable()
	}
	withSubject(&a, p.Subject)
	edit := s.shownFor(sessionID, &a)
	opened := s.open(a, p.Fingerprint, nil, nil)
	s.withEntry(opened.RequestID, func(e *entry) { e.shown, e.edit, e.drawn = p.Subject, edit, detect.Drawn(p.Snippet, p) })
}

// PromptGone records that the prompt on a session's screen went away, which
// with no phone answer in flight means the desk answered it.
func (s *Store) PromptGone(ctx context.Context, sessionID string) {
	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.pendingForSession(sessionID); cur != nil {
		s.closeLocked(cur, wire.ResolutionDesk)
	}
}

// SessionGone closes the pending approvals of a session that no longer
// exists, including a hook approval whose prompt was never drawn, which
// PromptGone does not reach. Asks stay open: their caller is not the pane
// and still waits for an answer or its own timeout. It is the store's end
// of a start of the session (starts.Registry), which comes before
// anything of a later start exists.
func (s *Store) SessionGone(_ context.Context, sessionID string) {
	mu := s.lockFor(sessionID)
	// Dropped once given back: the session is gone for good, and its pane
	// lock would otherwise stay for the life of the daemon.
	defer panelock.Forget(sessionID)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for cur := s.pendingForSession(sessionID); cur != nil; cur = s.pendingForSession(sessionID) {
		s.closeLocked(cur, wire.ResolutionGone)
	}
	s.removeMarksLocked(sessionID, "", time.Time{})
	delete(s.commands, sessionID)
}

// AgentExited clears the dead agent's requests and uncertain keys.
// Keep asks and anything opened by its replacement.
func (s *Store) AgentExited(_ context.Context, sessionID string, before time.Time) {
	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeMarksLocked(sessionID, "", before)
	for _, e := range s.entries {
		if e.state == statePending && e.a.Source != wire.SourceAsk && e.a.SessionID != nil &&
			*e.a.SessionID == sessionID && e.a.CreatedAt.Before(before) {
			s.closeLocked(e, wire.ResolutionGone)
		}
	}
}

// OpenFromHook opens an approval for an agent permission hook. The title
// and detail come from the hook; the options come from the screen when a
// prompt is already visible, otherwise from the prompt the watcher reports
// next. The hook's subject wins over one read off the screen: it comes from
// the tool call itself rather than from what the TUI drew.
func (s *Store) OpenFromHook(ctx context.Context, sessionID string, ev wire.HookEvent) wire.Approval {
	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	a := s.base(ctx, sessionID, wire.SourceHook)
	a.Agent = cmp.Or(ev.Agent, a.Agent)
	a.Title = truncate(cmp.Or(ev.Data.Message, ev.Data.Tool, "Permission requested"), wire.MaxTitle)
	if d := cmp.Or(ev.Data.Command, ev.Data.Tool); d != "" {
		d = truncate(d, wire.MaxDetail)
		a.Detail = &d
	}
	var fp, drawn string
	var shown *wire.Subject
	subject := ev.Data.Subject
	if sessionID != "" {
		if screen, err := s.cfg.Tmux.CapturePane(ctx, target(sessionID)); err == nil {
			// The prompt on screen is taken only when it asks about what
			// the hook asked about; another one opens its own request.
			if p, ok := detect.Detect(screen); ok && hookOwns(ev.Data.Subject, a.Agent, p.Subject) {
				fp, a.Options, a.Snippet, shown, drawn = p.Fingerprint, p.Options, p.Snippet, p.Subject, detect.Drawn(p.Snippet, p)
				if subject == nil {
					subject = p.Subject
				}
				if p.ReadOnly {
					a.Answerable = notAnswerable()
				}
			}
		}
	}
	if fp == "" && len(a.Options) == 0 {
		// Nothing on screen to answer through yet: shown as waiting in the
		// terminal until the watcher sees the prompt and adopts it.
		a.Answerable = notAnswerable()
	}
	withSubject(&a, subject)
	s.mu.Lock()
	edit := s.hookAskedLocked(sessionID, ev, fp, &a)
	if s.questionWaitingLocked(sessionID) {
		// An AskUserQuestion hook is holding this prompt for the phone; its
		// question item answers it, so no second request opens.
		s.mu.Unlock()
		return wire.Approval{}
	}
	if cur := s.pendingForSession(sessionID); cur != nil {
		if fp == "" && cur.fingerprint != "" {
			if !hookOwns(ev.Data.Subject, a.Agent, cur.shown) {
				// The request the watcher read is about something else:
				// it keeps its own words, and this hook opens nothing that
				// could take its prompt.
				s.mu.Unlock()
				return wire.Approval{}
			}
			// A hook that saw nothing on screen never replaces a request
			// the watcher read: that one can be answered, this one not.
			cur.a.Source, cur.a.Agent, cur.a.Title, cur.a.Detail = a.Source, a.Agent, a.Title, a.Detail
			if a.Subject != nil {
				cur.a.Subject = a.Subject
			}
			s.takeCommandLocked(cur)
			s.cfg.Pub.Publish(wire.EventApprovalOpen, cur.a.SessionID, openEvent(cur))
			s.mu.Unlock()
			return cur.a
		}
		if fp != "" && cur.fingerprint == fp {
			// The watcher already opened this prompt; the hook only adds
			// what it knows about the request.
			cur.a.Source, cur.a.Agent, cur.a.Title, cur.a.Detail = a.Source, a.Agent, a.Title, a.Detail
			cur.a.Subject = a.Subject
			s.takeCommandLocked(cur)
			s.cfg.Pub.Publish(wire.EventApprovalOpen, cur.a.SessionID, openEvent(cur))
			s.mu.Unlock()
			return cur.a
		}
		s.closeLocked(cur, wire.ResolutionDesk)
	}
	s.mu.Unlock()
	opened := s.open(a, fp, nil, nil)
	s.withEntry(opened.RequestID, func(e *entry) { e.hookSubject, e.shown, e.edit, e.drawn = ev.Data.Subject, shown, edit, drawn })
	return opened
}

// OpenAsk opens an approval for `togo ask`. Nothing is typed when it is
// answered: the decision is sent once on the returned channel, which is
// closed without a value when the approval closes any other way.
func (s *Store) OpenAsk(ctx context.Context, p wire.AskParams) (wire.Approval, <-chan string) {
	var a wire.Approval
	if p.SessionID != nil {
		a = s.base(ctx, *p.SessionID, wire.SourceAsk)
	} else {
		a = s.base(ctx, "", wire.SourceAsk)
	}
	a.Title = truncate(p.Title, wire.MaxTitle)
	a.AllowText = p.AllowText
	roles := AskRoles(p.Options, p.Approve, p.Deny)
	if p.Plain {
		for i := range roles {
			roles[i] = wire.RoleOther
		}
	}
	for i, label := range p.Options {
		a.Options = append(a.Options, wire.Option{N: i + 1, Label: truncate(label, wire.MaxOptionLabel), Role: roles[i]})
	}
	if p.TimeoutSec > 0 {
		// The caller waits this long, whatever the store's own limit.
		exp := a.CreatedAt.Add(time.Duration(p.TimeoutSec) * time.Second)
		a.ExpiresAt = &exp
	}
	ch := make(chan string, 1)
	// The wire label is cut to MaxOptionLabel; the caller gets its own back.
	full := make(map[int]string, len(p.Options))
	for i, label := range p.Options {
		full[i+1] = label
	}
	return s.open(a, "", ch, full), ch
}

// CloseDesk closes a pending approval as answered at the desk.
func (s *Store) CloseDesk(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[requestID]; ok && e.state == statePending {
		s.closeLocked(e, wire.ResolutionDesk)
	}
}

// base fills the fields every approval shares. Bib and agent are read from
// the session's tmux options; a session that cannot be listed keeps nulls.
func (s *Store) base(ctx context.Context, sessionID, source string) wire.Approval {
	now := wire.Stamp(s.cfg.Clock())
	exp := now.Add(s.cfg.TTL)
	a := wire.Approval{
		RequestID: s.cfg.NewID(),
		Agent:     "shell",
		Source:    source,
		CreatedAt: now,
		ExpiresAt: &exp,
		State:     wire.StatePending,
	}
	if sessionID == "" {
		return a
	}
	a.SessionID = &sessionID
	infos, err := s.cfg.Tmux.ListSessions(ctx)
	if err != nil {
		return a
	}
	for _, info := range infos {
		if info.Name == sessionID {
			if info.Bib != "" {
				bib := info.Bib
				a.Bib = &bib
			}
			a.Agent = cmp.Or(info.Agent, a.Agent)
		}
	}
	return a
}

func (s *Store) open(a wire.Approval, fingerprint string, ask chan string, labels map[int]string) wire.Approval {
	e := &entry{a: a, fingerprint: fingerprint, ask: ask, labels: labels}
	s.mu.Lock()
	s.entries[a.RequestID] = e
	s.expireAfterLocked(a.RequestID, e, s.cfg.TTL)
	s.cfg.Pub.Publish(wire.EventApprovalOpen, a.SessionID, wire.ApprovalOpenEvent{Approval: a})
	s.mu.Unlock()
	return a
}

func (s *Store) forget(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, requestID)
}

// pendingForSession returns the session's pending screen or hook approval.
// Asks are left alone: they are not drawn on the pane. Callers hold s.mu.
func (s *Store) pendingForSession(sessionID string) *entry {
	for _, e := range s.entries {
		if e.state == statePending && e.a.Source != wire.SourceAsk &&
			e.a.SessionID != nil && *e.a.SessionID == sessionID {
			return e
		}
	}
	return nil
}

// closeLocked marks e closed and announces it. Publishing under s.mu keeps
// approval.closed after the approval.open it ends; the publisher must not
// call back into the store. Callers hold s.mu.
func (s *Store) closeLocked(e *entry, resolution string) {
	e.state = stateClosed
	e.resolution = resolution
	if e.ask != nil {
		close(e.ask)
		e.ask = nil
	}
	s.cfg.Pub.Publish(wire.EventApprovalClosed, e.a.SessionID, wire.ApprovalClosedEvent{
		RequestID: e.a.RequestID, Resolution: resolution,
	})
}

// withSubject sets a's subject and, for apps that predate subjects, its
// detail to the subject text. A nil or invalid subject changes nothing.
func withSubject(a *wire.Approval, s *wire.Subject) {
	if s == nil || s.Validate() != nil {
		return
	}
	v := *s
	d := truncate(v.Text, wire.MaxDetail)
	a.Subject, a.Detail = &v, &d
}

func target(sessionID string) string { return "=" + sessionID + ":" }

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
