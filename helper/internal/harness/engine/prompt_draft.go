package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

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
	// DraftUnknown: the line does not show the text exactly as it was put
	// there. Togo clears nothing, so someone at the desk may have sent it,
	// and may have typed since.
	DraftUnknown Draft = iota
	// DraftThere: the line still shows exactly what was put there.
	DraftThere
	// DraftNeverShown: a whole second went by with something else on the
	// line and never this text, as when an agent draws a paste in a way
	// that is not known.
	DraftNeverShown
)

func (s *sess) draftNow(ctx context.Context, text string, proof pasteProof) Draft {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if proof.visible != "" || proof.badge != "" {
		if got, ok := s.readPaste(ctx, text); ok && got == proof {
			return DraftThere
		}
		return DraftUnknown
	}
	if _, body, ok := s.inputBody(ctx); ok && strings.TrimSpace(body) != "" && !s.promptEmpty(ctx) {
		return DraftNeverShown
	}
	return DraftUnknown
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

// Quiet reports an agent that is idle, asks nothing and shows an empty
// input line. The hub's word that the pane is at work counts here at once:
// for a while after a turn's end idleNow does not take it.
func (t *PromptTarget) Quiet(ctx context.Context) bool {
	s := t.s
	return t.Current() && s.hubStatus() != "working" && s.e.idleNow(s) && s.e.asking(ctx, s, false) == "" && s.promptEmpty(ctx)
}

// RecordEnd names where the agent's record ends, to see it stand still. A
// record that cannot be read, or is not there yet, stands still too.
func (t *PromptTarget) RecordEnd(ctx context.Context) string {
	end, err := t.s.e.SourceEnd(ctx, t.s.id)
	if err != nil {
		return "none"
	}
	return fmt.Sprintf("%s/%s/%d/%s", end.Conversation, end.Identity, end.Size, end.Native)
}
