package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Exercise the daemon's hub and harness together. The Pi transcript ends at
// a tool call. Only the wrapper's exit report can close the turn and tool.
func TestPiExitDuringToolClearsChatWorking(t *testing.T) {
	env := newRestartEnv(t)
	t.Setenv("TOGO_HOME", env.togoHome)
	const standIn = "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 0.73.1; exit 0; fi\nread -r line\nkill -KILL $$\n"
	if err := os.WriteFile(filepath.Join(env.bin, "pi"), []byte(standIn), 0o755); err != nil {
		t.Fatal(err)
	}
	c := env.daemon(t)
	c.API.Sessions.Now = time.Now // the Pi log is created with the session
	ctx := t.Context()
	s, err := c.API.Sessions.Create(ctx, session.CreateOpts{Agent: "pi", Cwd: "~/proj", Muted: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Harness.Forget(s.ID) })
	waitAgentRunning(t, c.API.Sessions, s.ID)
	open := func() (working bool, turn, tool string) {
		t.Helper()
		frame := json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"harness.open","params":{"id":"` + s.ID + `","after":0,"limit":20}}`)
		var reply struct {
			Result *harness.OpenResult
		}
		raw := serve(t, c.Handler(), helloFrame, frame)
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Result == nil {
			t.Fatalf("harness.open: %s", raw)
		}
		for _, it := range reply.Result.Items {
			if it.Turn != nil {
				turn = it.Turn.State
			}
			if it.Tool != nil {
				tool = it.Tool.State
			}
		}
		return reply.Result.Mission.Summary.Working, turn, tool
	}
	open() // start the file feed before the stand-in writes its transcript
	_, err = sessiongen.Write(env.home, &sessiongen.Pi{Extra: map[int]sessiongen.PiTurn{1: {Unfinished: true}}}, sessiongen.Script{
		Start: time.Now(), Cwd: s.Cwd, Turns: []sessiongen.Turn{{Tools: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		working, turn, tool := open()
		return working && turn == harness.StateRunning && tool == harness.StateRunning
	})
	if err := env.tm.SendKeys(ctx, "="+s.ID+":", false, "Enter"); err != nil {
		t.Fatal(err)
	}
	reportExit(t, c, s.ID, 137)
	if got := listed(t, c); got.Status != wire.StatusFailed {
		t.Fatalf("session.list status = %q, want failed", got.Status)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		working, turn, tool := open()
		if !working && turn == harness.StateInterrupted && tool == harness.StateInterrupted {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after exit 137: session.list=failed, harness.open working=%t turn=%s tool=%s", working, turn, tool)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
