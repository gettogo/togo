package engine

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// PromptText excludes terminal commands. A bracketed paste may contain
// several lines, be wrapped on screen, or be folded into a paste badge.
func PromptText(text string) bool {
	clean := strings.TrimSpace(text)
	return PromptInput(text) && clean[0] != '/' && clean[0] != '!'
}

// PromptInput also permits commands with no transcript proof. They go
// through the terminal writer and can only be reported as sent.
func PromptInput(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) &&
		strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) < 0
}

func (t *PromptTarget) ready(ctx context.Context, p PromptProcess) bool {
	s := t.s
	if ctx.Err() != nil || !t.Current() || panelock.Stopped(ctx, s.id, 0) || !s.e.idleNow(s) || s.e.asking(ctx, s, false) != "" {
		return false
	}
	if s.openCode2() {
		_, ok := s.openCodeSource(ctx, p)
		return ok
	}
	if s.claudeCode() {
		_, _, ok := s.claudeSource(ctx, p)
		return ok
	}
	v, err := s.piSource()
	return err == nil && v.conv == p.Native && p.live(ctx, v.env)
}

// Staged fences a possible paste. Attempted starts at Enter, or at
// the combined terminal writer for input without transcript proof.
// Neither Enter nor the editor's release is a delivery receipt.
type PromptWrite struct {
	Anchor                      source.PromptAnchor
	Staged, Attempted, Released bool
	Result                      harness.SendResult
}

func (t *PromptTarget) awaitLine(ctx context.Context, text string) bool {
	deadline := time.Now().Add(time.Second)
	for ctx.Err() == nil && t.Current() && !panelock.Stopped(ctx, t.s.id, 0) {
		if t.s.promptLine(ctx, text) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return false
}

// Write holds the same pane from the mark through the final key. claim
// commits before any input, valid rechecks the binding at each write.
func (t *PromptTarget) Write(ctx context.Context, p PromptProcess, id, text string, images []string, claim func(source.PromptAnchor) error, valid func() bool) (out PromptWrite, err error) {
	s := t.s
	terminal := len(images) > 0 || !PromptText(text)
	if !t.Current() {
		return out, errNotSent
	}
	w := typingLock(s.id)
	if !w.TryLock() {
		return out, harness.ErrBusy
	}
	defer w.Unlock()
	ctx, release, ok := panelock.TryAcquire(context.WithValue(ctx, dispatchKey{}, t.token), s.id)
	if !ok {
		return out, harness.ErrBusy
	}
	defer release()
	targets.Lock()
	d := w.held
	if d.target != t {
		targets.Unlock()
		return out, errNotSent
	}
	d.fence = t
	targets.Unlock()
	defer func() {
		targets.Lock()
		d.fence = nil
		if out.Staged || out.Attempted {
			d.checkLine = !out.Released
		}
		targets.Unlock()
	}()
	if !t.ready(ctx, p) || !s.promptLine(ctx, "") {
		return out, harness.ErrBusy
	}
	if !terminal && s.claudeCode() {
		out.Anchor, err = s.claudeAnchor(ctx, p)
		if err != nil {
			return out, err
		}
	} else if !terminal && s.openCode2() {
		out.Anchor, err = s.openCodeAnchor(ctx, p)
		if err != nil {
			return out, err
		}
	} else if !terminal {
		out.Anchor, err = s.piAnchor(ctx, p)
		if err != nil {
			return out, err
		}
	}
	if !valid() || !t.ready(ctx, p) {
		return out, harness.ErrBusy
	}
	if err = claim(out.Anchor); err != nil {
		return out, err
	}
	if !valid() || !t.ready(ctx, p) || !s.promptLine(ctx, "") || !currentTarget(ctx, s.id) || panelock.Stopped(ctx, s.id, 0) {
		return out, errNotSent
	}
	s.mu.Lock()
	gen := s.convGen
	refs := harness.ImageRefs(images)
	s.pendPhoneLocked(id, text, refs)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !out.Released {
			s.settlePhoneLocked(id, false)
			return
		}
		out.Result, _ = s.sentLocked(gen, id, text, refs, nil)
	}()
	if terminal {
		out.Attempted = true
		// Lend just this drained head to the existing typed route. Its
		// paneSeq borrows our lease and Stop can interrupt it as usual.
		err = s.e.typePrompt(ctx, s, text, images)
		out.Released = err == nil
		return out, err
	}
	out.Staged = true
	if err = s.e.cfg.Typist.Type(ctx, s.id, text, false, false); err != nil {
		return out, err
	}
	// A failed Type does not prove who put matching text on screen.
	defer func() {
		if !out.Attempted && s.ad.Adapter.Adapter == "pi" {
			t.undoPaste(ctx, p, text)
		}
	}()
	canSubmit := func() bool {
		return valid() && t.ready(ctx, p) && s.promptLine(ctx, text) && currentTarget(ctx, s.id) && !panelock.Stopped(ctx, s.id, 0)
	}
	if !t.awaitLine(ctx, text) || !canSubmit() {
		return out, errNotTaken
	}
	if s.openCode2() {
		screen, readErr := s.e.cfg.Screen(ctx, s.id)
		if readErr != nil {
			return out, errNotTaken
		}
		if openCodeSeparator(screen, text) {
			if err = s.e.cfg.Typist.Keys(ctx, s.id, "BSpace"); err != nil {
				return out, err
			}
			if !canSubmit() {
				return out, errNotTaken
			}
		}
	}
	out.Attempted = true
	if err = s.e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
		return out, err
	}
	out.Released = t.awaitLine(ctx, "")
	if !out.Released {
		return out, errNotTaken
	}
	return out, nil
}

// Pi records the entire bracketed paste as one undo step, including
// newlines. Only undo under the original lease and on a complete match.
// A Stop, a changed chat or process, or any hidden text vetoes cleanup.
func (t *PromptTarget) undoPaste(ctx context.Context, p PromptProcess, text string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if !t.ready(ctx, p) {
		return
	}
	ed, ok := t.s.piEditor(ctx)
	if !ok || !ed.matches(text) || !currentTarget(ctx, t.s.id) || panelock.Stopped(ctx, t.s.id, 0) {
		return
	}
	_ = t.s.e.cfg.Typist.Keys(ctx, t.s.id, "C--")
}

// The generic key allow list does not expose undo to adapters.
func ownsPiPaste(ctx context.Context, id string) bool {
	token, ok := ctx.Value(dispatchKey{}).(dispatchToken)
	if !ok || token.id != id {
		return false
	}
	targets.Lock()
	defer targets.Unlock()
	d := targets.byID[id]
	return d != nil && d.token == token.token && d.fence != nil && d.fence == d.target
}
