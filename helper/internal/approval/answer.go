package approval

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// ErrUnknown is returned by Answer for a request id the store never had or
// has forgotten.
var ErrUnknown = errors.New("approval: unknown request")

// Conflict is the data of a -32006 answer refusal.
type Conflict struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

func conflict(reason, by string) error {
	return &api.CodeError{Code: rpc.CodeConflict, Data: Conflict{Reason: reason, By: by}}
}

func invalid(msg string) error { return &session.InvalidParamsError{Msg: msg} }

// Answer applies a decision to a pending approval. by names the answerer
// (wire.ByPhone) and becomes the approval.closed resolution.
//
// For a prompt on screen the pane is captured again and the keys are
// resolved from that capture, all while holding the pane's lock: if the
// prompt is gone or changed, the desk got there first, so nothing is typed
// and the approval closes as gone. Errors are *api.CodeError (-32006),
// *session.InvalidParamsError, ErrUnknown, or a tmux failure.
func (s *Store) Answer(ctx context.Context, requestID, raw, by string) error {
	_, err := s.answerWith(ctx, requestID, raw, by, false)
	return err
}

// AnswerTaken is Answer that also reports whether the asker waiting on an
// ask took the reply: the acknowledgement of this very answer. Typed keys
// and an asker that gave up as the reply came report false.
func (s *Store) AnswerTaken(ctx context.Context, requestID, raw, by string) (taken bool, err error) {
	return s.answerWith(ctx, requestID, raw, by, true)
}

func (s *Store) answerWith(ctx context.Context, requestID, raw, by string, wait bool) (taken bool, err error) {
	if by != wire.ByPhone {
		return false, fmt.Errorf("approval: answerer %q is not the phone", by)
	}
	d, err := wire.ParseDecision(raw)
	if err != nil {
		return false, invalid(err.Error())
	}
	s.mu.Lock()
	e, ok := s.entries[requestID]
	s.mu.Unlock()
	if !ok {
		return false, ErrUnknown
	}
	return s.answerEntry(ctx, e, d, by, wait)
}

func (s *Store) answerEntry(ctx context.Context, e *entry, d wire.Decision, by string, wait bool) (taken bool, err error) {
	requestID := e.a.RequestID
	if e.a.SessionID != nil {
		// One answer at a time per session, from here, the engine or the
		// workspace, before the pane and the store's own lock.
		var done func()
		if ctx, done, err = panelock.AcquireAnswers(ctx, *e.a.SessionID); err != nil {
			return false, err
		}
		defer done()
	}
	held, unlockPane, err := s.lockAnswer(ctx, e)
	if err != nil {
		return false, err
	}
	// A request can be past its expiry before its timer has renewed it:
	// the answer took s.mu first, or waited on the pane lock across the
	// expiry, or came while the renewal checks the question or the screen.
	// Release only locks we took. Renewal may borrow the caller's pane,
	// never a context whose lease we just released. Check the request
	// again afterwards and verify the screen at the actual write.
	if s.dueLocked(e) {
		s.mu.Unlock()
		unlockPane()
		s.extendWith(ctx, requestID)
		held, unlockPane, err = s.lockAnswer(ctx, e)
		if err != nil {
			return false, err
		}
	}
	defer unlockPane()
	if s.redrawnLocked(e) {
		// Another edit announced since draws the very same change: which
		// one the dialog asks about cannot be told, so nothing is typed.
		s.closeLocked(e, wire.ResolutionGone)
		s.mu.Unlock()
		return false, conflict(wire.ConflictPromptGone, "")
	}
	if err := s.checkOpenLocked(e); err != nil {
		s.mu.Unlock()
		return false, err
	}
	if e.doubt {
		// Earlier keys for it were not seen taken (typed.go).
		s.mu.Unlock()
		return false, unconfirmed()
	}
	if e.a.Answerable != nil && !*e.a.Answerable {
		s.mu.Unlock()
		return false, invalid("this request can only be answered in the terminal")
	}
	opt, err := pick(e.a, d)
	if err != nil {
		s.mu.Unlock()
		return false, err
	}
	if e.a.Source == wire.SourceAsk {
		ch := e.ask
		e.ask <- answerFor(e, d, opt)
		e.ask = nil
		s.closeLocked(e, by)
		s.mu.Unlock()
		// What it decided is kept only once the asker took the reply: a
		// closing read before then names no choice. Waited for outside the
		// lock, which an asker giving up at this moment needs to expire its
		// ask. Version 1 returns at once, as it always did.
		took := func() bool {
			if !drained(func() int { return len(ch) }) {
				return false
			}
			s.mu.Lock()
			endedLocked(e, d, opt)
			s.mu.Unlock()
			return true
		}
		if !wait {
			go took()
			return false, nil
		}
		return took(), nil
	}
	a, fp, same := e.a, e.fingerprint, drawnCheck(e)
	s.mu.Unlock()

	if err := s.typeAnswer(held, a, fp, same, d, opt); err != nil {
		if errors.Is(err, errPromptGone) {
			s.closeIfPending(e, wire.ResolutionGone)
			return false, conflict(wire.ConflictPromptGone, "")
		}
		if errors.Is(err, errUnconfirmed) || errors.Is(err, errSendKeys) {
			// The request stays open for the desk, but in doubt: the keys
			// may still be read, so none are typed for it again.
			s.doubted(e)
			return false, unconfirmed()
		}
		return false, err
	}
	// Typed keys and a dialog gone from the screen prove no choice: the
	// approval closes without one.
	s.closeIfPending(e, by)
	return false, nil
}

