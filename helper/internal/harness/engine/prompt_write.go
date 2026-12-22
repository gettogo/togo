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
	return t.s.e.idleNow(t.s) && t.reachable(ctx, p)
}

// reachable is ready without asking whether a turn runs: the pane is still
// this target's, shows no question and belongs to the same process.
func (t *PromptTarget) reachable(ctx context.Context, p PromptProcess) bool {
	s := t.s
	if ctx.Err() != nil || !t.Current() || panelock.Stopped(ctx, s.id, 0) || s.e.asking(ctx, s, false) != "" {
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

// Staged fences a possible paste. Attempted starts at Enter, including
// for commands without transcript proof.
// Neither Enter nor the editor's release is a delivery receipt.
// Working says a turn ran when the staged text was held back, Cleared that
// the text was then taken off the input line, which was seen empty.
type PromptWrite struct {
	Anchor                      source.PromptAnchor
	Staged, Attempted, Released bool
	Working, Cleared            bool
	Result                      harness.SendResult
}

func (t *PromptTarget) awaitLine(ctx context.Context, check func() bool) bool {
	deadline := time.Now().Add(time.Second)
	for ctx.Err() == nil && t.Current() && !panelock.Stopped(ctx, t.s.id, 0) {
		if check() {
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
	if s.e.heldNatively(s) != nil || !t.ready(ctx, p) || !s.promptEmpty(ctx) {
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
	if !valid() || !t.ready(ctx, p) || !s.promptEmpty(ctx) || !currentTarget(ctx, s.id) || panelock.Stopped(ctx, s.id, 0) {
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
	// Commands have no transcript proof but share the same checks before
	// a key. A picture path may be pasted separately by its adapter.
	insert := harness.InsertTogether
	if im := s.ad.Images; im != nil {
		insert = im.Insert
	}
	draft := ""
	var proof pasteProof
	canWrite := func() bool {
		if !valid() || !t.ready(ctx, p) {
			s.mu.Lock()
			out.Working = s.stateLocked()["working"] == "true"
			s.mu.Unlock()
			// Only clear on withdrawal, never after observing a mismatch.
			if proof.badge == "" && len(images) == 0 {
				out.Cleared = t.clearPaste(ctx, p, text, proof)
			}
			return false
		}
		got, ok := s.readPaste(ctx, draft)
		return ok && got == proof && currentTarget(ctx, s.id) && !panelock.Stopped(ctx, s.id, 0)
	}
	s.e.menuKeyAt.Delete(s.id)
	for i, step := range harness.Insertions(text, images, insert) {
		if i > 0 && !canWrite() {
			return out, errNotTaken
		}
		out.Staged = true
		if err = s.e.cfg.Typist.Type(ctx, s.id, step.Text, false, false); err != nil {
			return out, err
		}
		draft += step.Text
		if !t.awaitLine(ctx, func() bool {
			var matched bool
			proof, matched = s.readPaste(ctx, draft)
			return matched && (!s.openCode2() || proof.badge == "" || proof.separator)
		}) {
			return out, errNotTaken
		}
	}
	if !canWrite() {
		return out, errNotTaken
	}
	if proof.separator {
		if err = s.e.cfg.Typist.Keys(ctx, s.id, "BSpace"); err != nil {
			return out, err
		}
		proof.separator = false
		if !t.awaitLine(ctx, func() bool {
			got, ok := s.readPaste(ctx, draft)
			return ok && got == proof
		}) || !canWrite() {
			return out, errNotTaken
		}
	}
	out.Attempted = true
	if err = s.e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
		return out, err
	}
	// A command may open a menu in place of the editor. The receipt
	// promises only that the keys went.
	out.Released = terminal || t.awaitLine(ctx, func() bool { return s.promptEmpty(ctx) })
	if !out.Released {
		return out, errNotTaken
	}
	return out, nil
}

// Ctrl+U clears one line and is harmless if the desk just emptied it.
// Ctrl+C can exit OpenCode, and undo can restore someone else's edit in
// Pi and Claude. A wrapped, multiline or folded draft stays in place.
// A running turn does not matter: the line is still the prompt's own. It
// reports whether the line was seen empty afterwards.
func (t *PromptTarget) clearPaste(ctx context.Context, p PromptProcess, text string, proof pasteProof) bool {
	if proof.visible == "" || proof.badge != "" || strings.Contains(proof.visible, "\n") ||
		strings.ContainsAny(text, "\r\n") || piBadge.MatchString(text) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if !t.reachable(ctx, p) {
		return false
	}
	got, ok := t.s.readPaste(ctx, text)
	if !ok || got != proof || !currentTarget(ctx, t.s.id) || panelock.Stopped(ctx, t.s.id, 0) {
		return false
	}
	return t.s.e.cfg.Typist.Keys(ctx, t.s.id, "C-u") == nil &&
		t.awaitLine(ctx, func() bool { return t.s.promptEmpty(ctx) })
}
