package dispatch

import (
	"context"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// withdraw takes the send back. took says this call did: only then is it
// certain the send was cancelled here, and only then may a caller tell a
// person so. The lane also lets go of a send whose receipt already says
// withdrawn, so it does not stay busy: the store took it back for a
// question or a new generation, or recorded a terminal result. untyped
// says nothing of it was typed: this call took it, or the store took it
// back before this lane ever claimed it. After a claim Enter may have
// gone, and the writer settles its projection itself.
func (l *Lane) withdraw(ctx context.Context, p *projection) (took, untyped bool, err error) {
	return l.withdrawAs(ctx, p, "")
}

// withdrawAs is withdraw with a reason for the receipt.
func (l *Lane) withdrawAs(ctx context.Context, p *projection, reason string) (took, untyped bool, err error) {
	if reason == "" {
		took, err = l.ledger.WithdrawPrompt(ctx, p.effect)
	} else {
		took, err = l.ledger.RefusePrompt(ctx, p.effect, reason)
	}
	gone := took
	if err == nil && !took && p.command != "" {
		var r workspace.Receipt
		if r, err = l.ledger.ReadReceipt(ctx, p.command); err == nil {
			gone = r.State == "withdrawn"
		}
	}
	if err != nil {
		l.storageFailure(err)
		return false, false, err
	}
	untyped = took || gone && !p.claimed.Load()
	if untyped {
		l.target.Withdraw(p.item)
	}
	if gone {
		l.forget(p.item.ID)
	}
	return took, untyped, nil
}
