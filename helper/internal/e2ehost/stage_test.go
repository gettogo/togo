package e2ehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStageLayoutAndEnv(t *testing.T) {
	st := NewStage("/tmp", "abcd1234", "/usr/local/bin/tmux")
	if st.Root != "/tmp/togo-e2e-abcd1234" {
		t.Fatalf("root = %q", st.Root)
	}
	if st.Label != "te2e-abcd1234" {
		t.Fatalf("label = %q", st.Label)
	}
	env := st.Env()
	want := []string{
		"HOME=/tmp/togo-e2e-abcd1234/home",
		"TOGO_HOME=/tmp/togo-e2e-abcd1234/togo",
		"TOGO_TMUX_LABEL=te2e-abcd1234",
		"TMUX_TMPDIR=/tmp/togo-e2e-abcd1234/tmux",
		"SHELL=/bin/sh",
		"PATH=/tmp/togo-e2e-abcd1234/bin:/usr/bin:/bin:/usr/local/bin",
	}
	for _, w := range want {
		if !slices.Contains(env, w) {
			t.Errorf("env lacks %q: %q", w, env)
		}
	}
	hasLang := false
	for _, kv := range env {
		switch {
		case strings.HasPrefix(kv, "LANG="):
			hasLang = strings.Contains(kv, "UTF-8")
		case strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE="):
			t.Errorf("env carries %q", kv)
		}
	}
	if !hasLang {
		t.Errorf("no UTF-8 LANG in %q", env)
	}
	// Nothing of the caller's own environment leaks in.
	t.Setenv("TOGO_E2E_LEAK_PROBE", "x")
	for _, kv := range st.Env() {
		if strings.HasPrefix(kv, "TOGO_E2E_LEAK_PROBE=") {
			t.Errorf("caller environment leaked: %q", kv)
		}
	}
}

func TestGuardRefusesRealHomeAndTogoLabel(t *testing.T) {
	real := t.TempDir()
	realTogo := filepath.Join(real, ".togo")
	if err := os.MkdirAll(filepath.Join(realTogo, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()

	ok := NewStage(base, "okokokok", "/usr/bin/tmux")
	if err := Guard(ok, real); err != nil {
		t.Fatalf("a clean stage was refused: %v", err)
	}

	label := NewStage(base, "okokokok", "/usr/bin/tmux")
	label.Label = "togo"
	if err := Guard(label, real); err == nil {
		t.Error("label togo was accepted")
	}
	foreign := NewStage(base, "okokokok", "/usr/bin/tmux")
	foreign.Label = "work"
	if err := Guard(foreign, real); err == nil {
		t.Error("a label outside the te2e- family was accepted")
	}

	under := NewStage(base, "okokokok", "/usr/bin/tmux")
	under.TogoHome = filepath.Join(realTogo, "run")
	if err := Guard(under, real); err == nil {
		t.Error("TOGO_HOME under the real ~/.togo was accepted")
	}
	same := NewStage(base, "okokokok", "/usr/bin/tmux")
	same.TogoHome = realTogo
	if err := Guard(same, real); err == nil {
		t.Error("TOGO_HOME equal to the real ~/.togo was accepted")
	}

	// A symlink in the sandbox that points into the real ~/.togo.
	linked := NewStage(base, "okokokok", "/usr/bin/tmux")
	if err := os.MkdirAll(linked.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTogo, linked.TogoHome); err != nil {
		t.Fatal(err)
	}
	if err := Guard(linked, real); err == nil {
		t.Error("a symlinked TOGO_HOME into the real ~/.togo was accepted")
	}

	// The real ~/.togo may not exist yet; the check still resolves the parent.
	missing := t.TempDir()
	viaLink := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(missing, viaLink); err != nil {
		t.Fatal(err)
	}
	probe := NewStage(base, "zzzzzzzz", "/usr/bin/tmux")
	probe.TogoHome = filepath.Join(missing, ".togo", "x")
	if err := Guard(probe, viaLink); err == nil {
		t.Error("TOGO_HOME under a not-yet-created real ~/.togo was accepted")
	}
}

func TestRunnerRefusesUnstagedTmux(t *testing.T) {
	st := NewStage(t.TempDir(), "runnerid", "/usr/bin/tmux")
	r := NewRunner(st)
	if _, err := r.Command(t.Context(), "/usr/bin/tmux", "list-sessions"); err == nil {
		t.Error("tmux without -L label was accepted")
	}
	if _, err := r.Command(t.Context(), "/usr/bin/tmux", "-L", "togo", "list-sessions"); err == nil {
		t.Error("tmux with label togo was accepted")
	}
	cmd, err := r.Tmux(t.Context(), "list-sessions")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cmd.Args[1:3], []string{"-L", st.Label}) {
		t.Errorf("tmux args = %q", cmd.Args)
	}
	if !slices.Contains(cmd.Env, "TMUX_TMPDIR="+st.TmuxDir) {
		t.Errorf("tmux env = %q", cmd.Env)
	}
	hist := r.History()
	if len(hist) != 1 {
		t.Fatalf("history = %d entries, want only the accepted run", len(hist))
	}
	if err := Audit(st, hist[0]); err != nil {
		t.Errorf("audit: %v", err)
	}
	bad := Exec{Name: "/usr/bin/tmux", Args: []string{"-L", st.Label, "ls"}, Env: []string{"HOME=/Users/real"}}
	if err := Audit(st, bad); err == nil {
		t.Error("audit accepted an environment without the staged home")
	}
}

func TestStageEnvCarriesTheApprovalLifetimeOnlyWhenSet(t *testing.T) {
	st := NewStage("/tmp", "abcd1234", "/usr/bin/tmux")
	for _, kv := range st.Env() {
		if strings.HasPrefix(kv, "TOGO_TEST_APPROVAL_TTL=") {
			t.Errorf("env sets %q without a lifetime", kv)
		}
	}
	st.ApprovalTTL = 1500 * time.Millisecond
	if !slices.Contains(st.Env(), "TOGO_TEST_APPROVAL_TTL=1.5s") {
		t.Errorf("env lacks the lifetime: %q", st.Env())
	}
}
