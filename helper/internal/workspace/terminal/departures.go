package terminal

import (
	"context"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// departure is a conversation that went offline in a session, as the
// record has not said yet.
type departure struct{ session, conv string }

// owing is what the worker knows of a departure it owes: when it may be
// tried again, how long it waited last after a refusal, and whether the
// refusal was logged.
type owing struct {
	retryAt time.Time
	delay   time.Duration
	refused bool
}

// maxDepartureDelay bounds the wait between two tries of a departure the
// store refused as invalid.
const maxDepartureDelay = time.Minute

// owe notes that the record must say the conversation left the session
// before anything of either goes on. Worker only.
func (t *Terminal) owe(session, conv string) {
	if session == "" {
		return
	}
	if t.owed == nil {
		t.owed = map[departure]*owing{}
	}
	k := departure{session, conv}
	if t.owed[k] == nil {
		t.owed[k] = &owing{}
	}
}

// stay drops a departure not written yet: the session shows the
// conversation again, so in the record it never left. Worker only.
func (t *Terminal) stay(session, conv string) {
	delete(t.owed, departure{session, conv})
}

// awaiting lists the sessions and conversations that wait for a departure:
// none of them is written before it is.
func (t *Terminal) awaiting() (sessions, convs map[string]bool) {
	sessions, convs = map[string]bool{}, map[string]bool{}
	for k := range t.owed {
		sessions[k.session], convs[k.conv] = true, true
	}
	return sessions, convs
}

// depart writes the departures that are due, each in a reading of its
// own, so nothing bundled with it can make the store refuse it. One the
// store took is done; one refused as invalid is logged once and tried
// again later each time, up to maxDepartureDelay; any other failure is
// tried again after Retry. Until then it counts as not written. Worker
// only.
func (t *Terminal) depart(ctx context.Context, st Store) {
	now := time.Now()
	for k, d := range t.owed {
		if wait := d.retryAt.Sub(now); wait > 0 {
			t.soon(wait)
			continue
		}
		err := st.RecordReading(ctx, store.Reading{ConversationID: k.conv,
			Conversation: &store.ConversationUpdate{SessionID: k.session, Availability: "offline", Departs: true}})
		switch {
		case err == nil:
			delete(t.owed, k)
			continue
		case errors.Is(err, store.ErrInvalid):
			if !d.refused {
				d.refused = true
				t.opt.Logf("terminal: %s: the store refused a departure: %v", k.session, err)
			}
			d.delay = min(max(2*d.delay, t.opt.Retry), maxDepartureDelay)
		default:
			t.opt.Logf("terminal: %s: the store could not be written; trying again", k.session)
			d.delay = t.opt.Retry
		}
		d.retryAt = now.Add(d.delay)
		t.soon(d.delay)
	}
}
