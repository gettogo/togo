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
// Enter pressed; a multi-select's rows are toggled with Space, then Enter
// moves on; a typed answer picks the Other row, types into the field and
// presses Enter; a Review page is submitted with Enter. It stops at the
// first mismatch and says so; nothing is sent once the screen shows
// something else. The pane lock is held throughout, so the prompt watcher
// and other answers wait. omp's ask tool (18.16) is driven this way; any
// agent whose dialog ParseChoice reads is too.
//
// omp's form dialog (18.20 on) is not such a list: when the screen shows
// one, answerForm drives it instead.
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
	if open != nil && !open() {
		return &AskError{"The question was already answered"}
	}
	// Only the request of the prompt on screen now is the phone's to
	// settle; a form waits for omp's record after the pane is given back,
	// and what the watcher opens meanwhile is not touched.
	req := s.screenRequestFor(held, sessionID)
	defer func() {
		if err == nil && req != "" {
			s.ClosePhone(req)
		}
	}()
	sent, lost := false, false
	defer func() { err = doubtAfterKeys(err, sent, lost) }()
	d := choiceDriver{s: s, ctx: held, target: target(sessionID), id: sessionID, gen: s.lockFor(sessionID).Gen(), sent: &sent, lost: &lost}
	for _, a := range answers {
		if a.Text != "" {
			// Free text goes out by keys nowhere: no selection list or form
			// was seen to take words for certain. Nothing of the answer is
			// typed; the words are typed in the terminal.
			return &AskError{textNotRecorded}
		}
	}
	if d.form() {
		fd, err := s.answerForm(held, sessionID, answers, &sent, &lost)
		if err != nil {
			return err
		}
		// Waiting for omp to take the answer sends no key: the pane is
		// given back first.
		release()
		return fd.formGone(open)
	}
	for _, a := range answers {
		if a.Keep {
			return &AskError{"Answer every question"}
		}

		if strings.ContainsAny(a.Text, "\n\r") {
			return &AskError{"A typed answer with a line break can only be sent from the terminal"}
		}
		if a.Multi && a.Text != "" {
			return &AskError{"Type that answer in the terminal: a typed answer to a pick-any question can't be sent"}
		}
	}
	for i, a := range answers {
		cur, ok := d.settled(func(c detect.Choice) bool { return !c.Review && sameQuestion(c.Prompt, a.Prompt) })
		if !ok {
			if i == 0 {
				return &AskError{"The question is not waiting at the terminal"}
			}
			return &AskError{"The terminal shows a different question; stopped there"}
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
			if err := d.keys(false, "Enter"); err != nil {
				return err
			}
			return d.gone()
		case !found && !d.waiting():
			return nil
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return &AskError{"The dialog is still open; check the terminal"}
		}
		time.Sleep(askPoll)
	}
}

// sameQuestion is the one comparison of a question on screen before a key
// decides: its whole prompt, every word, not a first line or a prefix. A
// pane that shows only part of it cannot show it is the same question.
func sameQuestion(screen, prompt string) bool {
	a, b := strings.ToLower(strings.Join(strings.Fields(screen), " ")), strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	return a != "" && a == b
}

