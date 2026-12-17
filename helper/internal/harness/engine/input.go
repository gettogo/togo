package engine

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

// Typed text is checked against the harness's input line when the adapter
// declares one (spec.Input). Seen live on omp: a typed "/login anthropic"
// sat in the input line because a completion popup took the Enter, and the
// next prompt was appended to it ("/login anthropic/model"). So:
//
//   - before typing, leftover text in the line is cleared (the adapter's
//     clear keys, then one backspace per character), or nothing is typed;
//   - after Enter, the line must stop holding the text. When it does not,
//     the adapter's dismiss keys close the popup and Enter is pressed
//     again, a bounded number of times; then the send fails, with the text
//     left visible, instead of reporting it sent.

var (
	// submitWait is how long one Enter has to show on screen.
	submitWait = 2 * time.Second
	// submitRetries is how many more Enters follow the first.
	submitRetries = 2
)

// maxBackspaces bounds the backspaces one clear sends.
const maxBackspaces = 400

var ansiCSI = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// readInput returns the text in the input line and whether the line was
// found on screen.
func (a *adapter) readInput(screen string) (string, bool) {
	in := a.Input
	if in == nil {
		return "", false
	}
	re, err := regexp.Compile(in.Line)
	if err != nil {
		return "", false
	}
	lines := strings.Split(screen, "\n")
	last := len(lines) - 1
	if f := compileFramed(in.Framed); f != nil {
		if c, ok := f.read(lines, in); ok {
			// The shape drawn lower on the screen is the input.
			if at := a.lastRow(re, lines); at < c.row {
				return c.text, true
			}
		}
	}
	for i := last; i >= 0; i-- {
		line, dim := dimMap(lines[i])
		line = strings.TrimRight(plainSpaces(line), " \t\r")
		m := re.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		if len(m) < 4 || m[2] < 0 {
			return "", true
		}
		if allDim(line, dim, m[2], m[3]) {
			// Drawn dim from its first character to its last: a suggestion
			// or a placeholder the agent shows in an empty line, not text
			// that was typed.
			return "", true
		}
		text := strings.TrimSpace(line[m[2]:m[3]])
		for _, e := range in.Empty {
			if ok, _ := regexp.MatchString(e, text); ok {
				return "", true
			}
		}
		return text, true
	}
	return "", false
}

// lastRow is the last row of lines that matches re, or -1.
func (a *adapter) lastRow(re *regexp.Regexp, lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		line, _ := dimMap(lines[i])
		if re.MatchString(strings.TrimRight(plainSpaces(line), " \t\r")) {
			return i
		}
	}
	return -1
}

// dimMap removes a line's colour sequences and reports, for each rune left,
// whether it was drawn dim (SGR 2, until SGR 0 or 22). A screen captured
// without colour has no dim runes.
func dimMap(raw string) (string, []bool) {
	if !strings.Contains(raw, "\x1b") {
		return raw, nil
	}
	var out strings.Builder
	var dim []bool
	on := false
	for len(raw) > 0 {
		if loc := ansiCSI.FindStringIndex(raw); loc != nil && loc[0] == 0 {
			seq := raw[:loc[1]]
			if strings.HasSuffix(seq, "m") {
				on = sgrDim(seq[2:len(seq)-1], on)
			}
			raw = raw[loc[1]:]
			continue
		}
		r, n := utf8.DecodeRuneInString(raw)
		out.WriteRune(r)
		dim = append(dim, on)
		raw = raw[n:]
	}
	return out.String(), dim
}

// sgrDim follows the dim attribute through one SGR sequence's parameters.
// The parameters of an extended colour (38, 48 or 58, then 5;n or 2;r;g;b)
// are skipped: the 2 in "38;2;..." is not dim.
func sgrDim(params string, on bool) bool {
	if params == "" {
		return false // ESC[m resets
	}
	p := strings.Split(params, ";")
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case "", "0":
			on = false
		case "2":
			on = true
		case "22":
			on = false
		case "38", "48", "58":
			if i+1 < len(p) && p[i+1] == "5" {
				i += 2
			} else if i+1 < len(p) && p[i+1] == "2" {
				i += 4
			}
		}
	}
	return on
}

// allDim reports whether the bytes [from, to) of line hold visible text and
// every visible rune of it was drawn dim. Spaces do not count either way.
func allDim(line string, dim []bool, from, to int) bool {
	if dim == nil {
		return false
	}
	seen := false
	idx := 0
	for off, r := range line {
		if off >= to {
			break
		}
		if off >= from && r != ' ' && r != '\t' {
			if idx >= len(dim) || !dim[idx] {
				return false
			}
			seen = true
		}
		idx++
	}
	return seen
}

