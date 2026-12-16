package rpc

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
)

// Optional is a capability a client must ask for in hello. It is returned,
// and its methods served, only on a stream whose first hello offered it
// while Available reported it ready. On every other stream its methods are
// unknown, exactly as they are to a helper that never heard of them, so a
// client that offers nothing sees no difference at all.
type Optional struct {
	Name    string
	Methods []string
	// Available reports whether this process can serve the capability now.
	// Nil means always.
	Available func() bool
	// MaxInFlight bounds how many of its calls run at once on one stream.
	// Without Schedule the stream waits for a slot at the bound.
	// Zero means defaultInFlight.
	MaxInFlight int
	// Schedule runs on the read loop before the handler starts. Non-empty
	// keys serialize handlers with the same key on this stream. When set,
	// the last slot is reserved for priority calls and excess calls get busy.
	Schedule func(method string, params json.RawMessage) (key string, priority bool)
	// Queued lists methods of which at most MaxRunning run at once; the
	// rest wait their turn in the order they arrived, up to MaxQueued
	// running and waiting, and past that are answered busy. A waiting call
	// whose client has left never runs.
	Queued     []string
	MaxRunning int
	MaxQueued  int
}

const defaultInFlight = 64

// MaxOptionalID bounds, as encoded, the id of a call to an optional
// capability. Such a stream may lower its frame size, and a reply, even an
// error, must fit it whatever the id; a longer id is refused at once.
const MaxOptionalID = 128

// replyHooks run once a call's reply has been written or has failed. Only
// the call's handler adds to them, before the reply is sent.
type replyHooks struct{ fns []func(written bool) }

type hooksKey struct{}

// AfterReply arranges for fn to run once the reply to ctx's call has been
// written, with true, or has failed or been replaced by an error, with
// false. A call that starts something the client must only see after its
// reply, or that must be counted until its reply is out, uses it. It
// reports false, and runs nothing, when ctx did not come from Serve.
func AfterReply(ctx context.Context, fn func(written bool)) bool {
	h, _ := ctx.Value(hooksKey{}).(*replyHooks)
	if h == nil {
		return false
	}
	h.fns = append(h.fns, fn)
	return true
}

type callIDKey struct{}

// CallID returns the JSON id of the call ctx belongs to, so a handler can
// size its reply to the frame it will travel in.
func CallID(ctx context.Context) json.RawMessage {
	id, _ := ctx.Value(callIDKey{}).(json.RawMessage)
	return id
}

// optionals indexes info.Optional by method for one stream.
type optionals struct {
	byMethod map[string]*optionalLane
}

// optionalLane is one capability's share of a stream.
type optionalLane struct {
	Optional
	slots    chan struct{}
	queued   map[string]bool
	fifo     fifo
	refusals chan struct{}
	mu       sync.Mutex
	tails    map[string]chan struct{}
}

func newOptionals(info HelperInfo) optionals {
	o := optionals{byMethod: map[string]*optionalLane{}}
	for _, opt := range info.Optional {
		n := opt.MaxInFlight
		if n <= 0 {
			n = defaultInFlight
		}
		lane := &optionalLane{Optional: opt, slots: make(chan struct{}, n), queued: map[string]bool{},
			refusals: make(chan struct{}, 1), fifo: fifo{max: max(opt.MaxRunning, 1), bound: max(opt.MaxQueued, 1)}}
		for _, m := range opt.Queued {
			lane.queued[m] = true
		}
		for _, m := range opt.Methods {
			o.byMethod[m] = lane
		}
	}
	return o
}

// offered reads the capabilities a hello offers. Version 1 helpers never
// looked at the field, so anything malformed counts as no offer rather
// than failing a hello that used to succeed.
func offered(params json.RawMessage) []string {
	var p struct {
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	var caps []string
	if json.Unmarshal(p.Capabilities, &caps) != nil {
		return nil
	}
	return caps
}

// negotiate settles the stream's optional capabilities on its first
// successful hello and returns the list to report. A later hello reports
// only what was settled and is offered again; it never adds anything,
// because methods already running were admitted under the first answer.
func negotiate(c *Conn, info HelperInfo, offers []string) []string {
	c.nmu.Lock()
	defer c.nmu.Unlock()
	if !c.greeted {
		c.greeted = true
		for _, opt := range info.Optional {
			if slices.Contains(offers, opt.Name) && (opt.Available == nil || opt.Available()) {
				if c.negotiated == nil {
					c.negotiated = map[string]bool{}
				}
				c.negotiated[opt.Name] = true
			}
		}
	}
	caps := info.Capabilities
	if caps == nil {
		caps = []string{}
	}
	for _, opt := range info.Optional {
		if c.negotiated[opt.Name] && slices.Contains(offers, opt.Name) {
			caps = append(slices.Clip(caps), opt.Name)
		}
	}
	return caps
}

// Negotiated reports whether this stream's hello settled capability name.
// It never waits for a write: the set has its own lock.
func (c *Conn) Negotiated(name string) bool {
	if c == nil {
		return false
	}
	c.nmu.Lock()
	defer c.nmu.Unlock()
	return c.negotiated[name]
}

// fifo admits calls in arrival order. take runs on the read loop, so the
// order of tickets is the order on the wire.
type fifo struct {
	mu      sync.Mutex
	running int
	max     int
	bound   int
	waiting []chan struct{}
}

// take returns whether the call may wait for a turn, and the turn to wait
// for; a nil turn means it runs now.
func (q *fifo) take() (chan struct{}, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running < q.max && len(q.waiting) == 0 {
		q.running++
		return nil, true
	}
	if q.running+len(q.waiting) >= q.bound {
		return nil, false
	}
	turn := make(chan struct{})
	q.waiting = append(q.waiting, turn)
	return turn, true
}

// wait reports whether the turn came before the client left.
func (q *fifo) wait(ctx context.Context, c *Conn, turn chan struct{}) bool {
	if turn == nil {
		return true
	}
	select {
	case <-turn:
		return true
	case <-c.gone:
	case <-c.done:
	case <-ctx.Done():
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if i := slices.Index(q.waiting, turn); i >= 0 {
		q.waiting = slices.Delete(q.waiting, i, i+1)
		return false
	}
	// The turn came as the client left: pass it on.
	q.handOnLocked()
	return false
}

func (q *fifo) done() {
	q.mu.Lock()
	q.handOnLocked()
	q.mu.Unlock()
}

func (q *fifo) handOnLocked() {
	if len(q.waiting) == 0 {
		q.running--
		return
	}
	close(q.waiting[0])
	q.waiting = q.waiting[1:]
}

// busy answers a queued call past the bound, in the words version 1
// already uses for a call the helper cannot take now.
func busy(id json.RawMessage) response {
	return failure(id, NewError(CodeConflict, map[string]string{"reason": "busy"}))
}
