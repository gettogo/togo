package codex

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestPermissionInspectionKeepsTheShellWrapperFromTheRecordedCall(t *testing.T) {
	f, err := os.Open("testdata/evidence/approval-closed-as-sent/feed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	a := NewAppServer(harness.Env{})
	sc := bufio.NewScanner(f)
	seen := false
	for sc.Scan() {
		items, _ := a.Map(harness.Record{Data: sc.Bytes()})
		for _, it := range items {
			if it.Question == nil || len(it.Question.Answered) > 0 {
				continue
			}
			i := it.Question.Inspection
			if i == nil || i.Text != "/bin/zsh -lc 'go test ./...'" || i.Kind != wire.SubjectCommand || i.Source != wire.SourceHook {
				t.Fatal("the shell wrapper or command was lost")
			}
			seen = true
		}
	}
	if sc.Err() != nil || !seen || len(a.targets) != 0 {
		t.Fatal("missing permission or stale target after completion")
	}
}

func TestPermissionInspectionIsBoundToTheLiveItem(t *testing.T) {
	const method = "item/commandExecution/requestApproval"
	a := NewAppServer(harness.Env{})
	var p itemParams
	p.ThreadID, p.TurnID, p.Item.ID, p.Item.Type = "a", "b", "c", "commandExecution"
	p.Item.Command = " echo >out\n\nthree\nfour\t  \u202e"
	a.trackTarget(p, nil, false)
	target := func(thread, turn, id, extra string) *wire.Inspection {
		return a.targetFor(thread, turn, id, method, json.RawMessage(extra))
	}
	if i := target("a", "b", "c", "{}"); i == nil || i.Text != p.Item.Command {
		t.Fatal("lost whitespace or control")
	}
	if target("other", "b", "c", "{}") != nil || target("a", "other", "c", "{}") != nil ||
		target("a", "b", "other", "{}") != nil || target("a", "b", "c", `{"command":"something else"}`) != nil ||
		target("a", "b", "c", `{"additionalPermissions":{"network":true}}`) != nil {
		t.Fatal("a different approval inherited this command")
	}
	a.clearTargets("a", "b")
	if target("a", "b", "c", "{}") != nil {
		t.Fatal("command survived the turn")
	}
}

func TestRepeatedCommandIsComparedBeforeMaskingAndClipping(t *testing.T) {
	a := NewAppServer(harness.Env{})
	var p itemParams
	p.ThreadID, p.TurnID, p.Item.ID, p.Item.Type = "a", "b", "c", "commandExecution"
	for _, cmd := range []string{"echo [redacted]", strings.Repeat("x", wire.MaxInspectionBytes+1)} {
		p.Item.Command = cmd
		a.trackTarget(p, nil, false)
		lookup := func(command string) *wire.Inspection {
			args, _ := json.Marshal(map[string]string{"command": command})
			return a.targetFor("a", "b", "c", "item/commandExecution/requestApproval", args)
		}
		if got := lookup(cmd); got == nil || !got.Redacted && got.OmittedBytes != 1 || lookup(cmd+"x") != nil {
			t.Fatal("lost the original command boundary")
		}
	}
}
