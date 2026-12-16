package approval

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The rule every key into an approval's dialog follows, from version 1
// and from the workspace alike:
//
//   - A key goes only to the request its answer is pinned to: a capture
//     taken under the pane lease shows that very request, and the store
//     still holds it as pinned, checked again right before each key.
//   - From the first key that may have gone out, the answer ends typed
//     only when a capture shows the dialog gone. Every other way out, a
//     failed capture, a stop, a cancelled wait or a timeout included, is
//     a doubt; the doubt is kept with the request, and nothing is typed
//     for it again.
//
// typeKeys is the only function that sends a key or words for an
// approval, and the only one that can end an answer as typed.

// keyed is one answer to type and the request it is pinned to.
type keyed struct {
	session, fp string
	// shows reports whether a capture shows the pinned request; still
	// whether the store holds it as pinned. Both before every key.
	shows func(detect.Prompt, string) bool
	still func() bool
	// opt is a choice, its keys read from the capture; otherwise words
	// are typed when words is set, and Escape declines when it is not.
	opt    *wire.Option
	words  bool
	text   string
	secret bool
}

var (
	errChanged   = errors.New("approval: the request changed before the key")
	errNoCapture = errors.New("approval: the pane could not be read")
)

// typeKeys types k and says how far it went: TypedNone with why when not
// one key went out, TypedTaken when the dialog was then seen gone,
// TypedDoubt otherwise.
func (s *Store) typeKeys(ctx context.Context, k keyed) (end TypedEnd, why string, err error) {
	t := &typist{s: s, ctx: ctx, k: k, tgt: target(k.session)}
	err = t.run()
	switch {
	case err == nil:
		return TypedTaken, "", nil
	case t.sent:
		return TypedDoubt, "", err
	case errors.Is(err, errPromptGone):
		return TypedNone, TypedPromptGone, err
	case errors.Is(err, errNoOption):
		return TypedNone, TypedNoOption, err
	case errors.Is(err, errChanged):
		return TypedNone, TypedChanged, err
	}
	return TypedNone, TypedUnavailable, err
}

// typist types one answer; sent is set once a key may have gone out.
type typist struct {
	s    *Store
	ctx  context.Context
	k    keyed
	tgt  string
	sent bool
}

// look reads the pane and reports what it shows when it shows the pinned
// request, else errPromptGone.
func (t *typist) look(first bool) (string, detect.Prompt, error) {
	var screen string
	var err error
	if first {
		screen, err = t.s.firstCapture(t.ctx, t.tgt)
	} else {
		screen, err = t.s.cfg.Tmux.CapturePane(t.ctx, t.tgt)
	}
	if err != nil {
		return "", detect.Prompt{}, fmt.Errorf("%w: %w", errNoCapture, err)
	}
	p, ok := detect.Detect(screen)
	if !ok || p.Fingerprint != t.k.fp || !t.k.shows(p, screen) {
		return screen, p, errPromptGone
	}
	return screen, p, nil
}

// key sends keys, after asking once more whether the request is still the
// pinned one. Once tmux is asked, they may have gone out.
//
// Between the capture the keys were read from and the key itself the
// desk can answer and the agent draw its next dialog; a key then lands
// there. tmux can close that gap: "if-shell -F" with "#{C/r:...}", which
// searches the pane's content (tmux 3.1 and later), checks the screen
// and sends the key in one command the server runs at once. It needs one
// search per distinctive line, every regular expression escaped for both
// tmux's format and its regex, and a capture to find which lines those
// are; it is not done yet.
func (t *typist) key(literal bool, keys ...string) error {
	if err := canWrite(t.ctx, t.k.session); err != nil {
		return err
	}
	if !t.k.still() {
		return errChanged
	}
	t.sent = true
	return t.s.cfg.Tmux.SendKeys(t.ctx, t.tgt, literal, keys...)
}

