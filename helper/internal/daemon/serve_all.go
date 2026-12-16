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
// stays as it is with the workspace off.

// serveAllAtOnce bounds the sessions being started together, and
// serveAllEvery is how often the list is read again without an event.
const (
	serveAllAtOnce = 3
	serveAllEvery  = 30 * time.Second
)

// serveAll has the engine serve every managed session that runs: those
// there at the start, those created or relaunched later, a few at a time
// and the most recently active first, so one slow or broken session never
// holds up the others. Ended and removed sessions are let go as before.
// It returns a function that stops it.
func (c *Components) serveAll(serve func(id string)) func() {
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
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveLoop(ctx, c.API.Sessions.List, serve, kick, serveAllEvery)
	}()
	return func() {
		cancel()
		<-done
	}
}

// serveLoop starts serving the sessions list gives, at most
// serveAllAtOnce at a time, again on every kick and every period.
func serveLoop(ctx context.Context, list func(context.Context) ([]session.Session, error), serve func(id string),
	kick <-chan struct{}, every time.Duration) {
	var mu sync.Mutex
	starting := map[string]bool{}
	slots := make(chan struct{}, serveAllAtOnce)
	var running sync.WaitGroup
	defer running.Wait()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if all, err := list(ctx); err == nil {
			for _, s := range byActivity(all) {
				mu.Lock()
				busy := starting[s.ID]
				starting[s.ID] = true
				mu.Unlock()
				if busy {
					continue
				}
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				running.Add(1)
				go func(id string) {
					defer running.Done()
					defer func() { <-slots }()
					serve(id)
					mu.Lock()
					delete(starting, id)
					mu.Unlock()
				}(s.ID)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-kick:
		case <-tick.C:
		}
	}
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
