package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// statusAwaitingApproval is the status of a session waiting on an approval.
const statusAwaitingApproval = "needs_you"

// ReplyRefusedError means a reply was not typed because the pane is not an
// agent waiting for input. Reason is the protocol's -32006 data.reason:
// wire.ConflictShell, wire.ConflictNeedsYou or wire.ConflictEnded.
type ReplyRefusedError struct {
	Reason string
}

// Error names the reason.
func (e *ReplyRefusedError) Error() string { return "reply refused: " + e.Reason }

// ValidateSendText checks reply text against the protocol: 1 to
// wire.MaxSendText Unicode scalar values of valid UTF-8 with no control
// character other than newline. That keeps out escape sequences, including
// the end of a bracketed paste, carriage returns and tabs. A rejection is
// an *InvalidParamsError with Reason wire.ReasonText; its message never
// quotes the text.
func ValidateSendText(text string) error {
	bad := func(msg string) error { return &InvalidParamsError{Reason: wire.ReasonText, Msg: msg} }
	switch n := utf8.RuneCountInString(text); {
	case text == "":
		return bad("text must not be empty")
	case !utf8.ValidString(text):
		return bad("text is not valid UTF-8")
	case n > wire.MaxSendText:
		return bad(fmt.Sprintf("text has %d characters, the limit is %d", n, wire.MaxSendText))
	case strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }):
		return bad("text contains a control character")
	}
	return nil
}

// SendText types text into a managed session's pane as one bracketed paste
// and, when submit is set, presses Enter once the pane's screen shows it;
// a screen that does not gets no Enter, and the call fails. status and
// exit are the session's status as the app sees it (the hub's view); an
// empty status falls back to what tmux reports. Nothing is typed, and the
// error is a *ReplyRefusedError, when the session runs the plain shell,
// waits on an approval, has ended or exited, failed with an exit code, or
// has a shell in the foreground of its pane, where the text would run as
// a command. The text is never logged or put in an error.
func (s *Service) SendText(ctx context.Context, id, text string, submit bool, status string, exit *wire.SessionExit) error {
	if err := requireManaged(id); err != nil {
		return err
	}
	if err := ValidateSendText(text); err != nil {
		return err
	}
	// One reply at a time per session: the checks, the paste, the settle
	// and Enter of two replies must not interleave into one submission.
	// The pane's one lock (panelock): an answer typing keys into a dialog
	// must not interleave with them either.
	// Taken for this request only: a request that ends while it waits
	// types nothing (the app's retry must not send it twice).
	ctx, release, err := panelock.Acquire(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	sess, err := s.find(ctx, id)
	if err != nil {
		return err
	}
	if reason := replyRefusal(sess.Agent, cmp.Or(status, sess.Status), exit); reason != "" {
		return &ReplyRefusedError{Reason: reason}
	}
	if sess.Status == statusExited {
		return &ReplyRefusedError{Reason: wire.ConflictEnded}
	}
	target := "=" + id + ":"
	cmd, err := s.Tmux.PaneCommand(ctx, target)
	if err != nil {
		return notFoundOr(err, id)
	}
	if isShell(cmd, s.shell()) {
		return &ReplyRefusedError{Reason: wire.ConflictEnded}
	}
	if err := typeReply(ctx, s.Tmux, id, text, submit, sleepCtx); err != nil {
		return notFoundOr(err, id)
	}
	return nil
}

// knownShells are the shells whose name in the foreground of an agent's
// pane means the agent is gone and the text would run as a command.
var knownShells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true,
	"mksh": true, "tcsh": true, "csh": true, "nu": true, "pwsh": true,
}

// isShell reports whether cmd, a pane's foreground command, is a shell:
// a known one or the login shell. A login shell reports a leading "-". The
// list matters on macOS, where /bin/sh runs bash and reports as bash.
func isShell(cmd, loginShell string) bool {
	cmd = strings.TrimPrefix(cmd, "-")
	return knownShells[cmd] || cmd == filepath.Base(loginShell)
}

