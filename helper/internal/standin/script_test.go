package standin

import "testing"

func TestParsePrompt(t *testing.T) {
	cases := []struct {
		in   string
		want Directive
	}{
		{"hello there", Directive{Kind: KindEcho, Reply: "Echo: hello there"}},
		{"ECHO hello there", Directive{Kind: KindEcho, Reply: "Echo: hello there"}},
		{"ECHO", Directive{Kind: KindEcho, Reply: "Echo: ECHO"}},
		{"SLOW 3", Directive{Kind: KindSlow, N: 3, Reply: "Echo: SLOW 3"}},
		{"SLOW 2 take your time", Directive{Kind: KindSlow, N: 2, Reply: "Echo: SLOW 2 take your time"}},
		{"PRINT 40", Directive{Kind: KindPrint, N: 40, Reply: "Printed 40 lines"}},
		{"EXIT", Directive{Kind: KindExit}},
		{"  EXIT  ", Directive{Kind: KindExit}},
		// Not a directive: no count, a count out of range, or lower case.
		{"SLOW", Directive{Kind: KindEcho, Reply: "Echo: SLOW"}},
		{"SLOW fast", Directive{Kind: KindEcho, Reply: "Echo: SLOW fast"}},
		{"SLOW 100000", Directive{Kind: KindEcho, Reply: "Echo: SLOW 100000"}},
		{"print 3", Directive{Kind: KindEcho, Reply: "Echo: print 3"}},
		{"PRINT -1", Directive{Kind: KindEcho, Reply: "Echo: PRINT -1"}},
		// An approval and a question. The reply here is the agent's fallback
		// when nothing answers (omp has neither): an echo.
		{"ASK Which color?", Directive{Kind: KindAsk, Arg: "Which color?", Reply: "Echo: ASK Which color?"}},
		{"RUN: ls -la", Directive{Kind: KindRun, Arg: "ls -la", Reply: "Echo: RUN: ls -la"}},
		{"RUN:  ls  ", Directive{Kind: KindRun, Arg: "ls", Reply: "Echo: RUN:  ls"}},
		{"ASK", Directive{Kind: KindEcho, Reply: "Echo: ASK"}},
		{"RUN:", Directive{Kind: KindEcho, Reply: "Echo: RUN:"}},
		{"RUN ls", Directive{Kind: KindEcho, Reply: "Echo: RUN ls"}},
		{"EXIT now", Directive{Kind: KindEcho, Reply: "Echo: EXIT now"}},
		{"exit", Directive{Kind: KindEcho, Reply: "Echo: exit"}},
		{"ask later", Directive{Kind: KindEcho, Reply: "Echo: ask later"}},
		{"  spaced  ", Directive{Kind: KindEcho, Reply: "Echo: spaced"}},
		// A long turn: STORY alone takes the default, a number sets the
		// seconds (5 to 120).
		{"STORY", Directive{Kind: KindStory, N: 24}},
		{"STORY\nExplain the retry change.", Directive{Kind: KindStory, N: 24}},
		{"STORY 12\r\nExplain the retry change.", Directive{Kind: KindStory, N: 12}},
		{"STORY 40", Directive{Kind: KindStory, N: 40}},
		{"STORY 5 for the demo", Directive{Kind: KindStory, N: 5}},
		{"STORY 120", Directive{Kind: KindStory, N: 120}},
		{"STORY 4", Directive{Kind: KindEcho, Reply: "Echo: STORY 4"}},
		{"STORY 121", Directive{Kind: KindEcho, Reply: "Echo: STORY 121"}},
		{"STORY soon", Directive{Kind: KindEcho, Reply: "Echo: STORY soon"}},
		{"story", Directive{Kind: KindEcho, Reply: "Echo: story"}},
	}
	for _, c := range cases {
		if got := ParsePrompt(c.in); got != c.want {
			t.Errorf("ParsePrompt(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}
