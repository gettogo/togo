package preview

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadyJudgesTheOnlineConversationAndItsLastRun(t *testing.T) {
	jobs := []Job{{Agent: "pi", Special: "question"}, {Agent: "omp", Special: "failed"},
		{Agent: "opencode", Special: "stopped"}, {Agent: "pi"}}
	titles := []string{"q", "f", "s", "p"}
	ids := []string{"a", "b", "c", "d"}
	t0 := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	conv := func(id, session, avail string) map[string]any {
		return map[string]any{"kind": "conversation", "id": id, "sessionId": session, "availability": avail}
	}
	msg := func(c string) map[string]any { return map[string]any{"kind": "message", "conversationId": c} }
	run := func(c, phase string, min int) map[string]any {
		return map[string]any{"kind": "run", "conversationId": c, "phase": phase, "startedAt": t0.Add(time.Duration(min) * time.Minute)}
	}
	ready := func() []map[string]any {
		return []map[string]any{
			conv("ca", "a", "online"), msg("ca"), {"kind": "request", "conversationId": "ca", "state": "open"},
			conv("cb", "b", "online"), msg("cb"), run("cb", "failed", 1),
			conv("cc", "c", "online"), msg("cc"), run("cc", "stopped", 1),
			conv("cd", "d", "online"), msg("cd"), run("cd", "completed", 1),
		}
	}
	judge := func(items []map[string]any) []string {
		var raws []json.RawMessage
		for _, it := range items {
			raw, _ := json.Marshal(it)
			raws = append(raws, raw)
		}
		return readyGaps(jobs, titles, ids, rowsOf(raws, ids))
	}
	if gaps := judge(ready()); len(gaps) != 0 {
		t.Fatalf("a ready board has gaps: %v", gaps)
	}
	for name, extra := range map[string][]map[string]any{
		// An offline double that finished does not make a running row ready.
		"later run still running": {run("cd", "running", 5), conv("xd", "d", "offline"), msg("xd"), run("xd", "completed", 9)},
		"failed then completed":   {run("cb", "completed", 3)},
		"two online":              {conv("yd", "d", "online")},
		"a second open question":  {{"kind": "request", "conversationId": "cd", "state": "open"}},
		"question on an ended double only": {conv("za", "a", "ended"),
			{"kind": "request", "conversationId": "za", "state": "open"}},
	} {
		items := ready()
		if name == "question on an ended double only" {
			items = append(items[:2], items[3:]...)
		}
		if gaps := judge(append(items, extra...)); len(gaps) != 1 {
			t.Errorf("%s: gaps %v, want one", name, gaps)
		}
	}
	noMsgs := ready()
	noMsgs = append(noMsgs[:10], noMsgs[11:]...) // the plain row's message
	if gaps := judge(noMsgs); len(gaps) != 1 {
		t.Errorf("no messages: gaps %v", gaps)
	}
}

// The desk's file name exists before its header; the story may only be
// appended once a whole first line is there.
func TestDeskJournalWaitsForItsHeader(t *testing.T) {
	home, cwd := t.TempDir(), "/w/atlas"
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--w-atlas--")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	after := time.Now().Add(-time.Second)
	name := filepath.Join(dir, time.Now().UTC().Format("2006-01-02T15-04-05-000Z")+"_x.jsonl")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		file, _ := waitDeskJournal(context.Background(), home, cwd, after)
		got <- file
	}()
	select {
	case f := <-got:
		t.Fatalf("took %q before it had a header", f)
	case <-time.After(700 * time.Millisecond):
	}
	if err := os.WriteFile(name, []byte(`{"type":"session","id":"h"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-got:
		if f != name {
			t.Errorf("took %q, want %q", f, name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never took the file once its header was there")
	}
}
