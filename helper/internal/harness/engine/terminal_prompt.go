package engine

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/termmenu"
)

// A harness may ask for one line of text in its terminal: a key, a name, a
// code. The phone shows it as one write-only field. What is entered is
// pasted into the pane from standard input, never as a process argument,
// is not read back from the screen and is not logged.

const (
	promptField  = "terminal.input"
	promptAction = "terminal.input"
	maxPromptLen = 4096
)

func (e *Engine) readPrompt(ctx context.Context, s *sess) (termmenu.Prompt, bool) {
	if e.cfg.StyledScreen == nil {
		return termmenu.Prompt{}, false
	}
	screen, err := e.cfg.StyledScreen(ctx, s.id)
	if err != nil {
		return termmenu.Prompt{}, false
	}
	p, ok := termmenu.ReadPrompt(screen)
	if !ok {
		return termmenu.Prompt{}, false
	}
	// A box that only looks like a prompt (an example printed in a reply)
	// takes no typing. This one must hold the cursor: the one the harness
	// draws, or the terminal's own, shown, on the input line.
	if !p.Focused {
		if e.cfg.Cursor == nil {
			return termmenu.Prompt{}, false
		}
		x, y, visible, err := e.cfg.Cursor(ctx, s.id)
		if err != nil || !visible || y != p.Row {
			return termmenu.Prompt{}, false
		}
		// Empty means the cursor stands right after the mark: spaces typed
		// at the desk are text too.
		if p.Empty && e.cfg.Screen != nil {
			p.Empty = false
			if plain, err := e.cfg.Screen(ctx, s.id); err == nil {
				if lines := strings.Split(plain, "\n"); y < len(lines) {
					before := strings.TrimLeft(beforeCursor(lines[y], x), " │┃")
					switch before {
					case "> ", "❯ ", ">", "❯":
						p.Empty = true
					default:
						p.Empty = p.Label != "" && (before == p.Label+": " || before == p.Label+":")
					}
				}
			}
		}
	}
	return p, true
}

// promptPin is the whole field a prompt's entry is taken in: the box's
// title, the field's own label (none for a field after a mark), the
// field's place in the box, and the menu it belongs to. A sign-in can
// show a second field under the same title (a code's box, then a name's
// box) and the pin tells the fields apart. Nothing secret is in the pin:
// the field's own name and place, never the text entered in it. Whether
// the field hides its text is not pinned: it is seen only once text is
// in the field, and is decided on the reading that holds the entry.
type promptPin struct {
	title string
	label string
	pos   int
	token string
	// requests are the entries' request ids this field has taken: the
	// same request sent again is not typed a second time.
	requests map[string]bool
}

func pinOf(token string, p termmenu.Prompt) promptPin {
	return promptPin{title: p.Title, label: p.Label, pos: p.Pos, token: token}
}

// pinField reports that the screen shows the pinned field: the same
// title, the same label of its own and the same place in the box.
func (m *terminalMenu) pinField(p termmenu.Prompt) bool {
	return p.Title == m.pin.title && p.Label == m.pin.label && p.Pos == m.pin.pos
}

// promptOurs reports that m is still the session's prompt, the one this
// call began with: not released, replaced or answered by another call.
func (e *Engine) promptOurs(session string, m *terminalMenu) bool {
	e.menuMu.Lock()
	defer e.menuMu.Unlock()
	return e.menus[session] == m && m.token == m.pin.token
}

// dropPrompt lets go of m only while it is still the session's prompt: a
// prompt opened since, by another call, is left as it is.
func (e *Engine) dropPrompt(session string, m *terminalMenu) {
	e.menuMu.Lock()
	defer e.menuMu.Unlock()
	if e.menus[session] == m {
		e.markLeftLocked(session, m)
		delete(e.menus, session)
	}
}

