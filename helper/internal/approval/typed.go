package approval

import (
	"context"
	"errors"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The rule every key into a dialog follows, from version 1 and from the
// workspace alike, is written in keys.go, beside the one function that
// sends them: a key only to the request pinned, words only into its field
// seen open, and from the first key on nothing but the dialog seen gone
// ends an answer as typed; all else is a doubt, kept, and nothing more.
//
// The workspace types an answer into an agent's dialog the way version 1
// does: under the session's answer lock and the pane lease, from a fresh
// capture whose prompt has the approval's fingerprint, arrow moves first
// and the confirm key only once the cursor is on the option. Its person
// saw a request's record rather than the screen, so it asks more: the
// approval must still ask what that record holds, every capture the keys
// are read from must show it, and an approval past its expiry is not
// renewed here, since the renewal is a newer request than the one seen.
//
// What it reports is how far the keys went, never that the agent took
// them: the desk can answer at the same moment, and a dialog that left
// the screen says nothing about who answered it. So a typed answer keeps
// no decision or choice for the request's record to show.

// Typed is an answer the workspace types into the dialog of an approval.
type Typed struct {
	RequestID string
	// N is the option the person chose. Only its keys are typed, so a
	// wider choice such as "always allow" goes only when it was chosen.
	N int
	// Asks reports whether the approval, as it is now, still asks what
	// the person saw. It is called with the store's lock held.
	Asks func(wire.Approval) bool
	// Shows reports whether a capture of the pane shows what the person
	// saw, beyond what the prompt's fingerprint covers. Every capture keys
	// are read from must pass it.
	Shows func(p detect.Prompt, screen string) bool
}

// TypedEnd is how far a typed answer went.
type TypedEnd int

const (
	// TypedNone: not one key was typed; the reason says why.
	TypedNone TypedEnd = iota
	// TypedTaken: every key was typed and the dialog then left the
	// screen.
	TypedTaken
	// TypedDoubt: a key was or may have been typed, and then something
	// failed or the dialog stayed.
	TypedDoubt
)

// Reasons a typed answer typed nothing.
const (
	TypedElsewhere   = "answered_elsewhere"
	TypedClosed      = "request_closed"
	TypedChanged     = "request_changed"
	TypedExpired     = "expired"
	TypedTerminal    = "terminal_only"
	TypedBusy        = "busy"
	TypedPromptGone  = "prompt_gone"
	TypedNoOption    = "option_not_shown"
	TypedUnavailable = "input_unavailable"
	// TypedInDoubt: earlier keys for the request may still be read.
	TypedInDoubt = "answer_uncertain"
	// TypedNoField: the words' input field cannot be told as this
	// request's on screen (keys.go).
	TypedNoField = "field_unknown"
)

var errNoOption = errors.New("approval: the chosen option is not on screen")

// Keys that went out and were not seen taken leave their request in
// doubt: an agent that was only slow may still read them, and a second
// answer's key would land on whatever it shows next. So nothing is typed
// for that request again, by the workspace or by version 1, however long
// after and over a restart, until its dialog leaves the screen and the
// request closes; a person answers it in the terminal.

// doubted marks e in doubt and keeps that for a restart.
func (s *Store) doubted(e *entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.doubt = true
	s.saveLocked()
}

// unconfirmed is version 1's refusal of an answer whose keys did not take,
// which tells a person to look at the terminal.
func unconfirmed() error {
	return &api.CodeError{Code: rpc.CodeRefused, Data: map[string]string{"reason": wire.RefusedUnconfirmed}}
}

// AnswerTyped types option t.N into the dialog of approval t.RequestID
// and says how far it went. The caller has committed its claim to the
// answer before calling, and holds the session's answer lock in ctx or
// gets it here.
func (s *Store) AnswerTyped(ctx context.Context, t Typed) (TypedEnd, string) {
	s.mu.Lock()
	e, ok := s.entries[t.RequestID]
	var session string
	if ok && e.a.SessionID != nil && e.a.Source != wire.SourceAsk {
		session = *e.a.SessionID
	}
	s.mu.Unlock()
	switch {
	case !ok:
		return TypedNone, TypedClosed
	case session == "":
		return TypedNone, TypedChanged
	}
	ctx, done, err := panelock.AcquireAnswers(ctx, session)
	if err != nil {
		return TypedNone, TypedBusy
	}
	defer done()
	held, unlockPane, err := s.lockAnswer(ctx, e)
	if err != nil {
		return TypedNone, TypedBusy
	}
	defer unlockPane()
	fp, label, why := s.typedLocked(e, t)
	s.mu.Unlock()
	if why != "" {
		return TypedNone, why
	}
	// What the person saw is compared whole before each key, not only at
	// the first (keys.go).
	end, why, _ := s.typeKeys(held, keyed{session: session, fp: fp, shows: t.Shows,
		still: func() bool { return s.stillPinned(e, t.Asks) }, opt: &wire.Option{N: t.N, Label: label}})
	switch end {
	case TypedTaken:
		s.closeIfPending(e, wire.ResolutionPhone)
	case TypedDoubt:
		// The request stays open, as version 1 leaves it: the person
		// decides what happened, and nothing is typed for it again.
		s.doubted(e)
	}
	return end, why
}

// stillPinned reports whether the store still holds e as the request an
// answer is pinned to: open, not past its expiry, not in doubt, with no
// other announced command or change its dialog could stand for, and, for
// the workspace, the very approval it pinned (asks).
func (s *Store) stillPinned(e *entry, asks func(wire.Approval) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return e.state == statePending && !s.dueLocked(e) && !e.doubt && !s.redrawnLocked(e) && (asks == nil || asks(e.a))
}

// typedLocked says what to type for t, or why nothing. Callers hold s.mu.
func (s *Store) typedLocked(e *entry, t Typed) (fingerprint, label, why string) {
	if s.dueLocked(e) {
		// Past its expiry: version 1 would renew it first, which makes a
		// request the person has not seen.
		return "", "", TypedExpired
	}
	if e.state != statePending {
		switch e.resolution {
		case wire.ResolutionPhone, wire.ResolutionDesk:
			return "", "", TypedElsewhere
		case wire.ResolutionExpired:
			return "", "", TypedExpired
		}
		return "", "", TypedClosed
	}
	switch {
	case e.a.Answerable != nil && !*e.a.Answerable:
		return "", "", TypedTerminal
	case e.doubt:
		return "", "", TypedInDoubt
	case e.fingerprint == "" || s.redrawnLocked(e):
		return "", "", TypedPromptGone
	case t.Asks == nil || t.Shows == nil || !t.Asks(e.a):
		return "", "", TypedChanged
	}
	for _, o := range e.a.Options {
		if o.N == t.N {
			return e.fingerprint, o.Label, ""
		}
	}
	return "", "", TypedChanged
}
