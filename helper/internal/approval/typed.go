package approval

import (
	"context"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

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
	// Checked again right before the confirm key: what the person saw is
	// compared whole at each key that decides, not only at the first.
	still := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return e.state == statePending && !s.dueLocked(e) && t.Asks(e.a)
	}
	sent, err := s.typeOption(held, session, fp, t.N, label, t.Shows, still)
	switch {
	case err == nil:
		s.closeIfPending(e, wire.ResolutionPhone)
		return TypedTaken, ""
	case sent:
		// The request stays open, as version 1 leaves it: the person
		// decides what happened, and nothing is typed for it again.
		s.doubted(e)
		return TypedDoubt, ""
	case errors.Is(err, errPromptGone):
		return TypedNone, TypedPromptGone
	case errors.Is(err, errNoOption):
		return TypedNone, TypedNoOption
	}
	return TypedNone, TypedUnavailable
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

// typeOption types the keys of the option labelled label into the dialog
// with fingerprint fp; the confirm key after moves goes only while still
// holds. sent reports whether a key was or may have been
// typed when it fails. Callers hold the pane lease.
func (s *Store) typeOption(ctx context.Context, id, fp string, n int, label string, shows func(detect.Prompt, string) bool, still func() bool) (sent bool, err error) {
	tgt := target(id)
	screen, err := s.firstCapture(ctx, tgt)
	if err != nil {
		return false, err
	}
	keys, err := keysShown(screen, fp, n, label, shows)
	if err != nil {
		return false, err
	}
	if n := len(keys); n > 1 && movesOnly(keys[:n-1]) {
		if sent, err := s.sendTyped(ctx, id, keys[:n-1]...); err != nil {
			return sent, err
		}
		// From here on keys went: whatever fails is a doubt.
		last, err := s.awaitShown(ctx, tgt, fp, n, label, shows)
		if err != nil {
			return true, err
		}
		if !still() {
			return true, errUnconfirmed
		}
		keys = last
		if _, err := s.sendTyped(ctx, id, keys...); err != nil {
			return true, err
		}
		return true, s.awaitTaken(ctx, tgt, fp)
	}
	if sent, err := s.sendTyped(ctx, id, keys...); err != nil {
		return sent, err
	}
	return true, s.awaitTaken(ctx, tgt, fp)
}

// keysShown reads the keys of the option labelled label from screen, when
// it shows the prompt with fingerprint fp as shows wants it.
func keysShown(screen, fp string, n int, label string, shows func(detect.Prompt, string) bool) ([]string, error) {
	p, ok := detect.Detect(screen)
	if !ok || p.Fingerprint != fp || !shows(p, screen) {
		return nil, errPromptGone
	}
	keys, ok := detect.KeysForOption(screen, fp, n, label)
	if !ok || len(keys) == 0 {
		return nil, errNoOption
	}
	return keys, nil
}

// sendTyped sends keys. A refusal before tmux is asked sent nothing; a
// failure from tmux may have sent some of them.
//
// Between the capture the keys were read from and the key itself the
// desk can answer and the agent draw its next dialog; a key then lands
// there. tmux can close that gap: "if-shell -F" with "#{C/r:...}", which
// searches the pane's content (tmux 3.1 and later), checks the screen
// and sends the key in one command the server runs at once. It needs one
// search per distinctive line, every regular expression escaped for both
// tmux's format and its regex, and a capture to find which lines those
// are; it is not done yet.
func (s *Store) sendTyped(ctx context.Context, id string, keys ...string) (sent bool, err error) {
	if err := canWrite(ctx, id); err != nil {
		return false, err
	}
	if err := s.cfg.Tmux.SendKeys(ctx, target(id), false, keys...); err != nil {
		return true, err
	}
	return true, nil
}

// awaitShown is awaitSelected with every capture checked by shows: the
// confirm key goes only onto the dialog the person saw.
func (s *Store) awaitShown(ctx context.Context, tgt, fp string, n int, label string, shows func(detect.Prompt, string) bool) ([]string, error) {
	deadline := time.Now().Add(answerSelect)
	for {
		screen, err := s.cfg.Tmux.CapturePane(ctx, tgt)
		if err != nil {
			return nil, err
		}
		keys, err := keysShown(screen, fp, n, label, shows)
		if err != nil {
			return nil, err
		}
		if len(keys) == 1 {
			return keys, nil
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return nil, errUnconfirmed
		}
		time.Sleep(answerPoll)
	}
}
