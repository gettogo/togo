package dispatch

import (
	"reflect"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// sameRequest compares what a person sees of a request: its question,
// target, choices and their labels, deadline and how it is answered.
// checkLink compares the phone link against the same live read as the pin.
func sameRequest(a, b store.OpenRequest) bool {
	return a.Occurrence == b.Occurrence && a.Native == b.Native && a.RunNative == b.RunNative && a.Generation == b.Generation && a.Question == b.Question &&
		a.ResponseMode == b.ResponseMode && a.ExpiresAt == b.ExpiresAt &&
		reflect.DeepEqual(a.Form, b.Form) && reflect.DeepEqual(a.Action, b.Action) && reflect.DeepEqual(a.Choices, b.Choices)
}

// checkLink runs after the question print has matched. Only the offer
// reserved in that print can gain its first link. The store can lag this
// read, so check and close the phone copy even before the store names it.
func (t *target) checkLink(stored string, q engine.Question, apr Approvals) string {
	if t.linked != "" || t.approval || q.OfferLink == "" {
		if stored != t.linked || q.OfferLink != "" && q.OfferLink != t.linked {
			return requestChanged
		}
		return ""
	}
	if stored != "" && stored != q.OfferLink {
		return requestChanged
	}
	t.linked = q.OfferLink
	if _, ok := apr.Waiting(t.linked); !ok && ended(apr, t.linked) == answeredElsewhere {
		return answeredElsewhere
	}
	return ""
}
