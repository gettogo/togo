package engine

import (
	"testing"
	"time"
)

// A prompt on its way when the chat starts over is kept for the agent's
// record of it in the new conversation, once, and so is one sent a moment
// ago whose record has not come (the agent's first event of a conversation
// can arrive after typing returned); a prompt already recorded, one sent
// long ago and one noted after the start-over are not.
func TestStartOverCarriesOnlyPromptsStillOnTheirWay(t *testing.T) {
	t.Parallel()
	const id = "s_phonemoved1"
	e, _ := newRecordEngine(t, id)
	s := sessOf(e, id)
	pending := s.pendPhone("on its way", nil)
	recorded := s.pendPhone("recorded", nil)
	settled := s.pendPhone("settled", nil)
	old := s.pendPhone("settled long ago", nil)
	s.mu.Lock()
	for i := range s.phone {
		if s.phone[i].id == recorded {
			s.phone[i].matched = true
		}
	}
	s.settlePhoneLocked(settled, true)
	s.settlePhoneLocked(old, true)
	for i := range s.phone {
		if s.phone[i].id == old {
			s.phone[i].at = s.phone[i].at.Add(-movedWait - time.Second)
		}
	}
	s.startOverLocked("")
	var kept []string
	for _, p := range s.phone {
		kept = append(kept, p.id)
		if !p.moved {
			t.Errorf("note %s is carried but not marked moved", p.id)
		}
	}
	// A second start-over drops it: a prompt is carried across one move.
	s.startOverLocked("")
	left := len(s.phone)
	s.mu.Unlock()
	if len(kept) != 2 || kept[0] != pending || kept[1] != settled {
		t.Errorf("carried %v, want %s and %s", kept, pending, settled)
	}
	if left != 0 {
		t.Errorf("%d notes survived a second start-over", left)
	}
}

// Across a start-over, the agent's record is the phone's only when it was
// made after the send began; the same words typed earlier at the desk are
// the desk's, and a record with no time is not taken.
func TestMovedPromptMatchesOnlyARecordMadeAfterTheSendBegan(t *testing.T) {
	t.Parallel()
	const id = "s_phonemoved2"
	e, _ := newRecordEngine(t, id)
	s := sessOf(e, id)
	note := s.pendPhone("carry on", nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startOverLocked("")
	began := s.phone[0].began
	if _, ok := s.matchPhoneLocked("deskrec", "carry on", "carry on", began.Add(-time.Minute)); ok {
		t.Error("a record from before the send began was taken for it")
	}
	if _, ok := s.matchPhoneLocked("deskrec", "carry on", "carry on", time.Time{}); ok {
		t.Error("a record with no time was taken for it")
	}
	if _, ok := s.matchPhoneLocked("deskrec", "carry on", "carry on", began.Add(-2*time.Second)); ok {
		t.Error("a record from two seconds before the send began was taken for it")
	}
	if _, ok := s.matchPhoneLocked("deskrec", "something else", "something else", began.Add(time.Second)); ok {
		t.Error("another prompt's record was taken for it")
	}
	// An agent that stamps to the whole second: the record's time can be
	// just before the send began.
	p, ok := s.matchPhoneLocked("agentrec", "carry on", "carry on", began.Add(-500*time.Millisecond))
	if !ok || p.id != note {
		t.Fatalf("the record made after the send began was not matched: %+v %v", p, ok)
	}
	if !s.matchedLocked(note) {
		t.Error("the note is not marked matched")
	}
	// Matched once: the sender settles it, and the same words after that are
	// not the phone's.
	if recorded := s.settlePhoneLocked(note, true); !recorded {
		t.Error("settling does not report the record")
	}
	if _, ok := s.matchPhoneLocked("later", "carry on", "carry on", began.Add(2*time.Second)); ok {
		t.Error("a second record claimed the settled send")
	}
}
