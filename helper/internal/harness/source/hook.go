package source

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Bus kinds.
const (
	BusHook       = "hook"
	BusStatusline = "statusline"
)

// Before a reader starts, keep up to one live queue per session and
// kind. The byte limit also bounds a burst of large tool results.
const (
	backlogSize  = 256
	backlogBytes = 8 << 20
)

// MaxPayload bounds a forwarded hook payload.
const MaxPayload = 256 << 10

// Payload is one forwarded hook or status line payload.
type Payload struct {
	Kind  string // BusHook or BusStatusline
	Event string // the agent's own hook event name; empty for the status line
	At    time.Time
	Data  json.RawMessage
}

// Bus carries hook payloads from local.hook to the hook and statusline
// feeds of the session they belong to.
type Bus struct {
	mu        sync.Mutex
	idle      *sync.Cond // signalled when a queued payload is done or a feed leaves
	backlog   hookQueues
	replacing hookQueues
	subs      map[busKey]map[*busSub]bool
	starting  map[string]int // sessions being started for a hook, by id
	// OnDeliver, when set, is told the session of every delivery, so the
	// engine can start serving a session the moment its agent speaks.
	OnDeliver func(session string)
}

type busKey struct{ session, kind string }

type pendingHooks struct {
	items    []Payload
	bytes    int
	expected map[string]bool // named readers that have not taken their copy yet
}

func (q *pendingHooks) push(p Payload) {
	q.items = append(q.items, p)
	q.bytes += len(p.Data)
	for len(q.items) > backlogSize || q.bytes > backlogBytes {
		q.bytes -= len(q.items[0].Data)
		q.items[0] = Payload{}
		q.items = q.items[1:]
	}
}

type busSub struct {
	ctx context.Context
	ch  chan Payload
	// queued counts startup and live payloads that the feed has not yet
	// finished with (under Bus.mu).
	queued int
}

// Hooks is the bus the daemon delivers to and the hook runners read.
var Hooks = NewBus()

// NewBus returns an empty bus.
func NewBus() *Bus {
	b := &Bus{
		backlog:   map[busKey]*pendingHooks{},
		replacing: map[busKey]*pendingHooks{},
		subs:      map[busKey]map[*busSub]bool{},
		starting:  map[string]int{},
	}
	b.idle = sync.NewCond(&b.mu)
	return b
}

type hookQueues map[busKey]*pendingHooks

func (queues hookQueues) pending(key busKey) *pendingHooks {
	if queues[key] == nil {
		queues[key] = new(pendingHooks)
	}
	return queues[key]
}

// Expect tells Drain a reader is starting. A stray hook for a session
// without a matching feed must not hold up daemon shutdown.
func (b *Bus) Expect(session, kind, name string) {
	key := busKey{session, kind}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.backlog.pending(key).expect(name)
}

// Starting tells Drain that session is being started for a payload it was
// sent, and which feeds read it is not known yet: its payloads count as
// unread until settled is called, once the readers are declared (Expect) or
// there are none.
func (b *Bus) Starting(session string) (settled func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.starting[session]++
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.starting[session]--; b.starting[session] <= 0 {
			delete(b.starting, session)
		}
		b.idle.Broadcast()
	}
}

// ExpectReplacement holds incoming calls while the pane is being
// respawned. Earlier calls still belong to the original readers.
func (b *Bus) ExpectReplacement(session, kind, name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.replacing.pending(busKey{session, kind}).expect(name)
}

func (q *pendingHooks) expect(name string) {
	if q.expected == nil {
		q.expected = make(map[string]bool)
	}
	q.expected[name] = true
}

// FinishReplacement gives the waiting calls to the replacement, or
// returns them to the original feeds in order if the pane did not change.
// It reports whether the replacement needs to start to read them.
func (b *Bus) FinishReplacement(session string, replaced bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	pending := false
	for _, kind := range []string{BusHook, BusStatusline} {
		key := busKey{session, kind}
		q := b.replacing[key]
		if q == nil {
			continue
		}
		delete(b.replacing, key)
		if replaced {
			b.backlog[key] = q
			pending = pending || len(q.items) > 0
		} else {
			for _, p := range q.items {
				b.deliverLocked(key, p)
			}
		}
	}
	b.idle.Broadcast()
	return pending
}

