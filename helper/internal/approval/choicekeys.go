package approval

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// AnswerChoice answers a selection dialog (detect.ParseChoice: a cursor on
// radio or check-box rows, an Other row that takes words, questions in
// turn with a Review page) with keys, one question at a time, reading the
// screen back after every step: the cursor is moved to the chosen row and
// Enter pressed; a multi-select's rows are ticked one by one, and words
// typed into the text field, only where fields.go lists the dialog, and
// both are read back before the key that leaves the question; a Review
// page is submitted with Enter. It stops at the first mismatch and says
// so; nothing is sent once the screen shows something else. The pane lock
// is held throughout, so the prompt watcher and other answers wait. omp's
// ask tool (18.16) is driven this way; any agent whose dialog ParseChoice
// reads is too.
//
// omp's form dialog (18.20 on) is not such a list: answerForm drives it,
// for an answer whose record is of a form (AskAnswer.Form).
func (s *Store) AnswerChoice(ctx context.Context, sessionID string, answers []AskAnswer) error {
	return s.AnswerChoiceOpen(ctx, sessionID, answers, nil)
}

// AnswerChoiceOpen is AnswerChoice for a question the caller tracks: open
// reports that it is still waiting for an answer. It is asked once the
// pane lock is held, so an answer that waited behind another one is not
// typed into a follow-up dialog asking the same; and a form's answer is
// taken only once open turns false (the agent recorded it).
func (s *Store) AnswerChoiceOpen(ctx context.Context, sessionID string, answers []AskAnswer, open func() bool) (err error) {
	// The session's answer lock first, then the pane: never the other way.
	ctx, done, aerr := panelock.AcquireAnswers(ctx, sessionID)
	if aerr != nil {
		return &AskError{"The terminal is busy with another answer or prompt; nothing was typed. Try again"}
	}
	defer done()
	held, release, aerr := panelock.Acquire(ctx, sessionID)
	if aerr != nil {
		return &AskError{"The terminal is busy with another answer or prompt; nothing was typed. Try again"}
	}
	defer release()
	for i, a := range answers {
		if err := unsendable(a.Text); err != nil {
			return err
		}
		if a.Form && a.Text != "" {
			if words, _ := questionAtTerminal("omp", AskShape{Options: a.Choices, Multi: a.Multi, Form: true}, i, len(answers)); words != "" {
				return &AskError{textNotRecorded}
			}
		}
	}
	return s.driveQuestion(held, sessionID, func(sent, lost *bool) error {
		if open != nil && !open() {
			return &AskError{"The question was already answered"}
		}
		d := choiceDriver{s: s, ctx: held, target: target(sessionID), id: sessionID, gen: s.lockFor(sessionID).Gen(), sent: sent, lost: lost}
		// The record says whether it is omp's form; the screen may show a
		// list that reads the same, which has none of the form's checks.
		if slices.ContainsFunc(answers, func(a AskAnswer) bool { return a.Form }) {
			fd, err := s.answerForm(held, sessionID, answers, sent, lost)
			if err != nil {
				return err
			}
			// Waiting for omp to take the answer sends no key.
			release()
			return fd.formGone(open)
		}
		if d.form() {
			return &AskError{otherDialog}
		}
		return d.answerAll(answers)
	})
}

func (d choiceDriver) answerAll(answers []AskAnswer) error {
	for _, a := range answers {
		if a.Keep {
			return &AskError{"Answer every question"}
		}
		if len(a.Labels) > 1 && !a.Multi {
			return &AskError{severalByKeys}
		}
	}
	var first dialog
	for i, a := range answers {
		cur, ok := d.settled(func(c dialog) bool { return !c.Review && c.asksFor(a) && (i == 0 || c.sameForm(first)) })
		if !ok {
			if i == 0 {
				return &AskError{"The question is not waiting at the terminal"}
			}
			return &AskError{"The terminal shows a different question; stopped there"}
		}
		if i == 0 {
			// The whole answer is checked before its first key.
			if err := sendable(cur, answers); err != nil {
				return err
			}
			first = cur
		}
		if err := d.answer(cur, a); err != nil {
			return err
		}
	}
	// A batch, or a multi-select, ends on a Review page: submit it. One
	// single-choice question closed on its Enter.
	deadline := time.Now().Add(askWait)
	for {
		c, found := d.read()
		switch {
		case found && c.Review:
			return d.submit(answers)
		case !found && !d.waiting():
			return nil
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return &AskError{"The dialog is still open; check the terminal"}
		}
		time.Sleep(askPoll)
	}
}

