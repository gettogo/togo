package dispatch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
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
	// Its own words first: the kind may be a refusal with others.
	return []error{&harness.FallbackError{Reason: "source", Detail: r.reason}, r.kind}
}

var errNotRead = errors.New(store.TurnUnread)

// uncertainText is what version 1 is told of a prompt in doubt.
const uncertainText = "The agent may already have this prompt. Check the terminal before sending it again."

// recorded reports whether the agent's record already has the prompt.
func (l *Lane) recorded(ctx context.Context, r reader) bool {
	b, changed, ready := l.inspect(ctx, r)
	if changed || !ready {
		return false
	}
	_, err := l.target.Intake(ctx, r.promptProcess(b), r.Anchor, r.work.Text)
	return err == nil
}

// settled lets the next prompt go once the chat has read the turn before
// it, so that nothing is typed while it is unknown whether that turn runs.
// The caller holds the writer and has checked the binding.
func (l *Lane) settled(ctx context.Context, p *projection, text string) error {
	switch l.target.Barrier(ctx, p.admitted, l.patience) {
	case engine.BarrierWait:
		return errUnread
	case engine.BarrierExpired:
		return l.refuse(ctx, p, text, store.TurnUnread, errNotRead)
	case engine.BarrierChanged:
		return l.refuse(ctx, p, text, store.RecordReplaced, errNotRead)
	}
	return nil
}

// refuse takes back a prompt nothing of which was typed, for good.
func (l *Lane) refuse(ctx context.Context, p *projection, text, reason string, kind error) error {
	took, _, err := l.withdrawAs(context.WithoutCancel(ctx), p, reason)
	if err != nil {
		return err
	}
	if took {
		l.target.NotSent(reason, text)
	}
	return &refusal{reason, kind}
}

// giveUp takes back a "now" send that could not go in time.
func (l *Lane) giveUp(ctx context.Context, p *projection, why error) (untyped bool, out, err error) {
	if errors.Is(why, errEarlier) {
		_, untyped, err = l.withdrawAs(ctx, p, why.Error())
		return untyped, why, err
	}
	if !errors.Is(why, errUnread) {
		_, untyped, err = l.withdraw(ctx, p)
		return untyped, why, err
	}
	_, untyped, err = l.withdrawAs(ctx, p, store.TurnUnread)
	return untyped, &refusal{store.TurnUnread, errNotRead}, err
}

// maybeEntered settles a prompt whose text left the input line without
// this helper pressing Enter. Someone at the desk may have sent it, so it
// is never called not sent: the agent's record says it arrived, or it
// stays in doubt while the record is watched.
func (l *Lane) maybeEntered(ctx context.Context, p *projection, r reader, terminal bool, sent harness.SendResult) (harness.SendResult, error) {
	outcome := store.Sent
	if terminal || !l.current() {
		outcome = store.Ambiguous // no record to look in, or not ours to read
	}
	if outcome == store.Ambiguous {
		l.unproven(r)
	}
	if err := l.ledger.RecordDispatch(ctx, r.work.EffectID, outcome); err != nil {
		l.storageFailure(err)
		return sent, ErrUncertain
	}
	if outcome == store.Ambiguous {
		return sent, ErrUncertain
	}
	again, err := l.observe(r)
	if again && err == nil {
		again, err = l.doubt(ctx, r, true)
	}
	if again {
		l.follow(r)
	}
	if err == nil && sent.Item.ID == "" {
		// The chat shows the agent's own record of it, or soon will.
		l.target.Withdraw(p.item)
		sent.Item = p.item
		if u := p.item.User; u != nil {
			own := *u
			own.Queued = false
			sent.Item.User = &own
		}
	}
	return sent, err
}
