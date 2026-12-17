package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
)

// A lone Pi whose conversation is already there when the chat is first
// opened shows it at once, whatever other Pi processes of this user run
// elsewhere on the machine (their folders are read with lsof on macOS,
// outside the tests' short PATH).
func TestPiConversationThereAtTheFirstLookIsRead(t *testing.T) {
	env := newRestartEnv(t)
	t.Setenv("TOGO_HOME", env.togoHome)
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 0.73.1; exit 0; fi\nread -r line\n"
	if err := os.WriteFile(filepath.Join(env.bin, "pi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := env.daemon(t)
	c.API.Sessions.Now = time.Now
	s, err := c.API.Sessions.Create(t.Context(), session.CreateOpts{Agent: "pi", Cwd: "~/proj", Muted: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Harness.Forget(s.ID) })
	waitAgentRunning(t, c.API.Sessions, s.ID)
	if _, err := sessiongen.Write(env.home, &sessiongen.Pi{Extra: map[int]sessiongen.PiTurn{1: {Unfinished: true}}}, sessiongen.Script{
		Start: time.Now(), Gap: time.Millisecond, Cwd: s.Cwd, Turns: []sessiongen.Turn{{Tools: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	// Another Pi of this user, in another folder.
	other := exec.Command(filepath.Join(env.bin, "pi"))
	other.Dir = t.TempDir()
	stdin, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); _ = other.Process.Kill(); _ = other.Wait() })
	waitFor(t, func() bool {
		for _, it := range openPiChat(t, c, s.ID).Items {
			if it.Turn != nil && it.Turn.State == harness.StateRunning {
				return true
			}
		}
		return false
	})
}
