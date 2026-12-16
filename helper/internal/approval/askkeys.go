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

// doubtAfterKeys is the one way out of a question driver: once a key may
// have gone out, any error, and any read that failed on the way, which a
// wait could have taken for the dialog having left, is a doubt.
func doubtAfterKeys(err error, sent, lost bool) error {
	switch {
	case !sent:
		return err
	case err != nil:
		return &DoubtError{err}
	case lost:
		return &DoubtError{&AskError{"The terminal could not be read after the answer; check it there"}}
	}
	return nil
}

func (e *DoubtError) Error() string { return e.Err.Error() }
func (e *DoubtError) Unwrap() error { return e.Err }

// textNotRecorded refuses words typed by keys: no dialog was seen to take
// them for certain, so they are typed in the terminal.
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
		if a.Text != "" {
			// Free text goes out by keys nowhere, Claude Code's own row
			// included: the hook for the question takes it without a key.
			return &AskError{textNotRecorded}
		}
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
	sent, lost := false, false
	defer func() { err = doubtAfterKeys(err, sent, lost) }()
	d := askDriver{s: s, ctx: ctx, target: target(sessionID), id: sessionID, gen: s.lockFor(sessionID).Gen(), sent: &sent, lost: &lost}
	var last detect.Ask
	for i, a := range answers {
		cur, ok := d.await(func(x detect.Ask) bool { return !x.Review && sameQuestion(x.Prompt, a.Prompt) })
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
	lost   *bool  // set once a read failed after a key
}

func (d askDriver) read() (detect.Ask, bool) {
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		if *d.sent {
			*d.lost = true
		}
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
		return &AskError{textNotRecorded}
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

// checks reports whether a's boxes are checked on rows and nowhere else.
func checks(a detect.Ask, rows []int) bool {
	for i, o := range a.Options {
		if o.Checked != slices.Contains(rows, i) {
			return false
		}
	}
	return true
}
