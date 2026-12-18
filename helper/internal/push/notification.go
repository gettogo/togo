package push

import (
	"context"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Message is one push before it is sealed for each device.
type Message struct {
	Plaintext wire.PushPlaintext
	inspected bool
	replacing bool
	// Kind is the relay kind: alert, or background for clear.
	Kind       string
	CollapseID string
	// watchAlert sends an alert to Watch devices as an alert rather than
	// silently: a phone's Live Activity stands in for its own alert, so
	// nothing is mirrored to the Watch.
	watchAlert bool
	// skip names devices the push does not go to: their app is on screen.
	skip map[string]bool
	// only, when set, limits the push to these devices: the ones skipped
	// when it first went out.
	only map[string]bool
}

// A silent background update cannot replace a visible notification on
// iOS. The released app removes it on clear. Keep the one tap until
// the prompt really closes. The old id is never accepted for an answer.
func (s *Sender) keepNotification(d Device, m *Message) bool {
	if d.EffectivePlatform() != wire.PlatformIOS {
		return false
	}
	id := m.Plaintext.RequestID
	tap := s.requests.tap(id, d.DeviceID)
	if m.replacing {
		return tap != "" || s.requests.has(id, seenRestored)
	}
	if m.Plaintext.Kind != wire.PushNeedsYou || tap == "" || tap == id {
		return false
	}
	if m.Plaintext.Reminder {
		// Replace the visible notification rather than stacking them.
		m.CollapseID = tap
		return false
	}
	// An upsert with a new id would count this prompt twice in the
	// old widget. The existing notification is the delivery here.
	return m.Kind == relayBackground
}

func (d *requestSeen) phoneAlert(id, phone, collapse string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.phones == nil {
		d.phones = map[string]map[string]string{}
	}
	if d.phones[id] == nil {
		d.phones[id] = map[string]string{}
	}
	d.phones[id][phone] = collapse
}

func (d *requestSeen) tap(id, phone string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.phones[id][phone]
}

func (d *requestSeen) inheritPhones(id, old string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.phones[old]) > 0 {
		d.phones[id] = d.phones[old]
	}
}

// Retired ids travel with the pending entry across helper restarts,
// when the sender can no longer know which phone received which alert.
func (s *Sender) clearRetired(ctx context.Context, ev wire.Event, m Message) {
	closed, ok := deref(ev.Payload).(wire.ApprovalClosedEvent)
	if !ok || closed.Replaced {
		return
	}
	for _, id := range closed.Retired {
		m.Plaintext.RequestID, m.CollapseID = id, id
		s.deliver(ctx, m, func(d Device) bool {
			return d.EffectivePlatform() == wire.PlatformIOS && (s.requests.tap(id, d.DeviceID) == id || !s.requests.has(id, seenClosed) || s.requests.has(id, seenRestored))
		})
	}
}