// lockAnswer takes or borrows the pane before the store mutex. A hook
// answer sent straight to its caller has no pane to lock.
func (s *Store) lockAnswer(ctx context.Context, e *entry) (context.Context, func(), error) {
	release := func() {}
	if e.a.SessionID != nil && e.a.Source != wire.SourceAsk {
		var err error
		ctx, release, err = panelock.Acquire(ctx, *e.a.SessionID)
		if err != nil {
			return nil, nil, err
		}
	}
	s.mu.Lock()
	return ctx, release, nil
}

// checkOpenLocked reports why e can no longer be answered, closing it as
// expired when its time has passed. Callers hold s.mu.
func (s *Store) checkOpenLocked(e *entry) error {
	if s.dueLocked(e) {
		s.closeLocked(e, wire.ResolutionExpired)
	}
	if e.state == statePending {
		return nil
	}
	switch e.resolution {
	case wire.ResolutionPhone:
		return conflict(wire.ConflictAnswered, wire.ByPhone)
	case wire.ResolutionDesk:
		return conflict(wire.ConflictAnswered, wire.ByDesk)
	case wire.ResolutionExpired:
		return conflict(wire.ConflictExpired, "")
	}
	return conflict(wire.ConflictPromptGone, "")
}

func (s *Store) closeIfPending(e *entry, resolution string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.state == statePending {
		s.closeLocked(e, resolution)
	}
}

// pick returns the option d selects, or nil for a deny with no deny option
// (answered with Escape) and for text. approve never picks approve_always:
// a one-tap answer must not grant a lasting permission.
func pick(a wire.Approval, d wire.Decision) (*wire.Option, error) {
	find := func(match func(wire.Option) bool) *wire.Option {
		for i := range a.Options {
			if match(a.Options[i]) {
				return &a.Options[i]
			}
		}
		return nil
	}
	// A one-tap approve or deny names no option: one whose words another
	// option shares could be either, so nothing is picked.
	alone := func(o *wire.Option) (*wire.Option, error) {
		for _, other := range a.Options {
			if o != nil && other.N != o.N && normalise(other.Label) == normalise(o.Label) {
				return nil, invalid("two choices read the same; answer it in the terminal")
			}
		}
		return o, nil
	}
	switch d.Kind {
	case wire.DecisionApprove:
		if o := find(func(o wire.Option) bool { return o.Role == wire.RoleApprove }); o != nil {
			return alone(o)
		}
		return nil, invalid("approval offers no approve option")
	case wire.DecisionDeny:
		return alone(find(func(o wire.Option) bool { return o.Role == wire.RoleDeny }))
	case wire.DecisionOption:
		if o := find(func(o wire.Option) bool { return o.N == d.N }); o != nil {
			return o, nil
		}
		return nil, invalid(fmt.Sprintf("approval offers no option %d", d.N))
	}
	if !a.AllowText {
		return nil, invalid("approval does not accept text")
	}
	return nil, nil
}