// openPrompt holds the prompt for the caller and returns its screen.
func (e *Engine) openPrompt(ctx context.Context, s *sess, title string, p termmenu.Prompt) harness.ActionResult {
	m := &terminalMenu{client: e.client(ctx), sess: s, conv: menuConv(ctx, s), token: newToken(), title: title,
		panel: p.Title, prompt: true, keys: hintKeys(p.Hint)}
	m.pin = pinOf(m.token, p)
	e.setMenu(s.id, m)
	return harness.ActionResult{Result: harness.ResultApplied, Screen: e.promptScreen(m, p)}
}

func (e *Engine) promptScreen(m *terminalMenu, p termmenu.Prompt) *harness.Screen {
	sc := &harness.Screen{
		ID: "terminal.prompt/" + m.token, Primitive: harness.PrimSettings, Title: p.Title, FetchedAt: e.cfg.Now(),
		Interaction: m.token, Actions: []harness.ActionRef{},
		Settings: &harness.Settings{Sections: []harness.SettingsSection{{Fields: []harness.Field{{
			ID: promptField, Label: promptLabel(p), Kind: harness.FieldSecret, Value: json.RawMessage("null"),
			Action: promptAction, ActionLabel: "Continue", Presentation: "prompt",
		}}}}},
	}
	// The title of a prompt that follows an entry may repeat the entry.
	if m.sess != nil {
		e.redactScreen(m.sess.id, sc)
	}
	return sc
}

// answerPrompt types the entry into the prompt and submits it. It types
// only into the field the prompt's pin names, and only while that field
// is empty: text someone typed there at the desk is not added to.
func (e *Engine) answerPrompt(ctx context.Context, s *sess, m *terminalMenu, value string) (harness.ActionResult, error) {
	failed := func(msg string) (harness.ActionResult, error) {
		return harness.ActionResult{Result: harness.ResultFailed, Message: msg}, nil
	}
	if value == "" || len(value) > maxPromptLen ||
		strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 }) {
		return failed("That entry cannot be typed.")
	}
	l := typingLock(s.id)
	l.Lock()
	defer l.Unlock()
	ctx, release, err := e.paneSeq(ctx, s)
	if err != nil {
		return harness.ActionResult{}, err
	}
	defer release()
	// The pin is checked before the first character: the entry goes to
	// the pinned field, not to any field under the title.
	p, is := e.readPrompt(ctx, s)
	if !is || !m.pinField(p) {
		e.dropPrompt(s.id, m)
		return failed("This prompt has closed. Nothing was typed.")
	}
	if !p.Empty {
		return failed("The prompt already holds text typed at the desk. Nothing was typed.")
	}
	if err := e.menuStillOurs(ctx, s); err != nil {
		return harness.ActionResult{}, err
	}
	// The prompt is still this call's, after the reading and right
	// before the first character: one released or replaced meanwhile
	// takes nothing, and the same request is not typed twice. The app
	// names each entry it sends; older apps send no name.
	request, _ := ctx.Value(requestIDKey{}).(string)
	e.menuMu.Lock()
	again := request != "" && m.pin.requests[request]
	e.menuMu.Unlock()
	if again || !e.promptOurs(s.id, m) {
		return failed("This prompt has closed. Nothing was typed.")
	}
	e.menuKeyAt.Store(s.id, e.cfg.Now())
	if !e.noteEntry(s.id, value) {
		return failed("This session has taken too many entries to keep them out of what is shown. Use the terminal.")
	}
	if request != "" {
		e.menuMu.Lock()
		if m.pin.requests == nil {
			m.pin.requests = map[string]bool{}
		}
		m.pin.requests[request] = true
		e.menuMu.Unlock()
	}
	if err := e.cfg.Typist.Type(ctx, s.id, value, false, false); err != nil {
		return harness.ActionResult{}, err
	}
	// Enter goes only on a reading that shows the pinned field holding the
	// whole entry, as text or as marks. An agent may draw the entry in
	// several steps, so the field is read until it holds it or the time
	// is up. A reading with no box (the agent redrawing) changes nothing;
	// one with another field, label, title or place ends the wait for
	// good, even if the pinned field comes back.
	ready := false
	for deadline := time.Now().Add(e.scaled(1500 * time.Millisecond)); time.Now().Before(deadline); {
		if now, is := e.readPrompt(ctx, s); is {
			if !m.pinField(now) {
				break
			}
			if !now.Empty && fieldHolds(now, value) {
				ready = true
				break
			}
		}
		time.Sleep(e.scaled(60 * time.Millisecond))
	}
	// Still this call's prompt, after that reading and right before Enter.
	if !ready || !e.promptOurs(s.id, m) {
		e.dropPrompt(s.id, m)
		return e.notShown(s, composerMark{}), nil
	}
	if err := e.menuKeys(ctx, s, "Enter"); err != nil {
		return harness.ActionResult{}, err
	}
	// What follows: the prompt goes (a list, another prompt or the input
	// line takes its place), or the harness refuses the entry and shows
	// the same prompt empty again.
	for deadline := time.Now().Add(e.scaled(2500 * time.Millisecond)); time.Now().Before(deadline); {
		now, is := e.readPrompt(ctx, s)
		if !is || now.Title != m.panel {
			return e.afterKey(ctx, s, m.title, m)
		}
		if now.Empty && !m.pinField(now) {
			// Another field took the entry's place under the same title:
			// the sign-in's next field. The entry was taken; the next
			// field is a prompt of its own with its own token, and a
			// request for the field before cannot reach it.
			if !e.promptOurs(s.id, m) {
				return e.notShown(s, composerMark{}), nil
			}
			return e.openPrompt(ctx, s, m.title, now), nil
		}
		if now.Empty {
			// The same field is shown empty again: the entry was refused.
			// It can be entered again through the same prompt; the same
			// request is not typed twice. The message never repeats the
			// entry or what the harness said about it.
			return harness.ActionResult{Result: harness.ResultFailed,
				Message: s.ad.Name + " did not accept this entry.", Screen: e.promptScreen(m, now)}, nil
		}
		time.Sleep(e.scaled(80 * time.Millisecond))
	}
	// Still showing the entry: not known to be taken or refused.
	e.dropPrompt(s.id, m)
	return e.notShown(s, composerMark{}), nil
}

