package e2ehost

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Exec records one process the tool started.
type Exec struct {
	Name string
	Args []string
	Env  []string
	Dir  string
}

// Runner builds every command the tool runs, with the staged environment,
// refuses ones that would reach outside the sandbox, and keeps a record so a
// test can check afterwards.
type Runner struct {
	stage *Stage
	mu    sync.Mutex
	hist  []Exec
}

// NewRunner returns a runner for st.
func NewRunner(st *Stage) *Runner { return &Runner{stage: st} }

// Command returns cmd with the staged environment and the sandbox's work
// directory. It errors for tmux without the staged label.
func (r *Runner) Command(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	return r.CommandWithEnv(ctx, nil, name, args...)
}

// CommandWithEnv is Command with extra variables after the staged ones, for
// what an SSH client may set (TERM, LANG, LC_*). Audit refuses any other.
func (r *Runner) CommandWithEnv(ctx context.Context, extra []string, name string, args ...string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(r.stage.Env(), extra...)
	cmd.Dir = r.stage.WorkDir
	rec := Exec{Name: name, Args: slices.Clone(args), Env: slices.Clone(cmd.Env), Dir: cmd.Dir}
	if err := Audit(r.stage, rec); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.hist = append(r.hist, rec)
	r.mu.Unlock()
	return cmd, nil
}

// Tmux runs tmux against the staged server only.
func (r *Runner) Tmux(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return r.Command(ctx, r.stage.TmuxBin, append([]string{"-L", r.stage.Label}, args...)...)
}

// Togo runs the staged helper binary.
func (r *Runner) Togo(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return r.Command(ctx, r.stage.HelperPath(), args...)
}

// History returns every command the runner accepted.
func (r *Runner) History() []Exec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.hist)
}

// Audit reports why rec could reach outside the sandbox: an environment that
// is not the staged one, or tmux without the staged label and socket directory.
// Variables the SSH client may set (TERM, LANG, LC_*) are the only additions.
func Audit(st *Stage, rec Exec) error {
	have := map[string]string{}
	for _, kv := range rec.Env {
		k, v, _ := strings.Cut(kv, "=")
		have[k] = v
	}
	for _, kv := range st.Env() {
		k, v, _ := strings.Cut(kv, "=")
		if got, ok := have[k]; !ok || (got != v && k != "LANG") {
			return fmt.Errorf("e2ehost: %s runs with %s=%q, want %q", rec.Name, k, got, v)
		}
	}
	for k := range have {
		switch {
		case k == "TMUX" || k == "TMUX_PANE":
			return fmt.Errorf("e2ehost: %s inherits %s", rec.Name, k)
		case k == "TERM" || k == "LANG" || strings.HasPrefix(k, "LC_"):
		case !slices.ContainsFunc(st.Env(), func(kv string) bool { return strings.HasPrefix(kv, k+"=") }):
			return fmt.Errorf("e2ehost: %s runs with unstaged variable %s", rec.Name, k)
		}
	}
	if filepath.Base(rec.Name) == "tmux" {
		if len(rec.Args) < 2 || rec.Args[0] != "-L" || rec.Args[1] != st.Label || st.Label == "togo" {
			return fmt.Errorf("e2ehost: tmux started without the staged label %s: %q", st.Label, rec.Args)
		}
		if have["TMUX_TMPDIR"] != st.TmuxDir {
			return fmt.Errorf("e2ehost: tmux started without the staged socket directory")
		}
	}
	return nil
}
