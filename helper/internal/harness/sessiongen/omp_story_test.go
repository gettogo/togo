package sessiongen

import (
	"path/filepath"
	"testing"
	"time"
)

func ompStoryHome(t *testing.T) (*OMP, *Layout, string) {
	t.Helper()
	home := t.TempDir()
	p := &OMP{TTY: "ttys042"}
	l, err := Write(home, p, Script{Seed: 3, Start: time.Now(), Gap: time.Millisecond, Cwd: filepath.Join(home, "w"), OutsideHome: true,
		Turns: []Turn{{Prompt: "STORY", Hold: true}}})
	if err != nil {
		t.Fatal(err)
	}
	return p, l, home
}

// omp's story: the prompt, the first call with the reasoning beside it, each
// result after a pause, and the reply as one record at the end.
func TestOMPStoryWritesWholeRecordsInOrder(t *testing.T) {
	p, l, _ := ompStoryHome(t)
	f := &fakePace{now: time.Now()}
	if err := p.PlayStory(l, testStory(), f.pace()); err != nil {
		t.Fatal(err)
	}
	if d := f.waited - 24*time.Second; d < -time.Millisecond || d > time.Millisecond {
		t.Errorf("waited %v, want 24s", f.waited)
	}
	var seq []string
	var thinking int
	for _, r := range readRecords(t, l.Mains) {
		m, _ := r["message"].(map[string]any)
		if m == nil {
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "assistant":
			for _, b := range m["content"].([]any) {
				blk := b.(map[string]any)
				switch blk["type"] {
				case "toolCall":
					seq = append(seq, "call:"+blk["name"].(string))
				case "thinking":
					thinking++
				case "text":
					seq = append(seq, "reply:"+m["stopReason"].(string))
				}
			}
		case "toolResult":
			seq = append(seq, "result")
		case "user":
			seq = append(seq, "user")
		}
	}
	want := []string{"user", "call:read", "result", "call:bash", "result", "call:edit", "result", "reply:stop"}
	if len(seq) != len(want) {
		t.Fatalf("records %v, want %v", seq, want)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("records %v, want %v", seq, want)
		}
	}
	if thinking != 1 {
		t.Errorf("%d thinking blocks, want 1", thinking)
	}
	// Each call is on disk before the pause that shows it running.
	if len(f.waits) != 1+3*2+1 {
		t.Errorf("%d waits: %v", len(f.waits), f.waits)
	}
}

func TestOMPStoryAndSeedMatchRecordedFields(t *testing.T) {
	p, l, _ := ompStoryHome(t)
	f := &fakePace{now: time.Now()}
	if err := p.PlayStory(l, testStory(), f.pace()); err != nil {
		t.Fatal(err)
	}
	if err := p.Seed(l, []SeedTurn{{Prompt: "a", Reply: "b"},
		{Prompt: "c", Reply: "d", Tool: &StoryTool{Kind: "read", Path: "x.go", Output: "package x"}}}, 0); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.Glob("../adapters/omp/testdata/*.jsonl")
	checkHonest(t, readRecords(t, real), readRecords(t, l.Mains), ompKind, readOMP)
}

func TestOMPStoryStopsWhenToldTo(t *testing.T) {
	p, l, _ := ompStoryHome(t)
	f := &fakePace{now: time.Now(), stopAt: 3}
	if err := p.PlayStory(l, testStory(), f.pace()); err != nil {
		t.Fatal(err)
	}
	for _, r := range readRecords(t, l.Mains) {
		if m, _ := r["message"].(map[string]any); m != nil && m["stopReason"] == "stop" {
			t.Error("a stopped turn wrote its reply")
		}
	}
}

func TestOMPSeedWritesTurnsInOrder(t *testing.T) {
	p, l, _ := ompStoryHome(t)
	if err := p.Seed(l, []SeedTurn{{Prompt: "one", Reply: "r1"}, {Prompt: "two", Reply: "r2"}, {Prompt: "three", Reply: "r3"}}, 0); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for _, ln := range readOMPLines(t, l.Main()) {
		if ln.Type == "message" && ln.Message.Role == "user" {
			prompts = append(prompts, ln.Message.Content[0].Text)
		}
	}
	if len(prompts) != 4 || prompts[1] != "one" || prompts[3] != "three" {
		t.Errorf("prompts %v", prompts)
	}
}

// A seeded turn can end failed or stopped, with its reply on record and
// the stop reason omp writes for that end.
func TestOMPSeedEndsTurnsAsPlanned(t *testing.T) {
	for end, reason := range map[string]string{EndFailed: "error", EndStopped: "aborted", "": "stop"} {
		p, l, _ := ompStoryHome(t)
		if err := p.Seed(l, []SeedTurn{{Prompt: "one", Reply: "r1"}, {Prompt: "two", Reply: "r2", End: end}}, 0); err != nil {
			t.Fatal(err)
		}
		var last ompLine
		for _, ln := range readOMPLines(t, l.Main()) {
			if ln.Type == "message" && ln.Message.Role == "assistant" {
				last = ln
			}
		}
		if last.Message.StopReason != reason || len(last.Message.Content) == 0 || last.Message.Content[0].Text != "r2" {
			t.Errorf("end %q: last reply %+v, want %q with the reply", end, last.Message, reason)
		}
	}
	p, l, _ := ompStoryHome(t)
	if err := p.Seed(l, []SeedTurn{{Prompt: "x", Reply: "y", End: "lost"}}, 0); err == nil {
		t.Error("an unknown end was written")
	}
}
