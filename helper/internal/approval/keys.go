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
//   - Words are typed only into a field that was recorded empty and with
//     words (screenwords.go), seen empty right before them, and Enter
//     follows only once the field shows exactly them. No key empties a
//     field. All other words are typed in the terminal.
//   - A key goes only to the request its answer is pinned to: a capture
//     taken under the pane lease shows that very request, and the store
//     still holds it as pinned, checked again right before each key.
//   - Before the first key the request is saved as in doubt, on disk;
//     a helper that dies between two keys comes back with it in doubt.
//     When that save fails, no key goes.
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
	e           *entry
	session, fp string
	// shows reports whether a capture shows the pinned request; still
	// whether the store holds it as pinned. Both before every key.
	shows func(detect.Prompt, string) bool
	still func() bool
	// opt is a choice, its keys read from the capture; otherwise words
	// are typed when words is set, and Escape declines when it is not.
	opt   *wire.Option
	words bool
	text  string
}

var (
	errChanged      = errors.New("approval: the request changed before the key")
	errFieldUnknown = errors.New("approval: the input field for the words cannot be told on screen")
	errNoCapture    = errors.New("approval: the pane could not be read")
	errNotKept      = errors.New("approval: the request could not be saved before its first key")
)

// typeKeys types k and says how far it went: TypedNone with why when not
// one key went out, TypedTaken when the dialog was then seen gone,
// TypedDoubt otherwise.
func (s *Store) typeKeys(ctx context.Context, k keyed) (end TypedEnd, why string, err error) {
	t := &typist{s: s, ctx: ctx, k: k, tgt: target(k.session)}
	err = t.run()
	switch {
	case err == nil:
		// The caller closes the request; the mark goes with it.
		return TypedTaken, "", nil
	case t.sent:
		// Keys went out and were not seen taken: the doubt saved before
		// the first key stays, for good.
		s.keyingDone(k.e, true)
		return TypedDoubt, "", err
	}
	afterReceipt(ctx, func(recorded bool) { s.keyingDone(k.e, !recorded) })
	switch {
	case errors.Is(err, errPromptGone):
		return TypedNone, TypedPromptGone, err
	case errors.Is(err, errNoOption):
		return TypedNone, TypedNoOption, err
	case errors.Is(err, errChanged):
		return TypedNone, TypedChanged, err
	case errors.Is(err, errFieldUnknown):
		return TypedNone, TypedNoField, err
	case errors.As(err, new(*onlyThere)):
		return TypedNone, TypedTerminal, err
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

// keyingOn saves e as in doubt and waits for the disk, before the first
// look the keys are chosen from: a helper that dies between two keys must
// not type them again after a restart, and nothing that can wait stands
// between a look and its key. The snapshot and its place in the writer's
// queue are taken under s.mu, so no older snapshot is written after it.
// Redacted requests leave only a keyed mark, matched on rediscovery.
func (s *Store) keyingOn(ctx context.Context, e *entry) error {
	if e == nil {
		return nil
	}
	s.mu.Lock()
	e.keying = true
	e.claim = claimOf(ctx).id
	if s.saver == nil || e.a.Source == wire.SourceAsk || e.a.SignIn != nil {
		s.mu.Unlock()
		return nil
	}
	if !keepable(e) {
		if e.state != statePending || e.a.SessionID == nil || e.screen {
			s.mu.Unlock()
			return errNotKept
		}
		session, fp := *e.a.SessionID, screenIdentity(e)
		create := s.canCreateKeyLocked()
		s.mu.Unlock()
		return s.saveScreen(ctx, e, session, fp, create)
	}
	b, ok := s.keptLocked()
	var ver uint64
	if ok {
		ver = s.saver.queue(s.cfg.Path, b)
	}
	s.mu.Unlock()
	if !ok {
		return errNotKept
	}
	return s.saver.wait(ctx, ver)
}

// keyingDone ends the typing of e's keys when they were not seen taken:
// in doubt for good when doubt is set, else cleared, no key having gone
// out. A request seen taken keeps its mark until its close takes it off
// the disk, so no crash leaves it open without one.
func (s *Store) keyingDone(e *entry, doubt bool) {
	if e == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !e.keying && !doubt {
		return
	}
	e.keying = false
	e.doubt = e.doubt || doubt
	if !e.doubt {
		e.claim = ""
		if e.screen {
			s.clearScreenLocked(*e.a.SessionID)
			e.screen = false
		}
	}
	s.saveLocked()
}

func (t *typist) run() error {
	if err := t.s.keyingOn(t.ctx, t.k.e); err != nil {
		if errors.Is(err, errRunNotPrivate) {
			t.s.logf("approval: %v", errRunNotPrivate)
		}
		return fmt.Errorf("%w: %w", errNotKept, err)
	}
	if err := startAnswer(t.ctx); err != nil {
		return errNotKept
	}
	screen, p, err := t.look(true)
	if err != nil {
		return err
	}
	if t.k.words {
		return t.typeWords(screen, p)
	}
	if t.k.opt != nil {
		return t.choose(screen)
	}
	if err := t.key(false, "Escape"); err != nil {
		return err
	}
	return t.taken()
}

// choose types the keys of the option picked: moves first, the confirm
// key only once a capture shows the cursor on it.
func (t *typist) choose(screen string) error {
	if c, ok := detect.ParseChoice(screen); ok && c.Toggle {
		// Two buttons whose highlight a capture does not show: neither a
		// key to the other one nor Enter can be told to take the one meant.
		return &onlyThere{yesNoUnread}
	}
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
