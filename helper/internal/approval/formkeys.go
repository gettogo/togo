package approval

import (
	"context"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// maxFormMoves bounds the Tab, arrow and Space presses of one step.
const maxFormMoves = 64

// otherPrefixCells is what an Other row draws before its typed words:
// "❯ ○ Other: ".
const otherPrefixCells = 11

// answerForm answers omp's form dialog (detect.ParseForm) with keys, one
// field at a time:
//
//   - Tab (Shift+Tab when the field lies behind) moves to the field whose
//     question the answer names; fields with no answer keep what they hold;
//   - on a group, Up and Down move the cursor and Space picks a radio or
//     flips a check box; its Other row takes no words from away (fields.go),
//     and words of the desk's that count there stop the answer;
//   - on a dropdown, Right and Left step to the option;
//   - on a text field that is empty, the words are typed; one that holds
//     other words is left as it is, and the answer stops.
//
// Then the whole form is read back, field by field from the first, and
// every answered field must show exactly the answer (checkForm). On Submit
// the folded form must hold every question of the answer and no other, each
// with its picks as the only ones checked (detect.OMPFields); only then is
// Enter pressed, and only when the dialog has left the screen
// and, with open, the agent has recorded the answer (the question is no
// longer open) is the answer taken (formGone).
//
// Before every key the screen is read: the form must be there, whole and
// with nothing the answer does not name, and its focus where the driver
// left it, or nothing is sent. Escape, Ctrl+C and Tab on
// Submit are never sent: they hand the keys to omp's composer. No key ever
// empties a field: words that did not show as typed are left for the desk.
// The caller holds the pane lock.
func (s *Store) answerForm(ctx context.Context, sessionID string, answers []AskAnswer, sent, lost *bool) (formDriver, error) {
	d := formDriver{s: s, ctx: ctx, target: target(sessionID), id: sessionID, gen: s.lockFor(sessionID).Gen(), sent: sent, lost: lost, fields: formFields(answers)}
	cur, ok := d.settled()
	if !ok {
		return d, &AskError{"The question is not waiting at the terminal"}
	}
	for _, a := range answers {
		// Typed words must fit their row to be read back: an input scrolls
		// longer text and shows no sign of it.
		if cells(a.Text) > cur.Width-otherPrefixCells-1 {
			return d, &AskError{"An answer this long can only be typed in the terminal"}
		}
		if !cur.Scrolled && !asksAny(cur, []AskAnswer{a}) {
			// The whole form shows: a question it does not ask is refused
			// before any key.
			return d, &AskError{"The terminal shows a different question; nothing was sent"}
		}
	}
	if err := d.provable(cur, answers); err != nil {
		return d, err
	}
	var err error
	for _, a := range answers {
		if a.Keep {
			continue // Tab passes it on the way to the next one
		}
		if cur, err = d.seek(cur, func(f detect.Form) bool {
			return f.Stop != detect.FormSubmit && samePromptExact(f.Prompt, a.Prompt)
		}); err != nil {
			return d, err
		}
		switch cur.Stop {
		case detect.FormOption, detect.FormOther:
			cur, err = d.group(cur, a)
		case detect.FormSelect:
			cur, err = d.dropdown(cur, a)
		case detect.FormText:
			cur, err = d.text(cur, a)
		}
		if err != nil {
			return d, err
		}
	}
	if cur, err = d.checkForm(cur, answers); err != nil {
		return d, err
	}
	answered := func(f detect.Form) bool {
		return d.fields.Answered(f) && wordsShown(f, answers) && keptShown(f, answers)
	}
	if !keptShown(cur, answers) {
		return d, &AskError{keptHeld}
	}
	if !answered(cur) {
		return d, &AskError{notProved}
	}
	return d, d.press(answered, false, "Enter")
}

func samePromptExact(a, b string) bool { return strings.EqualFold(normalise(a), normalise(b)) }

// asksAny reports a form whose body shows one of the answers' questions:
// the same form, not a new one.
func asksAny(f detect.Form, answers []AskAnswer) bool {
	body := strings.ToLower(normalise(strings.Join(f.Lines, " ")))
	for _, a := range answers {
		if a.Prompt != "" && strings.Contains(body, strings.ToLower(normalise(a.Prompt))) {
			return true
		}
	}
	return false
}

func normalise(s string) string { return strings.Join(strings.Fields(s), " ") }

// cells counts the terminal cells s takes, a wide character as two.
func cells(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x1100 && (r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 ||
			r >= 0xf900 && r <= 0xfaff || r >= 0xfe30 && r <= 0xfe4f || r >= 0xff00 && r <= 0xff60 ||
			r >= 0xffe0 && r <= 0xffe6 || r >= 0x1f300 && r <= 0x1faff || r >= 0x20000) {
			n++
		}
	}
	return n
}