// Deliver hands a payload to the session's feeds. Oversized or malformed
// payloads are dropped; the rest are redacted first.
func (b *Bus) Deliver(session string, p Payload) {
	if (p.Kind != BusHook && p.Kind != BusStatusline) || len(p.Data) == 0 || len(p.Data) > MaxPayload || !json.Valid(p.Data) {
		return
	}
	p.Data = redact.JSON(p.Data)
	if p.At.IsZero() {
		p.At = time.Now()
	}
	b.mu.Lock()
	key := busKey{session, p.Kind}
	if q := b.replacing[key]; q != nil {
		q.push(p)
	} else {
		b.deliverLocked(key, p)
	}
	on := b.OnDeliver
	b.mu.Unlock()
	if on != nil {
		on(session)
	}
}

func (b *Bus) deliverLocked(key busKey, p Payload) {
	listening := false
	// Each reader takes its backlog under this same lock. A call can
	// be live for one feed and still pending for another.
	for s := range b.subs[key] {
		if s.ctx.Err() != nil {
			continue
		}
		listening = true
		select {
		case s.ch <- p:
			s.queued++
		default: // a stuck feed loses payloads rather than blocking hooks
		}
	}
	if q := b.backlog[key]; !listening || (q != nil && len(q.expected) > 0) {
		b.backlog.pending(key).push(p)
	}
}

// Forget drops a session's backlog.
func (b *Bus) Forget(session string) {
	b.mu.Lock()
	for _, kind := range []string{BusHook, BusStatusline} {
		key := busKey{session, kind}
		delete(b.backlog, key)
		delete(b.replacing, key)
	}
	b.idle.Broadcast()
	b.mu.Unlock()
}

// subscribe transfers the startup queue once, without a gap in Drain.
func (b *Bus) subscribe(ctx context.Context, key busKey, name string) (*busSub, []Payload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return nil, nil
	}
	s := &busSub{ctx: ctx, ch: make(chan Payload, backlogSize)}
	if b.subs[key] == nil {
		b.subs[key] = map[*busSub]bool{}
	}
	b.subs[key][s] = true
	if q := b.backlog[key]; q != nil && (len(q.expected) == 0 || q.expected[name]) {
		delete(q.expected, name)
		s.queued = len(q.items)
		if len(q.expected) > 0 {
			// A later push may evict and clear the oldest slot.
			return s, slices.Clone(q.items)
		}
		delete(b.backlog, key)
		return s, q.items
	}
	return s, nil
}

func (b *Bus) unsubscribe(key busKey, s *busSub) {
	b.mu.Lock()
	delete(b.subs[key], s)
	if len(b.subs[key]) == 0 {
		delete(b.subs, key)
	}
	b.idle.Broadcast()
	b.mu.Unlock()
}

// done reports that the feed has finished with one payload from its
// queue: its record is mapped, stored and published.
func (b *Bus) done(s *busSub) {
	b.mu.Lock()
	s.queued--
	if s.queued <= 0 {
		b.idle.Broadcast()
	}
	b.mu.Unlock()
}

// Subscribed reports whether a live feed reads the session's payloads.
func (b *Bus) Subscribed(session string) bool { return b.subscribed(session) }

// subscribed reports whether a feed reads the session's payloads.
func (b *Bus) subscribed(session string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[busKey{session, BusHook}]) > 0 || len(b.subs[busKey{session, BusStatusline}]) > 0
}

// queuedLocked counts the payloads delivered to the session's feeds (all
// sessions' for "") that the feeds have not finished with.
func (b *Bus) queuedLocked(session string) int {
	n := 0
	for _, queues := range []hookQueues{b.backlog, b.replacing} {
		for key, q := range queues {
			if (len(q.expected) > 0 || b.starting[key.session] > 0) && (session == "" || key.session == session) {
				n += len(q.items)
			}
		}
	}
	for key, subs := range b.subs {
		if session != "" && key.session != session {
			continue
		}
		for s := range subs {
			n += s.queued
		}
	}
	return n
}

