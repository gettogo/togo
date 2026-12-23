package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// An agent's own event stream repeats nothing (stream_serve.go), and the
// session that reads it is built, checked and served some time after its
// agent was launched, behind others on a busy machine. So the stream is
// opened with the endpoint, and what it tells is kept until the session's
// feed takes the open stream over. Where the helper starts the server itself
// (OpenCode 2.x), that is before the terminal exists: nothing can be typed
// before it is heard. Where the terminal is the server (1.x, Kilo), the
// stream is opened as soon as the server listens.
//
// Nothing of it is kept on disk: a helper that restarts opens the stream
// again, and knows the conversation from run/harness.

const (
	// launchStreamWait bounds the wait for a stream of a server that has
	// just answered its health check; the agent starts without it after.
	launchStreamWait = 3 * time.Second
	// launchStreamDial is how often a server not listening yet is tried,
	// and launchStreamFast for how long. Past it the stream's own watch
	// dials, slower, and tells of its failures: a terminal that never
	// listens is then a feed that cannot be read.
	launchStreamDial = 50 * time.Millisecond
	launchStreamFast = 10 * time.Second
	// launchStreamKeep is how long an open stream waits for its session's
	// feed. It outlasts serveAllEvery (daemon) many times over; past it the
	// launch came to nothing.
	launchStreamKeep = 5 * time.Minute
)

type launchStreams struct {
	mu   sync.Mutex
	byID map[string]*launchStream
}

// launchStream is one open stream and what it told before a feed took it.
type launchStream struct {
	url, auth string
	raw       []byte
	cancel    context.CancelFunc
	heard     chan struct{} // closed at the first event or refusal
	hearOnce  sync.Once
	ended     chan struct{} // closed when the watch returned, err set
	err       error
	expire    *time.Timer // set while kept (launchStreamKeep)

	mu     sync.Mutex
	recs   []harness.Record
	size   int
	missed bool // more came than is kept
	status int  // the last answer to a connect, 0 for none
	// ctx and emit are the feed's, once it took the stream.
	ctx  context.Context
	emit func(harness.Record)
}

// openLaunchStream opens the event stream of a session just given the
// endpoint ep. The caller holds the session's endpoint operation, so no
// other launch of it runs.
func (e *Engine) openLaunchStream(a *adapter, id string, ep endpoint) {
	for _, name := range a.feedOrder {
		f := a.Feeds[name]
		if f.History == nil || kindOf(f.Kinds) != spec.KindSSE {
			continue
		}
		raw, err := rawOf(f.Kinds)
		r, ok := harness.LookupRunner(spec.KindSSE)
		if err != nil || !ok || bytes.Contains(raw, []byte("{{")) {
			return
		}
		ctx, cancel := context.WithCancel(e.ctx)
		ls := &launchStream{url: ep.url(), auth: ep.auth(), raw: raw, cancel: cancel, heard: make(chan struct{}), ended: make(chan struct{})}
		e.launchStr.mu.Lock()
		if e.launchStr.byID == nil {
			e.launchStr.byID = map[string]*launchStream{}
		}
		if old := e.launchStr.byID[id]; old != nil {
			old.expire.Stop()
			old.cancel()
		}
		e.launchStr.byID[id] = ls
		ls.expire = time.AfterFunc(launchStreamKeep, func() { e.removeLaunchStream(id, ls, true) })
		e.launchStr.mu.Unlock()
		env := harness.Env{SessionID: id, Endpoint: ls.url, Auth: ls.auth, Vars: map[string]string{}}
		watch := httpsrc.WithAnswered(harness.WithReadFailed(ctx, ls.failed), ls.answered)
		go func() {
			defer close(ls.ended)
			awaitListening(ctx, ep, e.scaled(launchStreamFast))
			ls.err = r.Watch(watch, harness.SourceSpec{Name: name, Kind: spec.KindSSE, Raw: raw}, env, ls.record)
		}()
		if len(a.Endpoint.Server) == 0 {
			return // the terminal is the server: it does not run yet
		}
		select {
		case <-ls.heard:
		case <-e.launching.Done():
		case <-time.After(launchStreamWait):
			e.cfg.Logf("harness: %s: its event stream did not open before its terminal started", a.Adapter.Adapter)
		}
		return
	}
}

