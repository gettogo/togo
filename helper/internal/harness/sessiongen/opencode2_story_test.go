package sessiongen

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/opencode"
)

func testStory() Story {
	return Story{Total: 24 * time.Second,
		Reasoning: strings.Repeat("Think about the retry loop. ", 8),
		Tools: []StoryTool{
			{Kind: "read", Path: "internal/queue/worker.go", Output: "package queue\n\nfunc a() {}\n"},
			{Kind: "shell", Command: "go test ./...", Output: "ok  \texample.test/queue\t0.1s"},
			{Kind: "edit", Path: "internal/queue/worker.go", Old: "a\n", New: "b\n", Output: "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n"},
		},
		Reply: strings.Repeat("A sentence of the reply that goes on for a while. ", 20)}
}

// A fake clock: each look at it is 100 ms later, and each wait adds up.
type fakePace struct {
	now    time.Time
	waited time.Duration
	waits  []time.Duration
	stopAt int // stop at this wait, 0 never
}

func (f *fakePace) pace() Pace {
	return Pace{
		Now: func() time.Time { f.now = f.now.Add(100 * time.Millisecond); return f.now },
		Wait: func(d time.Duration) bool {
			f.waited += d
			f.waits = append(f.waits, d)
			return f.stopAt == 0 || len(f.waits) < f.stopAt
		}}
}