// submit sends the Review page, once it lists the whole answer, and
// nothing else.
func (d choiceDriver) submit(answers []AskAnswer) error {
	if err := d.press(func(c dialog, screen string) bool { return c.Review && reviewShows(c.agent, screen, answers) },
		reviewOther, false, "Enter"); err != nil {
		return err
	}
	return d.gone(answers)
}

// sameQuestion is the one comparison of a question on screen before a key
// decides: its whole prompt, every word, not a first line or a prefix. A
// pane that shows only part of it cannot show it is the same question.
func sameQuestion(screen, prompt string) bool {
	a, b := strings.ToLower(strings.Join(strings.Fields(screen), " ")), strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	return a != "" && a == b
}

// samePrompt matches the question's prompt as the screen draws it, which
// may be its first line when the pane wrapped it: whether the question
// may still be there, never whether a key may go to it.
func samePrompt(screen, prompt string) bool {
	a, b := strings.ToLower(strings.Join(strings.Fields(screen), " ")), strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasPrefix(b, a) || strings.HasPrefix(a, b)
}

type choiceDriver struct {
	s      *Store
	ctx    context.Context
	target string
	id     string
	gen    uint64 // the pane's stop generation when the answer began
	sent   *bool  // set once a key may have gone out
	lost   *bool  // set once a read failed after a key
}

// lostRead notes a read that failed: after a key, it says nothing of the
// dialog having left, and the answer ends in doubt.
func (d choiceDriver) lostRead() {
	if d.sent != nil && *d.sent && d.lost != nil {
		*d.lost = true
	}
}

// form waits up to askWait for a dialog and reports whether it is omp's
// form rather than a selection list.
func (d choiceDriver) form() bool {
	deadline := time.Now().Add(askWait)
	for {
		if screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target); err == nil {
			if _, ok := readDialog(screen); ok {
				return false
			}
			if _, ok := detect.ParseForm(screen); ok {
				return true
			}
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return false
		}
		time.Sleep(askPoll)
	}
}

func (d choiceDriver) read() (dialog, bool) {
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
		return dialog{}, false
	}
	return readDialog(screen)
}

// waiting reports a dialog with nothing to pick: the text field.
func (d choiceDriver) waiting() bool {
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
		return false
	}
	p, ok := detect.Detect(screen)
	return ok && p.Kind == detect.KindWaiting
}

func (d choiceDriver) await(ok func(dialog) bool) (dialog, bool) {
	deadline := time.Now().Add(askWait)
	for {
		if c, found := d.read(); found && ok(c) {
			return c, true
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return dialog{}, false
		}
		time.Sleep(askPoll)
	}
}

// settled waits for the question, lets it stand for askSettle so the
// agent takes keys, and reads it again: still that question, as it is now.
func (d choiceDriver) settled(ok func(dialog) bool) (dialog, bool) {
	if _, found := d.await(ok); !found {
		return dialog{}, false
	}
	if askSettle > 0 {
		select {
		case <-d.ctx.Done():
			return dialog{}, false
		case <-time.After(askSettle):
		}
	}
	return d.await(ok)
}

func (d choiceDriver) keys(literal bool, keys ...string) error {
	if panelock.Stopped(d.ctx, d.id, d.gen) {
		return &AskError{"A stop was sent to the terminal; nothing more was typed"}
	}
	if err := stillOpen(d.ctx); err != nil {
		return err
	}
	if d.sent != nil {
		*d.sent = true
	}
	if err := d.s.cfg.Tmux.SendKeys(d.ctx, d.target, literal, keys...); err != nil {
		return &AskError{"Sending keys to the terminal failed"}
	}
	return nil
}

