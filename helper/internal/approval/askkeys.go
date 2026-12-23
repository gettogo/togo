package approval

import (
	"context"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// AskAnswer is the answer to one question of Claude Code's question
// dialog: the labels chosen (one for a single-select), or typed text.
type AskAnswer struct {
	// Above is what the question's record says above it. omp's form must
	// show it (answerForm); the other dialogs show a name there, or nothing.
	Above  string
	Prompt string
	Multi  bool
	// Dropdown says the record is of a form's dropdown.
	Dropdown bool
	// Form says the record is of omp's form, not of a list, and Other that
	// its question has a row for other words.
	Form, Other bool
	Labels      []string
	// Choices is the question's whole list of choices as the person saw
	// it, in order, and Picks each label's place in it, from one: two
	// choices can read the same (askpick.go). Empty says nothing.
	Choices []string
	Picks   []int
	Text    string
	// Keep leaves an optional question unanswered: only omp's form takes it
	// (answerForm), and only while the form shows it empty or with Default,
	// the words or choices its record starts with; other drivers refuse it.
	Keep    bool
	Default []string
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

// severalByKeys refuses a question with several choices before any key.
const severalByKeys = "A question with several choices can only be answered in the terminal"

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
		if a.Multi || len(a.Labels) > 1 {
			// Each box's digit is a key on its own, and the rows can change
			// between them: several choices go by the hook, never by keys.
			return &AskError{severalByKeys}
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
	return s.driveQuestion(ctx, sessionID, func(sent, lost *bool) error {
		d := askDriver{s: s, ctx: ctx, target: target(sessionID), id: sessionID, gen: s.lockFor(sessionID).Gen(), sent: sent, lost: lost}
		return d.answerAll(answers)
	})
}

func (d askDriver) answerAll(answers []AskAnswer) error {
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
	if err := stillOpen(d.ctx); err != nil {
		return err
	}
	*d.sent = true
	if err := d.s.cfg.Tmux.SendKeys(d.ctx, d.target, literal, keys...); err != nil {
		return &AskError{"Sending keys to the terminal failed"}
	}
	return nil
}

func (d askDriver) answer(cur detect.Ask, a AskAnswer) error {
	if cur.Multi {
		// A digit in a pick-any dialog ticks a box and leaves it open.
		return &AskError{severalByKeys}
	}
	if len(a.Labels) != 1 {
		return &AskError{"Pick one answer"}
	}
	rows, err := askRows(cur, a)
	if err != nil {
		return err
	}
	return d.moved(cur, strconv.Itoa(cur.Options[rows[0]].N))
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