func storyHome(t *testing.T) (string, *OpenCode2, *Layout) {
	t.Helper()
	home := t.TempDir()
	p := &OpenCode2{}
	l, err := Write(home, p, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	return home, p, l
}

// The story's waits add up to its total, so a turn of 24 s takes 24 s.
func TestOpenCode2StoryTakesItsTotalTime(t *testing.T) {
	_, p, l := storyHome(t)
	f := &fakePace{now: time.Now()}
	if err := p.PlayStory(l, "STORY", testStory(), f.pace()); err != nil {
		t.Fatal(err)
	}
	if d := f.waited - 24*time.Second; d < -time.Millisecond || d > time.Millisecond {
		t.Errorf("waited %v in all, want 24s", f.waited)
	}
}

// Through the real mapper: reasoning, three tools seen running and then
// done, one assistant text that grows and ends whole, a turn that ends.
func TestOpenCode2StoryMapsToTheChatItems(t *testing.T) {
	home, p, l := storyHome(t)
	st := testStory()
	f := &fakePace{now: time.Now()}
	if err := p.PlayStory(l, "STORY", st, f.pace()); err != nil {
		t.Fatal(err)
	}
	m := opencode.NewEvents2(harness.Env{Cwd: filepath.Join(home, "w")})
	final := map[string]harness.Item{}
	toolStates := map[string][]string{}
	var textLens []int
	partials, order := 0, []string{}
	for _, r := range readRecords(t, l.Mains) {
		raw, _ := json.Marshal(r)
		its, _ := m.Map(harness.Record{Data: raw})
		for _, it := range its {
			if _, seen := final[it.ID]; !seen {
				order = append(order, it.ID)
			}
			final[it.ID] = it
			switch {
			case it.Tool != nil:
				toolStates[it.ID] = append(toolStates[it.ID], it.Tool.State)
			case it.Assistant != nil:
				textLens = append(textLens, len(it.Assistant.Text))
				if it.Assistant.Partial {
					partials++
				}
			}
		}
	}
	var tools []harness.Item
	var think, text *harness.Item
	for _, id := range order {
		it := final[id]
		switch {
		case it.Tool != nil:
			tools = append(tools, it)
		case it.Thinking != nil:
			think = &it
		case it.Assistant != nil:
			text = &it
		}
	}
	if think == nil || strings.TrimSpace(think.Thinking.Text) != strings.TrimSpace(st.Reasoning) {
		t.Errorf("reasoning = %+v", think)
	}
	if len(tools) != 3 {
		t.Fatalf("%d tool items", len(tools))
	}
	for i, want := range []string{"read", "shell", "edit"} {
		it := tools[i]
		states := toolStates[it.ID]
		if it.Tool.Name != want && !(want == "shell" && it.Tool.Name == "shell") {
			t.Errorf("tool %d is %s, want %s", i, it.Tool.Name, want)
		}
		if n := len(states); n < 2 || states[n-1] != harness.StateOK || states[0] != harness.StateRunning || strings.Count(strings.Join(states, ","), harness.StateOK) != 1 {
			t.Errorf("tool %s went through %v, want running, then ok once", it.Tool.Name, states)
		}
		if !strings.Contains(it.Tool.Output, strings.TrimSpace(strings.Split(st.Tools[i].Output, "\n")[0])) {
			t.Errorf("tool %s output = %q", it.Tool.Name, it.Tool.Output)
		}
	}
	if tools[0].Tool.Category != harness.ToolRead || tools[1].Tool.Category != harness.ToolShell || tools[2].Tool.Category != harness.ToolEdit {
		t.Errorf("categories %s %s %s", tools[0].Tool.Category, tools[1].Tool.Category, tools[2].Tool.Category)
	}
	if text == nil || text.Assistant.Text != st.Reply || text.Assistant.Partial {
		t.Fatalf("the reply is not whole at the end: %+v", text)
	}
	if partials == 0 || len(textLens) < 2 || textLens[0] >= len(st.Reply) {
		t.Errorf("the reply did not grow: %d partials, lengths %v", partials, textLens)
	}
	if it, ok := final[l.Truth.Last]; !ok || it.Assistant == nil {
		t.Errorf("Truth.Last %s is not the reply", l.Truth.Last)
	}
	if s := m.State(); s["working"] != "false" {
		t.Errorf("state %v: the turn did not end", s)
	}
}

// What a played story and a seed write is what the 2.2.5 stream has.
func TestOpenCode2StoryAndSeedMatchRecordedEvents(t *testing.T) {
	home, p, l := storyHome(t)
	f := &fakePace{now: time.Now()}
	if err := p.Seed(l, []SeedTurn{
		{Prompt: "a", Reply: "b\nc"},
		{Prompt: "d", Reply: "e", Tool: &StoryTool{Kind: "shell", Command: "go build ./...", Output: "(no output)"}},
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := p.PlayStory(l, "STORY", testStory(), f.pace()); err != nil {
		t.Fatal(err)
	}
	_ = home
	// A tool's input is the tool's own: the stream recordings hold only the
	// shell's (command) and a question's. The read and edit inputs are
	// checked as the shell's, the shape of the event being the same.
	gen := readRecords(t, l.Mains)
	for _, r := range gen {
		if r["type"] == "session.tool.called" {
			if d := dataOf(r); d["input"] != nil {
				d["input"] = map[string]any{"command": "x"}
			}
		}
	}
	checkHonest(t, readServerEvents2(t), gen, openCode2Kind, readOpenCode2)
}

// A stop part way leaves the turn running, as an interrupt does, and no
// error.
func TestOpenCode2StoryStopsWhenToldTo(t *testing.T) {
	home, p, l := storyHome(t)
	f := &fakePace{now: time.Now(), stopAt: 6}
	if err := p.PlayStory(l, "STORY", testStory(), f.pace()); err != nil {
		t.Fatal(err)
	}
	if len(f.waits) != 6 {
		t.Errorf("%d waits, want it to stop at 6", len(f.waits))
	}
	evs := journalEvents(t, home)
	if len(eventsOf(evs, "session.execution.succeeded")) != 0 || len(eventsOf(evs, "session.text.ended")) != 0 {
		t.Error("a stopped turn went on")
	}
}

// A seeded conversation: turns in order, each finished, a minute apart, with
// no waiting.
func TestOpenCode2SeedWritesFinishedTurnsInOrder(t *testing.T) {
	home, p, l := storyHome(t)
	var turns []SeedTurn
	for i := 0; i < 5; i++ {
		turns = append(turns, SeedTurn{Prompt: "question " + string(rune('A'+i)), Reply: "answer " + string(rune('A'+i))})
	}
	if err := p.Seed(l, turns, time.Minute); err != nil {
		t.Fatal(err)
	}
	evs := journalEvents(t, home)
	prompts := eventsOf(evs, "session.inbox.enqueued")
	done := eventsOf(evs, "session.execution.succeeded")
	if len(prompts) != 5 || len(done) != 5 {
		t.Fatalf("%d prompts, %d finished turns", len(prompts), len(done))
	}
	var last float64
	for i, e := range prompts {
		text := dataOf(e)["item"].(map[string]any)["payload"].(map[string]any)["text"]
		if text != turns[i].Prompt {
			t.Errorf("prompt %d = %v", i, text)
		}
		at := e["created"].(float64)
		if i > 0 && at-last < 59000 {
			t.Errorf("turn %d is %v ms after the one before, want a minute", i, at-last)
		}
		last = at
	}
}

// A seeded turn can end failed or stopped: the chat shows its reply and
// the run ends in that state, as OpenCode records it.
func TestOpenCode2SeedEndsTurnsAsPlanned(t *testing.T) {
	for _, end := range []string{EndFailed, EndStopped} {
		home, p, l := storyHome(t)
		if err := p.Seed(l, []SeedTurn{{Prompt: "a", Reply: "b"},
			{Prompt: "c", Reply: "d", Tool: &StoryTool{Kind: "shell", Command: "make", Output: "ok"}, End: end}}, time.Minute); err != nil {
			t.Fatal(err)
		}
		m := opencode.NewEvents2(harness.Env{Cwd: filepath.Join(home, "w")})
		turns := map[string]string{}
		var order []string
		replies := 0
		for _, r := range readRecords(t, l.Mains) {
			raw, _ := json.Marshal(r)
			its, _ := m.Map(harness.Record{Data: raw})
			for _, it := range its {
				if it.Kind == harness.KindTurn && it.Turn != nil {
					if _, seen := turns[it.ID]; !seen {
						order = append(order, it.ID)
					}
					turns[it.ID] = it.Turn.State
				}
				if it.Assistant != nil && it.Assistant.Text == "d" && !it.Assistant.Partial {
					replies++
				}
			}
		}
		want := map[string]string{EndFailed: harness.StateFailed, EndStopped: harness.StateInterrupted}[end]
		if len(order) != 2 || turns[order[0]] != harness.StateOK || turns[order[1]] != want {
			t.Errorf("end %s: turns %v in order %v, want ok then %s", end, turns, order, want)
		}
		if replies == 0 {
			t.Errorf("end %s: the reply of the last turn is not in the chat", end)
		}
	}
}
