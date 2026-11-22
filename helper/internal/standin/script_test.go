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
		// Not a directive: no count, a count out of range, or lower case.
		{"SLOW", Directive{Kind: KindEcho, Reply: "Echo: SLOW"}},
		{"SLOW fast", Directive{Kind: KindEcho, Reply: "Echo: SLOW fast"}},
		{"SLOW 100000", Directive{Kind: KindEcho, Reply: "Echo: SLOW 100000"}},
		{"print 3", Directive{Kind: KindEcho, Reply: "Echo: print 3"}},
		{"PRINT -1", Directive{Kind: KindEcho, Reply: "Echo: PRINT -1"}},
		// Directives of later steps are plain text until they exist.
		{"ASK colour?", Directive{Kind: KindEcho, Reply: "Echo: ASK colour?"}},
		{"RUN: touch x", Directive{Kind: KindEcho, Reply: "Echo: RUN: touch x"}},
		{"  spaced  ", Directive{Kind: KindEcho, Reply: "Echo: spaced"}},
	}
	for _, c := range cases {
		if got := ParsePrompt(c.in); got != c.want {
			t.Errorf("ParsePrompt(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}
