package engine

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// OMP and Pi change the text of a prompt before they record it: Pi's
// pi-tui editor turns CRLF and CR into a line feed and a tab into four
// spaces, drops characters below 32 other than the line feed (editor.js,
// normalizeText and the paste filter), and trims the whole text. The record
// is still the phone's prompt: the chat shows it once, with the phone item's
// id and source, and the text the agent recorded.
//
// The record shapes are built, not recorded: the recorded OMP session holds
// no prompt with a tab, CR or control character. They use the recorded
// shape (a user item with one text part).
var recordedAsChanged = []struct{ name, sent, recorded string }{
	{"Makefile tab", "add a rule:\n\nbuild:\n\tgo build ./...\n\tgo vet ./...\n", "add a rule:\n\nbuild:\n    go build ./...\n    go vet ./..."},
	{"Python with tabs", "fix this:\n\ndef total(xs):\n\tn = 0\n\tfor x in xs:\n\t\tn += x\n\treturn n", "fix this:\n\ndef total(xs):\n    n = 0\n    for x in xs:\n        n += x\n    return n"},
	{"CRLF", "first line\r\nsecond line", "first line\nsecond line"},
	{"CR", "first line\rsecond line", "first line\nsecond line"},
	{"control character", "run it\x1b now\x07", "run it now"},
	{"trailing whitespace", "check main.go  \n", "check main.go"},
}

func TestPromptRecordedWithChangedTextShowsOnce(t *testing.T) {
	t.Parallel()
	for _, early := range []bool{false, true} {
		for i, c := range recordedAsChanged {
			id := "s_promptmatch" + string(rune('a'+i))
			if early {
				id += "e"
			}
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				e, pane := newRecordEngine(t, id)
				pane.early = early
				r := sendNow(t, e, id, c.sent)
				if !early {
					pane.record(id, c.recorded)
				}
				waitUntil(t, func() bool { return pane.hasRenamed(id, "agent-1") })
				// The record read again stays that item.
				deliver(id, map[string]any{"items": []harness.Item{{ID: "agent-1", TurnID: "agent-1", Kind: harness.KindUser, User: &harness.UserBody{Text: c.recorded}}}})
				deliver(id, map[string]any{"items": []harness.Item{{ID: "a-reply", Kind: harness.KindAssistant, Assistant: &harness.TextBody{Text: "ok"}}}})
				waitUntil(t, func() bool { _, ok := e.log.Get(id, "a-reply"); return ok })
				var users []harness.Item
				for _, it := range allItems(e, id) {
					if it.Kind == harness.KindUser {
						users = append(users, it)
					}
				}
				if len(users) != 1 || users[0].ID != r.Item.ID || users[0].User.Source != "phone" || users[0].User.Text != strings.TrimSpace(c.recorded) {
					t.Fatalf("prompts = %+v, sent %+v", users, r.Item)
				}
			})
		}
	}
}

// The wait that confirms a send through the agent's input (OpenCode 1.x,
// Kilo Code) ends on the same match, so a prompt the agent changed is
// confirmed, not reported as not taken.
func TestChangedRecordConfirmsPendingPrompt(t *testing.T) {
	t.Parallel()
	const id = "s_promptmatchconf"
	e, pane := newRecordEngine(t, id)
	s, err := e.session(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.pendPhoneLocked("phone-1", "make:\n\tgcc -o a a.c", nil)
	s.mu.Unlock()
	pane.record(id, "make:\n    gcc -o a a.c")
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.matchedLocked("phone-1")
	})
}

