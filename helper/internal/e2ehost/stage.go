package e2ehost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// LabelPrefix starts every tmux label this tool uses.
const LabelPrefix = "te2e-"

// DirPrefix starts every sandbox folder name.
const DirPrefix = "togo-e2e-"

// Stage describes one sandbox: its folders and the names the staged helper
// and tmux server use.
type Stage struct {
	ID       string
	Root     string // <base>/togo-e2e-<id>
	Home     string // HOME
	TogoHome string // TOGO_HOME
	TmuxDir  string // TMUX_TMPDIR
	BinDir   string // first on PATH; stand-in agents go here
	WorkDir  string // working directory of everything the SSH server runs
	Label    string // tmux -L label and TOGO_TMUX_LABEL
	TmuxBin  string // absolute path of the real tmux
	// ApprovalTTL, when positive, is how long the staged helper keeps an
	// approval open (TOGO_TEST_APPROVAL_TTL); zero keeps the normal lifetime.
	ApprovalTTL time.Duration
	// RealAgent names a real agent staged in place of its stand-in. It puts
	// the agent's config and data folders inside the sandbox.
	RealAgent string
	// AgentEnv holds extra variables for the staged environment, such as the
	// real agent's API key. They never reach a log or a file.
	AgentEnv []string
}

// NewStage lays out the paths for id under base. It creates nothing. base is
// /tmp in practice: tmux socket paths must fit in sun_path.
func NewStage(base, id, tmuxBin string) *Stage {
	root := filepath.Join(base, DirPrefix+id)
	return &Stage{
		ID:       id,
		Root:     root,
		Home:     filepath.Join(root, "home"),
		TogoHome: filepath.Join(root, "togo"),
		TmuxDir:  filepath.Join(root, "tmux"),
		BinDir:   filepath.Join(root, "bin"),
		WorkDir:  filepath.Join(root, "work"),
		Label:    LabelPrefix + id,
		TmuxBin:  tmuxBin,
	}
}

// HelperPath is where the staged togo binary lives, the first place the app's
// serve command looks.
func (s *Stage) HelperPath() string {
	return filepath.Join(s.Home, ".togo", "bin", "togo")
}

// Lang is the UTF-8 locale the staged environment uses.
func Lang() string {
	if runtime.GOOS == "darwin" {
		return "en_US.UTF-8"
	}
	return "C.UTF-8"
}

// Env is the whole environment of everything the tool runs. It starts from
// nothing: no TMUX, no user PATH, no other variable of the caller.
func (s *Stage) Env() []string {
	path := []string{s.BinDir, "/usr/bin", "/bin"}
	if s.TmuxBin != "" {
		if dir := filepath.Dir(s.TmuxBin); dir != "/usr/bin" && dir != "/bin" {
			path = append(path, dir)
		}
	}
	env := []string{
		"HOME=" + s.Home,
		"TOGO_HOME=" + s.TogoHome,
		"TOGO_TMUX_LABEL=" + s.Label,
		"TMUX_TMPDIR=" + s.TmuxDir,
		"SHELL=/bin/sh",
		"PATH=" + strings.Join(path, ":"),
		"LANG=" + Lang(),
		// Never hold the real machine awake or read its power state.
		"TOGO_TEST_AWAKE_OFF=1",
	}
	if s.ApprovalTTL > 0 {
		env = append(env, "TOGO_TEST_APPROVAL_TTL="+s.ApprovalTTL.String())
	}
	if s.RealAgent != "" {
		// A real agent keeps its config, sessions and credentials under the
		// XDG folders; point every one inside the sandbox.
		env = append(env,
			"XDG_CONFIG_HOME="+s.XDGConfig(),
			"XDG_DATA_HOME="+s.XDGData(),
			"XDG_CACHE_HOME="+s.XDGCache(),
			"XDG_STATE_HOME="+s.XDGState())
		env = append(env, s.AgentEnv...)
	}
	return env
}

// XDGConfig, XDGData, XDGCache and XDGState are the sandbox's XDG folders.
func (s *Stage) XDGConfig() string { return filepath.Join(s.Home, ".config") }
func (s *Stage) XDGData() string   { return filepath.Join(s.Home, ".local", "share") }
func (s *Stage) XDGCache() string  { return filepath.Join(s.Home, ".cache") }
func (s *Stage) XDGState() string  { return filepath.Join(s.Home, ".local", "state") }

// Guard refuses a stage that could reach the user's real setup: a TOGO_HOME
// or HOME that resolves, after symlinks, to or under realHome/.togo, or a tmux
// label that is not in this tool's family (which keeps "togo", the live
// server, out).
func Guard(s *Stage, realHome string) error {
	if s.Label == "togo" || !strings.HasPrefix(s.Label, LabelPrefix) || len(s.Label) == len(LabelPrefix) {
		return fmt.Errorf("e2ehost: tmux label %q is not a %s label", s.Label, LabelPrefix+"<id>")
	}
	if realHome == "" {
		return errors.New("e2ehost: cannot tell the real home directory")
	}
	realTogo, err := resolve(filepath.Join(realHome, ".togo"))
	if err != nil {
		return err
	}
	for name, p := range map[string]string{"TOGO_HOME": s.TogoHome, "HOME": s.Home} {
		got, err := resolve(p)
		if err != nil {
			return err
		}
		if within(got, realTogo) {
			return fmt.Errorf("e2ehost: %s %s resolves to %s, inside the real %s", name, p, got, realTogo)
		}
	}
	return nil
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolve follows symlinks in p even when its last parts do not exist yet, by
// resolving the deepest existing ancestor and appending the rest.
func resolve(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rest := ""
	for cur := p; ; cur = filepath.Dir(cur) {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if filepath.Dir(cur) == cur {
			return p, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
	}
}
