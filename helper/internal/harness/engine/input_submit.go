package engine

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

// Enter follows typed text only on a read of the screen that shows it, by
// the one rule every sender shares (session.TypedCheck). A read that
// failed, a line that is gone and a line that reads something else are
// each no ground for it, the first Enter or a repeated one.

// typedCheck starts the shared check for text about to be typed, from the
// screen as it is now. With no screen to compare with, text counts as
// shown only on a row that holds nothing else. The check carries the
// rows-under-the-line exception (ListedBy): these panes offer their
// completion list under whatever stands in the line, and its caller —
// confirmSubmit's dismiss and re-read, closePopup — judges that list
// from the same rows before any repeated Enter.
func (e *Engine) typedCheck(ctx context.Context, s *sess, text string) *session.TypedCheck {
	before := ""
	if e.cfg.Screen != nil {
		before, _ = e.cfg.Screen(ctx, s.id)
	}
	return session.NewTypedCheck(s.ad.Adapter.Adapter, before, text).ListedBy(commandList(s))
}

// commandList returns the shape of the selected row of the harness's
// own command list (input.list), nil when its adapter declares none:
// then no row that opens like an input line may stand under a command.
func commandList(s *sess) *regexp.Regexp {
	if s.ad.Input == nil || s.ad.Input.List == "" {
		return nil
	}
	re, err := regexp.Compile(s.ad.Input.List)
	if err != nil {
		return nil // the adapter's parse refuses it; nothing passes as a list
	}
	return re
}

// errUnread is what a screen that could not be read shows of typed text.
var errUnread = errors.New("its screen could not be read")

// typedAt reads the screen once and returns the row the typed text ends
// on, or why the screen does not count as showing it.
func (e *Engine) typedAt(ctx context.Context, s *sess, check *session.TypedCheck) (int, error) {
	screen, err := e.cfg.Screen(ctx, s.id)
	if err != nil {
		return -1, errUnread
	}
	at, why := check.Where(screen)
	if why == nil {
		// The command's list may stand under the line (that is what it
		// is for); a modal standing at or above it would take the Enter.
		why = check.DialogOver(screen)
	}
	return at, why
}

// notEntered is the refusal for typed text that got no Enter. why, from
// the shared check, says what the screen showed instead.
func notEntered(s *sess, why error) error {
	return &harness.FallbackError{Reason: "source",
		Detail: s.ad.Name + " was not given Enter: " + why.Error() + ". Check the terminal."}
}

// typedIn reports whether a reading shows what was typed: the input line
// holds it and nothing else, or the screen shows it by the shared rule (a
// prompt of several lines, or one the line wraps, is more than the line's
// one row).
func typedIn(r lineRead, text string, check *session.TypedCheck) bool {
	return r.err == nil && r.found && (session.VerifyTypedLine(r.text, text) == nil || check.Shown(r.screen) == nil)
}

// confirmSubmit checks that Enter took text out of the input line, and
// presses it again after the dismiss keys when it did not.
func (e *Engine) confirmSubmit(ctx context.Context, s *sess, text string, check *session.TypedCheck) error {
	in := s.ad.Input
	if in == nil || e.cfg.Screen == nil {
		return nil
	}
	for try := 0; ; try++ {
		if e.waitSubmitted(ctx, s, text) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := e.lineNow(ctx, s)
		switch {
		case now.err != nil:
			// No read says the text went, and none that it is still
			// there: it is not called sent, and Enter is not repeated.
			// Uncertain: a queued prompt is not typed again either,
			// because its text may be in the line now.
			return &harness.FallbackError{Reason: "source", Uncertain: true,
				Detail: s.ad.Name + "’s screen could not be read after Enter, so it is not known whether this was sent. Check the terminal."}
		case !now.found || now.text == "":
			return nil // taken a moment after the wait ended
		case typedIn(now, text, check):
			if try >= submitRetries {
				return &harness.FallbackError{Reason: "source", Typed: true,
					Detail: s.ad.Name + " did not take Enter: “" + clipText(text) + "” is still in its input line. Check the terminal."}
			}
		case !isCommand(text) && holds(now.text, text):
			// The line holds a piece of the prompt and the screen does not
			// show the whole of it: not another's text to wipe, and no
			// ground for another Enter.
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " did not take Enter, and its screen does not show the whole prompt; Enter was not pressed again. Check the terminal."}
		default:
			// Something else is in the line now (a completion the popup
			// applied): pressing Enter again would run that instead.
			_ = e.clearInput(ctx, s)
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " changed the command in its input line to “" + clipText(now.text) + "”. Nothing was run."}
		}
		if len(in.Dismiss) > 0 {
			if err := e.cfg.Typist.Keys(ctx, s.id, in.Dismiss...); err != nil {
				return err
			}
			if !e.pause(ctx) {
				return ctx.Err()
			}
			// Read the line back before pressing Enter again: a dismiss can
			// leave something else there, and a blind Enter would run it.
			// A list still drawn under the line takes that Enter too, so
			// it is read again here as it was before the first one.
			if now = e.lineNow(ctx, s); !typedIn(now, text, check) {
				return &harness.FallbackError{Reason: "source", Uncertain: true,
					Detail: s.ad.Name + "’s input line no longer shows what was typed; Enter was not pressed again. Check the terminal."}
			}
			if check.DrawnUnder(now.screen) {
				return &harness.FallbackError{Reason: "source", Typed: true,
					Detail: s.ad.Name + " kept a list open under its input line; Enter was not pressed again, and “" + clipText(text) + "” is still in the line. Check the terminal."}
			}
		}
		if check.DialogOver(now.screen) != nil {
			// A modal over the line would take the Enter meant for it.
			return &harness.FallbackError{Reason: "source", Typed: true,
				Detail: s.ad.Name + " shows a dialog over its input line; Enter was not pressed again, and “" + clipText(text) + "” is still in the line. Check the terminal."}
		}
		if err := e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
			return err
		}
	}
}

