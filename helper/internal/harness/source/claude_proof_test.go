package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestClaudeIntake(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "chat.jsonl")
	env := harness.Env{SessionID: "s", Cwd: dir}
	user := func(id, kind, body string) string {
		return fmt.Sprintf(`{"type":"user","sessionId":"chat","uuid":%q,"promptSource":%q,"message":{"role":"user","content":%q}}`+"\n", id, kind, body)
	}
	var h FileHistory
	sample := func(data string) End {
		t.Helper()
		if data != "" {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		m, err := h.TranscriptEnd(env, path, harness.FileRead{})
		if err != nil {
			t.Fatal(err)
		}
		m.Feed, m.Conversation = "transcript", "chat"
		return m
	}
	anchor := func(data string) PromptAnchor {
		a, err := AnchorClaude(env, path, sample(data))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := anchor("")
	first.MissingAt = first.MissingAt.Add(-time.Second)
	typed := user("two", "typed", "same")
	end := sample(typed)
	if got, err := first.ClaudeIntake(env, path, end, "same"); !end.Born.IsZero() && (err != nil || got.ID != "two") {
		t.Fatal(got, err)
	}
	first.MissingAt = end.Born
	if _, err := first.ClaudeIntake(env, path, end, "same"); err == nil {
		t.Fatal("file predates claim")
	}
	old := user("one", "typed", "same")
	h = FileHistory{}
	a := anchor(old)
	enq := `{"type":"queue-operation","operation":"enqueue","content":"same","sessionId":"chat"}` + "\n"
	deq := `{"type":"queue-operation","operation":"dequeue","sessionId":"chat"}` + "\n"
	queued := user("two", "queued", "same")
	for _, tc := range []struct {
		name, tail string
		want       error
	}{
		{"typed", typed, nil},
		{"missing uuid", user("", "typed", "same"), ErrNoEnd},
		{"wrong paste tag", user("two", "typed", "\n\n<pasted_content id=\"77d0\">\nsame\n</pasted_content id=\"77d1\">\n"), ErrNoEnd},
		{"tool response", `{"type":"user","sessionId":"chat","message":{"role":"user","content":[{"type":"tool_result","content":"same"}]}}` + "\n", ErrPromptPending},
		{"queued", enq + deq + queued, nil},
		{"long paste", user("two", "typed", "\n\n<pasted_content id=\"77d0\">\nsame\n</pasted_content id=\"77d0\">\n"), nil},
		{"old only", "", ErrPromptPending},
		{"not consumed", enq + deq, ErrPromptPending},
		{"queue before mark", queued, ErrNoEnd},
		{"different queue", strings.Replace(enq, "same", "other", 1) + deq + queued, ErrNoEnd},
		{"unfinished", strings.TrimSpace(typed), ErrPromptPending},
		{"changed", user("two", "typed", "same "), ErrNoEnd},
		{"twice", typed + user("three", "typed", "same"), ErrNoEnd},
		{"old uuid", old, ErrNoEnd},
		{"agent", user("two", "agent", "same"), ErrNoEnd},
		{"other chat", strings.Replace(typed, "chat", "other", 1), ErrNoEnd},
		{"subagent", strings.Replace(typed, `"uuid"`, `"isSidechain":true,"uuid"`, 1), ErrNoEnd},
		{"compact", `{"type":"system","subtype":"compact_boundary"}` + "\n" + typed, ErrNoEnd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Independent view, as after a helper restart.
			h = FileHistory{}
			got, err := a.ClaudeIntake(env, path, sample(old+tc.tail), "same")
			if !errors.Is(err, tc.want) || err == nil && (got.Native != "chat" || got.ID != "two" || got.Position != int64(len(old+tc.tail))) {
				t.Fatal(got, err)
			}
		})
	}
	h = FileHistory{}
	if _, err := a.ClaudeIntake(env, path, sample(strings.Replace(old, "one", "new", 1)+typed), "same"); err == nil {
		t.Fatal("rewritten prefix accepted")
	}
}

// The transcript, not a matching claim in the hook stream, decides.
func TestClaudeRecordedIntake(t *testing.T) {
	base := "../adapters/claude/testdata/evidence/"
	var cases []struct {
		Name, Kind, Sent, ClaimAfter, Proof, Outcome string
		File                                         []string
		Attempts                                     int
	}
	raw, err := os.ReadFile(base + "cases.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.Kind != "prompt" || c.Attempts != 1 {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			data, err := os.ReadFile(base + c.File[1])
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.SplitAfter(string(data), "\n")
			var chat string
			var start, stop int
			for i, l := range lines {
				var rec struct{ SessionID, UUID string }
				if json.Unmarshal([]byte(l), &rec) != nil {
					continue
				}
				if rec.UUID == c.ClaimAfter {
					chat, start = rec.SessionID, i+1
				}
				if c.Proof != "" && rec.UUID == c.Proof {
					stop = i + 1
				}
			}
			if start == 0 || chat == "" {
				t.Fatal("missing recorded mark")
			}
			if stop == 0 {
				stop = len(lines)
			}
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := harness.Env{SessionID: "s", Cwd: dir}
			path := filepath.Join(dir, chat+".jsonl")
			var h FileHistory
			read := func(n int) End {
				if err := os.WriteFile(path, []byte(strings.Join(lines[:n], "")), 0600); err != nil {
					t.Fatal(err)
				}
				end, err := h.TranscriptEnd(env, path, harness.FileRead{})
				if err != nil {
					t.Fatal(err)
				}
				end.Feed, end.Conversation = "transcript", chat
				return end
			}
			a, err := AnchorClaude(env, path, read(start))
			if err != nil {
				t.Fatal(err)
			}
			got, err := a.ClaudeIntake(env, path, read(stop), c.Sent)
			if (err == nil) != (c.Outcome == "accepted") || err == nil && got.ID != c.Proof {
				t.Fatal(got, err)
			}
		})
	}
}