// promptLabel names the field: the input line's own label where the
// program draws one, else the box's title.
func promptLabel(p termmenu.Prompt) string {
	if p.Label != "" {
		return p.Label
	}
	return p.Title
}

// fieldHolds reports that the field shows the entry typed into it
// while it was empty. A field shows at most p.Width cells of text and
// scrolls a longer text to show its end. Where the field shows its text,
// an entry that fits must be the text itself, and one that does not must
// end with the text, the text filling the field so that not one more
// character of the entry would fit. Where it hides its text, the marks
// count the entry's characters, or fill the field exactly for an entry
// longer than it. Shorter, other or added-to text does not hold. The screen's
// own text is compared; nothing of the entry is kept or repeated.
func fieldHolds(p termmenu.Prompt, entry string) bool {
	if p.Secure {
		n, marks := utf8.RuneCountInString(entry), termmenu.MaskCount(p.Text)
		if p.Width <= 0 || n <= p.Width {
			return marks == n
		}
		return marks == p.Width
	}
	// Without a drawn cursor the field's trailing spaces cannot be seen.
	if !p.Focused {
		entry = strings.TrimRight(entry, " ")
	}
	if entry == "" || p.Text == "" {
		return false
	}
	if p.Text == entry {
		return true
	}
	if p.Width <= 0 || termmenu.Width(entry) <= p.Width || !strings.HasSuffix(entry, p.Text) {
		return false
	}
	before, _ := utf8.DecodeLastRuneInString(strings.TrimSuffix(entry, p.Text))
	return termmenu.Width(p.Text)+termmenu.RuneWidth(before) > p.Width
}
