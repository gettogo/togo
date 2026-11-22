package apifed

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// OpenCode 1.x and Kilo Code announce neither a /new nor a conversation
// picked in their terminal: the stream says nothing until a prompt is
// recorded there. A prompt from the phone in that gap must reach the
// conversation the terminal shows, so it is typed into the terminal rather
// than posted to the session id the helper last saw.

// atTheDesk is a session whose terminal the test moves without telling the
// helper (the agent sends no event for it). The agent's own turn for a
// prompt it takes is written into the conversation the terminal shows.
type atTheDesk struct {
	*apiSession
	fresh bool // the terminal shows a conversation not made yet (/new)
}

func deskStart(t *testing.T, agent string, seed int64, turns ...sessiongen.Turn) *atTheDesk {
	t.Helper()
	s := &atTheDesk{apiSession: apiStart(t, agent, seed, nil, turns...)}
	s.r.Term.OnSubmit = func(text string) {
		s.mu.Lock()
		fresh := s.fresh
		s.fresh = false
		s.mu.Unlock()
		s.take(text, fresh)
	}
	return s
}

// sendAndAnswer sends a prompt from the phone and waits for the agent's
// answer to it in the chat. It returns the sent item and the chat.
func (s *atTheDesk) sendAndAnswer(t *testing.T, text string) (harness.Item, enginetest.State) {
	t.Helper()
	res, err := s.r.Send(text, harness.SendNow)
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	support.Eventually(t, support.DriveLimit, "the agent to take "+text, func() bool { return slices.Contains(s.r.Term.Submitted(), text) })
	st := support.WaitFor(t, s.r, "the phone's prompt "+text+" answered", func(st enginetest.State) bool {
		return shown(text)(st) && !st.Mission.Summary.Working && s.conversation() == s.p.Session()
	})
	return res.Item, st
}

// conversation is the conversation the engine has named for the chat.
func (s *atTheDesk) conversation() string {
	b, _ := os.ReadFile(filepath.Join(s.r.TogoHome, "run", "harness", s.r.ID+".conversation"))
	return strings.TrimSpace(string(b))
}

// notPosted fails when a prompt was posted to a session id: nothing tells
// which conversation the terminal shows, so the post may go to another.
func (s *atTheDesk) notPosted(t *testing.T) {
	t.Helper()
	// Even where the post would reach the right session, the helper cannot
	// know that: a prompt is never posted.
	if got := s.posted(); len(got) > 0 {
		t.Errorf("a prompt was posted to a session id (the terminal shows %s): %q", s.p.Session(), got)
	}
}

// onceFromThePhone checks the chat holds text once, as the phone's.
func onceFromThePhone(t *testing.T, st enginetest.State, text string) {
	t.Helper()
	var n int
	for _, it := range support.UserPrompts(st) {
		if it.User.Text == text {
			n++
			if it.User.Source != "phone" {
				t.Errorf("%q has source %q, want phone", text, it.User.Source)
			}
		}
	}
	if n != 1 {
		t.Errorf("%q shown %d times in %q, want once", text, n, textsOf(st))
	}
}

func eachDeskAgent(t *testing.T, run func(t *testing.T, agent string)) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			run(t, agent)
		})
	}
}

// /new at the desk, then a prompt from the phone before anything is typed
// there: the prompt goes to the new conversation, which the chat moves to.
func TestOpenCodeKiloPromptAfterNewAtTheDesk(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "opencode/lifecycle/new_conversation", "kilo/lifecycle/new_conversation")
	eachDeskAgent(t, func(t *testing.T, agent string) {
		s := deskStart(t, agent, 81, sessiongen.Turn{Say: 20, Tools: 1}, sessiongen.Turn{Say: 20})
		support.SettleUntil(s.r, 2)
		first := s.p.Session()
		s.mu.Lock()
		s.fresh = true
		s.mu.Unlock()
		const text = "Sent after new at the desk"
		item, st := s.sendAndAnswer(t, text)
		s.notPosted(t)
		if s.p.Session() == first {
			t.Fatal("the agent did not start a new conversation")
		}
		if item.User == nil || item.User.Source != "phone" {
			t.Errorf("the sent item is %+v", item)
		}
		onceFromThePhone(t, st, text)
		if got := textsOf(st); !slices.Equal(got, []string{text}) {
			t.Errorf("the chat after /new shows %q, want only the new conversation's prompt", got)
		}
	})
}

