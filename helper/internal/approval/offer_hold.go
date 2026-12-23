package approval

import (
	"context"
	"sync"

	"github.com/gettogo/togo/helper/internal/wire"
)

// OfferHold belongs to one reservation, even before OpenAsk has an id.
// Keep the notification pending for the agent's record, but refuse stale
// buttons once a reply may have gone out.
type OfferHold struct {
	mu     sync.Mutex
	held   bool
	update func()
}

type offerHoldKey struct{}

func (h *OfferHold) Bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, offerHoldKey{}, h)
}

func (h *OfferHold) Hold() {
	h.mu.Lock()
	h.held = true
	update := h.update
	h.update = nil
	h.mu.Unlock()
	// Never take the store lock under the reservation's lock.
	if update != nil {
		update()
	}
}

// With s.mu held, either open read-only or arrange to update this exact
// entry. A different ask with the same words cannot inherit the hold.
func (s *Store) bindOfferLocked(ctx context.Context, e *entry) {
	if e.a.Source != wire.SourceAsk || e.a.OfferID == "" {
		return
	}
	h, _ := ctx.Value(offerHoldKey{}).(*OfferHold)
	if h == nil {
		return
	}
	disable := func() {
		// Removing the options alone still allows a one-tap deny.
		e.a.Options, e.a.AllowText, e.a.Answerable = nil, false, notAnswerable()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held {
		disable()
		return
	}
	h.update = func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if e.state == statePending && s.entries[e.a.RequestID] == e {
			disable()
			s.cfg.Pub.Publish(wire.EventApprovalOpen, e.a.SessionID, openEvent(e))
		}
	}
}
