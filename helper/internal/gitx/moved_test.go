package gitx_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/gitx"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/state"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
)

// repoWith makes a repository with one untracked file, note.
func repoWith(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "note"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func staged(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "diff", "--cached", "--name-only").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// A pane that started in repository A and moved to B is written to in B, a
// moment after it started as later. When its folder cannot be read, a write
// fails: it never falls back to A.
func TestWritesFollowThePaneToItsFolder(t *testing.T) {
	a, b := repoWith(t), repoWith(t)
	t.Setenv("SHELL", "/bin/sh")
	tm := tmuxtest.New(t)
	bin, err := exec.LookPath(tm.Bin)
	if err != nil {
		t.Skip("no tmux")
	}
	tm.Bin = bin
	root := t.TempDir()
	sh, agent := filepath.Join(root, "sh"), filepath.Join(root, "agent")
	for p, script := range map[string]string{
		sh:    "[ \"$1\" = -lic ] || exit 64\nshift\nexec /bin/sh -c \"$@\"\n",
		agent: "exec sleep 600\n",
	} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	svc := &session.Service{Tmux: tm, Shell: sh, LockFile: filepath.Join(root, "bib.lock"),
		Recent: &state.Recent{File: filepath.Join(root, "recent.json")}}
	made, err := svc.Create(context.Background(), session.CreateOpts{Agent: wire.AgentCustom, Program: agent, Cwd: a})
	if err != nil {
		t.Fatal(err)
	}
	// The pane's own process moves, as a person's shell does.
	if out, err := exec.Command(bin, append(tm.Socket, "respawn-pane", "-k", "-t", "="+made.ID+":", "-c", a,
		"/bin/sh", "-c", "cd '"+b+"' && exec sleep 600")...).CombinedOutput(); err != nil {
		t.Fatalf("respawn: %v %s", err, out)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if p, err := tm.AgentPane(context.Background(), made.ID); err == nil && p.Path == b {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the pane never moved")
		}
	}
	git := &gitx.Service{Sessions: svc}
	stage := func() error {
		raw, _ := json.Marshal(map[string]any{"id": made.ID, "paths": []string{"note"}})
		_, err := git.Methods()[wire.MethodGitStage](context.Background(), raw)
		return err
	}
	if err := stage(); err != nil {
		t.Fatal(err)
	}
	if staged(t, a) != "" || staged(t, b) != "note" {
		t.Fatalf("staged %q in A and %q in B, want note in B alone", staged(t, a), staged(t, b))
	}

	// From here tmux gives no current folder.
	blind := filepath.Join(root, "tmux")
	script := "#!/bin/sh\nfor a; do shift\ncase $a in *pane_current_path*) a=$(printf %s \"$a\" | sed 's/#{pane_current_path}//g');; esac\nset -- \"$@\" \"$a\"; done\nexec '" + bin + "' \"$@\"\n"
	if err := os.WriteFile(blind, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	tm.Bin = blind
	if err := stage(); err == nil {
		t.Fatal("a write went on without knowing the folder")
	}
	if dir, err := gitx.SessionDir(context.Background(), svc, made.ID); err == nil || errors.Is(err, session.ErrNotFound) {
		t.Fatalf("folder %q, %v; want it unavailable", dir, err)
	}
	if err := svc.RelaunchWith(context.Background(), made.ID, made.Run, []string{agent}, nil, nil); err == nil {
		t.Fatal("a relaunch went on without knowing the folder")
	}
	if staged(t, a) != "" {
		t.Fatal("something was staged in A")
	}

	tm.Bin = bin
	if err := svc.RelaunchWith(context.Background(), made.ID, made.Run, []string{agent}, nil, nil); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, append(tm.Socket, "list-panes", "-t", "="+made.ID+":", "-F", "#{pane_start_path}")...).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != b {
		t.Fatalf("relaunched in %q, %v; want B", got, err)
	}
}
