package push

import (
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// maxSeenRequests caps how many request ids the Sender remembers. An
// approval lives at most a few TTLs, so the oldest ids are long settled.
const maxSeenRequests = 512

const (
	seenPushed   = 1 << iota // a needs_you for the request went out
	seenClosed               // the request closed: it never rings again
	seenAlerted              // an alert or Live Activity start reached the relay
	seenUpgrade              // an earlier id for this same prompt already rang
	seenReminded             // the one reminder already fired
	seenRestored             // the original delivery was before a restart
)

// requestSeen remembers which requests already rang or closed, so a
// needs_you push goes out at most once per request id and never after the
// request was answered, withdrawn or made moot.
type requestSeen struct {
	mu     sync.Mutex
	m      map[string]int
	order  []string
	phones map[string]map[string]string // request -> alerted phone -> notification id
}

// blocks reports whether a needs_you for id must not go out.
func (d *requestSeen) blocks(id string) bool {
	return d.has(id, seenPushed|seenClosed)
}

func (d *requestSeen) has(id string, flags int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.m[id]&flags != 0
}

// Keep the delivery history after close: the next open can replace that id.
func (d *requestSeen) mark(id string, state int) {
	if id == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.m == nil {
		d.m = map[string]int{}
	}
	_, known := d.m[id]
	d.m[id] |= state
	if known {
		return
	}
	d.order = append(d.order, id)
	if len(d.order) > maxSeenRequests {
		drop := len(d.order) - maxSeenRequests
		for _, old := range d.order[:drop] {
			delete(d.m, old)
			delete(d.phones, old)
		}
		d.order = append([]string(nil), d.order[drop:]...)
	}
}

// A screen reading can precede Claude's hook by a fraction of a second.
// Delay only that preview, without holding up closes or other sessions.
func (s *Sender) enqueue(ev wire.Event) {
	queue := func() {
		select {
		case s.queue <- ev:
		default:
			s.logf("push: queue full, dropped %s event", ev.Kind)
		}
	}
	if pl, ok := deref(ev.Payload).(wire.ApprovalOpenEvent); ok && !pl.Restored && pl.Replaces == "" {
		a := pl.Approval
		if a.Agent == "claude" && a.Source == wire.SourceScreen && a.Inspection != nil {
			time.AfterFunc(300*time.Millisecond, queue)
			return
		}
	}
	queue()
}

// Check on the sender's queue, before a delayed preview can reopen the
// retired request in the Live Activity. Only inherit an actual alert.
func (d *requestSeen) accept(ev wire.Event) bool {
	pl, ok := deref(ev.Payload).(wire.ApprovalOpenEvent)
	if !ok {
		return true
	}
	id := pl.Approval.RequestID
	if d.has(id, seenClosed) {
		return false
	}
	if pl.Replaces != "" && d.has(pl.Replaces, seenAlerted) {
		d.mark(id, seenAlerted|seenUpgrade)
		d.inheritPhones(id, pl.Replaces)
		if d.has(pl.Replaces, seenReminded) {
			d.mark(id, seenReminded)
		}
	}
	return true
}