// plainSpaces turns every Unicode space (NBSP, which Claude draws its
// empty input row with, narrow and wide spaces) into an ASCII space, so
// input patterns written with " " and \s match what the TUI drew.
func plainSpaces(line string) string {
	if isASCII(line) {
		return line
	}
	return strings.Map(func(r rune) rune {
		if r != ' ' && r != '\t' && (unicode.Is(unicode.Zs, r) || r == '\u200b' || r == '\ufeff') {
			return ' '
		}
		return r
	}, line)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// inputReadyWait bounds the wait for an adapter's input line to show
// before typing: right after a relaunch (a model or effort change) the
// agent is still drawing, and a prompt typed then sat in the line with
// its Enter lost.
var inputReadyWait = 15 * time.Second

// waitInputLine waits, for adapters that declare an input line and a
// session relaunched in the last minute, until the line is on screen. A line that never shows changes nothing: typing goes on
// as before.
func (e *Engine) waitInputLine(ctx context.Context, s *sess) {
	s.mu.Lock()
	recent := !s.relaunchedAt.IsZero() && time.Since(s.relaunchedAt) < time.Minute
	s.mu.Unlock()
	if s.ad.Input == nil || e.cfg.Screen == nil || !recent {
		return
	}
	deadline := time.Now().Add(e.scaled(inputReadyWait))
	for {
		if _, ok := e.inputNow(ctx, s); ok || time.Now().After(deadline) || !e.pause(ctx) {
			return
		}
	}
}

// inputNow reads the session's input line.
func (e *Engine) inputNow(ctx context.Context, s *sess) (string, bool) {
	// With its colours when they can be had: a dim suggestion in an empty
	// line is told from typed text only by how it is drawn.
	text, ok := e.inputRaw(ctx, s)
	if ok && e.shownSuggestion(ctx, s, text) {
		return "", true
	}
	return text, ok
}

// inputRaw reads the session's input line as drawn.
func (e *Engine) inputRaw(ctx context.Context, s *sess) (string, bool) {
	if e.cfg.StyledScreen != nil {
		if screen, err := e.cfg.StyledScreen(ctx, s.id); err == nil {
			return s.ad.readInput(screen)
		}
	}
	screen, err := e.cfg.Screen(ctx, s.id)
	if err != nil {
		return "", false
	}
	return s.ad.readInput(screen)
}

// clearInput empties an input line that holds leftover text. It returns a
// FallbackError when the text stays.
func (e *Engine) clearInput(ctx context.Context, s *sess) error {
	in := s.ad.Input
	if in == nil || e.cfg.Screen == nil {
		return nil
	}
	// Raw: a remembered suggestion proves nothing before the clear keys
	// went out; a draft can read the same.
	cur, ok := e.inputRaw(ctx, s)
	if ok {
		s.lineBeforeTyping(cur)
	}
	if !ok || cur == "" {
		return nil
	}
	if len(in.Clear) > 0 {
		if err := e.cfg.Typist.Keys(ctx, s.id, in.Clear...); err != nil {
			return err
		}
		if cur, ok = e.repainted(ctx, s, cur); !ok || cur == "" {
			return nil
		}
		if e.shownSuggestion(ctx, s, cur) {
			return nil
		}
	}
	kept := cur
	n := min(utf8.RuneCountInString(cur)+8, maxBackspaces)
	keys := make([]string, n)
	for i := range keys {
		keys[i] = "BSpace"
	}
	if err := e.cfg.Typist.Keys(ctx, s.id, keys...); err != nil {
		return err
	}
	if !e.pause(ctx) {
		return ctx.Err()
	}
	if cur, ok = e.inputNow(ctx, s); !ok || cur == "" {
		return nil
	}
	if e.keptSuggestion(ctx, s, kept, cur) {
		return nil
	}
	return &harness.FallbackError{Reason: "source",
		Detail: s.ad.Name + "'s input line already holds text (" + clipText(cur) + ") that could not be cleared. Nothing was typed."}
}

// confirmSubmit checks that Enter took text out of the input line, and
// presses it again after the dismiss keys when it did not.
func (e *Engine) confirmSubmit(ctx context.Context, s *sess, text string) error {
	in := s.ad.Input
	if in == nil || e.cfg.Screen == nil {
		return nil
	}
	for try := 0; ; try++ {
		if e.waitSubmitted(ctx, s, text) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cur, ok := e.inputNow(ctx, s); ok && cur != "" && !lineShows(cur, text) {
			// Something else is in the line now (a completion the popup
			// applied): pressing Enter again would run that instead.
			_ = e.clearInput(ctx, s)
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " changed the command in its input line to “" + clipText(cur) + "”. Nothing was run."}
		}
		if try >= submitRetries {
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " did not take Enter: “" + clipText(text) + "” is still in its input line. Check the terminal."}
		}
		if len(in.Dismiss) > 0 {
			if err := e.cfg.Typist.Keys(ctx, s.id, in.Dismiss...); err != nil {
				return err
			}
			if !e.pause(ctx) {
				return ctx.Err()
			}
			// Read the line back before pressing Enter again: a dismiss can
			// leave something else there, and a blind Enter would run it.
			cur, ok := e.inputNow(ctx, s)
			if !ok || !lineShows(cur, text) {
				return &harness.FallbackError{Reason: "source",
					Detail: s.ad.Name + "’s input line no longer shows what was typed; Enter was not pressed again. Check the terminal."}
			}
		}
		if err := e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
			return err
		}
	}
}