// answerFor is what an ask receives: the chosen option's label, the text,
// or "deny" when the user declined an ask with no deny option.
func answerFor(e *entry, d wire.Decision, opt *wire.Option) string {
	switch {
	case opt != nil:
		if l, ok := e.labels[opt.N]; ok {
			return l
		}
		return opt.Label
	case d.Kind == wire.DecisionText:
		return d.Text
	}
	return wire.DecisionDeny
}

var errPromptGone = errors.New("approval: prompt no longer on screen")

// errSendKeys is tmux failing to send keys: some may have gone.
var errSendKeys = errors.New("send keys")

// typeAnswer captures the pane, confirms the approval's prompt is still the
// one on screen, and sends the keys for the decision. The keys are resolved
// from this capture because arrow-menu moves depend on where the cursor is
// now. Callers hold the pane lock.
func (s *Store) typeAnswer(ctx context.Context, a wire.Approval, fingerprint string, same func(string) bool, d wire.Decision, opt *wire.Option) error {
	if fingerprint == "" {
		return errPromptGone
	}
	id := *a.SessionID
	tgt := target(id)
	screen, err := s.firstCapture(ctx, tgt)
	if err != nil {
		return fmt.Errorf("capture pane: %w", err)
	}
	if !same(screen) {
		// The fingerprint matches, but what the prompt asks about is
		// drawn otherwise: another command, alike but for spaces.
		return errPromptGone
	}
	if opt != nil {
		keys, ok := detect.KeysForOption(screen, fingerprint, opt.N, opt.Label)
		if !ok || len(keys) == 0 {
			return errPromptGone
		}
		if n := len(keys); n > 1 && movesOnly(keys[:n-1]) {
			// Moves, then the key that confirms. Sent in one batch, a menu
			// can take the moves and drop the confirm (seen live on omp
			// 18.20: Deny stayed selected and the tool call kept waiting).
			// The moves go first; the confirm follows once the screen
			// shows the cursor on the option, and only then.
			if err := s.send(ctx, id, false, keys[:n-1]...); err != nil {
				return err
			}
			last, err := s.awaitSelected(ctx, tgt, fingerprint, opt.N, opt.Label, same)
			if err != nil {
				return err
			}
			keys = last
		}
		if err := s.send(ctx, id, false, keys...); err != nil {
			return err
		}
		return s.awaitTaken(ctx, tgt, fingerprint)
	}
	p, ok := detect.Detect(screen)
	if !ok || p.Fingerprint != fingerprint {
		return errPromptGone
	}
	if d.Kind == wire.DecisionText && len(p.TextKeys) > 0 {
		// The option that opens the field first (Kimi's "Reject with
		// feedback"), then the words once the field shows.
		if err := s.send(ctx, id, false, p.TextKeys...); err != nil {
			return err
		}
		// Words typed before the field opens would land in the option
		// list, where a digit picks an option. No change on screen, or a
		// capture that fails, means nothing more is typed.
		if !s.awaitChange(ctx, tgt, screen) {
			return errUnconfirmed
		}
	}
	if d.Kind == wire.DecisionText {
		if a.SignIn != nil && a.SignIn.Secret {
			// A key or code goes in as one paste, never as typed keys, and
			// no error carries it: tmux reads it from a pipe.
			if err := canWrite(ctx, id); err != nil {
				return err
			}
			if err := s.cfg.Tmux.PasteText(ctx, tgt, d.Text); err != nil {
				return errors.New("approval: could not paste the secret into the session")
			}
			return s.send(ctx, id, false, "Enter")
		}
		if err := s.send(ctx, id, true, d.Text); err != nil {
			return err
		}
		if err := s.send(ctx, id, false, "Enter"); err != nil {
			return err
		}
		// Recorded as answered only once the prompt has left the screen.
		return s.awaitTaken(ctx, tgt, fingerprint)
	}
	if err := s.send(ctx, id, false, "Escape"); err != nil {
		return err
	}
	return s.awaitTaken(ctx, tgt, fingerprint)
}

// errUnconfirmed means the answer's keys were sent and the prompt did not
// leave the screen: nothing shows the program took the answer.
var errUnconfirmed = errors.New("approval: the prompt is still on screen after the answer")

