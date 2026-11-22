package apifed

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// A prompt sent through the agent's input routes counts as sent when the
// agent's record of it arrives (engine/send.go awaitRecord). These cells
// fix the order of events: the record comes late, or while the helper
// reads a conversation's past and holds the stream's records back. The
// prompt the agent took is reported sent, shown once and as the phone's.

// sendConfirmed sends text from the phone, which must be reported sent,
// and checks it is shown once, as the phone's, in session want.
func (s *apiSession) sendConfirmed(t *testing.T, text, want string) {
	t.Helper()
	if _, err := s.r.Send(text, harness.SendNow); err != nil {
		t.Fatalf("send %q: %v (the agent took it: %v)", text, err, s.prompts())
	}
	st := s.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return len(promptsWith(st, text)) > 0 })
	if got := promptsWith(st, text); len(got) != 1 || got[0].User.Source != "phone" {
		t.Errorf("%q is shown as %+v, want once, from the phone", text, got)
	}
	got := s.prompts()
	if len(got) == 0 || got[len(got)-1] != [2]string{want, text} {
		t.Errorf("the agent took %v, want %q last, in %s", got, text, want)
	}
}

// promptsWith lists the chat's prompts with text.
func promptsWith(st enginetest.State, text string) []harness.Item {
	return support.Items(st, func(it harness.Item) bool { return it.User != nil && it.User.Text == text })
}

// apiLateRecord: the agent records the prompt well after the submit
// route answered (a loaded machine), within the wait.
func apiLateRecord(t *testing.T, agent string) {
	s := apiStart(t, agent, 65, nil, sessiongen.Turn{Say: 20})
	support.SettleUntil(s.r, 1)
	s.r.Term.OnSubmit = func(text string) {
		time.Sleep(600 * time.Millisecond)
		s.take(text, false)
	}
	s.sendConfirmed(t, "Recorded late", s.p.Session())
}

// apiRecordDuringHistory: the phone resumes an earlier conversation, and a
// prompt sent while the helper still reads its past is recorded by the
// agent at once; the stream's record is held until the read ends, which
// takes longer than the wait for the record.
func apiRecordDuringHistory(t *testing.T, agent string) {
	s := apiStart(t, agent, 67, nil, sessiongen.Turn{Say: 20}, sessiongen.Turn{Say: 20})
	support.SettleUntil(s.r, 2)
	first := s.p.Session()
	s.add(t, sessiongen.Turn{New: true, Say: 20})
	support.SettleUntil(s.r, 3)
	s.answerPrompts(t)
	before := s.r.Read().Epoch
	s.api.SlowHistory(3 * time.Second)
	if res, err := s.r.Act("resume", "", map[string]any{"id": first}); err != nil || !confirmedAct(res) {
		t.Fatalf("resume: %+v %v", res, err)
	}
	s.waitPost(t, "/tui/select-session")
	s.mu.Lock()
	s.p.Select(first)
	s.mu.Unlock()
	s.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return st.Epoch != before })
	reads := len(s.api.HistoryReads())
	s.sendConfirmed(t, "While the past is read", first)
	if len(s.api.HistoryReads()) == reads {
		t.Error("the past was read before the prompt was sent: the order this cell fixes did not happen")
	}
}
