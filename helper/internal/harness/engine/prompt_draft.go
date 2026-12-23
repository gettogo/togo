package engine

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/gettogo/togo/helper/internal/harness"
)

// LeftoverText is the answer to a prompt sent while the text of one held
// back before it is still on the agent's input line.
const LeftoverText = "Not sent. Unsent text is still on the agent's input line in the terminal. Clear it or send it there, then send this again."

// errLeftover is that answer from version 1's own path. It is still busy
// to a caller that asks only that.
var errLeftover error = leftover{}

type leftover struct{}

func (leftover) Error() string { return LeftoverText }
func (leftover) Unwrap() []error {
	return []error{harness.ErrBusy, &harness.FallbackError{Reason: "source", Detail: LeftoverText}}
}

// Draft is where the text of a prompt held back before Enter is.
type Draft int

const (
	// DraftHidden: the input line could not be read, or never showed it.
	DraftHidden Draft = iota
	// DraftThere: the line holds the text, perhaps with more typed to it.
	DraftThere
	// DraftReplaced: the line holds something else.
	DraftReplaced
	// DraftGone: the text was seen on the line and the line is empty now.
	// Togo clears nothing, so someone at the desk removed or sent it.
	DraftGone
)

func (s *sess) draftNow(ctx context.Context, text string, proof pasteProof) Draft {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	shown := proof.visible != "" || proof.badge != ""
	if s.promptEmpty(ctx) {
		if shown {
			return DraftGone
		}
		return DraftHidden
	}
	agent, body, ok := s.inputBody(ctx)
	if !ok {
		return DraftHidden
	}
	want := proof.badge
	if want == "" {
		want = editorText(agent, text)
	}
	if strings.Contains(unspaced(body), unspaced(want)) {
		return DraftThere
	}
	return DraftReplaced
}

func (s *sess) inputBody(ctx context.Context) (agent, body string, ok bool) {
	switch {
	case s.claudeCode():
		body, _, ok = s.claudeRows(ctx)
		return "claude", body, ok
	case s.openCode2():
		screen, err := s.e.cfg.Screen(ctx, s.id)
		_, _, ok, body, _ := openCodeInput(screen)
		return "opencode2", body, err == nil && ok
	}
	ed, ok := s.piEditor(ctx)
	return "pi", strings.Join(ed.rows, "\n"), ok && !ed.scrolled
}

// unspaced ignores how the editor wrapped the text.
func unspaced(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
}

// Leftover reports whether text this helper pasted and did not enter may
// still be on the input line, which is not empty.
func (t *PromptTarget) Leftover(ctx context.Context) bool {
	targets.Lock()
	d := targets.byID[t.s.id]
	left := d != nil && d.checkLine
	targets.Unlock()
	if !left {
		return false
	}
	visible, occupied := t.Editor(ctx)
	return visible && occupied
}

// handbackBlock is why version 1 may not type after a handback.
func (s *sess) handbackBlock(ctx context.Context, selected dispatchToken) error {
	if selected.fenced {
		return harness.ErrBusy
	}
	if !selected.checkLine || s.emptyAfterHandback(ctx, selected) {
		return nil
	}
	if _, body, ok := s.inputBody(ctx); ok && strings.TrimSpace(body) != "" {
		return errLeftover
	}
	return harness.ErrBusy
}
