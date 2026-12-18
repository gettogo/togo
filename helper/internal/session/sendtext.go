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

	"github.com/gettogo/togo/helper/internal/detect"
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
// a screen that does not (a dialog, another program, one that cannot be
// read) gets no Enter, and the error is a *WithheldError that says why.
// status and exit are the session's status as the app sees it (the hub's
// view); an empty status falls back to what tmux reports. Nothing is
// typed, and the error is a *ReplyRefusedError, when the session runs the
// plain shell, waits on an approval, has ended or exited, failed with an
// exit code, or has a shell in the foreground of its pane, where the text
// would run as a command. The text is never logged or put in an error.
func (s *Service) SendText(ctx context.Context, id, text string, submit bool, status string, exit *wire.SessionExit) error {
	return s.SendTextSeen(ctx, id, text, submit, func(sess Session) (string, *wire.SessionExit, bool) {
		return cmp.Or(status, sess.Status), exit, true
	})
}

// SendTextSeen is SendText with the session's status and exit as the app
// sees them read by seen for the row found under the pane's lock, so they
// are of the start that row is, and nothing can open an approval between
// the look and the paste. seen reports false for a row that is not the
// current start's: nothing is typed then.
func (s *Service) SendTextSeen(ctx context.Context, id, text string, submit bool,
	seen func(Session) (status string, exit *wire.SessionExit, ok bool)) error {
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
	status, exit, current := seen(sess)
	if !current {
		return &ReplyRefusedError{Reason: wire.ConflictEnded}
	}
	if reason := replyRefusal(sess.Agent, status, exit); reason != "" {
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
	if err := typeReply(ctx, s.Tmux, typedInto{id: id, agent: sess.Agent, command: cmd}, text, submit, wallClock); err != nil {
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
	PaneCommand(ctx context.Context, target string) (string, error)
}

// typedInto is the pane a reply goes to: its session, the agent the
// session runs, and the program in the pane's foreground when the reply
// was let through.
type typedInto struct {
	id, agent, command string
}

// replyClock is the time typeReply waits by.
type replyClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

var wallClock = replyClock{now: time.Now, sleep: sleepCtx}

// How long typeReply lets the pane settle between the paste and Enter.
// A TUI reading the end of a paste and Enter in one burst can take the
// Enter as part of the paste and leave the reply unsent. settleMax is how
// long the reply has to show on the screen, by the clock: time spent
// reading the screen counts. Past it nothing is pressed.
const (
	settleMin      = 120 * time.Millisecond
	settleMax      = 2 * time.Second
	settleInterval = 50 * time.Millisecond
)

// ErrStopped is returned when a stop was sent to the pane while a reply
// was being typed: what was left of it was not sent.
var ErrStopped = errors.New("a stop was sent to the terminal; the rest of the text was not sent")

// typeReply pastes text into a session's pane and, with submit, presses
// Enter only on a capture that lets it (TypedCheck.Verify, against the
// capture before the paste) with the same program still in the pane's
// foreground, after at least settleMin and at most settleMax. A screen
// that cannot be read, or shows a dialog, before the paste gets no paste.
// One that cannot be read after it, shows a dialog, another program, or
// never the text, gets no Enter. Each is a *WithheldError.
func typeReply(ctx context.Context, p replyPane, to typedInto, text string, submit bool, clock replyClock) error {
	target := "=" + to.id + ":"
	gen := panelock.For(to.id).Gen()
	if panelock.Stopped(ctx, to.id, gen) {
		return ErrStopped
	}
	if !submit {
		return p.PasteText(ctx, target, text)
	}
	screen, err := p.CaptureHistory(ctx, to.id, 0, true)
	if err != nil {
		// Enter could never follow: the text is not left unsent in the
		// pane's input.
		return &WithheldError{Message: "The terminal's screen could not be read, so nothing was typed.", Err: err}
	}
	if _, dialog := detect.Dialog(screen); dialog {
		return &WithheldError{Message: "The terminal shows a dialog, so nothing was typed. Answer it in the terminal, then send again."}
	}
	check := NewTypedCheck(to.agent, screen, text)
	if err := p.PasteText(ctx, target, text); err != nil {
		return err
	}
	if err := settle(ctx, p, to, check, clock); err != nil {
		return err
	}
	if panelock.Stopped(ctx, to.id, gen) {
		// A stop came during the settle: its Enter is not pressed.
		return ErrStopped
	}
	return p.SendKeys(ctx, target, false, "Enter")
}

// notEntered is the error for text left in the pane without Enter; seen
// is what was found instead of ground to press it.
func notEntered(seen string, err error) error {
	return &WithheldError{Message: "The text was typed, but " + seen + ", so Enter was not pressed. Check the terminal.", Typed: true, Err: err}
}

// settle waits until a capture lets Enter be pressed. A read counts
// for the instant it started (a screen of a past is not the screen that
// stands now), so one started before the settle's minimum is dropped,
// and one that finishes strictly after the whole wait presses nothing
// whatever it read: its answer is too old to press on. A read that
// finishes exactly at the deadline still decides, and so the wait ends
// at settleMax, by the clock, with what the last read that could speak
// said. The read of the pane's program that follows counts the same way:
// an answer past the deadline presses nothing, one exactly at it still
// decides, and the wait never starts again. When reads in time were
// judged and only the last one ran over, the caller is told what those
// showed, not that reading was slow. Text that showed and went
// again gets no Enter either way: a read that shows it presses Enter at
// once, so it cannot have gone.
func settle(ctx context.Context, p replyPane, to typedInto, check *TypedCheck, clock replyClock) error {
	start := clock.now()
	lastWhy := error(errTypedNotShown)
	judged := false // a read in time was judged
	for {
		if err := clock.sleep(ctx, settleInterval); err != nil {
			return err
		}
		seen := clock.now()
		if !seen.Before(start.Add(settleMax)) {
			// A read started now could only answer after the wait.
			return notEntered(lastWhy.Error(), nil)
		}
		cur, err := p.CaptureHistory(ctx, to.id, 0, true)
		if err != nil {
			return notEntered("the terminal's screen could not be read after it", err)
		}
		if clock.now().After(start.Add(settleMax)) {
			if judged {
				// Reads in time already said what the screen shows; a
				// last one that ran over adds nothing to say.
				return notEntered(lastWhy.Error(), nil)
			}
			return notEntered(errTypedTooLate.Error(), nil)
		}
		if seen.Before(start.Add(settleMin)) {
			continue
		}
		judged = true
		why := check.Verify(cur)
		if why == nil {
			if err := sameProgram(ctx, p, to); err != nil {
				return err
			}
			// The program's read takes time too: an answer that came
			// after the whole wait is as old as a late screen.
			if clock.now().After(start.Add(settleMax)) {
				return notEntered(errTypedTooLate.Error(), nil)
			}
			return nil
		}
		if errors.Is(why, errDialogShown) {
			return notEntered(why.Error(), nil) // a modal ends the wait now
		}
		if !errors.Is(why, errTypedNotShown) {
			lastWhy = why // what it said instead is what the wait ends on
		}
	}
}

// sameProgram reports, as an error, a pane whose foreground program is no
// longer the one the text was typed for: the agent ended into its shell,
// or started something else, and Enter would go there.
func sameProgram(ctx context.Context, p replyPane, to typedInto) error {
	now, err := p.PaneCommand(ctx, "="+to.id+":")
	if err != nil {
		return notEntered("the program in the terminal could not be read after it", err)
	}
	if now != to.command {
		return notEntered("another program is now in the foreground of the terminal", nil)
	}
	return nil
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
