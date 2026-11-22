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
	_, err := s.r.Send(text, harness.SendNow)
	s.confirmed(t, err, text, want)
}

// confirmed checks a send of text that returned err was reported sent and
// is shown once, as the phone's, in session want.
func (s *apiSession) confirmed(t *testing.T, err error, text, want string) {
	t.Helper()
	if err != nil {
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

// resumeHeld makes the phone resume the conversation first, with the
// agent's answer to the helper's read of its past held until released.
func (s *apiSession) resumeHeld(t *testing.T, first string) {
	t.Helper()
	before := s.r.Read().Epoch
	s.api.HoldHistoryFirm()
	if res, err := s.r.Act("resume", "", map[string]any{"id": first}); err != nil || !confirmedAct(res) {
		t.Fatalf("resume: %+v %v", res, err)
	}
	s.waitPost(t, "/tui/select-session")
	s.mu.Lock()
	s.p.Select(first)
	s.mu.Unlock()
	s.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return st.Epoch != before })
}

// heldReadFor is how long the read of the past is held after the send
// began: past the 2 s the rig's wait for the record lasts (engine
// confirmFloor), well before the 4 s cap of a wait through a read.
const heldReadFor = 2500 * time.Millisecond

// sendDuringRead sends text from the phone while the read of the past is
// held, and releases the read once the send has waited heldReadFor or
// returned. It reports what the send returned.
// The read must have been asked for and held while the prompt was sent.
func (s *apiSession) sendDuringRead(t *testing.T, text string) error {
	t.Helper()
	reads := len(s.api.HistoryReads())
	done := make(chan error, 1)
	go func() {
		_, err := s.r.Send(text, harness.SendNow)
		done <- err
	}()
	var err error
	select {
	case err = <-done:
		s.api.ReleaseHistory()
	case <-time.After(heldReadFor):
		s.api.ReleaseHistory()
		err = <-done
	}
	// The held answer goes only once released: one coming now shows the
	// read was on while the prompt was sent.
	for deadline := time.Now().Add(5 * time.Second); len(s.api.HistoryReads()) == reads; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("no read of the past was held during the send: the order this cell fixes did not happen")
			break
		}
	}
	return err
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
	s.resumeHeld(t, first)
	err := s.sendDuringRead(t, "While the past is read")
	s.confirmed(t, err, "While the past is read", first)
}

// apiPastNotTaken: the resumed conversation's past holds the same words,
// typed earlier at the desk, as a phone prompt a dialog in the terminal
// swallowed. The past read during the send is not the agent's record of
// the prompt: the send is reported not taken, and the chat shows the
// desk's prompt only.
func apiPastNotTaken(t *testing.T, agent string) {
	began := time.Now()
	s := apiStart(t, agent, 69, nil, sessiongen.Turn{Prompt: "Yes", Say: 20}, sessiongen.Turn{Say: 20})
	support.SettleUntil(s.r, 2)
	first := s.p.Session()
	s.add(t, sessiongen.Turn{New: true, Say: 20})
	support.SettleUntil(s.r, 3)
	s.answerPrompts(t)
	s.api.OpenDialog(true)
	s.resumeHeld(t, first)
	// The desk's "Yes" is older than the send by more than the second an
	// agent's stamp may lag (engine stampSlack).
	time.Sleep(time.Until(began.Add(1500 * time.Millisecond)))
	if err := s.sendDuringRead(t, "Yes"); err == nil {
		t.Error("a prompt the agent never took was confirmed by the same words in the past")
	}
	st := s.r.Settle(time.Second)
	for _, it := range promptsWith(st, "Yes") {
		if it.User.Source == "phone" {
			t.Errorf("the desk's prompt is shown as the phone's: %+v", it)
		}
	}
	if got := s.prompts(); len(got) != 0 {
		t.Errorf("the agent took %v behind a dialog", got)
	}
}

// apiCapDuringRead: a prompt a dialog swallowed is sent while the read of
// the past is held longer than any wait. The send is reported not taken
// at the cap of a wait through a read (4 s in the rig; 25 s at full
// scale, under the app's 30 s), not when the read ends.
func apiCapDuringRead(t *testing.T, agent string) {
	s := apiStart(t, agent, 71, nil, sessiongen.Turn{Say: 20}, sessiongen.Turn{Say: 20})
	support.SettleUntil(s.r, 2)
	first := s.p.Session()
	s.add(t, sessiongen.Turn{New: true, Say: 20})
	support.SettleUntil(s.r, 3)
	s.answerPrompts(t)
	s.api.OpenDialog(true)
	s.resumeHeld(t, first)
	defer s.api.ReleaseHistory()
	done := make(chan error, 1)
	go func() {
		_, err := s.r.Send("Behind a dialog", harness.SendNow)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a prompt the agent never took was reported sent")
		}
	case <-time.After(8 * time.Second):
		t.Error("the send still waits 8 s on: the wait through a read has no cap")
		s.api.ReleaseHistory()
		<-done
	}
}
