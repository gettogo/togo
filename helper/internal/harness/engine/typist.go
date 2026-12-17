package engine

import (
	"context"
	"errors"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// SessionTypist types through the session service's sendText path (one
// bracketed paste, then Enter once the screen shows it) and sends
// allow-listed keys with tmux, each under the pane's one lock (panelock),
// as answers and prompts are.
type SessionTypist struct {
	Sessions *session.Service
	Tmux     *tmux.Client
	// Status is the hub's status, so sendText refuses the same sessions it
	// refuses for the reply bar.
	Status func(id string) (string, *wire.SessionExit)
}

var _ harness.Typist = SessionTypist{}

// Type pastes text into the session's pane. whenIdle is handled by the
// engine, which knows the agent's state. Text left without Enter is a
// fallback that carries the reason to the phone.
func (t SessionTypist) Type(ctx context.Context, id, text string, submit, _ bool) error {
	status := ""
	var exit *wire.SessionExit
	if t.Status != nil {
		status, exit = t.Status(id)
	}
	if status == "working" {
		// sendText's own refusal is about approvals and exits; a working
		// agent accepts typed input.
		status = ""
	}
	if !currentTarget(ctx, id) {
		return errNotSent
	}
	err := t.Sessions.SendText(ctx, id, text, submit, status, exit)
	if withheld, ok := errors.AsType[*session.WithheldError](err); ok {
		return &harness.FallbackError{Reason: "source", Detail: withheld.Message, Typed: withheld.Typed}
	}
	return err
}

// TypeKeys types text as keystrokes, not as a paste. A harness offers its
// commands, and filters a list, as keys arrive; pasted text does neither
// in some of them (Pi, Kimi). Only printable text on one line is sent.
func (t SessionTypist) TypeKeys(ctx context.Context, id, text string) error {
	if _, err := session.ValidateID(id); err != nil {
		return err
	}
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return errors.New("harness: text has a control character")
		}
	}
	ctx, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	if !currentTarget(ctx, id) {
		return errNotSent
	}
	if panelock.Stopped(ctx, id, 0) {
		return errStopped
	}
	return t.Tmux.SendKeys(ctx, "="+id+":", true, text)
}

// Keys sends named keys from the allow list, the stop chords an
// until-idle interrupt sends, or the keys that clear an input line (the
// engine checks which keys a route may send).
func (t SessionTypist) Keys(ctx context.Context, id string, keys ...string) error {
	if _, err := session.ValidateID(id); err != nil {
		return err
	}
	for _, k := range keys {
		if !spec.AllowedKeys[k] && !spec.StopKeys[k] && !spec.InputKeys[k] && !spec.MenuKeys[k] && !spec.MenuChord(k) {
			return errors.New("harness: key not allowed")
		}
	}
	ctx, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	if !currentTarget(ctx, id) {
		return errNotSent
	}
	if panelock.Stopped(ctx, id, 0) {
		return errStopped
	}
	return t.Tmux.SendKeys(ctx, "="+id+":", false, keys...)
}

// errStopped: a stop was sent while this sequence held the pane.
var errStopped = errors.New("harness: a stop was sent; the rest was not typed")

// StopKeys sends a stop's keys (spec.StopKeys and the interrupt keys) at
// once, without waiting for the pane: a stop never waits behind a write.
// A sequence holding the pane sends no further key after it.
func (t SessionTypist) StopKeys(ctx context.Context, id string, keys ...string) error {
	if _, err := session.ValidateID(id); err != nil {
		return err
	}
	for _, k := range keys {
		if !spec.StopKeys[k] && !spec.AllowedKeys[k] {
			return errors.New("harness: key not allowed")
		}
	}
	panelock.Stop(id)
	return t.Tmux.SendKeys(ctx, "="+id+":", false, keys...)
}
