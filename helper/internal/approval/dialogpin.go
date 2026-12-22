package approval

import (
	"context"

	"github.com/gettogo/togo/helper/internal/detect"
)

// A person in the workspace answers a question's record, not the screen.
// So its answer carries one more check than version 1's: what a capture
// must show for the dialog to be that record's and nothing more. It is
// asked of a capture taken right before each key.

type dialogKey struct{}

// otherDialog is why no key goes to a dialog the answer was not given for.
const otherDialog = "The terminal shows more than this question, or another one; nothing more was typed. Answer it in the terminal"

// WithDialog returns a context under which a question's keys go only
// while shows holds for the pane's screen.
func WithDialog(ctx context.Context, shows func(screen string) bool) context.Context {
	return context.WithValue(ctx, dialogKey{}, shows)
}

func dialogShown(ctx context.Context, screen string) bool {
	shows, ok := ctx.Value(dialogKey{}).(func(string) bool)
	return !ok || shows(screen)
}

// still looks once more before a key, when the answer is held to a
// dialog: the dialog is that one and, with cur, the cursor is where the
// key was chosen from.
func (d choiceDriver) still(cur *detect.Choice) error {
	if d.ctx.Value(dialogKey{}) == nil {
		return nil
	}
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
		return &AskError{"The terminal could not be read; nothing more was typed"}
	}
	c, ok := detect.ParseChoice(screen)
	if !ok || !dialogShown(d.ctx, screen) || cur != nil && c.Cursor != cur.Cursor {
		return &AskError{otherDialog}
	}
	return nil
}