// waitSubmitted polls until the input line no longer holds text, or
// submitWait passes. A line that is gone (the harness opened a picker or a
// login box) counts as submitted; for a command, a line holding anything
// does not.
func (e *Engine) waitSubmitted(ctx context.Context, s *sess, text string) bool {
	deadline := time.Now().Add(e.confirmWait(submitWait))
	command := isCommand(text)
	for {
		cur, ok := e.inputNow(ctx, s)
		// A command was submitted only when the line is empty (or gone):
		// a line holding other text is a completion that took the Enter.
		if !ok || cur == "" || !command && !holds(cur, text) {
			return true
		}
		if time.Now().After(deadline) || !e.pause(ctx) {
			return false
		}
	}
}

// lineShows reports whether the input line reads what was typed: a
// command in full, a prompt also by the piece of it that a line shows
// when it wraps or the prompt has several lines.
func lineShows(line, text string) bool {
	return session.VerifyTypedOnScreen(line, text) == nil || !isCommand(text) && holds(line, text)
}

// holds reports whether the input line's text is (part of) the typed
// text: a line that wraps shows only a piece of it.
func holds(line, text string) bool {
	line, text = squash(line), squash(text)
	if line == "" || text == "" {
		return false
	}
	piece := line
	if r := []rune(piece); len(r) > 30 {
		piece = string(r[:30])
	}
	return strings.Contains(text, piece) || strings.Contains(line, firstRunes(text, 30))
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

func firstRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func clipText(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return s
}

// pause waits one verify poll; false when ctx ended.
func (e *Engine) pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(e.scaled(verifyPoll)):
		return true
	}
}

// typeChecked types text into an empty input line and, with submit,
// confirms Enter took it. A slash command goes in without Enter first when
// the adapter names keys that close a completion popup: seen live on omp
// 18.16, Enter on the popup applies the highlighted completion and keeps
// it in the line, so "/switch anthropic/claude-opus-5-5" could become
// another model's id, sit unsent, and be wiped by the next prompt. The
// popup is closed, the line must still read exactly what was typed, and
// only then is Enter pressed.
func (e *Engine) typeChecked(ctx context.Context, s *sess, text string, submit bool) error {
	e.waitInputLine(ctx, s)
	if err := e.clearInput(ctx, s); err != nil {
		return err
	}
	if submit && e.dismissFirst(s, text) {
		if err := e.cfg.Typist.Type(ctx, s.id, text, false, false); err != nil {
			return err
		}
		if err := e.closePopup(ctx, s, text); err != nil {
			return err
		}
		if err := e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
			return err
		}
		return e.confirmSubmit(ctx, s, text)
	}
	if submit && s.ad.Input == nil && e.cfg.Screen != nil && isCommand(text) {
		return e.genericSubmit(ctx, s, text)
	}
	if err := e.cfg.Typist.Type(ctx, s.id, text, submit, false); err != nil {
		return err
	}
	if !submit {
		return nil
	}
	return e.confirmSubmit(ctx, s, text)
}

// isCommand reports a typed slash command.
func isCommand(text string) bool { return strings.HasPrefix(strings.TrimSpace(text), "/") }

// dismissFirst reports whether text is a command typed into a line whose
// completion popup the adapter can close.
func (e *Engine) dismissFirst(s *sess, text string) bool {
	in := s.ad.Input
	return in != nil && len(in.Dismiss) > 0 && e.cfg.Screen != nil && isCommand(text)
}

// closePopup waits for the typed command to show in the input line, sends
// the dismiss keys, and checks the line still reads the command in full.
// A line that reads something else is cleared, and neither it nor a line
// that cannot be read is submitted.
func (e *Engine) closePopup(ctx context.Context, s *sess, text string) error {
	deadline := time.Now().Add(e.scaled(submitWait))
	for {
		cur, ok := e.inputNow(ctx, s)
		if ok && session.VerifyTypedOnScreen(cur, text) == nil {
			break
		}
		if time.Now().After(deadline) {
			// A line that wraps or is not drawn yet: go on, the read after
			// the dismiss keys decides.
			break
		}
		if !e.pause(ctx) {
			return ctx.Err()
		}
	}
	if err := e.cfg.Typist.Keys(ctx, s.id, s.ad.Input.Dismiss...); err != nil {
		return err
	}
	if !e.pause(ctx) {
		return ctx.Err()
	}
	cur, ok := e.inputNow(ctx, s)
	if !ok {
		return &harness.FallbackError{Reason: "source",
			Detail: s.ad.Name + "’s input line is not on screen; Enter was not pressed. Check the terminal."}
	}
	if session.VerifyTypedOnScreen(cur, text) != nil {
		_ = e.clearInput(ctx, s)
		return &harness.FallbackError{Reason: "source",
			Detail: s.ad.Name + " changed the command in its input line to “" + clipText(cur) + "”. Nothing was run."}
	}
	return nil
}
