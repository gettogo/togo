package approval

import "testing"

func TestQuestionRouteMatchesTheActualAskWithoutTakingIt(t *testing.T) {
	st := New(Config{})
	// Different original prompts can display the same redaction. The
	// hook receives its answers by position and names them by originals.
	shown := []string{"Where?", "Where?"}
	w := &questionWait{session: "s", tool: "ask", asked: shown, prompts: []string{"First?", "Second?"}, ch: make(chan []string, 1)}
	st.questions[1] = w
	if st.QuestionWaitingFor("s", "ask", w.prompts) || st.QuestionWaitingFor("other", "ask", shown) ||
		st.QuestionWaitingFor("s", "other", shown) {
		t.Fatal("the displayed wording, target and session must all match")
	}
	for _, tool := range []string{"", Untied} {
		w.tool = tool
		if st.QuestionWaitingFor("s", tool, shown) || st.QuestionWaitingFor("s", "ask", shown) {
			t.Fatal("a hook with no binding is not a workspace route")
		}
	}
	w.tool = "ask"
	st.questions[2] = &questionWait{session: "s", tool: "ask", asked: shown, prompts: []string{"Third?", "Fourth?"}}
	if st.QuestionWaitingFor("s", "ask", shown) {
		t.Fatal("two hooks for one displayed ask are ambiguous")
	}
	delete(st.questions, 2)
	if !st.QuestionWaitingFor("s", "ask", shown) || !st.QuestionWaitingFor("s", "ask", shown) || len(w.ch) != 0 {
		t.Fatal("checking a bound hook must not consume or answer it")
	}
	w.prompts = []string{"Same?", "Same?"}
	assertUnavailable := func() {
		t.Helper()
		if st.QuestionWaitingFor("s", "ask", shown) {
			t.Fatal("unavailable hook offered")
		}
		if waiting, _, other := st.AnswerQuestionFor("s", "ask", shown, []string{"a", "b"}, true); waiting || !other || len(w.ch) != 0 {
			t.Fatal("handoff disagrees with route check")
		}
	}
	assertUnavailable()
	w.prompts = []string{"First?", "Second?"}
	cancelled := make(chan struct{})
	close(cancelled)
	w.done = cancelled
	assertUnavailable()
}