// awaitListening waits until something listens on the endpoint's port, at
// most for limit.
func awaitListening(ctx context.Context, ep endpoint, limit time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	d := net.Dialer{Timeout: time.Second}
	for {
		if c, err := d.DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(ep.port)); err == nil {
			c.Close()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(launchStreamDial):
		}
	}
}

// takeLaunchStream gives a feed the stream opened at its agent's launch, once,
// if it is of the same endpoint and source.
func (e *Engine) takeLaunchStream(id string, src harness.SourceSpec, env harness.Env) *launchStream {
	if src.Kind != spec.KindSSE {
		return nil
	}
	e.launchStr.mu.Lock()
	ls := e.launchStr.byID[id]
	e.launchStr.mu.Unlock()
	if ls == nil || ls.url != env.Endpoint || ls.auth != env.Auth || !bytes.Equal(ls.raw, src.Raw) {
		return nil
	}
	if !e.removeLaunchStream(id, ls, false) {
		return nil
	}
	return ls
}

// removeLaunchStream lets go of ls if it is still the one kept for id, and
// closes it when asked to.
func (e *Engine) removeLaunchStream(id string, ls *launchStream, closeIt bool) bool {
	e.launchStr.mu.Lock()
	defer e.launchStr.mu.Unlock()
	if ls == nil || e.launchStr.byID[id] != ls {
		return false
	}
	delete(e.launchStr.byID, id)
	ls.expire.Stop()
	if closeIt {
		ls.cancel()
	}
	return true
}

// dropLaunchStream closes the stream no feed took: its endpoint is retired.
func (e *Engine) dropLaunchStream(id string) {
	e.launchStr.mu.Lock()
	ls := e.launchStr.byID[id]
	e.launchStr.mu.Unlock()
	e.removeLaunchStream(id, ls, true)
}

// attach gives what the stream told so far to a feed, then all that follows,
// until ctx or the stream ends.
func (ls *launchStream) attach(ctx context.Context, emit func(harness.Record)) error {
	defer ls.cancel()
	ls.mu.Lock()
	if ls.status != 0 {
		httpsrc.Answered(ctx, ls.status)
	}
	for _, rec := range ls.recs {
		emit(rec)
	}
	if ls.missed {
		// As after a drop: what is open may have closed. The conversation
		// is known from the first events, and its past is read.
		emit(harness.Record{Source: ls.recs[0].Source, At: time.Now(), Data: json.RawMessage(`{"type":"` + httpsrc.Reconnected + `"}`)})
	}
	ls.recs, ls.ctx, ls.emit = nil, ctx, emit
	ls.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ls.ended:
		return ls.err
	}
}

func (ls *launchStream) record(rec harness.Record) {
	defer ls.hearOnce.Do(func() { close(ls.heard) })
	ls.mu.Lock()
	defer ls.mu.Unlock()
	switch {
	case ls.emit != nil:
		ls.emit(rec)
	case ls.missed || len(ls.recs) >= maxHeld || ls.size+len(rec.Data) > historyBytesMax && len(ls.recs) > 0:
		ls.missed = true
	default:
		ls.recs = append(ls.recs, rec)
		ls.size += len(rec.Data)
	}
}

func (ls *launchStream) answered(status int) {
	if status != http.StatusOK {
		defer ls.hearOnce.Do(func() { close(ls.heard) })
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.status = status
	if ls.ctx != nil {
		httpsrc.Answered(ls.ctx, status)
	}
}

func (ls *launchStream) failed(err error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.ctx != nil {
		harness.ReadFailed(ls.ctx, err)
	}
}
