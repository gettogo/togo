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

// AskAnswer is the answer to one question of Claude Code's question
// dialog: the labels chosen (one for a single-select), or typed text.
type AskAnswer struct {
	Prompt string
	Multi  bool
	Labels []string
	// Choices is the question's whole list of choices as the person saw
	// it, in order, and Picks each label's place in it, from one: two
	// choices can read the same (askpick.go). Empty says nothing.
	Choices []string
	Picks   []int
	Text    string
	// Keep leaves an optional question as the dialog holds it: only omp's
	// form takes it (answerForm); the other drivers refuse it.
	Keep bool
}

// AskError says why the key driver stopped; Msg is shown to the user.
type AskError struct{ Msg string }

func (e *AskError) Error() string { return e.Msg }

// DoubtError is a stop after a key may have gone out: the agent may still
// read the keys, so nothing more is typed for that question until it has
// left the screen (the engine keeps it with the question).
type DoubtError struct{ Err error }

func (e *DoubtError) Error() string { return e.Err.Error() }
func (e *DoubtError) Unwrap() error { return e.Err }

// textNotRecorded refuses words for a question whose free-text row has
// not been recorded open: they could not be seen going into it.
const textNotRecorded = "This question's typed answer can only be given in the terminal"

// Waits of the key driver: how often the pane is read back and how long a
// step may take to show on screen. Tests shrink them.
var (
	askPoll = 100 * time.Millisecond
	askWait = 3 * time.Second
	// askSettle is how long a question the driver just found stays on
	// screen before its first key: Vibe 3.1 drops keys for up to half a
	// second after drawing its dialog (a digit sent at once is lost), and
	// Copilot loses keys sent right after its form opens.
	askSettle = 700 * time.Millisecond
)

// AnswerAsk answers Claude Code's question dialog with keys, one question
// at a time, reading the screen back after every step: the option's digit
// (a single-select moves on by itself), digits that toggle a multi-select's
// boxes and then Tab, or Type something, the text and Enter; then Submit
// answers on the review. It stops at the first mismatch and says so;
// nothing is sent once the screen shows something else. The pane lock is
// held throughout, so the prompt watcher and other answers wait.
func (s *Store) AnswerAsk(ctx context.Context, sessionID string, answers []AskAnswer) (err error) {
	for _, a := range answers {
		if a.Keep {
			return &AskError{"Answer every question"}
		}
	}
	for _, a := range answers {
		if strings.ContainsAny(a.Text, "\n\r") {
			return &AskError{"A typed answer with a line break can only be sent from the terminal"}
		}
		if a.Multi && a.Text != "" {
			return &AskError{"Type that answer in the terminal: a typed answer to a pick-any question can't be sent"}
		}
	}
	// The session's answer lock first, then the pane: never the other way.
	ctx, done, err := panelock.AcquireAnswers(ctx, sessionID)
	if err != nil {
		return err
	}
	defer done()
	ctx, release, err := panelock.Acquire(ctx, sessionID)
	if err != nil {
		return err
	}
	defer release()
	req := s.screenRequestFor(ctx, sessionID)
	defer func() {
		if err == nil && req != "" {
			s.ClosePhone(req)
		}
	}()
	sent := false
	defer func() {
		if err != nil && sent {
			err = &DoubtError{err}
		}
	}()
	d := askDriver{s: s, ctx: ctx, target: target(sessionID), id: sessionID, gen: s.lockFor(sessionID).Gen(), sent: &sent}
	var last detect.Ask
	for i, a := range answers {
		cur, ok := d.await(func(x detect.Ask) bool { return !x.Review && samePrompt(x.Prompt, a.Prompt) })
		if !ok {
			if i == 0 {
				return &AskError{"The question is not waiting at the terminal"}
			}
			return &AskError{"The terminal shows a different question; stopped there"}
		}
		if err := d.answer(cur, a); err != nil {
			return err
		}
		last = cur
	}
	if len(last.Tabs) == 0 && !last.Multi {
		// One single-select question: its digit submitted it.
		return d.gone(func(x detect.Ask) bool { return !x.Review && x.Prompt == last.Prompt })
	}
	review, ok := d.await(func(x detect.Ask) bool { return x.Review })
	if !ok {
		return &AskError{"The answers did not reach the Submit step; finish in the terminal"}
	}
	key := strconv.Itoa(review.SubmitN)
	if review.Cursor == review.SubmitN {
		key = "Enter"
	}
	if err := d.keys(false, key); err != nil {
		return err
	}
	return d.gone(func(x detect.Ask) bool { return x.Review })
}

type askDriver struct {
	s      *Store
	ctx    context.Context
	target string
	id     string
	gen    uint64 // the pane's stop generation when the answer began
	sent   *bool  // set once a key may have gone out
}

func (d askDriver) read() (detect.Ask, bool) {
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		return detect.Ask{}, false
	}
	return detect.ParseAsk(screen)
}

// await reads the pane until ok holds for the dialog on it.
func (d askDriver) await(ok func(detect.Ask) bool) (detect.Ask, bool) {
	deadline := time.Now().Add(askWait)
	for {
		if a, found := d.read(); found && ok(a) {
			return a, true
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return detect.Ask{}, false
		}
		time.Sleep(askPoll)
	}
}

