package session_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

func TestPiLaunchFileOnlyReachesTheFirstProcess(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	s := newService(t)
	s.Home = t.TempDir()
	bin := fakeBin(t, "pi")
	s.Path = bin + string(filepath.ListSeparator) + "/usr/bin:/bin"
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > args\nread -r line\n"), 0755); err != nil {
		t.Fatal(err)
	}
	s.EnablePiLaunchFiles()
	dir := realpath(t, t.TempDir())
	c := mustCreate(t, s, session.CreateOpts{Agent: "pi", Cwd: dir})
	path := s.PiLaunchFile(c.ID)
	if path == "" || len(c.Command) != 1 {
		t.Fatal("missing launch file or changed stored command")
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		data, _ := os.ReadFile(filepath.Join(dir, "args"))
		if strings.TrimSpace(string(data)) == "--session\n"+path {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Pi did not get the launch path")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s.RelaunchWith(t.Context(), c.ID, []string{"pi", "--continue"}); err != nil {
		t.Fatal(err)
	}
	if s.PiLaunchFile(c.ID) != "" {
		t.Fatal("first process path survived relaunch")
	}
}