// How long an answer waits for the cursor to reach its option, and for the
// prompt to leave once confirmed. A menu redraws within a frame or two; a
// program busy starting the approved tool can take a moment to clear it.
var (
	answerSelect  = 2 * time.Second
	answerConfirm = 3 * time.Second
	answerPoll    = 80 * time.Millisecond
	// answerFieldWait is how long a typed answer waits for its field.
	answerFieldWait = 2 * time.Second
)

// awaitSelected waits for the screen to show the cursor on the option
// labelled label, which is when one key confirms it, and returns that key.
// A prompt that left meanwhile was answered at the desk.
// movesOnly reports whether every key moves the cursor. Only then does the
// screen show the option selected before the confirm key: a prompt answered
// by a digit and Enter (Kimi) never puts the cursor on the option, so its
// keys go in one batch.
func movesOnly(keys []string) bool {
	for _, k := range keys {
		switch k {
		case "Up", "Down", "Left", "Right", "Tab", "BTab":
		default:
			return false
		}
	}
	return len(keys) > 0
}

func (s *Store) awaitSelected(ctx context.Context, tgt, fingerprint string, n int, label string, same func(string) bool) ([]string, error) {
	deadline := time.Now().Add(answerSelect)
	for {
		screen, err := s.cfg.Tmux.CapturePane(ctx, tgt)
		if err != nil {
			return nil, fmt.Errorf("capture pane: %w", err)
		}
		keys, ok := detect.KeysForOption(screen, fingerprint, n, label)
		if !ok || !same(screen) {
			return nil, errPromptGone
		}
		if len(keys) == 1 {
			return keys, nil
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			// The cursor never arrived. No confirm key was sent, so
			// nothing was chosen.
			return nil, errUnconfirmed
		}
		time.Sleep(answerPoll)
	}
}

// awaitTaken waits for the prompt to leave the screen (or become another
// prompt) after its answer was sent.
func (s *Store) awaitTaken(ctx context.Context, tgt, fingerprint string) error {
	deadline := time.Now().Add(answerConfirm)
	for {
		screen, err := s.cfg.Tmux.CapturePane(ctx, tgt)
		if err != nil {
			return fmt.Errorf("capture pane: %w", err)
		}
		if p, ok := detect.Detect(screen); !ok || p.Fingerprint != fingerprint {
			return nil
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return errUnconfirmed
		}
		time.Sleep(answerPoll)
	}
}

// A stop can pass a held pane, including between moving the selection
// and pressing Enter. Never finish the old answer on the new screen.
func canWrite(ctx context.Context, id string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if panelock.Stopped(ctx, id, 0) {
		return errUnconfirmed
	}
	return nil
}

func (s *Store) send(ctx context.Context, id string, literal bool, keys ...string) error {
	if err := canWrite(ctx, id); err != nil {
		return err
	}
	if err := s.cfg.Tmux.SendKeys(ctx, target(id), literal, keys...); err != nil {
		return fmt.Errorf("%w: %w", errSendKeys, err)
	}
	return nil
}

// awaitChange waits a moment for the pane to differ from before, as a
// field opens after the key that asked for it. It reports whether a
// capture differed; a failed capture or the deadline report false.
func (s *Store) awaitChange(ctx context.Context, tgt, before string) bool {
	deadline := time.Now().Add(answerFieldWait)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		time.Sleep(100 * time.Millisecond)
		now, err := s.cfg.Tmux.CapturePane(ctx, tgt)
		if err != nil {
			return false
		}
		if now != before {
			return true
		}
	}
	return false
}

// captureRetries are the waits before reading the screen again after a read
// that failed. Nothing has been typed yet at that point, so reading again is
// safe, and an answer that came through the relay cannot be sent twice: one
// failed start of tmux must not lose it.
var captureRetries = []time.Duration{150 * time.Millisecond, 600 * time.Millisecond}

func (s *Store) firstCapture(ctx context.Context, tgt string) (string, error) {
	screen, err := s.cfg.Tmux.CapturePane(ctx, tgt)
	for _, wait := range captureRetries {
		if err == nil || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(wait):
		}
		screen, err = s.cfg.Tmux.CapturePane(ctx, tgt)
	}
	return screen, err
}
