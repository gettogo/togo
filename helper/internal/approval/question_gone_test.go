package approval

import (
	"context"
	"testing"
	"time"
)

// The end of a start also ends the question a hook of it waits on: the
// hook gets no answer, and a later start's question is not answered by
// what was meant for the old one.
func TestSessionGoneEndsTheQuestionsOfTheOldHook(t *testing.T) {
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	const sid = "s_questgone1"
	got := make(chan bool, 1)
	go func() {
		_, ok := st.WaitQuestion(context.Background(), sid, []string{"Which one?"})
		got <- ok
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !st.QuestionWaiting(sid) {
		if time.Now().After(deadline) {
			t.Fatal("setup: the question never waited")
		}
		time.Sleep(5 * time.Millisecond)
	}
	st.SessionGone(context.Background(), sid)
	select {
	case ok := <-got:
		if ok {
			t.Fatal("the old hook got an answer")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the old hook still waits after its start ended")
	}
	if st.QuestionWaiting(sid) {
		t.Fatal("the question still waits")
	}
}