// paste pastes a secret as one bracketed paste: it goes in off the command
// line, and no error carries it.
func (t *typist) paste(text string) error {
	if err := canWrite(t.ctx, t.k.session); err != nil {
		return err
	}
	if !t.k.still() {
		return errChanged
	}
	t.sent = true
	if err := t.s.cfg.Tmux.PasteText(t.ctx, t.tgt, text); err != nil {
		return errors.New("approval: could not paste the secret into the session")
	}
	return nil
}

func (t *typist) run() error {
	screen, p, err := t.look(true)
	if err != nil {
		return err
	}
	switch {
	case t.k.opt != nil:
		return t.choose(screen)
	case t.k.words:
		if len(p.TextKeys) > 0 {
			// The option that opens the field first (Kimi's "Reject with
			// feedback"), then the words once the screen changed.
			if err := t.key(false, p.TextKeys...); err != nil {
				return err
			}
			if !t.changed(screen) {
				return errUnconfirmed
			}
		}
		if t.k.secret {
			if err := t.paste(t.k.text); err != nil {
				return err
			}
		} else if err := t.key(true, t.k.text); err != nil {
			return err
		}
		if err := t.key(false, "Enter"); err != nil {
			return err
		}
		return t.taken()
	}
	if err := t.key(false, "Escape"); err != nil {
		return err
	}
	return t.taken()
}

// choose types the keys of the option picked: moves first, the confirm
// key only once a capture shows the cursor on it.
func (t *typist) choose(screen string) error {
	o := t.k.opt
	keys, ok := detect.KeysForOption(screen, t.k.fp, o.N, o.Label)
	if !ok || len(keys) == 0 {
		return errNoOption
	}
	if m := len(keys); m > 1 && movesOnly(keys[:m-1]) {
		// Sent in one batch, a menu can take the moves and drop the
		// confirm (seen live on omp 18.20).
		if err := t.key(false, keys[:m-1]...); err != nil {
			return err
		}
		if keys, err := t.selected(); err != nil {
			return err
		} else if err := t.key(false, keys...); err != nil {
			return err
		}
		return t.taken()
	}
	if err := t.key(false, keys...); err != nil {
		return err
	}
	return t.taken()
}

// selected waits for a capture that shows the pinned request with the
// cursor on the option picked, and returns the one key that confirms it.
func (t *typist) selected() ([]string, error) {
	deadline := time.Now().Add(answerSelect)
	for {
		screen, _, err := t.look(false)
		if err != nil {
			return nil, err
		}
		keys, ok := detect.KeysForOption(screen, t.k.fp, t.k.opt.N, t.k.opt.Label)
		if !ok {
			return nil, errNoOption
		}
		if len(keys) == 1 {
			return keys, nil
		}
		if !time.Now().Before(deadline) || t.ctx.Err() != nil {
			return nil, errUnconfirmed
		}
		time.Sleep(answerPoll)
	}
}

// changed waits a moment for the pane to differ from before.
func (t *typist) changed(before string) bool {
	deadline := time.Now().Add(answerFieldWait)
	for time.Now().Before(deadline) && t.ctx.Err() == nil {
		time.Sleep(100 * time.Millisecond)
		now, err := t.s.cfg.Tmux.CapturePane(t.ctx, t.tgt)
		if err != nil {
			return false
		}
		if now != before {
			return true
		}
	}
	return false
}

// taken waits for the dialog to leave the screen, or to become another
// prompt, after its keys: the one way an answer ends typed.
func (t *typist) taken() error {
	deadline := time.Now().Add(answerConfirm)
	for {
		screen, err := t.s.cfg.Tmux.CapturePane(t.ctx, t.tgt)
		if err != nil {
			return fmt.Errorf("%w: %w", errNoCapture, err)
		}
		if p, ok := detect.Detect(screen); !ok || p.Fingerprint != t.k.fp {
			return nil
		}
		if !time.Now().Before(deadline) || t.ctx.Err() != nil {
			return errUnconfirmed
		}
		time.Sleep(answerPoll)
	}
}
