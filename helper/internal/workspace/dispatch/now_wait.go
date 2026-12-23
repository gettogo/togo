package dispatch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// nowPatience bounds how long an accepted "now" send waits for a moment
// in which it may go. A refusal before the claim is often only "not this
// instant" or "could not look": the lane is reading the pane, a look at
// the agent's process or record could not finish, the input line is not
// drawn yet. None of these says the agent is gone or at work, so none
// ends the send at once. It stays below laneSafety and well inside the
// writer's 30 seconds. What the send waited to be admitted (settle)
// counts towards it.
const nowPatience = 5 * time.Second

var (
	// errAtWork is a settled no: a complete look shows a turn running or
	// a question open. The send is refused at once, never held for later.
	errAtWork = fmt.Errorf("%w: the agent is at work or asking", harness.ErrBusy)
	// errMoved: a run or request began or ended while the send waited, so
	// it would land after something the person did not see when sending.
	errMoved = fmt.Errorf("%w: a turn or a question came and went while the send waited", harness.ErrBusy)
)

func atWork(b Binding) bool {
	return b.Complete && (b.ActiveRun != "" || len(b.OpenRequests) > 0)
}

// moved says a run or request began or ended since the complete look the
// send was admitted on: something happened the person did not see when
// sending. Entries that are no turn, such as a header or a title, do not
// count. A send admitted before the lane's own last prompt showed its
// turn lets that turn, and only it, begin and end: the person sent that
// prompt and saw it taken. A turn still running is caught as at work.
func moved(p *projection, b Binding) bool {
	seen := p.seen
	if seen == nil || !seen.Complete || !b.Complete || b.Events == seen.Events {
		return false
	}
	t := b.LastTurn
	own := p.ownPrompt != "" && t.Prompt == p.ownPrompt && t.First == seen.Events+1 && b.Events == seen.Events+t.Count
	return !own
}

// retryNow tries a "now" send again while it is still this lane's, not
// taken back, and refused only for a moment, until nowPatience has
// passed. A claim makes a send final either way: it was typed, or the
// store already took it back. A complete look at the agent at work, or
// a turn or a question that came and went since the send was admitted, ends the
// wait. What is left is withdrawn by the caller as not sent, which is then true.
func (l *Lane) retryNow(ctx context.Context, p *projection, out harness.SendResult, err error) (harness.SendResult, error) {
	deadline := time.Now().Add(nowPatience - p.gated)
	for wait := 50 * time.Millisecond; momentary(err) && time.Now().Before(deadline); wait = min(2*wait, 500*time.Millisecond) {
		if !l.current() || p.stopped.Load() || l.lookup(p.item.ID) != p {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-l.closed:
			return out, err
		case <-time.After(min(wait, time.Until(deadline))):
		}
		// Looked at even while the writer is held, so a turn or a
		// question that begins meanwhile ends the wait at once.
		if b, _ := l.binding(ctx); atWork(b) {
			return out, errAtWork
		} else if moved(p, b) {
			return out, errMoved
		}
		// A slow look may end past the bound: no delivery starts after it.
		if !time.Now().Before(deadline) {
			return out, err
		}
		out, err = l.deliver(ctx, p)
	}
	return out, err
}

// ownPrompt names the text prompt this lane entered last while b has
// counted nothing since, in the same conversation and generation. The
// lane proves a prompt from the agent's record itself, so its receipt can
// say applied before the projection behind the binding has taken that
// prompt's turn in. Once anything was counted, or the count is another,
// the entry is let go: moved then allows nothing.
func (l *Lane) ownPrompt(b Binding) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	o := l.own
	if o.prompt == "" || b.ConversationID != o.conv || b.Generation != o.gen || b.Events != o.events {
		l.own = ownEntry{}
		return ""
	}
	return o.prompt
}

func momentary(err error) bool {
	return errors.Is(err, harness.ErrBusy) && !errors.Is(err, errAtWork) && !errors.Is(err, errMoved)
}
