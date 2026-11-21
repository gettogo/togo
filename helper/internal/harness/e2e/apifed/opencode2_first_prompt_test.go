package apifed

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// newConversationOnSubmit makes the agent take a submitted prompt into a
// conversation it starts for it (a /new typed at the desk makes the
// conversation with the next prompt), then holds the typing until the chat
// has started over on it. The send is still unsettled when the chat moves:
// the interleaving a slow machine produces by chance. record is what the
// agent writes as the first prompt of the new conversation.
func (s *oc2) newConversationOnSubmit(t *testing.T, record func(typed string) string) {
	t.Helper()
	s.r.Term.OnSubmit = func(typed string) {
		before := len(s.r.Sub.Notes())
		s.mu.Lock()
		support.Now(s.l)
		_ = s.l.Append(sessiongen.Turn{Prompt: record(typed), Say: 12, New: true})
		s.mu.Unlock()
		s.r.SettleUntil(support.DriveLimit, func(enginetest.State) bool {
			for _, n := range s.r.Sub.Notes()[before:] {
				if n.Kind == harness.NoteReset && n.Reason == "epoch" {
					return true
				}
			}
			return false
		})
	}
}

// A prompt from the phone that is the first one of the conversation the
// agent starts for it is sent, though the chat started over on that
// conversation before the send settled. It shows once, as the phone's.
func TestOpenCode2FirstPromptAfterNewIsSent(t *testing.T) {
	t.Parallel()
	s := oc2Start(t, 73, nil, sessiongen.Turn{Say: 30}, sessiongen.Turn{Say: 20})
	support.SettleUntil(s.r, 2)
	first := s.p.Session()
	const text = "First prompt after new"
	s.newConversationOnSubmit(t, func(typed string) string { return typed })
	res, err := s.r.Send(text, harness.SendNow)
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	if res.Item.User == nil || res.Item.User.Source != "phone" {
		t.Errorf("the sent item is %+v", res.Item)
	}
	st := support.WaitFor(t, s.r, "the prompt answered in the new conversation", func(st enginetest.State) bool {
		return shown(text)(st) && !st.Mission.Summary.Working && s.conversation() == s.p.Session()
	})
	if s.p.Session() == first {
		t.Fatal("the agent did not start a new conversation")
	}
	got := support.UserPrompts(st)
	if len(got) != 1 || got[0].User.Text != text || got[0].User.Source != "phone" {
		t.Errorf("want the prompt once, from the phone, got %+v", got)
	}
}

// A conversation the agent moved to that does not begin with the prompt
// leaves the send refused: it may not have arrived.
func TestOpenCode2SendRefusedWhenNewConversationLacksThePrompt(t *testing.T) {
	t.Parallel()
	s := oc2Start(t, 74, nil, sessiongen.Turn{Say: 30})
	support.SettleUntil(s.r, 1)
	s.newConversationOnSubmit(t, func(string) string { return "Something typed at the desk" })
	_, err := s.r.Send("The phone's prompt", harness.SendNow)
	if err == nil {
		t.Fatal("a send was accepted that the new conversation does not hold")
	}
	st := support.WaitFor(t, s.r, "the desk prompt in the new conversation", shown("Something typed at the desk"))
	if shown("The phone's prompt")(st) {
		t.Errorf("the chat shows the refused prompt: %q", textsOf(st))
	}
}
