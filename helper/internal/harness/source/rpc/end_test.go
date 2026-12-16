package rpc

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Use the recorded app-server snapshot and following turn, served
// through the read-only route. Resuming could change the live session.
func TestThreadEnd(t *testing.T) {
	b, err := os.ReadFile("../../adapters/codex/testdata/appserver-0167.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(b, []byte("\n"))
	var snapshot struct {
		Result struct {
			Thread struct {
				ID    string
				Turns []json.RawMessage
			}
		}
	}
	var live struct {
		Params struct {
			ThreadID string
			Turn     json.RawMessage
		}
	}
	if json.Unmarshal(lines[0], &snapshot) != nil || json.Unmarshal(lines[3], &live) != nil {
		t.Fatal("bad recording")
	}
	thread := snapshot.Result.Thread
	if thread.ID == "" || thread.ID != live.Params.ThreadID || len(thread.Turns) != 1 {
		t.Fatal("wrong recording")
	}
	var before, after turnHead
	if json.Unmarshal(thread.Turns[0], &before) != nil || json.Unmarshal(live.Params.Turn, &after) != nil || before.ID == after.ID {
		t.Fatal("want distinct turns")
	}
	sock := filepath.Join(socketDir(t), "s.sock")
	f := startFake(t, sock)
	var step atomic.Int32
	var item struct {
		Params struct{ Item json.RawMessage }
	}
	if json.Unmarshal(lines[4], &item) != nil {
		t.Fatal("missing item")
	}
	f.handle = func(method string, params json.RawMessage) (any, *Error) {
		var p struct {
			ThreadID     string
			IncludeTurns bool
		}
		if method != "thread/read" || json.Unmarshal(params, &p) != nil || !p.IncludeTurns || p.ThreadID != thread.ID {
			t.Errorf("unexpected operation %s", method)
		}
		turns := thread.Turns
		if step.Load() == 1 {
			turns = append(turns, json.RawMessage(`{"id":"`+after.ID+`","itemsView":"full","items":[`+string(item.Params.Item)+`]}`))
		} else if step.Load() == 2 {
			turns = append(turns, live.Params.Turn)
		} else if step.Load() == 3 {
			turns = []json.RawMessage{}
		} else if step.Load() == 4 {
			turns = nil
		} else if step.Load() == 5 {
			return nil, &Error{Code: -32601, Message: "list_turns is not supported yet"}
		}
		return map[string]any{"thread": map[string]any{"id": thread.ID, "turns": turns}}, nil
	}
	runner := NewRunner()
	ep := "unix://" + sock
	defer runner.Forget(ep)
	var next struct{ ID string }
	if err := json.Unmarshal(item.Params.Item, &next); err != nil {
		t.Fatal(err)
	}
	for i, want := range []source.Cursor{before.cursor(), {Native: after.ID, Item: next.ID}} {
		step.Store(int32(i))
		got, err := runner.ThreadEnd(t.Context(), ep, thread.ID)
		if err != nil || got != want || got.Item == "" {
			t.Fatalf("got %+v %v want %+v", got, err, want)
		}
	}
	step.Store(2)
	if _, err := runner.ThreadEnd(t.Context(), ep, thread.ID); err == nil {
		t.Fatal("notLoaded is not an empty turn")
	}

	// codex-cli 0.177.4: thread/read with includeTurns before the first
	// prompt succeeds with an explicit empty array. null proves nothing.
	step.Store(3)
	if c, err := runner.ThreadEnd(t.Context(), ep, thread.ID); err != nil || c.Native != "" {
		t.Fatalf("empty %+v %v", c, err)
	}
	step.Store(4)
	if _, err := runner.ThreadEnd(t.Context(), ep, thread.ID); err == nil {
		t.Fatal("null turns treated as empty")
	}

	// 0.167.0 before a first turn. Retrying without includeTurns
	// returns [] even though the server could not provide its history.
	step.Store(5)
	if _, err := runner.ThreadEnd(t.Context(), ep, thread.ID); err == nil {
		t.Fatal("refusal treated as empty")
	}
}