type formDriver struct {
	s      *Store
	ctx    context.Context
	target string
	id     string
	gen    uint64           // the pane's stop generation when the answer began
	sent   *bool            // set once a key may have gone out
	lost   *bool            // set once a read failed after a key
	fields detect.OMPFields // what the form must hold, and show on Submit
}

// lostRead notes a read that failed after a key (doubtAfterKeys).
func (d formDriver) lostRead() {
	if d.sent != nil && *d.sent && d.lost != nil {
		*d.lost = true
	}
}

func (d formDriver) read() (detect.Form, bool) {
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
		return detect.Form{}, false
	}
	return detect.ParseForm(screen)
}

// press reads the screen and sends keys only while the form is there and
// expect holds for it: the focus is where the driver left it.
func (d formDriver) press(expect func(detect.Form) bool, literal bool, keys ...string) error {
	if panelock.Stopped(d.ctx, d.id, d.gen) {
		return &AskError{"A stop was sent to the terminal; nothing more was typed"}
	}
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
	}
	f, found := detect.ParseForm(screen)
	if err != nil || !found {
		return &AskError{"The form left the screen; nothing more was sent"}
	}
	if !d.fields.Shown(f) || !dialogShown(d.ctx, screen) {
		return &AskError{otherDialog}
	}
	if !expect(f) {
		return &AskError{"The form changed at the terminal; stopped there. Finish in the terminal"}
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

// await waits for the form to show what ok wants, and to be the answer's
// form still: a row found in one read has its place in the next only then.
func (d formDriver) await(ok func(detect.Form) bool) (detect.Form, bool) {
	return d.awaitAny(func(f detect.Form) bool { return d.fields.Shown(f) && ok(f) })
}

func (d formDriver) awaitAny(ok func(detect.Form) bool) (detect.Form, bool) {
	deadline := time.Now().Add(askWait)
	for {
		f, found := d.read()
		if found && ok(f) {
			return f, true
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return f, false
		}
		time.Sleep(askPoll)
	}
}

// settled waits for the form, lets it stand for askSettle so omp takes
// keys, and reads it again.
func (d formDriver) settled() (detect.Form, bool) {
	any := func(f detect.Form) bool { return f.Stop != detect.FormNone }
	if _, ok := d.awaitAny(any); !ok {
		return detect.Form{}, false
	}
	if askSettle > 0 {
		select {
		case <-d.ctx.Done():
			return detect.Form{}, false
		case <-time.After(askSettle):
		}
	}
	return d.awaitAny(any)
}

// same reports that two reads show the focus on the same row.
func same(a, b detect.Form) bool {
	return a.Stop == b.Stop && a.Prompt == b.Prompt && a.Cursor == b.Cursor
}

// at is the check that the focus is still on cur's row.
func at(cur detect.Form) func(detect.Form) bool {
	return func(f detect.Form) bool { return same(f, cur) }
}

// seek moves the focus field by field until want holds: Tab forward, then
// Shift+Tab back from Submit. Tab is never pressed on Submit.
func (d formDriver) seek(cur detect.Form, want func(detect.Form) bool) (detect.Form, error) {
	for _, key := range []string{"Tab", "BTab"} {
		for n := 0; n < maxFormMoves; n++ {
			if want(cur) {
				return cur, nil
			}
			if key == "Tab" && cur.Stop == detect.FormSubmit {
				break
			}
			prev := cur
			if err := d.press(at(prev), false, key); err != nil {
				return cur, err
			}
			next, ok := d.await(func(f detect.Form) bool { return !same(f, prev) })
			if !ok {
				break // the first or last field: the focus stays
			}
			cur = next
		}
	}
	if want(cur) {
		return cur, nil
	}
	return cur, &AskError{"The terminal shows a different question; stopped there"}
}

// leaveAnswered moves past the field cur is on with key and waits for the
// focus to leave it. The question must show answer a as the key goes: every choice whole, as in the record, and a's the ones ticked. It
// is the last look at the whole of a pick longer than its folded cells
// (detect.OMPFields).
func (d formDriver) leaveAnswered(cur detect.Form, key string, a AskAnswer) (detect.Form, error) {
	return d.leaveWith(cur, key, func(f detect.Form) bool { return same(f, cur) && fieldShows(f, a) })
}

func (d formDriver) leaveWith(cur detect.Form, key string, expect func(detect.Form) bool) (detect.Form, error) {
	if err := d.press(expect, false, key); err != nil {
		return cur, err
	}
	next, ok := d.await(func(f detect.Form) bool { return f.Stop == detect.FormSubmit || f.Prompt != cur.Prompt })
	if !ok {
		return cur, &AskError{"The terminal did not move on from " + cur.Prompt}
	}
	return next, nil
}

// moveTo puts the cursor on row idx of cur's group, one arrow at a time.
func (d formDriver) moveTo(cur detect.Form, idx int) (detect.Form, error) {
	for n := 0; cur.Cursor != idx; n++ {
		key, want := "Down", cur.Cursor+1
		if idx < cur.Cursor {
			key, want = "Up", cur.Cursor-1
		}
		if n >= maxFormMoves {
			return cur, &AskError{"The cursor did not move; finish in the terminal"}
		}
		if err := d.press(at(cur), false, key); err != nil {
			return cur, err
		}
		prompt := cur.Prompt
		next, ok := d.await(func(f detect.Form) bool {
			return (f.Stop == detect.FormOption || f.Stop == detect.FormOther) && f.Prompt == prompt && f.Cursor == want
		})
		if !ok {
			return cur, &AskError{"The cursor did not move; finish in the terminal"}
		}
		cur = next
	}
	return cur, nil
}

// dropdown steps a dropdown to the chosen option: Right to the end, then Left.
func (d formDriver) dropdown(cur detect.Form, a AskAnswer) (detect.Form, error) {
	if a.Text != "" || len(a.Labels) != 1 {
		return cur, &AskError{"Pick one answer"}
	}
	if alikeChoices(a.Choices) {
		// A dropdown shows one value at a time, by its words alone: two
		// that read the same cannot be told apart there.
		return cur, &AskError{twoAlike}
	}
	want := normalise(a.Labels[0])
	for _, key := range []string{"Right", "Left"} {
		for n := 0; n < maxFormMoves && normalise(cur.Value) != want; n++ {
			prev := cur
			if err := d.press(func(f detect.Form) bool { return same(f, prev) && f.Value == prev.Value }, false, key); err != nil {
				return cur, err
			}
			next, ok := d.await(func(f detect.Form) bool {
				return f.Stop == detect.FormSelect && f.Prompt == prev.Prompt && f.Value != prev.Value
			})
			if !ok {
				break // the end of the list; the next press reads the screen again
			}
			cur = next
		}
	}
	if normalise(cur.Value) != want {
		return cur, &AskError{"The terminal does not offer " + a.Labels[0]}
	}
	return d.leaveAnswered(cur, "Tab", a)
}

// text answers a text field or text area.
func (d formDriver) text(cur detect.Form, a AskAnswer) (detect.Form, error) {
	t, ok := textOf(a)
	if !ok {
		return cur, &AskError{"This question takes typed words"}
	}
	var err error
	if cur, err = d.typeInto(cur, t); err != nil {
		return cur, err
	}
	return d.leaveAnswered(cur, "Tab", a)
}

// textOf is the words an answer types into a text field.
func textOf(a AskAnswer) (string, bool) {
	t := a.Text
	if t == "" && len(a.Labels) == 1 {
		t = a.Labels[0]
	}
	return t, t != "" && len(a.Labels) <= 1
}

// fieldHolds reports whether the focused text field shows words on its
// first row and nothing on the others; "" is the row recorded empty
// (omp/real-form-text-empty.txt). A field with a placeholder of its own,
// drawn after the cursor's cell, reads like a draft that starts with a
// space, and is not taken for empty. Spaces alone are a limit: a capture
// does not show them, and words typed after them do not read back.
func fieldHolds(f detect.Form, words string) bool {
	if f.Stop != detect.FormText || len(f.Values) == 0 || f.Values[0] != words {
		return false
	}
	for _, v := range f.Values[1:] {
		if v != "" {
			return false
		}
	}
	return true
}

// typeInto types t into the focused text field, which must be empty, and
// waits for it to show exactly t. A field that holds other words is left
// as it is, whoever typed them.
func (d formDriver) typeInto(cur detect.Form, t string) (detect.Form, error) {
	if fieldHolds(cur, t) {
		return cur, nil
	}
	here := func(words string) func(detect.Form) bool {
		return func(f detect.Form) bool { return same(f, cur) && f.Rows == cur.Rows && fieldHolds(f, words) }
	}
	if !fieldHolds(cur, "") {
		return cur, &AskError{fieldHeld}
	}
	if err := d.press(here(""), true, t); err != nil {
		return cur, err
	}
	next, ok := d.await(here(t))
	if !ok {
		return cur, &AskError{fieldOther}
	}
	return next, nil
}
