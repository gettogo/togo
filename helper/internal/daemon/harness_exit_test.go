package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The Pi transcript ends at a tool call. Only the wrapper's exit report
// can close the turn, interrupt the tool and withdraw the queued prompt.
// Named: the helper starts the Pi on a file of its own, which it writes;
// unnamed, the Pi names its file itself.
func TestPiExitDuringToolClearsChatWorking(t *testing.T) {
	for _, named := range []bool{true, false} {
		for _, tc := range []struct {
			status, command string
			code            int
		}{
			{wire.StatusFailed, "kill -KILL $$", 137},
			{wire.StatusEnded, "exit 0", 0},
		} {
			t.Run(fmt.Sprintf("%s/named=%v", tc.status, named), func(t *testing.T) {
				env := newRestartEnv(t)
				t.Setenv("TOGO_HOME", env.togoHome)
				script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 0.73.1; exit 0; fi\nread -r line\n" + tc.command + "\n"
				if err := os.WriteFile(filepath.Join(env.bin, "pi"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				c := env.daemon(t)
				c.API.Sessions.Now = time.Now // the Pi log is created with the session
				if named {
					c.API.Sessions.Home = env.home
				}
				ctx := t.Context()
				s, err := c.API.Sessions.Create(ctx, session.CreateOpts{Agent: "pi", Cwd: "~/proj", Muted: true})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.Harness.Forget(s.ID) })
				waitAgentRunning(t, c.API.Sessions, s.ID)
				read := func() harness.OpenResult { return openPiChat(t, c, s.ID) }
				read() // start the file feed before the stand-in writes its transcript
				file := c.API.Sessions.PiLaunchFile(s.ID)
				if named == (file == "") {
					t.Fatalf("launch file %q", file)
				}
				log, err := sessiongen.Write(env.home, &sessiongen.Pi{File: file, Extra: map[int]sessiongen.PiTurn{1: {Unfinished: true}}}, sessiongen.Script{
					Start: time.Now(), Gap: time.Millisecond, Cwd: s.Cwd, Turns: []sessiongen.Turn{{Tools: 1}},
				})
				if err != nil {
					t.Fatal(err)
				}
				var turnID, toolID string
				waitFor(t, func() bool {
					chat := read()
					for _, it := range chat.Items {
						if it.Turn != nil && it.Turn.State == harness.StateRunning {
							turnID = it.ID
						}
						if it.Tool != nil && it.Tool.State == harness.StateRunning {
							toolID = it.ID
						}
					}
					return chat.Mission.Summary.Working && turnID != "" && toolID != ""
				})
				queued, err := c.Harness.Send(ctx, harness.SendRequest{Session: s.ID, Text: "next prompt", Mode: harness.SendQueue})
				if err != nil || queued.Item.User == nil || !queued.Item.User.Queued {
					t.Fatalf("queue before exit: item=%+v error=%v", queued.Item, err)
				}
				if err := env.tm.SendKeys(ctx, "="+s.ID+":", false, "Enter"); err != nil {
					t.Fatal(err)
				}
				reportExit(t, c, s.ID, tc.code)
				if got := listed(t, c); got.Status != tc.status {
					t.Fatalf("session.list status = %q, want %q", got.Status, tc.status)
				}
				waitFor(t, func() bool {
					chat := read()
					prompt := piChatItem(chat, queued.Item.ID).User
					return piTurnInterrupted(chat, turnID, toolID) && prompt != nil && prompt.Withdrawn && !prompt.Queued
				})
				if tc.status != wire.StatusFailed {
					return
				}

				// Restart the helper over the same pane, exit record and transcript.
				c.Harness.Unload(s.ID)
				c = env.daemon(t)
				if got := listed(t, c); got.Status != wire.StatusFailed || got.Exit == nil || got.Exit.Code == nil || *got.Exit.Code != tc.code {
					t.Fatalf("session.list after restart: %+v", got)
				}
				waitFor(t, func() bool { return piTurnInterrupted(read(), turnID, toolID) })

				waitAgentGone(t, c.API.Sessions, s.ID)
				raw := relaunch(t, c)
				var response struct{ Result session.Session }
				if err := json.Unmarshal(raw, &response); err != nil || response.Result.ID != s.ID || response.Result.Exit != nil {
					t.Fatalf("session.relaunch: %s", raw)
				}
				waitAgentRunning(t, c.API.Sessions, s.ID)
				c.Hub.SetStatus(s.ID, "working", nil)
				waitFor(t, func() bool { return read().Mission.Summary.Working })
				c.Hub.SetStatus(s.ID, "idle", nil)
				waitFor(t, func() bool { return piTurnInterrupted(read(), turnID, toolID) })

				// Pi continues the same fenced turn. Its new tool and final reply
				// must complete even though the old tool was interrupted.
				log.Skip(time.Since(log.Now()))
				if err := log.Append(sessiongen.Turn{Say: 20, Tools: 1, Output: 20}); err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool {
					chat := read()
					turn, old := piChatItem(chat, turnID), piChatItem(chat, toolID)
					for _, it := range chat.Items {
						if it.Tool != nil && it.ID != toolID && it.Tool.State == harness.StateOK && it.TurnID == turn.TurnID {
							return !chat.Mission.Summary.Working && turn.Turn != nil && turn.Turn.State == harness.StateOK && old.Tool != nil && old.Tool.State == harness.StateInterrupted
						}
					}
					return false
				})
			})
		}
	}
}

func openPiChat(t *testing.T, c *Components, id string) harness.OpenResult {
	t.Helper()
	frame := json.RawMessage(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"harness.open","params":{"id":%q,"after":0,"limit":20}}`, id))
	raw := serve(t, c.Handler(), helloFrame, frame)
	var reply struct{ Result *harness.OpenResult }
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Result == nil {
		t.Fatalf("harness.open: %s", raw)
	}
	return *reply.Result
}

func piChatItem(chat harness.OpenResult, id string) harness.Item {
	for _, it := range chat.Items {
		if it.ID == id {
			return it
		}
	}
	return harness.Item{}
}

func piTurnInterrupted(chat harness.OpenResult, turnID, toolID string) bool {
	turn, tool := piChatItem(chat, turnID).Turn, piChatItem(chat, toolID).Tool
	return !chat.Mission.Summary.Working && turn != nil && turn.State == harness.StateInterrupted && tool != nil && tool.State == harness.StateInterrupted
}
