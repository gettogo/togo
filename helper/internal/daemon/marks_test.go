package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/state"
	"github.com/gettogo/togo/helper/internal/tmux"
)

// Ending a start runs every end function the daemon registers while the
// registry holds the id. Those may not wait for the pane, tmux or anyone
// holding them: a prompt writer holds the pane while it waits on the
// worker, and the worker may need the id. With the pane held and tmux
// hanging, Begin of the next start still returns at once.
func TestEveryMarkFinishesWhileThePaneAndTmuxAreHeld(t *testing.T) {
	const id = "s_markshelda"
	home := t.TempDir()
	hang := filepath.Join(home, "tmux")
	if err := os.WriteFile(hang, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := &session.Manifest{Path: filepath.Join(home, "sessions.json")}
	if err := manifest.Put(session.ManifestEntry{ID: id, Bib: "01", Name: "api", Agent: "shell", Cwd: home, CreatedAt: time.Now().UTC(), Run: 1}); err != nil {
		t.Fatal(err)
	}
	recent := &state.Recent{File: filepath.Join(home, "recent.json")}
	// No lock file: the clean that follows the mark runs on after the test
	// and would make the file again in a folder already being removed.
	svc := &session.Service{Tmux: &tmux.Client{Bin: hang, Socket: []string{"-L", "togo-marks-test"}}, Recent: recent, Manifest: manifest}
	c, err := Compose(&api.API{Sessions: svc, Recent: recent, Home: home}, ComposeOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	c.Starts.Observe(id, 1)
	_, release, err := panelock.Acquire(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	done := make(chan bool, 1)
	go func() { done <- c.Starts.Begin(id, 2) }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("begin 2 refused")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ending start 1 waited for the pane or tmux")
	}
}