// sameChoiceRows reports whether c lists the rows cur did, in order.
func sameChoiceRows(c, cur detect.Choice) bool {
	if len(c.Options) != len(cur.Options) {
		return false
	}
	for i := range c.Options {
		if c.Options[i].Label != cur.Options[i].Label || c.Options[i].Text != cur.Options[i].Text {
			return false
		}
	}
	return true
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
			if _, ok := detect.ParseChoice(screen); ok {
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

func (d choiceDriver) read() (detect.Choice, bool) {
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
		return detect.Choice{}, false
	}
	return detect.ParseChoice(screen)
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

func (d choiceDriver) await(ok func(detect.Choice) bool) (detect.Choice, bool) {
	deadline := time.Now().Add(askWait)
	for {
		if c, found := d.read(); found && ok(c) {
			return c, true
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return detect.Choice{}, false
		}
		time.Sleep(askPoll)
	}
}

// settled waits for the question, lets it stand for askSettle so the
// agent takes keys, and reads it again: still that question, as it is now.
func (d choiceDriver) settled(ok func(detect.Choice) bool) (detect.Choice, bool) {
	if _, found := d.await(ok); !found {
		return detect.Choice{}, false
	}
	if askSettle > 0 {
		select {
		case <-d.ctx.Done():
			return detect.Choice{}, false
		case <-time.After(askSettle):
		}
	}
	return d.await(ok)
}

func (d choiceDriver) keys(literal bool, keys ...string) error {
	if panelock.Stopped(d.ctx, d.id, d.gen) {
		return &AskError{"A stop was sent to the terminal; nothing more was typed"}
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
func (d choiceDriver) moveTo(cur detect.Choice, idx int) (detect.Choice, error) {
	for cur.Cursor != idx {
		key := "Down"
		if idx < cur.Cursor {
			key = "Up"
		}
		if err := d.keys(false, key); err != nil {
			return cur, err
		}
		want := cur.Cursor + 1
		if key == "Up" {
			want = cur.Cursor - 1
		}
		next, ok := d.await(func(c detect.Choice) bool {
			return sameQuestion(c.Prompt, cur.Prompt) && sameChoiceRows(c, cur) && c.Cursor == want
		})
		if !ok {
			return cur, &AskError{"The cursor did not move; finish in the terminal"}
		}
		cur = next
	}
	return cur, nil
}

func (d choiceDriver) answer(cur detect.Choice, a AskAnswer) error {
	if a.Text != "" {
		if cur.TextRow < 0 {
			return &AskError{"This question takes no typed answer"}
		}
		return &AskError{textNotRecorded}
	}
	if !a.Multi {
		if len(a.Labels) != 1 {
			return &AskError{"Pick one answer"}
		}
		rows, err := choiceRows(cur, a)
		if err != nil {
			return err
		}
		idx := rows[0]
		switch {
		case cur.Digits:
			return d.moved(cur, digit(idx))
		case cur.Toggle:
			// Two buttons the capture shows no highlight on: from the
			// agent's default, Left flips to the other one.
			if idx != cur.Cursor {
				if err := d.keys(false, "Left"); err != nil {
					return err
				}
			}
			return d.moved(cur, "Enter")
		}
		cur, err := d.moveTo(cur, idx)
		if err != nil {
			return err
		}
		return d.moved(cur, "Enter")
	}
	rows, err := choiceRows(cur, a)
	if err != nil {
		return err
	}
	for i := range cur.Options {
		o := cur.Options[i]
		if o.Text {
			continue
		}
		if want := slices.Contains(rows, i); want == o.Checked {
			continue
		}
		if cur.Digits {
			if err := d.keys(false, digit(i)); err != nil {
				return err
			}
		} else {
			next, err := d.moveTo(cur, i)
			if err != nil {
				return err
			}
			cur = next
			if err := d.keys(false, "Space"); err != nil {
				return err
			}
		}
		next, ok := d.await(func(c detect.Choice) bool {
			return sameQuestion(c.Prompt, cur.Prompt) && sameChoiceRows(c, cur) && c.Options[i].Checked != o.Checked
		})
		if !ok {
			return &AskError{"The choice did not stick; finish in the terminal"}
		}
		cur = next
	}
	done := cur.Next
	if done == "" {
		done = "Enter"
	}
	return d.moved(cur, done)
}

// digit is the key that picks row i of a numbered dialog.
func digit(i int) string { return strconv.Itoa(i + 1) }

// moved sends key and waits for the dialog to leave cur's question.
func (d choiceDriver) moved(cur detect.Choice, key string) error {
	if err := d.keys(false, key); err != nil {
		return err
	}
	deadline := time.Now().Add(askWait)
	for {
		c, found := d.read()
		if !found || c.Review || !samePrompt(c.Prompt, cur.Prompt) {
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
// was taken.
func (d choiceDriver) gone() error {
	deadline := time.Now().Add(askWait)
	for {
		if c, found := d.read(); found && !c.Review {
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
