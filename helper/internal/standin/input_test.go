package standin

import (
	"slices"
	"testing"
)

func feed(chunks ...string) (text string, events []Event) {
	var p Parser
	var e Editor
	for _, c := range chunks {
		for _, ev := range p.Feed([]byte(c)) {
			events = append(events, ev)
			e.Apply(ev)
		}
	}
	return e.Text(), events
}

func TestEditorKeys(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		text   string
		submit int
	}{
		{"typing", []string{"hello"}, "hello", 0},
		{"backspace", []string{"helo", "\x7f", "lo"}, "hello", 0},
		{"backspace on empty", []string{"\x7f\x7f"}, "", 0},
		{"unicode backspace", []string{"é", "ü", "\x7f"}, "é", 0},
		{"C-u clears", []string{"draft", "\x15"}, "", 0},
		{"End is not text", []string{"ab", "\x1b[F", "\x1bOF", "\x1b[4~", "c"}, "abc", 0},
		{"arrows and unknown CSI are not text", []string{"a", "\x1b[A", "\x1b[1;5C", "\x1b[3~", "b"}, "ab", 0},
		{"Escape alone then text", []string{"a", "\x1b", "b"}, "ab", 0},
		{"Enter submits", []string{"go", "\r"}, "go", 1},
		{"bracketed paste", []string{"\x1b[200~pasted text\x1b[201~"}, "pasted text", 0},
		{"paste split across reads", []string{"x\x1b[20", "0~par", "t one\x1b[2", "01~y"}, "xpart oney", 0},
		{"Line breaks in a paste are text", []string{"\x1b[200~a\r\nb\rc\nd\x1b[201~"}, "a\nb\nc\nd", 0},
		{"paste then Enter", []string{"\x1b[200~go\x1b[201~", "\r"}, "go", 1},
	}
	for _, c := range cases {
		text, events := feed(c.chunks...)
		if text != c.text {
			t.Errorf("%s: text = %q, want %q", c.name, text, c.text)
		}
		submits := 0
		for _, ev := range events {
			if ev.Kind == EvSubmit {
				submits++
			}
		}
		if submits != c.submit {
			t.Errorf("%s: %d submits, want %d", c.name, submits, c.submit)
		}
	}
}

func TestEditorTakeEmptiesTheLine(t *testing.T) {
	var e Editor
	for _, r := range "line" {
		e.Apply(Event{Kind: EvText, Text: string(r)})
	}
	if got := e.Take(); got != "line" || e.Text() != "" {
		t.Errorf("Take = %q, left %q", got, e.Text())
	}
}

func TestParserKeepsAnUnfinishedEscape(t *testing.T) {
	var p Parser
	if evs := p.Feed([]byte("\x1b[")); len(evs) != 0 {
		t.Errorf("an unfinished sequence produced %v", evs)
	}
	if evs := p.Feed([]byte("Fz")); !slices.Equal(kinds(evs), []EventKind{EvEnd, EvText}) {
		t.Errorf("after completing it: %v", evs)
	}
}

func kinds(evs []Event) []EventKind {
	var out []EventKind
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}
