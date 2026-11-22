package enginetest

import (
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// orderState lets a test pick the order of two things the helper runs on
// goroutines of their own: the engine's handling of an approval's open
// event (engine.Observe runs approvalOpened on its own goroutine) and the
// return of the engine's OpenAsk call. Real scheduling may run either
// late; a test holds them to reach that order every time.
type orderState struct {
	omu     sync.Mutex
	holding bool
	held    []wire.Event
	// holdingCloses keeps approval closed events back the same way, until
	// a test waits for the close to show (WaitResolved).
	holdingCloses bool
	askGate       chan struct{}
	askEnter      chan struct{}
}

// HoldApprovalOpens keeps the approval open events from the engine until
// the returned function is called, which hands them over in order.
func (r *Rig) HoldApprovalOpens() (release func()) {
	r.omu.Lock()
	r.holding = true
	r.omu.Unlock()
	return func() {
		r.omu.Lock()
		held := r.held
		r.holding, r.held = false, nil
		r.omu.Unlock()
		if e := r.engine(); e != nil {
			for _, ev := range held {
				e.Observe(ev)
			}
		}
	}
}

// holdEvent reports whether ev is kept back by HoldApprovalOpens or
// HoldApprovalCloses, keeping it.
func (r *Rig) holdEvent(ev wire.Event) bool {
	r.omu.Lock()
	defer r.omu.Unlock()
	switch {
	case r.holding && ev.Kind == wire.EventApprovalOpen:
	case r.holdingCloses && ev.Kind == wire.EventApprovalClosed:
	default:
		return false
	}
	r.held = append(r.held, ev)
	return true
}

// HoldApprovalCloses keeps the approval closed events from the engine
// (engine.Observe runs approvalClosed on its own goroutine, so real
// scheduling may run it late) until WaitResolved asks for the close: what
// happens before that wait, the engine has not taken the close yet.
func (r *Rig) HoldApprovalCloses() {
	r.omu.Lock()
	r.holdingCloses = true
	r.omu.Unlock()
}

// WaitResolved hands the engine any approval closed events
// HoldApprovalCloses kept, then waits until the chat shows approval
// request reqID resolved.
func (r *Rig) WaitResolved(reqID string, limit time.Duration) State {
	r.T.Helper()
	r.omu.Lock()
	var closes, rest []wire.Event
	for _, ev := range r.held {
		if ev.Kind == wire.EventApprovalClosed {
			closes = append(closes, ev)
		} else {
			rest = append(rest, ev)
		}
	}
	r.held, r.holdingCloses = rest, false
	r.omu.Unlock()
	if e := r.engine(); e != nil {
		for _, ev := range closes {
			e.Observe(ev)
		}
	}
	return r.SettleUntil(limit, func(st State) bool {
		for _, it := range st.Items {
			if it.Approval != nil && it.Approval.RequestID == reqID && it.Approval.Resolved != "" {
				return true
			}
		}
		return false
	})
}

// GateAsks makes the engine's next OpenAsk calls wait, once the store has
// opened the ask, until release is called. entered receives once per
// call that reached the gate.
func (r *Rig) GateAsks() (entered <-chan struct{}, release func()) {
	r.omu.Lock()
	defer r.omu.Unlock()
	gate, enter := make(chan struct{}), make(chan struct{}, 16)
	r.askGate, r.askEnter = gate, enter
	var once sync.Once
	return enter, func() {
		once.Do(func() {
			r.omu.Lock()
			r.askGate, r.askEnter = nil, nil
			r.omu.Unlock()
			close(gate)
		})
	}
}

// waitAskGate blocks an OpenAsk call at the gate GateAsks set, if any.
func (r *Rig) waitAskGate() {
	r.omu.Lock()
	gate, enter := r.askGate, r.askEnter
	r.omu.Unlock()
	if gate == nil {
		return
	}
	select {
	case enter <- struct{}{}:
	default:
	}
	<-gate
}