// Drain waits until the feeds of session (every session for "") have
// finished with every payload delivered to them, or limit passes, and
// says whether they did. A hook's `togo hook` command has its answer once
// Deliver returned, before its feed read it, so a helper on its way out
// drains first: what it accepted is then stored for the next start
// (engine/hookstore.go). A feed that stops leaves its queue behind.
func (b *Bus) Drain(session string, limit time.Duration) bool {
	// The deadline is taken first: the timer fires no earlier, so a wait
	// that begins before it fires is woken by it.
	deadline := time.Now().Add(limit)
	timer := time.AfterFunc(limit, func() {
		b.mu.Lock()
		b.idle.Broadcast()
		b.mu.Unlock()
	})
	defer timer.Stop()
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.queuedLocked(session) > 0 {
		if !time.Now().Before(deadline) {
			return false
		}
		b.idle.Wait()
	}
	return true
}

// Hook streams a session's hook payloads (kind hook) or status line
// payloads (kind statusline) from Hooks.
type Hook struct {
	kind string
	bus  *Bus
}

// NewHook returns a hook or statusline runner over bus, for tests.
func NewHook(kind string, bus *Bus) Hook { return Hook{kind: kind, bus: bus} }

func (h Hook) Kind() string { return h.kind }

func (h Hook) busOrDefault() *Bus {
	if h.bus != nil {
		return h.bus
	}
	return Hooks
}

// Fetch is not offered: hook payloads only stream.
func (h Hook) Fetch(context.Context, harness.SourceSpec, harness.Env) (json.RawMessage, error) {
	return nil, harness.ErrNotStreaming
}

// Watch emits the session's matching payloads, the backlog first, until
// ctx ends.
func (h Hook) Watch(ctx context.Context, s harness.SourceSpec, env harness.Env, emit func(harness.Record)) error {
	var events []string
	var fields []string
	switch h.kind {
	case spec.KindHook:
		var hs spec.Hook
		_ = json.Unmarshal(s.Raw, &hs)
		events = hs.Events
	case spec.KindStatusline:
		var ss spec.Statusline
		_ = json.Unmarshal(s.Raw, &ss)
		fields = ss.Fields
	}
	want := BusHook
	if h.kind == spec.KindStatusline {
		want = BusStatusline
	}
	bus := h.busOrDefault()
	key := busKey{env.SessionID, want}
	sub, backlog := bus.subscribe(ctx, key, s.Name)
	if sub == nil {
		return nil
	}
	defer bus.unsubscribe(key, sub)
	send := func(p Payload) {
		if want == BusHook && len(events) > 0 && p.Event != "" && !slices.Contains(events, p.Event) {
			return
		}
		data := p.Data
		if len(fields) > 0 {
			data = Project(data, fields)
		}
		emit(harness.Record{Source: s.Name, At: p.At, Data: data})
	}
	for _, p := range backlog {
		send(p)
		bus.done(sub)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case p := <-sub.ch:
			send(p)
			bus.done(sub)
		}
	}
}

// Project keeps only the dotted fields of a JSON object (plus session_id,
// transcript_path and cwd, which identify the session).
func Project(raw json.RawMessage, fields []string) json.RawMessage {
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return raw
	}
	out := map[string]any{}
	keep := append([]string{"session_id", "transcript_path", "cwd"}, fields...)
	for _, f := range keep {
		parts := strings.Split(f, ".")
		var cur any = obj
		ok := true
		for _, p := range parts {
			m, isMap := cur.(map[string]any)
			if !isMap {
				ok = false
				break
			}
			if cur, ok = m[p]; !ok {
				break
			}
		}
		if !ok {
			continue
		}
		dst := out
		for _, p := range parts[:len(parts)-1] {
			next, isMap := dst[p].(map[string]any)
			if !isMap {
				next = map[string]any{}
				dst[p] = next
			}
			dst = next
		}
		dst[parts[len(parts)-1]] = cur
	}
	b, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	return b
}