// waitSubmitted polls until the input line no longer holds text, or
// submitWait passes. A line that is gone (the harness opened a picker or a
// login box) counts as submitted; for a command, a line holding anything
// does not. Nor does a screen that could not be read: that says nothing.
func (e *Engine) waitSubmitted(ctx context.Context, s *sess, text string) bool {
	deadline := time.Now().Add(e.confirmWait(submitWait))
	command := isCommand(text)
	for {
		// A command was submitted only when the line is empty (or gone):
		// a line holding other text is a completion that took the Enter.
		r := e.lineNow(ctx, s)
		if r.err == nil && (!r.found || r.text == "" || !command && !holds(r.text, text)) {
			return true
		}
		if time.Now().After(deadline) || !e.pause(ctx) {
			return false
		}
	}
}

// typeChecked types text into an empty input line and, with submit,
// confirms Enter took it. A slash command goes in without Enter first when
// the adapter names keys that close a completion popup: seen live on omp
// 18.16, Enter on the popup applies the highlighted completion and keeps
// it in the line, so "/switch anthropic/claude-opus-5-5" could become
// another model's id, sit unsent, and be wiped by the next prompt. The
// popup is closed, the line must still read exactly what was typed with
// no list left under it, and only then is Enter pressed.
func (e *Engine) typeChecked(ctx context.Context, s *sess, text string, submit bool) error {
	e.waitInputLine(ctx, s)
	if err := e.clearInput(ctx, s); err != nil {
		return err
	}
	if !submit {
		return e.cfg.Typist.Type(ctx, s.id, text, false, false)
	}
	if s.ad.Input == nil && e.cfg.Screen != nil && isCommand(text) {
		return e.genericSubmit(ctx, s, text)
	}
	check := e.typedCheck(ctx, s, text)
	if e.dismissFirst(s, text) {
		if err := e.cfg.Typist.Type(ctx, s.id, text, false, false); err != nil {
			return err
		}
		if err := e.closePopup(ctx, s, text, check); err != nil {
			return err
		}
		if err := e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
			return err
		}
		return e.confirmSubmit(ctx, s, text, check)
	}
	if err := e.cfg.Typist.Type(ctx, s.id, text, true, false); err != nil {
		return err
	}
	return e.confirmSubmit(ctx, s, text, check)
}

// isCommand reports a typed slash command.
func isCommand(text string) bool { return strings.HasPrefix(strings.TrimSpace(text), "/") }

// dismissFirst reports whether text is a command typed into a line whose
// completion popup the adapter can close.
func (e *Engine) dismissFirst(s *sess, text string) bool {
	in := s.ad.Input
	return in != nil && len(in.Dismiss) > 0 && e.cfg.Screen != nil && isCommand(text)
}

// closePopup waits for the typed command to show in the input line, sends
// the dismiss keys, and checks the line still reads the command in full
// with nothing new drawn under it. A line that reads something else is
// cleared, and neither it, nor a line that cannot be read, nor one whose
// popup stayed open is submitted: Enter there would go to the popup.
func (e *Engine) closePopup(ctx context.Context, s *sess, text string, check *session.TypedCheck) error {
	deadline := time.Now().Add(e.scaled(submitWait))
	for {
		r := e.lineNow(ctx, s)
		if r.found && session.VerifyTypedLine(r.text, text) == nil {
			break
		}
		if time.Now().After(deadline) {
			// A line that wraps or is not drawn yet: go on, the read after
			// the dismiss keys decides.
			break
		}
		if !e.pause(ctx) {
			return ctx.Err()
		}
	}
	if err := e.cfg.Typist.Keys(ctx, s.id, s.ad.Input.Dismiss...); err != nil {
		return err
	}
	// The popup goes with the agent's next draw: the reads go on until
	// one shows it gone, for as long as a clear is given to show.
	deadline = time.Now().Add(e.scaled(clearSettle))
	for {
		if !e.pause(ctx) {
			return ctx.Err()
		}
		r := e.lineNow(ctx, s)
		switch {
		case r.err != nil || !r.found:
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + "’s input line is not on screen; Enter was not pressed. Check the terminal."}
		case session.VerifyTypedLine(r.text, text) != nil:
			_ = e.clearInput(ctx, s)
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " changed the command in its input line to “" + clipText(r.text) + "”. Nothing was run."}
		case check.DialogOver(r.screen) != nil:
			// A modal standing over the line takes the Enter meant for
			// the command; the list under the line is the only thing the
			// dismiss keys were for.
			return notEntered(s, session.ErrDialogOverInput)
		case !check.DrawnUnder(r.screen):
			return nil
		case time.Now().After(deadline):
			return &harness.FallbackError{Reason: "source", Typed: true,
				Detail: s.ad.Name + " kept a list open under its input line; Enter was not pressed, and “" + clipText(text) + "” is still in the line. Check the terminal."}
		}
	}
}
