package dispatch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// unreadPatience bounds how long a queued prompt waits for the chat to
// show the prompt before it. A session file still being told from its
// neighbours is read every 2 seconds, plus a process listing, so it stays
// well above that. A "now" send waits only nowPatience.
const unreadPatience = 30 * time.Second

// errUnread: the prompt before this one is in the agent's record, but the
// chat has not read that far, so whether its turn runs is not known yet.
var errUnread = fmt.Errorf("%w: the turn before it is still being read", harness.ErrBusy)

// refusal ends a send for good and gives the person the reason in words.
type refusal struct {
	reason string
	kind   error
}

func (r *refusal) Error() string { return r.reason }
func (r *refusal) Unwrap() []error {
	return []error{r.kind, &harness.FallbackError{Reason: "source", Detail: r.reason}}
}

var errNotRead = errors.New(store.TurnUnread)

// unread is the last prompt this lane proved from the agent's record. The
// proof reads the record itself and can be ahead of the chat, which says
// whether the agent works. The next prompt touches the input line only
// once the chat has read past it.
type unread struct {
	anchor source.PromptAnchor
	proof  source.PromptIntake
	// until ends the wait, and is set when a prompt first has to wait: the
	// turn itself may run for hours before anything asks. A prompt admitted
	// before it is refused then; one sent later is a person's new decision.
	until time.Time
}

// settled lets the next prompt go, or says why it may not. The caller
// holds the writer, and the binding still names the lane's process.
func (l *Lane) settled(ctx context.Context, p *projection) error {
	l.mu.Lock()
	u := l.unread
	l.mu.Unlock()
	if u == nil {
		return nil
	}
	read, same := l.target.ReadPast(ctx, u.anchor, u.proof)
	if read {
		l.mu.Lock()
		if l.unread == u {
			l.unread = nil
		}
		l.mu.Unlock()
		return nil
	}
	now := time.Now()
	if u.until.IsZero() {
		u.until = now.Add(unreadPatience)
	}
	if !same && now.Before(u.until) {
		// Another file or conversation: this wait can never be met, and
		// the prompts behind it were not meant for what is there now.
		u.until = now
	}
	switch {
	case now.Before(u.until):
		return errUnread
	case p.admitted.After(u.until):
		return nil
	}
	return errNotRead
}

// refuseUnread takes back a prompt whose wait ended before the paste.
func (l *Lane) refuseUnread(ctx context.Context, p *projection, text string) error {
	took, _, err := l.withdrawAs(context.WithoutCancel(ctx), p, store.TurnUnread)
	if err != nil {
		return err
	}
	if took {
		l.target.NotSent(store.TurnUnread, text)
	}
	return &refusal{store.TurnUnread, errNotRead}
}

// giveUp takes back a "now" send that could not go in time.
func (l *Lane) giveUp(ctx context.Context, p *projection, why error) (untyped bool, out, err error) {
	if !errors.Is(why, errUnread) {
		_, untyped, err = l.withdraw(ctx, p)
		return untyped, why, err
	}
	_, untyped, err = l.withdrawAs(ctx, p, store.TurnUnread)
	return untyped, &refusal{store.TurnUnread, errNotRead}, err
}
