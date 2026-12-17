package standin

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

func lineCount(s string) int { return len(strings.Split(strings.TrimRight(s, "\n"), "\n")) }

// The story reads like a coding agent's answer about a small change, with
// the parts the app has to lay out: a list, a code block, a table.
func TestStoryContentHasTheShapeTheChatMustShow(t *testing.T) {
	st := storyContent(24 * time.Second)
	if st.Total != 24*time.Second {
		t.Errorf("total = %v", st.Total)
	}
	if n := len(strings.Fields(st.Reply)); n < 250 || n > 350 {
		t.Errorf("reply is %d words, want 250 to 350", n)
	}
	if n := len(strings.Fields(st.Reasoning)); n < 30 || n > 90 {
		t.Errorf("reasoning is %d words", n)
	}
	if len(st.Tools) != 3 || st.Tools[0].Kind != "read" || st.Tools[1].Kind != "shell" || st.Tools[2].Kind != "edit" {
		t.Fatalf("tools = %+v", st.Tools)
	}
	if n := lineCount(st.Tools[0].Output); n < 30 || n > 40 {
		t.Errorf("the file read shows %d lines, want 30 to 40", n)
	}
	if n := lineCount(st.Tools[1].Output); n < 10 || n > 14 {
		t.Errorf("the test run shows %d lines, want about a dozen", n)
	}
	if d := st.Tools[2].Output; !strings.Contains(d, "@@") || !strings.Contains(d, "\n-") || !strings.Contains(d, "\n+") || lineCount(d) > 30 {
		t.Errorf("the edit is not a small diff:\n%s", d)
	}
	for _, tl := range st.Tools {
		if tl.Path == "" && tl.Command == "" {
			t.Errorf("tool %s has neither a path nor a command", tl.Kind)
		}
	}

	paras := strings.Split(st.Reply, "\n\n")
	var bullets, fenceLines, tableRows int
	fences := 0
	inFence := false
	for _, l := range strings.Split(st.Reply, "\n") {
		switch {
		case strings.HasPrefix(l, "```"):
			inFence = !inFence
			if inFence {
				fences++
			}
		case inFence:
			fenceLines++
		case strings.HasPrefix(l, "- "):
			bullets++
		case strings.HasPrefix(l, "|"):
			tableRows++
			if c := strings.Count(l, "|"); c != 4 {
				t.Errorf("table row %q has %d bars, want 4 (three columns)", l, c)
			}
		}
	}
	if inFence || fences != 1 {
		t.Errorf("want exactly one closed code fence, got %d", fences)
	}
	if fenceLines < 12 || fenceLines > 15 {
		t.Errorf("code block has %d lines, want 12 to 15", fenceLines)
	}
	if bullets != 4 {
		t.Errorf("%d bullets, want 4", bullets)
	}
	if tableRows != 6 { // header, rule and four rows
		t.Errorf("table has %d lines, want a header, a rule and four rows", tableRows)
	}
	if len(paras) < 5 || strings.HasPrefix(paras[0], "-") || strings.HasPrefix(paras[1], "-") {
		t.Errorf("want two paragraphs before the list; got %d blocks", len(paras))
	}
	last := paras[len(paras)-1]
	if strings.HasPrefix(last, "|") || strings.HasPrefix(last, "-") || strings.HasPrefix(last, "```") {
		t.Errorf("the reply must end on a paragraph: %q", last)
	}
}

// The text is public: plain ASCII, no emoji, no names or brands.
func TestStoryContentIsPlainPublicText(t *testing.T) {
	st := storyContent(time.Second)
	all := st.Reasoning + st.Reply
	for _, tl := range st.Tools {
		all += tl.Path + tl.Command + tl.Output + tl.Old + tl.New
	}
	if bad := regexp.MustCompile(`[^\x09\x0a\x20-\x7e]`).FindString(all); bad != "" {
		t.Errorf("non-ASCII character %q", bad)
	}
	for _, w := range []string{"Claude", "OpenAI", "Anthropic", "!", "seamless", "robust"} {
		if strings.Contains(all, w) {
			t.Errorf("contains %q", w)
		}
	}
}

func TestSeedTurnsAreFinishedShortAndInOrder(t *testing.T) {
	turns := seedContent(40)
	if len(turns) != 40 {
		t.Fatalf("%d turns", len(turns))
	}
	seen := map[string]bool{}
	tools := 0
	for i, s := range turns {
		if s.Prompt == "" || seen[s.Prompt] {
			t.Errorf("turn %d: prompt %q is empty or repeats", i, s.Prompt)
		}
		seen[s.Prompt] = true
		if n := lineCount(s.Reply); n < 2 || n > 6 {
			t.Errorf("turn %d: reply of %d lines", i, n)
		}
		if s.Tool != nil {
			tools++
		}
		if strings.Contains(s.Prompt+s.Reply, "!") {
			t.Errorf("turn %d has an exclamation mark", i)
		}
	}
	if tools < 2 || tools > 10 {
		t.Errorf("%d turns with a tool step, want a few", tools)
	}
	if again := seedContent(40); again[7].Prompt != turns[7].Prompt {
		t.Error("the seed is not repeatable")
	}
	if first := seedContent(3); first[2].Prompt != turns[2].Prompt {
		t.Error("a shorter seed is not the start of a longer one")
	}
}

// The turns a request brings are the ones written; a bare number still
// gets the stock turns.
func TestSeedTurnsPreferTheStory(t *testing.T) {
	got := seedTurns(ctl.Seed{Turns: 1, Story: []ctl.Turn{{Prompt: "p", Reply: "r", Tool: &ctl.Tool{Kind: "read", Path: "a.go", Output: "x"}}}})
	if len(got) != 1 || got[0].Prompt != "p" || got[0].Reply != "r" || got[0].Tool == nil || got[0].Tool.Path != "a.go" || got[0].Tool.Output != "x" {
		t.Errorf("turns %+v", got)
	}
	if got := seedTurns(ctl.Seed{Turns: 3}); len(got) != 3 || got[0].Prompt != SeedPrompts(1)[0] {
		t.Errorf("stock turns %+v", got)
	}
}
