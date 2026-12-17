package sessiongen

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A desk writes its header in RFC 3339 with nanoseconds; the appended
// story starts at its own start, a gap apart, and stays inside the
// window its record count and gap allow.
func TestAppendPiJournalKeepsItsWindow(t *testing.T) {
	file := filepath.Join(t.TempDir(), "desk.jsonl")
	header := `{"type":"session","version":3,"id":"h1","timestamp":"2026-12-17T10:00:00.123456Z","cwd":"/w"}` + "\n"
	if err := os.WriteFile(file, []byte(header), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	gap := 4 * time.Minute
	turns := []SeedTurn{
		{Prompt: "a", Reply: "b", Tool: &StoryTool{Kind: "read", Path: "x.go", Output: "x"}},
		{Prompt: "c", Reply: "d"},
	}
	if err := AppendPiJournal(file, 7, start, gap, turns); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	var stamps []time.Time
	for sc.Scan() {
		var e struct {
			ID        string `json:"id"`
			Timestamp string `json:"timestamp"`
		}
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if e.ID == "h1" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil {
			t.Fatalf("stamp %q: %v", e.Timestamp, err)
		}
		stamps = append(stamps, at)
	}
	if len(stamps) != 6 {
		t.Fatalf("%d records appended, want 6", len(stamps))
	}
	limit := start.Add(time.Duration(len(stamps)) * gap * 3 / 2)
	prev := start
	for i, at := range stamps {
		if !at.After(prev) || at.After(limit) {
			t.Errorf("record %d at %v: want after %v and no later than %v", i, at, prev, limit)
		}
		prev = at
	}
}
