package engine

import (
	"context"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

// typePrompt pastes a prompt and its image paths in the order the
// adapter's images.insert asks for, pressing Enter once at the end.
func (e *Engine) typePrompt(ctx context.Context, s *sess, text string, images []string) (err error) {
	// A prompt is real input: from here the pane changing is the agent
	// working, whatever keys a list had a moment ago.
	e.menuKeyAt.Delete(s.id)
	insert := harness.InsertTogether
	if im := s.ad.Images; im != nil {
		insert = im.Insert
	}
	if err := e.heldNatively(s); err != nil {
		return err
	}
	e.awaitReady(ctx, s)
	ctx, release, err := e.paneSeq(ctx, s)
	if err != nil {
		return err
	}
	defer release()
	if !currentTarget(ctx, s.id) {
		return errNotSent
	}
	if err := e.screenClear(ctx, s); err != nil {
		return err
	}
	if err := e.clearInput(ctx, s); err != nil {
		return err
	}
	steps := harness.Insertions(text, images, insert)
	// A later refusal, including one inside the typist, cannot promise
	// that nothing reached the input line.
	pasted := false
	defer func() {
		if pasted && errors.Is(err, errNotSent) {
			err = errMoved
		}
	}()
	for i, step := range steps {
		if i > 0 {
			// Let the input take one path before the next arrives.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(insertGap):
			}
		}
		if !currentTarget(ctx, s.id) {
			return errNotSent
		}
		// The screen as it is before the step that ends with Enter: what
		// that Enter, and one repeated after it, is checked against.
		var check *session.TypedCheck
		if step.Submit {
			check = e.typedCheck(ctx, s, step.Text)
		}
		if step.Submit && s.ad.Input != nil && s.ad.Input.Suggestion && e.cfg.Screen != nil {
			// Enter only once the line shows the prompt, not the suggestion.
			if err := e.typeOverSuggestion(ctx, s, step.Text, check); err != nil {
				return err
			}
		} else if err := e.cfg.Typist.Type(ctx, s.id, step.Text, step.Submit, false); err != nil {
			return err
		}
		pasted = true
		if step.Submit {
			if err := e.confirmSubmit(ctx, s, step.Text, check); err != nil {
				return err
			}
		}
	}
	return nil
}

// insertGap is the pause between two pastes of one prompt.
var insertGap = 150 * time.Millisecond
