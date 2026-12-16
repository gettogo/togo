package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Claude Code's recorded
// sources. Hooks carry working stamps and plan rows only - this file
// asserts they publish no chat items - so the transcript is the single
// source of intake text and request closures: a plain tool result is
// the recorded shape of an allowed call (its command failing with exit
// 1 changes the result, not the choice), the rejection wording Claude
// Code writes on a denied call is the only recorded denial.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 8 {
		t.Fatalf("%d cases, want 3 prompt cases and 5 approval cases", len(cases))
	}
	r := &evidence.Runner{
		Dir: "testdata/evidence",
		New: func(file string) harness.Mapper {
			if strings.Contains(file, "hooks") {
				return newHooks(env())
			}
			return newTranscript(env())
		},
		Records:  evidence.LineRecords,
		RecordID: func(raw string) string { return evidence.FieldID("uuid", raw) },
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			x, ok := items[requestID]
			if !ok || x.Tool == nil {
				return false, ""
			}
			switch x.Tool.State {
			case harness.StateOK, harness.StateFailed:
				return true, "Allow"
			case harness.StateDenied:
				return true, "Deny"
			default:
				return false, ""
			}
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if len(c.File) > 0 && strings.Contains(c.File[0], "hooks") {
				evidenceNoHookChatItems(t, c.File[0])
			}
			evidence.Run(t, r, c)
		})
	}
}

// evidenceNoHookChatItems replays a hooks feed once and requires it to
// publish no chat items at all, however the sequence plays out.
func evidenceNoHookChatItems(t *testing.T, name string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "evidence", name))
	if err != nil {
		t.Fatal(err)
	}
	h := newHooks(env())
	for _, line := range evidence.SplitLines(string(b)) {
		if items, _ := h.Map(harness.Record{Data: []byte(line)}); len(items) != 0 {
			t.Fatalf("hooks published %d chat items on record %.40q; the transcript alone carries the text", len(items), line)
		}
	}
}
