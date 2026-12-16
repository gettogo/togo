package engine

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// PiText excludes terminal commands. A bracketed paste may contain
// several lines, be wrapped on screen, or be folded into a paste badge.
func PiText(text string) bool {
	clean := strings.TrimSpace(text)
	return PiInput(text) && clean[0] != '/' && clean[0] != '!'
}

// PiInput also permits commands with no transcript proof. They go
// through the terminal writer and can only be reported as sent.
func PiInput(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) &&
		strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) < 0
}

func (s *sess) piLine(ctx context.Context, want string) bool {
	if s.e.cfg.Screen == nil {
		return false
	}
	screen, err := s.e.cfg.Screen(ctx, s.id)
	if err != nil {
		return false
	}
	if _, ok := detect.Dialog(screen); ok {
		return false
	}
	rows := strings.Split(strings.TrimRight(screen, " \r\t\n"), "\n")
	n := len(rows)
	if n < 5 {
		return false
	}
	rule := func(row string) bool {
		row = strings.TrimRight(row, " \r")
		return utf8.RuneCountInString(row) >= 10 && strings.Trim(row, "─") == ""
	}
	if !rule(rows[n-3]) {
		return false
	}
	for i := n - 5; i >= 0; i-- {
		if rule(rows[i]) {
			empty := i == n-5 && strings.TrimSpace(rows[i+1]) == ""
			return empty == (want == "")
		}
	}
	return false
}

func (t *PiTarget) ready(ctx context.Context, p PiProcess) bool {
	s := t.s
	if ctx.Err() != nil || !t.Current() || panelock.Stopped(ctx, s.id, 0) || !s.e.idleNow(s) || s.e.asking(ctx, s, false) != "" {
		return false
	}
	v, err := s.piSource()
	return err == nil && v.conv == p.Native && p.live(ctx, v.env)
}

// PiWrite separates crossing the first possible I/O from observing that
// Enter released the editor. Neither observation is a delivery receipt.
type PiWrite struct {
	Anchor              source.PiAnchor
	Attempted, Released bool
	Result              harness.SendResult
}

func (t *PiTarget) awaitLine(ctx context.Context, text string) bool {
	deadline := time.Now().Add(time.Second)
	for ctx.Err() == nil && t.Current() && !panelock.Stopped(ctx, t.s.id, 0) {
		if t.s.piLine(ctx, text) {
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
func (t *PiTarget) Write(ctx context.Context, p PiProcess, id, text string, images []string, claim func(source.PiAnchor) error, valid func() bool) (out PiWrite, err error) {
	s := t.s
	terminal := len(images) > 0 || !PiText(text)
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
	if d.pi != t {
		targets.Unlock()
		return out, errNotSent
	}
	d.fence = t
	targets.Unlock()
	defer func() {
		targets.Lock()
		d.fence = nil
		if out.Attempted {
			d.checkLine = !out.Released
		}
		targets.Unlock()
	}()
	if !t.ready(ctx, p) || !s.piLine(ctx, "") {
		return out, harness.ErrBusy
	}
	if !terminal {
		out.Anchor, err = t.anchor(ctx, p)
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
	if !valid() || !t.ready(ctx, p) || !s.piLine(ctx, "") || !currentTarget(ctx, s.id) || panelock.Stopped(ctx, s.id, 0) {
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
	out.Attempted = true
	if terminal {
		// Lend just this drained head to the existing typed route. Its
		// paneSeq borrows our lease and Stop can interrupt it as usual.
		err = s.e.typePrompt(ctx, s, text, images)
		out.Released = err == nil
		return out, err
	}
	if err = s.e.cfg.Typist.Type(ctx, s.id, text, false, false); err != nil {
		return out, err
	}
	if !t.awaitLine(ctx, text) || !valid() || !t.ready(ctx, p) || !s.piLine(ctx, text) || !currentTarget(ctx, s.id) || panelock.Stopped(ctx, s.id, 0) {
		return out, errNotTaken
	}
	if err = s.e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
		return out, err
	}
	out.Released = t.awaitLine(ctx, "")
	if !out.Released {
		return out, errNotTaken
	}
	return out, nil
}
