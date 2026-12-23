package dispatch

import (
	"context"
	"reflect"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// typedWait bounds a typed answer from its claim: the pane lease, the
// look, the keys and the wait for the dialog to go.
const typedWait = 15 * time.Second

// sendTyped types the chosen option into the approval's dialog, which
// must still be the one pinned (seen) and draw what the person was shown
// before each key. Once its claim is committed it is not cut short by the
// caller going away: keys stopped halfway leave a menu moved and nothing
// confirmed.
func sendTyped(ctx context.Context, t target, w store.Work, apr Approvals, eng Answerer) (store.AnswerOutcome, string) {
	id, n, asks := t.native, t.pick, asksAsSeen(t)
	shows := func(p detect.Prompt, screen string) bool {
		return terminal.ShowsAsked(t.agent, t.asked, p, screen) && terminal.SameDialog(t.seen, p)
	}
	if t.dialog {
		id, asks = t.linked, func(a wire.Approval) bool { return reflect.DeepEqual(a, t.seen) }
		shows = func(p detect.Prompt, _ string) bool {
			// The agent's record too: the same dialog can be drawn for its
			// next question before the approval store has read it.
			q, ok := eng.QuestionAt(context.WithoutCancel(ctx), t.session, t.native)
			return ok && q.Open && !q.Answered && q.Print == t.print && terminal.DrawsTheSame(t.seen, p)
		}
	} else {
		var err error
		if n, err = strconv.Atoi(w.ChoiceID); err != nil {
			return store.AnswerNotSent, requestChanged
		}
	}
	typing, cancel := context.WithTimeout(context.WithoutCancel(ctx), typedWait)
	defer cancel()
	end, why := apr.AnswerTyped(typing, approval.Typed{RequestID: id, N: n, Asks: asks, Shows: shows})
	switch {
	case end == approval.TypedTaken:
		// The dialog left the screen after our keys. That proves nothing
		// about who answered it: the record settles it.
		return store.AnswerSent, ""
	case end == approval.TypedDoubt:
		return store.AnswerAmbiguous, ""
	case why == approval.TypedElsewhere:
		return store.AnswerElsewhere, ""
	}
	return store.AnswerNotSent, why
}

// dialogStands reports whether the dialog pinned is still the one waiting.
func (t target) dialogStands(apr Approvals) bool {
	a, ok := apr.Waiting(t.linked)
	return ok && reflect.DeepEqual(a, t.seen)
}

// asksAsSeen is what an approval must be at each key of a typed answer:
// the whole approval the look before it pinned, every field of it, and
// the request the person saw. A field is never left out of it by name.
func asksAsSeen(t target) func(wire.Approval) bool {
	return func(a wire.Approval) bool { return reflect.DeepEqual(a, t.seen) && terminal.SameApproval(t.asked, a) }
}