// moveTo puts the cursor on row idx of the dialog that shows prompt, one
// arrow key at a time, and reads it back there.
func (d choiceDriver) moveTo(cur dialog, idx int) (dialog, error) {
	for cur.Cursor != idx {
		key := "Down"
		if idx < cur.Cursor {
			key = "Up"
		}
		if err := d.press(clean(cur), otherDialog, false, key); err != nil {
			return cur, err
		}
		want := cur.Cursor + 1
		if key == "Up" {
			want = cur.Cursor - 1
		}
		next, ok := d.await(func(c dialog) bool { return c.same(cur) && c.Cursor == want })
		if !ok {
			return cur, &AskError{"The cursor did not move; finish in the terminal"}
		}
		cur = next
	}
	return cur, nil
}

func (d choiceDriver) answer(cur dialog, a AskAnswer) error {
	if cur.PermissionCut && (a.Text != "" || a.Multi || !slices.Equal(a.Labels, []string{"Deny"})) {
		return &AskError{"Vibe may be hiding part of the request. Deny it or check the terminal"}
	}
	if cur.draft {
		return &AskError{fieldHeld}
	}
	if cur.Toggle {
		// Two buttons show no highlight: the one a key chose cannot be
		// read back before Enter.
		return &AskError{yesNoUnread}
	}
	if cur.Multi != a.Multi {
		// A key in a pick-any list ticks a box and leaves it open.
		return &AskError{severalByKeys}
	}
	if a.Text != "" {
		if cur.TextRow < 0 {
			return &AskError{"This question takes no typed answer"}
		}
		// Copilot shows its text field alone or after the fixed choices.
		// A typed answer has no picks for choiceRows to check against them.
		if cur.TextRow != len(a.Choices) || len(cur.Options) != cur.TextRow+1 {
			return &AskError{choicesChanged}
		}
		for i, label := range a.Choices {
			if cur.Options[i].Text || cur.Options[i].Label != label {
				return &AskError{choicesChanged}
			}
		}
		return d.typeWords(cur, a.Text)
	}
	if a.Multi {
		return d.tick(cur, a)
	}
	if len(a.Labels) != 1 {
		return &AskError{"Pick one answer"}
	}
	rows, err := choiceRows(cur.Choice, a)
	if err != nil {
		return err
	}
	idx := rows[0]
	if cur.Digits {
		if idx > 8 {
			return &AskError{noDigit}
		}
		return d.moved(cur, digit(idx))
	}
	cur, err = d.moveTo(cur, idx)
	if err != nil {
		return err
	}
	return d.moved(cur, "Enter")
}

// digit is the key that picks row i of a numbered dialog.
func digit(i int) string { return strconv.Itoa(i + 1) }

// moved sends key and waits for the dialog to leave cur's question.
func (d choiceDriver) moved(cur dialog, key string) error {
	if err := d.press(clean(cur), otherDialog, false, key); err != nil {
		return err
	}
	return d.left(cur)
}

// left waits for the dialog to leave cur's question.
func (d choiceDriver) left(cur dialog) error {
	deadline := time.Now().Add(askWait)
	for {
		c, found := d.read()
		if !found || c.Review || c.question() != "" && !samePrompt(c.question(), cur.question()) {
			return nil
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return &AskError{"The terminal did not move on from " + cur.Prompt}
		}
		time.Sleep(askPoll)
	}
}

// gone waits for the Review page that was submitted to leave the screen. A
// different dialog drawn at once (the agent asking again) means the page
// was taken; one of the answered questions means it was not.
func (d choiceDriver) gone(answers []AskAnswer) error {
	back := func(c dialog) bool { return slices.ContainsFunc(answers, c.asksFor) }
	deadline := time.Now().Add(askWait)
	for {
		if c, found := d.read(); found && !c.Review && !back(c) {
			return nil
		} else if !found && !d.waiting() {
			return nil
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return &AskError{"The dialog is still open; check the terminal"}
		}
		time.Sleep(askPoll)
	}
}