// Texts the agents would record differently are not the phone's prompt:
// indentation depth, spacing inside a line, other words, a path.
func TestRecordOfOtherTextIsNotPaired(t *testing.T) {
	t.Parallel()
	for i, c := range []struct{ name, sent, other string }{
		{"python depth", "if a:\n    if b:\n        c()\n    d()", "if a:\n    if b:\n        c()\n        d()"},
		{"yaml depth", "x:\n  - a\n  - b", "x:\n  - a\n    - b"},
		{"quoted spacing", "echo 'a  b'", "echo 'a b'"},
		{"line end spacing", "one  \ntwo", "one\ntwo"},
		{"other words", "all:\n\tgo build", "all:\n    go test"},
		{"file path", "open internal/harness/engine/phone.go", "open internal/harness/engine/phone_test.go"},
		{"prose", "Please rename task-management-service to tasks.", "Please rename task-management-service to jobs."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			id := "s_promptmatchneg" + string(rune('a'+i))
			e, pane := newRecordEngine(t, id)
			sendNow(t, e, id, c.sent)
			pane.record(id, c.other)
			waitUntil(t, func() bool { _, ok := e.log.Get(id, "agent-1"); return ok })
			phone, desk := 0, 0
			for _, it := range allItems(e, id) {
				if it.Kind == harness.KindUser {
					if it.User.Source == "phone" {
						phone++
					} else {
						desk++
					}
				}
			}
			if phone != 1 || desk != 1 {
				t.Fatalf("phone %d, desk %d", phone, desk)
			}
		})
	}
}

// Two phone prompts that differ only in spacing stay two prompts: each
// record takes the note with its own words first. Prompts that are the same
// text for the agent (a tab and four spaces) cross, and both still show once.
func TestPromptsDifferingInSpacingBothShow(t *testing.T) {
	t.Parallel()
	for i, c := range []struct{ name, a, b string }{
		{"inside a line", "echo 'a  b'", "echo 'a b'"},
		{"tab and four spaces", "a\tb", "a    b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			id := "s_promptmatchspace" + string(rune('a'+i))
			e, pane := newRecordEngine(t, id)
			a := sendNow(t, e, id, c.a)
			b := sendNow(t, e, id, c.b)
			pane.record(id, c.b)
			pane.record(id, c.a)
			waitUntil(t, func() bool { return pane.hasRenamed(id, "agent-1") && pane.hasRenamed(id, "agent-2") })
			n := 0
			for _, it := range allItems(e, id) {
				if it.Kind == harness.KindUser {
					n++
					if it.User.Source != "phone" || (it.ID != a.Item.ID && it.ID != b.Item.ID) {
						t.Fatalf("item %+v", it)
					}
				}
			}
			if n != 2 {
				t.Fatalf("%d prompts", n)
			}
			if i == 0 {
				for _, it := range allItems(e, id) {
					if it.Kind == harness.KindUser && (it.ID == a.Item.ID) != (it.User.Text == c.a) {
						t.Fatalf("exact words not paired first: %+v", it.User)
					}
				}
			}
		})
	}
}

// A prompt of tabs near the item limit pairs: both sides are cut at the
// limit after the agent's changes, not before.
func TestLongPromptWithTabsPairs(t *testing.T) {
	// Serial: it is the package's heaviest CPU user (redaction of a prompt at the
	// item limit), and its 30 s waits must not compete with parallel tests.
	const id = "s_promptmatchlong"
	e, pane := newRecordEngine(t, id)
	sent := strings.Repeat("\tab\n", 17000)
	recorded := strings.Repeat("    ab\n", 17000)
	if len(sent) <= harness.MaxItemText {
		t.Fatal("prompt too short")
	}
	r := sendNow(t, e, id, sent)
	pane.record(id, recorded)
	waitUntil(t, func() bool { return pane.hasRenamed(id, "agent-1") })
	for _, it := range allItems(e, id) {
		if it.Kind == harness.KindUser && it.ID != r.Item.ID {
			t.Fatalf("a second prompt %q", it.ID)
		}
	}
}

// A phone prompt whose record never came is forgotten after phoneWindow:
// the same words typed at the desk much later are the desk's.
func TestOldPhoneNoteDoesNotClaimDeskPrompt(t *testing.T) {
	t.Parallel()
	const id = "s_promptmatchold"
	var skew atomic.Int64
	e, pane := newRecordEngineAt(t, id, func() time.Time { return time.Now().Add(time.Duration(skew.Load())) })
	sendNow(t, e, id, "run the tests")
	skew.Store(int64(phoneWindow + time.Second))
	pane.record(id, "run the tests")
	waitUntil(t, func() bool { _, ok := e.log.Get(id, "agent-1"); return ok })
	for _, it := range allItems(e, id) {
		if it.ID == "agent-1" && it.User.Source == "phone" {
			t.Fatalf("a desk prompt took an old note: %+v", it)
		}
	}
}