// A conversation picked at the desk (an older one), then a prompt from the
// phone: it goes to the one the terminal shows.
func TestOpenCodeKiloPromptAfterPickingAnotherAtTheDesk(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "opencode/lifecycle/resume", "kilo/lifecycle/resume")
	eachDeskAgent(t, func(t *testing.T, agent string) {
		s := deskStart(t, agent, 82, sessiongen.Turn{Say: 20, Tools: 1}, sessiongen.Turn{Say: 20})
		support.SettleUntil(s.r, 2)
		first := s.p.Session()
		s.add(t, sessiongen.Turn{New: true, Say: 20})
		second := s.p.Session()
		support.SettleUntil(s.r, 3)
		if second == first {
			t.Fatal("no second conversation")
		}
		// The terminal's session list: no event says which one it shows.
		s.mu.Lock()
		s.p.Select(first)
		s.mu.Unlock()
		const text = "Sent after picking the older one"
		_, st := s.sendAndAnswer(t, text)
		s.notPosted(t)
		onceFromThePhone(t, st, text)
		if got := textsOf(st); len(got) != 3 || got[2] != text {
			t.Errorf("the chat shows %q, want the first conversation's past and then the prompt", got)
		}
	})
}

// No switch at the desk: a prompt from the phone lands in the conversation
// the chat shows, once, as the phone's, and starts its turn.
func TestOpenCodeKiloPromptWithoutASwitchStaysInTheConversation(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "opencode/capability/send.queue", "kilo/capability/send.queue")
	eachDeskAgent(t, func(t *testing.T, agent string) {
		s := deskStart(t, agent, 83, sessiongen.Turn{Say: 20, Tools: 1}, sessiongen.Turn{Say: 20})
		support.SettleUntil(s.r, 2)
		first := s.p.Session()
		const text = "Sent with no switch"
		_, st := s.sendAndAnswer(t, text)
		s.notPosted(t)
		onceFromThePhone(t, st, text)
		if s.p.Session() != first || len(textsOf(st)) != 3 {
			t.Errorf("session %s (was %s), chat %q", s.p.Session(), first, textsOf(st))
		}
	})
}

// Text typed at the desk and not submitted: append-prompt adds to it, so
// the agent records the two joined, which is not the phone's prompt. The
// send is reported failed and the phone's text is not shown as its own;
// the joined prompt is the agent's record, shown as it recorded it. The
// helper does not clear the box (that would erase the desk's text).
func TestOpenCodeKiloHalfTypedDeskText(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "opencode/capability/send.api", "kilo/capability/send.api")
	eachDeskAgent(t, func(t *testing.T, agent string) {
		s := deskStart(t, agent, 84, sessiongen.Turn{Say: 20})
		support.SettleUntil(s.r, 1)
		s.api.TypeAtDesk("fix the")
		if _, err := s.r.Send("PHONE", harness.SendNow); err == nil {
			t.Fatal("a prompt joined to text typed at the desk was reported as sent")
		}
		st := support.WaitFor(t, s.r, "the joined prompt the agent recorded", shown("fix thePHONE"))
		for _, it := range support.UserPrompts(st) {
			if it.User.Text == "fix thePHONE" && it.User.Source == "phone" {
				t.Errorf("the joined prompt is shown as the phone's: %+v", it.User)
			}
			if it.User.Text == "PHONE" {
				t.Errorf("the phone's own text is shown as sent: %+v", it.User)
			}
		}
		for _, c := range s.api.Posts() {
			if strings.HasSuffix(c.Path, "/tui/clear-prompt") {
				t.Error("the helper cleared the prompt box, erasing what the desk typed")
			}
		}
		s.notPosted(t)
	})
}
