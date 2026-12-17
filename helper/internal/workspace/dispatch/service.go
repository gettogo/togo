package dispatch

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Ready is a hint. Only a fresh Bind can authorize a write.
type Ready = terminal.Ready
type Writer = terminal.Writer

type Roster interface {
	Online() []Ready
	Writer(Ready, *Writer) func()
	Changed() <-chan struct{}
}

type Service struct {
	viewers atomic.Int32
	changed chan struct{}
	boot    time.Time
	ctx     context.Context
	cancel  context.CancelFunc
	db      *store.Store
	bind    Binder
	roster  Roster
	engine  *engine.Engine
	mu      sync.Mutex
	lanes   map[string]*entry
	stopped bool
	wg      sync.WaitGroup
	// approvals and answerer are what answers go through (answer.go).
	approvals Approvals
	answerer  Answerer
	// beforeCall runs between an answer's claim and its call, in tests.
	beforeCall func()
}

type entry struct {
	since time.Time
	Ready
	cancel context.CancelFunc
	lane   *Lane
	last   Binding
}

// Start runs after recovery, only while the daemon offers a workspace.
func Start(parent context.Context, db *store.Store, e *engine.Engine, binder Binder, roster Roster) *Service {
	ctx, cancel := context.WithCancel(parent)
	s := &Service{changed: make(chan struct{}), boot: time.Now(), ctx: ctx, cancel: cancel,
		db: db, engine: e, bind: binder, roster: roster, lanes: make(map[string]*entry),
	}
	if e != nil {
		s.answerer = e
	}
	s.wg.Add(1)
	go s.run()
	return s
}

// WorkspaceOpened counts only connections that actually opened the
// workspace. A legacy connection or a hello alone does not watch offers.
func (s *Service) WorkspaceOpened(done <-chan struct{}) {
	if s.viewers.Add(1) == 1 {
		s.viewersChanged()
	}
	go func() {
		select {
		case <-done:
		case <-s.ctx.Done():
		}
		if s.viewers.Add(-1) == 0 {
			s.viewersChanged()
		}
	}()
}

func (s *Service) viewersChanged() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.lanes {
		if x.lane != nil {
			x.lane.recheckEditor()
		}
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

func (s *Service) Close() {
	s.mu.Lock()
	s.stopped = true
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) run() {
	defer s.wg.Done()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for s.ctx.Err() == nil {
		changed := s.roster.Changed()
		s.reconcile(s.roster.Online())
		select {
		case <-s.ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

// Each worker follows a single generation. A slow probe on one machine
// must not block a different terminal or the daemon's command path.
func (s *Service) reconcile(rows []Ready) {
	wanted := make(map[string]Ready)
	for _, r := range rows {
		if RequiresWriter(r.Agent) && r.ConversationID != "" && r.Generation != "" && r.SessionID != "" {
			wanted[r.ConversationID] = r
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	for id, x := range s.lanes {
		if wanted[id] != x.Ready {
			x.cancel()
			delete(s.lanes, id)
		} else if x.lane != nil && !x.lane.current() {
			// A target can retire without changing the roster.
			x.lane.signal()
		}
	}
	for id, r := range wanted {
		if s.lanes[id] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		x := &entry{Ready: r, cancel: cancel, since: time.Now()}
		s.lanes[id] = x
		s.wg.Add(1)
		go s.serve(ctx, x)
	}
}

func (s *Service) serve(ctx context.Context, x *entry) {
	defer s.wg.Done()
	defer x.cancel()
	delay := time.Second
	for ctx.Err() == nil {
		changed := s.roster.Changed()
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		l, err := Attach(probe, true, s.engine, s.db, s.bind, x.ConversationID)
		cancel()
		if err == nil {
			s.mu.Lock()
			keep := ctx.Err() == nil && x.Generation == l.initial.Generation && x.SessionID == l.initial.SessionID
			if keep {
				x.lane = l
				x.last = l.initial
				close(s.changed)
				s.changed = make(chan struct{})
			}
			s.mu.Unlock()
			if keep {
				_ = l.run(ctx, s, x.Ready)
				delay = time.Second
				s.mu.Lock()
				x.lane = nil
				s.mu.Unlock()
			} else {
				l.Handback()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
			delay = time.Second
		case <-time.After(delay):
			delay = min(delay*2, 8*time.Second)
		}
	}
}

// After a restart the durable snapshot can arrive before the live
// binding. Wait only for admission, never queue a "now" command here.
func (s *Service) ready(ctx context.Context, id, generation string) *Lane {
	deadline := s.boot.Add(3 * time.Second)
	for {
		s.mu.Lock()
		x := s.lanes[id]
		changed := s.changed
		if s.stopped || s.ctx.Err() != nil || x != nil && x.Generation != generation {
			s.mu.Unlock()
			return nil
		}
		if x != nil {
			deadline = x.since.Add(3 * time.Second)
		}
		if x != nil && x.lane != nil && x.lane.current() {
			l := x.lane
			s.mu.Unlock()
			return l
		}
		s.mu.Unlock()
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.ctx.Done():
			return nil
		case <-time.After(time.Until(deadline)):
			return nil
		case <-changed:
		}
	}
}

// A write outlives the stream that submitted it. Stop all writers before
// closing the store. A queued send may instead be taken by the drain.
func (s *Service) write(l *Lane, p *projection, now bool) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		out, err := l.deliver(ctx, p)
		if now {
			_, err = l.retryNow(ctx, p, out, err)
		}
		if err != nil && now {
			l.recheckEditor()
			finish, done := context.WithTimeout(context.Background(), 3*time.Second)
			defer done()
			_, _ = l.withdraw(finish, p)
		}
	}()
}

// nowPatience bounds how long an accepted "now" send waits for a moment
// in which it may go. Busy before a claim is often only "not this
// instant": the lane is reading the pane, a look at the agent's process
// or record could not finish, the input line is not drawn yet. None of
// these says the agent is gone, so none ends the send at once. It stays
// below laneSafety and well inside the writer's 30 seconds.
const nowPatience = 5 * time.Second

// retryNow tries a "now" send again while it is still this lane's,
// still queued and nothing about it was claimed, until nowPatience has
// passed. A claim makes a send final either way: it was typed, or the
// store already took it back. What is left after the bound is withdrawn
// by the caller as not sent, which is then true.
func (l *Lane) retryNow(ctx context.Context, p *projection, out harness.SendResult, err error) (harness.SendResult, error) {
	deadline := time.Now().Add(nowPatience)
	for wait := 50 * time.Millisecond; errors.Is(err, harness.ErrBusy) && time.Now().Before(deadline); wait = min(2*wait, 500*time.Millisecond) {
		if !l.current() || p.stopped.Load() || l.lookup(p.item.ID) != p {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-l.closed:
			return out, err
		case <-time.After(min(wait, time.Until(deadline))):
		}
		out, err = l.deliver(ctx, p)
	}
	return out, err
}
