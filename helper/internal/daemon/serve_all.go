package daemon

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// With the workspace on, every managed session is a conversation whether
// or not an app ever opened it, so the engine serves them all. Version 1
// started serving a session when a client first asked about it; that
// stays as it is with the workspace off, but for the sessions followed on
// their agent's own event stream (ServeStreams).
//
// Each conversation is in the workspace at once, its history loading; the
// engine reads the histories a few at a time, since reading many large
// ones together holds every one of them up and the memory of all at once.

// serveAllAtOnce bounds the sessions whose history is read together,
// serveAllEvery is how often the list is read again without an event, and
// serveReadWait bounds the wait for one history, so a source that never
// answers holds a slot no longer than that.
const (
	serveAllAtOnce = 3
	serveAllEvery  = 30 * time.Second
	serveReadWait  = 30 * time.Second
)

// serveBacklog is how many entries of a history read may still wait to be
// written when the next session's is read. The store writes more slowly
// than the engine reads: without it, every history read piles up in
// memory ahead of the store, most of the peak with many sessions.
const serveBacklog = 200

// awaitWritten waits until no more than serveBacklog entries of the
// session wait to be written, backlog cannot tell, or ctx ends.
func awaitWritten(ctx context.Context, backlog func(context.Context, string) (int, error), id string) {
	for {
		if n, err := backlog(ctx, id); err != nil || n <= serveBacklog {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// servePlan is how serveLoop orders the sessions.
type servePlan struct {
	// first names sessions to serve before any other and without waiting
	// for a slot: one a client reads.
	first <-chan string
	// asks reports a session with an open request: it is read before the
	// others in the list.
	asks func(id string) bool
}

// serveAll has the engine serve every managed session that runs: those
// there at the start, those created or relaunched later, a few at a time;
// one a client reads at once, then those with an open request, then the
// most recently active, so one slow or broken session never holds up the
// others. Ended and removed sessions are let go as before. serve returns
// once the session's history is read or the wait for it ends. It returns a
// function that stops it.
func (c *Components) serveAll(list func(context.Context) ([]session.Session, error), serve func(context.Context, string)) func() {
	ctx, cancel := context.WithCancel(context.Background())
	kick := make(chan struct{}, 1)
	c.Hub.OnEvent(func(ev wire.Event) {
		if ev.Kind == wire.EventSession {
			select {
			case kick <- struct{}{}:
			default:
			}
		}
	})
	first := make(chan string, 16)
	c.serveFirst = first
	plan := servePlan{first: first, asks: func(id string) bool { return len(c.Approvals.Pending(id)) > 0 }}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveLoop(ctx, list, serve, kick, serveAllEvery, plan)
	}()
	return func() {
		cancel()
		<-done
	}
}

// ServeStreams has the engine follow, with the workspace off, every running
// session whose agent is told of only by its own server's event stream, from
// its launch or the helper's start: the stream does not repeat what it told
// before an app first opened the chat. It returns a function that stops it.
func (c *Components) ServeStreams() func() {
	return c.serveAll(func(ctx context.Context) ([]session.Session, error) {
		all, err := c.API.Sessions.List(ctx)
		return slices.DeleteFunc(all, func(s session.Session) bool { return !c.Harness.OwnStream(s) }), err
	}, c.Harness.ServeStream)
}

// ServeFirst requests a session ahead of the ordinary history slots.
// It never waits. A command can retry if the priority queue was full.
func (c *Components) ServeFirst(id string) bool {
	if c.serveFirst == nil || id == "" {
		return false
	}
	select {
	case c.serveFirst <- id:
		return true
	default:
		return false
	}
}

// serveLoop starts serving the sessions list gives, at most
// serveAllAtOnce at a time, again on every kick and every period.
func serveLoop(ctx context.Context, list func(context.Context) ([]session.Session, error), serve func(context.Context, string),
	kick <-chan struct{}, every time.Duration, plan servePlan) {
	var mu sync.Mutex
	starting := map[string]bool{}
	slots := make(chan struct{}, serveAllAtOnce)
	var running sync.WaitGroup
	defer running.Wait()
	tick := time.NewTicker(every)
	defer tick.Stop()
	// begin claims a session for serving; false when it is being served.
	begin := func(id string) bool {
		mu.Lock()
		defer mu.Unlock()
		busy := starting[id]
		starting[id] = true
		return !busy
	}
	run := func(id string, slot bool) {
		running.Add(1)
		go func() {
			defer running.Done()
			if slot {
				defer func() { <-slots }()
			}
			serve(ctx, id)
			mu.Lock()
			delete(starting, id)
			mu.Unlock()
		}()
	}
	// urgent serves a session a client reads at once, beside the slots.
	urgent := func(id string) {
		if begin(id) {
			run(id, false)
		}
	}
	for {
		if all, err := list(ctx); err == nil {
			for _, s := range ordered(all, plan.asks) {
			wait:
				for {
					select {
					case slots <- struct{}{}:
						break wait
					case id := <-plan.first:
						urgent(id)
					case <-ctx.Done():
						return
					}
				}
				// Claimed only now: one a client read while it waited was
				// served already.
				if !begin(s.ID) {
					<-slots
					continue
				}
				run(s.ID, true)
			}
		}
		select {
		case <-ctx.Done():
			return
		case id := <-plan.first:
			urgent(id)
		case <-kick:
		case <-tick.C:
		}
	}
}

// ordered is byActivity with the sessions that have an open request first.
func ordered(list []session.Session, asks func(id string) bool) []session.Session {
	out := byActivity(list)
	if asks != nil {
		slices.SortStableFunc(out, func(a, b session.Session) int {
			switch x, y := asks(a.ID), asks(b.ID); {
			case x && !y:
				return -1
			case y && !x:
				return 1
			}
			return 0
		})
	}
	return out
}

// byActivity keeps the managed sessions whose agent runs, the most
// recently active first.
func byActivity(list []session.Session) []session.Session {
	var out []session.Session
	for _, s := range list {
		if s.Managed && s.Status != "ended" && s.Status != "failed" {
			out = append(out, s)
		}
	}
	last := func(s session.Session) float64 {
		if n := len(s.ActivityHistory); n > 0 {
			return s.ActivityHistory[n-1]
		}
		return 0
	}
	slices.SortStableFunc(out, func(a, b session.Session) int {
		switch {
		case last(a) > last(b):
			return -1
		case last(a) < last(b):
			return 1
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return out
}