func (d askDriver) keys(literal bool, keys ...string) error {
	if panelock.Stopped(d.ctx, d.id, d.gen) {
		return &AskError{"A stop was sent to the terminal; nothing more was typed"}
	}
	*d.sent = true
	if err := d.s.cfg.Tmux.SendKeys(d.ctx, d.target, literal, keys...); err != nil {
		return &AskError{"Sending keys to the terminal failed"}
	}
	return nil
}

func (d askDriver) answer(cur detect.Ask, a AskAnswer) error {
	if a.Text != "" {
		if cur.TypeN == 0 {
			return &AskError{"This question takes no typed answer"}
		}
		return d.words(cur, a.Text)
	}
	if !a.Multi {
		if len(a.Labels) != 1 {
			return &AskError{"Pick one answer"}
		}
		rows, err := askRows(cur, a)
		if err != nil {
			return err
		}
		return d.moved(cur, strconv.Itoa(cur.Options[rows[0]].N))
	}
	// Every label is checked before the first key: a missing one must not
	// leave the other boxes half toggled.
	rows, err := askRows(cur, a)
	if err != nil {
		return err
	}
	for i, o := range cur.Options {
		if want := slices.Contains(rows, i); want != o.Checked {
			if err := d.keys(false, strconv.Itoa(o.N)); err != nil {
				return err
			}
		}
	}
	if _, ok := d.await(func(x detect.Ask) bool { return x.Prompt == cur.Prompt && checks(x, rows) }); !ok {
		return &AskError{"The choices did not stick; finish in the terminal"}
	}
	return d.moved(cur, "Tab")
}

// moved sends key and waits for the dialog to leave cur's question.
func (d askDriver) moved(cur detect.Ask, key string) error {
	if err := d.keys(false, key); err != nil {
		return err
	}
	deadline := time.Now().Add(askWait)
	for {
		a, found := d.read()
		if !found || a.Review || a.Prompt != cur.Prompt {
			return nil
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return &AskError{"The terminal did not move on from " + cur.Prompt}
		}
		time.Sleep(askPoll)
	}
}

// gone waits for the dialog that was answered to leave the screen after the
// last step. A different dialog drawn at once (the agent asking again) means
// this one was taken, so only still(x), the same dialog, keeps waiting.
func (d askDriver) gone(still func(detect.Ask) bool) error {
	deadline := time.Now().Add(askWait)
	for {
		if x, found := d.read(); !found || !still(x) {
			return nil
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return &AskError{"The dialog is still open; check the terminal"}
		}
		time.Sleep(askPoll)
	}
}

// words types text into cur's own free-text row (field.go): opened from
// closed, seen empty, then holding exactly the words, and Enter only then.
func (d askDriver) words(cur detect.Ask, text string) error {
	st, styled := d.s.cfg.Tmux.(styledTmux)
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil || !styled || cur.Typing || cur.TypeLabel != claudePlaceholder {
		// Already open, it may hold the desk's words; another dialog's row
		// was not recorded open.
		return &AskError{textNotRecorded}
	}
	if !typeable(text, "  ❯ "+strconv.Itoa(cur.TypeN)+". ", paneWidth(screen)) {
		return &AskError{"These words would not fit on the row; type them in the terminal"}
	}
	mine := func(x detect.Ask) bool {
		return !x.Review && x.Prompt == cur.Prompt && x.Typing && x.TypeN == cur.TypeN && sameAskChoices(x, cur)
	}
	if err := d.keys(false, strconv.Itoa(cur.TypeN)); err != nil {
		return err
	}
	var open string
	var row fieldRow
	if !d.until(func() bool {
		plain, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
		x, ok := detect.ParseAsk(plain)
		if err != nil || !ok || !mine(x) {
			return false
		}
		r, ok := findRow(plain, cur.TypeN)
		styledNow, err := st.CapturePaneStyled(d.ctx, d.target)
		if !ok || err != nil || !emptyRow(styledNow, r) {
			return false
		}
		open, row = plain, r
		return true
	}) {
		return &AskError{"The text field did not open; finish in the terminal"}
	}
	if err := d.keys(true, text); err != nil {
		return err
	}
	if !d.until(func() bool {
		plain, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
		if err != nil || !rowHolds(open, plain, row, text) {
			return false
		}
		styledNow, err := st.CapturePaneStyled(d.ctx, d.target)
		return err == nil && wordsRow(styledNow, row, text)
	}) {
		return &AskError{"The words did not show as typed in the field; finish in the terminal"}
	}
	return d.moved(cur, "Enter")
}

// until polls ok until it holds or the wait ends.
func (d askDriver) until(ok func() bool) bool {
	deadline := time.Now().Add(askWait)
	for {
		if ok() {
			return true
		}
		if time.Now().After(deadline) || d.ctx.Err() != nil {
			return false
		}
		time.Sleep(askPoll)
	}
}

// sameAskChoices reports whether x lists the choices cur did, in order.
func sameAskChoices(x, cur detect.Ask) bool {
	if len(x.Options) != len(cur.Options) {
		return false
	}
	for i := range x.Options {
		if x.Options[i].N != cur.Options[i].N || x.Options[i].Label != cur.Options[i].Label {
			return false
		}
	}
	return true
}

// checks reports whether a's boxes are checked on rows and nowhere else.
func checks(a detect.Ask, rows []int) bool {
	for i, o := range a.Options {
		if o.Checked != slices.Contains(rows, i) {
			return false
		}
	}
	return true
}
