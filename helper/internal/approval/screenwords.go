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
	return p.Title == "Approval Required" && !p.ReadOnly && ampFeedback(p) != nil && ampNamed(p, p.Snippet)
}

// ampNamed reports whether the transcript above the request on screen
// names the command it asks about. The feedback box itself does not say
// which request it is for: only what stands above it can, and it must be
// what stood above the request (ampAbove).
func ampNamed(p detect.Prompt, screen string) bool {
	if p.Subject == nil || p.Subject.Kind != wire.SubjectCommand || strings.TrimSpace(p.Subject.Text) == "" {
		return false
	}
	above, ok := ampAbove(screen, ampAskTop)
	return ok && ampCommand(above, p.Subject.Text)
}

// The recorded request has one command in backticks in the user's message
// just above the spinner. At 47 columns it wraps between words. Join those
// rows with one space, preserving every space within a row.
func ampCommand(above []string, command string) bool {
	end := len(above) - 2 // spinner and queue
	if end < 1 || above[end] != "Running 1 command ▸" {
		return false
	}
	start := end
	for start > 0 && strings.HasPrefix(above[start-1], "┃ ") {
		start--
	}
	var rows []string
	for _, row := range above[start:end] {
		rows = append(rows, strings.TrimPrefix(row, "┃ "))
	}
	parts := strings.Split(strings.Join(rows, " "), "`")
	return len(parts) == 3 && parts[1] == command
}

// ampAbove is the transcript above the one box whose top matches, without
// the spinner's frame, then the count of the queue below it.
func ampAbove(screen string, top *regexp.Regexp) ([]string, bool) {
	var lines []string
	at, queue := -1, ""
	for _, l := range strings.Split(screen, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case top.MatchString(l):
			if at >= 0 {
				return nil, false
			}
			at = len(lines)
		case at >= 0 && strings.HasPrefix(l, "Up next ("):
			queue = l
		case at < 0 && l != "":
			if r := []rune(l); len(r) > 1 && r[0] >= 0x2800 && r[0] <= 0x28ff {
				l = strings.TrimSpace(string(r[1:]))
			}
			lines = append(lines, l)
		}
	}
	if at < 1 {
		return nil, false
	}
	return append(lines, queue), true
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
	if top < 0 || slices.ContainsFunc(lines[top+1:], ampBoxTop.MatchString) || top+4 >= len(lines) || !ampBoxEnd.MatchString(lines[top+4]) {
		return "", false
	}
	for _, i := range []int{top + 1, top + 3} {
		if in, ok := unboxed(lines[i]); !ok || in != "" {
			return "", false
		}
	}
	row, marked := strings.CutPrefix(lines[top+2], ampBoxEdge)
	row, closed := strings.CutSuffix(row, "│")
	if !marked || !closed {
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
	if !ampNamed(p, screen) {
		return errFieldUnknown
	}
	keys := ampFeedback(p)
	if moves := keys[:len(keys)-2]; len(moves) > 0 {
		if err := t.key(false, moves...); err != nil {
			return err
		}
	}
	// The cursor on the row, in the request as pinned.
	var above []string
	deadline := time.Now().Add(answerSelect)
	for {
		shown, now, err := t.look(false)
		if err != nil {
			return err
		}
		if len(ampFeedback(now)) == 2 {
			if !ampNamed(now, shown) {
				return errFieldDiffers
			}
			above, _ = ampAbove(shown, ampAskTop)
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
	// The box opened over the same transcript: it is shorter than the
	// request's, so more of the transcript may show above it.
	holds := func(words string) func(string) bool {
		return func(screen string) bool {
			now, ok := ampAbove(screen, ampBoxTop)
			got, read := ampBox(screen)
			return ok && read && got == words && len(now) >= len(above) &&
				slices.Equal(now[len(now)-len(above):], above) && ampCommand(now, p.Subject.Text)
		}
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