// replyPane is the part of the tmux client a reply uses.
type replyPane interface {
	PasteText(ctx context.Context, target, text string) error
	SendKeys(ctx context.Context, target string, literal bool, keys ...string) error
	CaptureHistory(ctx context.Context, name string, lines int, join bool) (string, error)
}

// How long typeReply lets the pane settle between the paste and Enter.
// A TUI reading the end of a paste and Enter in one burst can take the
// Enter as part of the paste and leave the reply unsent. settleMax is how
// long the reply has to show on the screen; past it nothing is pressed.
const (
	settleMin      = 120 * time.Millisecond
	settleMax      = 2 * time.Second
	settleInterval = 50 * time.Millisecond
)

// ErrStopped is returned when a stop was sent to the pane while a reply
// was being typed: what was left of it was not sent.
var ErrStopped = errors.New("a stop was sent to the terminal; the rest of the text was not sent")

// typeReply pastes text into session id and, with submit, presses Enter
// only once a capture shows the typed line on the pane (or the agent's
// sign for a paste it folded) where the capture before the paste did not,
// after at least settleMin and at most settleMax. A row that read the same
// before the paste (an earlier turn, a dialog's option) is not the reply.
// A screen that cannot be read before the paste gets no paste; a capture
// that fails after it, or a screen that never shows the text, presses
// nothing. Each returns an error.
func typeReply(ctx context.Context, p replyPane, id, text string, submit bool, sleep func(context.Context, time.Duration) error) error {
	target := "=" + id + ":"
	gen := panelock.For(id).Gen()
	if panelock.Stopped(ctx, id, gen) {
		return ErrStopped
	}
	before := 0
	if submit {
		screen, err := p.CaptureHistory(ctx, id, 0, true)
		if err != nil {
			// Enter could never follow: the reply is not left unsent in
			// the pane's input.
			return fmt.Errorf("the pane's screen could not be read, so the reply was not typed: %w", err)
		}
		before = typedShown(screen, text)
	}
	if err := p.PasteText(ctx, target, text); err != nil {
		return err
	}
	if !submit {
		return nil
	}
	if err := settle(ctx, p, id, text, before, sleep); err != nil {
		return err
	}
	if panelock.Stopped(ctx, id, gen) {
		// A stop came during the settle: its Enter is not pressed.
		return ErrStopped
	}
	return p.SendKeys(ctx, target, false, "Enter")
}

// settle waits for the pane to show the reply on more rows than before,
// the number the capture ahead of the paste showed it on.
func settle(ctx context.Context, p replyPane, id, text string, before int, sleep func(context.Context, time.Duration) error) error {
	for waited := time.Duration(0); waited < settleMax; {
		if err := sleep(ctx, settleInterval); err != nil {
			return err
		}
		waited += settleInterval
		cur, err := p.CaptureHistory(ctx, id, 0, true)
		if err != nil {
			// The screen could not be read: there is no evidence the reply
			// is there, so Enter is not pressed.
			return fmt.Errorf("the pane's screen could not be read after the reply was typed, so Enter was not pressed: %w", err)
		}
		if waited >= settleMin && typedShown(cur, text) > before {
			return nil
		}
	}
	return errors.New("the reply was not shown on the pane's screen, so Enter was not pressed")
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// replyRefusal returns the reason a reply cannot go to a session running
// agent with the given status and exit, or "" when it can. A failure with
// no exit code (a usage limit or an error the agent reported) leaves the
// agent at its prompt, so it is not a refusal.
func replyRefusal(agent, status string, exit *wire.SessionExit) string {
	switch {
	case agent == "shell":
		return wire.ConflictShell
	case status == statusAwaitingApproval:
		return wire.ConflictNeedsYou
	case status == wire.StatusEnded || status == statusExited:
		return wire.ConflictEnded
	case status == wire.StatusFailed && exit != nil && exit.Code != nil:
		return wire.ConflictEnded
	}
	return ""
}
