package approval

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Words typed for an approval read off the screen. One dialog was recorded
// with its field empty and holding words: Amp's "Tell Amp what to do
// differently", the box that its "Reject with feedback" opens
// (amp/real-reject-feedback.txt and, with words, adapters/amp/testdata/
// screens/real-reject-feedback-typed.txt). Every other dialog's words are
// typed in the terminal: Kimi's feedback was recorded empty only, Goose's
// line field with no words standing on it before Enter, and a sign-in's
// secret not at all.

// takesWords reports whether words are typed for p from away.
func takesWords(p detect.Prompt) bool {
	return p.Title == "Approval Required" && !p.ReadOnly && ampFeedback(p) != nil
}

// ampFeedback is the keys to Amp's "Reject with feedback" and on: arrows,
// Enter to open the box and Enter to leave it empty.
func ampFeedback(p detect.Prompt) []string {
	for _, o := range p.Options {
		if k := p.Keys[o.N]; o.Label == "Reject with feedback" && len(k) >= 2 && k[len(k)-1] == "Enter" && k[len(k)-2] == "Enter" {
			return k
		}
	}
	return nil
}

// onlyThere is a refusal before any key, in words for the person.
type onlyThere struct{ msg string }

func (e *onlyThere) Error() string { return "approval: " + e.msg }

// errFieldDiffers means the field did not come up empty, or does not show
// the words sent: Enter was not pressed.
var errFieldDiffers = errors.New("approval: the field does not show the words, and only them")

// typeWords types the answer's words into the field of the pinned request
// on screen, p, and presses Enter once the field shows exactly them.
func (t *typist) typeWords(screen string, p detect.Prompt) error {
	if err := unsendable(t.k.text); err != nil {
		return &onlyThere{err.Error()}
	}
	if !takesWords(p) {
		return errFieldUnknown
	}
	return t.ampWords(screen, p)
}

// until reads the pane until ok holds for it, for at most wait.
func (t *typist) until(wait time.Duration, failed error, ok func(screen string) bool) error {
	deadline := time.Now().Add(wait)
	for {
		screen, err := t.s.cfg.Tmux.CapturePane(t.ctx, t.tgt)
		if err != nil {
			return errors.Join(errNoCapture, err)
		}
		if ok(screen) {
			return nil
		}
		if !time.Now().Before(deadline) || t.ctx.Err() != nil {
			return failed
		}
		time.Sleep(answerPoll)
	}
}

var (
	ampBoxTop  = regexp.MustCompile(`^╭─ Tell Amp what to do differently ─+╮$`)
	ampBoxEnd  = regexp.MustCompile(`^╰─+ Enter submit · Esc cancel ─+╯$`)
	ampAskTop  = regexp.MustCompile(`^╭─ Approval Required ─+╮$`)
	ampBoxEdge = "│ >"
)

// ampBox reads Amp's feedback box: the words in it, "" when it is empty.
// It holds one row; a box drawn any other way is not read.
func ampBox(screen string) (holds string, ok bool) {
	lines := strings.Split(screen, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \r")
	}
	if slices.ContainsFunc(lines, ampAskTop.MatchString) {
		return "", false
	}
	top := slices.IndexFunc(lines, ampBoxTop.MatchString)
	if top < 0 || top+4 >= len(lines) || !ampBoxEnd.MatchString(lines[top+4]) {
		return "", false
	}
	for _, i := range []int{top + 1, top + 3} {
		if in, ok := unboxed(lines[i]); !ok || in != "" {
			return "", false
		}
	}
	row, ok := strings.CutPrefix(lines[top+2], ampBoxEdge)
	if row, ok = strings.CutSuffix(row, "│"); !ok {
		return "", false
	}
	if row = strings.TrimRight(row, " "); row == "" {
		return "", true
	}
	// Words stand two cells after the mark.
	return strings.CutPrefix(row, "  ")
}

func (t *typist) ampWords(screen string, p detect.Prompt) error {
	width := 0
	for _, l := range strings.Split(screen, "\n") {
		if l = strings.TrimSpace(l); ampAskTop.MatchString(l) {
			width = cells(l)
		}
	}
	if cells(t.k.text) > width-8 {
		return &onlyThere{fieldLong}
	}
	keys := ampFeedback(p)
	if moves := keys[:len(keys)-2]; len(moves) > 0 {
		if err := t.key(false, moves...); err != nil {
			return err
		}
	}
	// The cursor on the row, in the request as pinned.
	deadline := time.Now().Add(answerSelect)
	for {
		_, now, err := t.look(false)
		if err != nil {
			return err
		}
		if len(ampFeedback(now)) == 2 {
			break
		}
		if !time.Now().Before(deadline) || t.ctx.Err() != nil {
			return errUnconfirmed
		}
		time.Sleep(answerPoll)
	}
	if err := t.key(false, "Enter"); err != nil {
		return err
	}
	holds := func(words string) func(string) bool {
		return func(screen string) bool { got, ok := ampBox(screen); return ok && got == words }
	}
	if err := t.until(answerSelect, errFieldDiffers, holds("")); err != nil {
		return err
	}
	if err := t.key(true, t.k.text); err != nil {
		return err
	}
	if err := t.until(answerSelect, errFieldDiffers, holds(t.k.text)); err != nil {
		return err
	}
	if err := t.key(false, "Enter"); err != nil {
		return err
	}
	return t.until(answerConfirm, errUnconfirmed, func(screen string) bool {
		return !slices.ContainsFunc(strings.Split(screen, "\n"), func(l string) bool { return ampBoxTop.MatchString(strings.TrimSpace(l)) })
	})
}

// buttonsUnread reports Crush's yes/no question, two buttons whose
// highlight a capture does not show (crush/real-ask-yes-no.txt): Left would
// move it, and which one Enter then takes cannot be told.
func buttonsUnread(agent string, p detect.Prompt) bool {
	return agent == "crush" && len(p.Options) == 2 && slices.ContainsFunc(p.Options, func(o wire.Option) bool {
		return slices.Equal(p.Keys[o.N], []string{"Left", "Enter"})
	})
}
