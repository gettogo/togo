package e2ehost

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

// Options configure Start.
type Options struct {
	// Base holds the sandbox folder. It defaults to /tmp, which keeps tmux
	// socket paths short enough.
	Base string
	// TogoBin is a built togo binary; it is copied into the sandbox.
	TogoBin string
	// StandinBin, if set, is copied to <sandbox>/bin/togo-standin.
	StandinBin string
	// RealHome is the user's real home, which the guard keeps the sandbox
	// out of. It defaults to the process's home directory.
	RealHome string
	// ApprovalTTL, when positive, shortens the staged helper's approval
	// lifetime (600 s normally). It is set for the whole daemon.
	ApprovalTTL time.Duration
	// StandinTimeScale, when above 1, makes the stand-in agents' pauses that
	// many times shorter (a turn of STORY 24 takes 24 s / scale), for tests
	// that must not wait. Real runs leave it out.
	StandinTimeScale float64
	// RealAgent, when set ("opencode"), stages the real agent found on PATH
	// in place of that agent's stand-in. The key comes from KeyVar in the
	// process environment. RealModel defaults to DefaultRealModel.
	RealAgent string
	RealModel string
	// NoSweep skips the sweep of earlier runs' leftovers.
	NoSweep bool
	// Log receives the tool's own messages; nil discards them.
	Log io.Writer
}

// Contract is the one JSON line printed when the host is ready.
type Contract struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	Root    string `json:"root"`
	SSH     struct {
		Address  string   `json:"address"`
		Port     int      `json:"port"`
		User     string   `json:"user"`
		UserKey  string   `json:"userKey"`
		HostKeys []string `json:"hostKeys"`
	} `json:"ssh"`
	Control struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	} `json:"control"`
	TmuxLabel string `json:"tmuxLabel"`
	TogoHome  string `json:"togoHome"`
	// Env holds the variables the app's test seam reads, ready to pass on
	// verbatim: the key as one line of Base64 over the whole PEM file, host
	// keys as comma-separated SHA256 fingerprints.
	Env map[string]string `json:"env"`
	// RealAgent is set when a real agent runs in place of a stand-in.
	RealAgent *RealAgent `json:"realAgent,omitempty"`
}

// Host is a running sandbox: the staged helper, its SSH server and its
// control endpoint.
type Host struct {
	stage    *Stage
	run      *Runner
	keys     *Keys
	ssh      *SSHServer
	ctl      *control
	lock     *os.File
	real     *RealAgent
	contract Contract
	log      io.Writer

	versionMu sync.Mutex // serialises setReportedVersion

	stopReq  chan struct{}
	stopOnce sync.Once
	downOnce sync.Once
}

// Contract returns the contract line's content.
func (h *Host) Contract() Contract { return h.contract }

// Runner returns the runner that started everything.
func (h *Host) Runner() *Runner { return h.run }

// Stage returns the sandbox layout.
func (h *Host) Stage() *Stage { return h.stage }

// StopRequested is closed when a client asked the host to stop.
func (h *Host) StopRequested() <-chan struct{} { return h.stopReq }

func (h *Host) requestStop() { h.stopOnce.Do(func() { close(h.stopReq) }) }

func (h *Host) logf(format string, a ...any) {
	if h.log != nil {
		fmt.Fprintf(h.log, "togo-e2e-host: "+format+"\n", a...)
	}
}

func newID() (string, error) {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])), nil
}

// Start stages a helper and serves SSH and the control endpoint for it.
func Start(ctx context.Context, opt Options) (*Host, error) {
	if opt.Base == "" {
		opt.Base = "/tmp"
	}
	if opt.RealHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		opt.RealHome = home
	}
	tmuxBin, err := lookTmux()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(opt.TogoBin); err != nil {
		return nil, fmt.Errorf("e2ehost: --togo: %w", err)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	st := NewStage(opt.Base, id, tmuxBin)
	st.ApprovalTTL = opt.ApprovalTTL
	if err := Guard(st, opt.RealHome); err != nil {
		return nil, err
	}
	if !opt.NoSweep {
		Sweep(opt.Base, tmuxBin, opt.RealHome, 5*time.Second, opt.Log)
	}
	h := &Host{stage: st, run: NewRunner(st), log: opt.Log, stopReq: make(chan struct{})}
	if err := h.create(opt); err != nil {
		h.shutdown()
		return nil, err
	}
	if err := h.serve(ctx); err != nil {
		h.shutdown()
		return nil, err
	}
	return h, nil
}

func lookTmux() (string, error) {
	p, err := execLookPath("tmux")
	if err != nil {
		return "", errors.New("e2ehost: tmux is not on PATH")
	}
	return filepath.Abs(p)
}

// create makes the folders, takes the sandbox lock and copies the binaries.
func (h *Host) create(opt Options) error {
	st := h.stage
	if err := os.Mkdir(st.Root, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(st.Root, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	h.lock = lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	for _, d := range []string{st.Home, st.TogoHome, st.TmuxDir, st.BinDir, st.WorkDir, filepath.Dir(st.HelperPath())} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	// Again, now that the folders exist and symlinks would resolve.
	if err := Guard(st, opt.RealHome); err != nil {
		return err
	}
	if err := copyExecutable(opt.TogoBin, st.HelperPath()); err != nil {
		return err
	}
	if err := h.prepareReal(opt); err != nil {
		return err
	}
	if opt.StandinTimeScale > 1 {
		if err := ctl.WriteTimeScale(st.Home, opt.StandinTimeScale); err != nil {
			return err
		}
	}
	if opt.StandinBin != "" {
		return linkStandin(st, opt.StandinBin, opt.RealAgent)
	}
	return nil
}

// standinAgents are the agent names the stand-in program runs as; each gets a
// link in the sandbox's bin folder, first on the staged PATH, so the helper
// finds and starts it as that agent. It matches standin.Agents (a test keeps
// them equal), repeated here so the host does not link the stand-in's code.
var standinAgents = []string{"omp", "opencode"}

// linkStandin copies the stand-in into bin as togo-standin and links it under
// each agent name.
// An agent run for real (skip) is not linked.
func linkStandin(st *Stage, bin, skip string) error {
	dest := filepath.Join(st.BinDir, "togo-standin")
	if err := copyExecutable(bin, dest); err != nil {
		return err
	}
	for _, name := range standinAgents {
		if name == skip {
			continue
		}
		if err := os.Symlink("togo-standin", filepath.Join(st.BinDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func copyExecutable(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// serve starts the helper's daemon, then the SSH server and control endpoint.
func (h *Host) serve(ctx context.Context) error {
	if err := h.run.Call(ctx, "hello", nil, nil); err != nil {
		return fmt.Errorf("e2ehost: the staged helper does not answer: %w", err)
	}
	keys, err := NewKeys()
	if err != nil {
		return err
	}
	h.keys = keys
	if h.ssh, err = ListenSSH(h.stage, h.run, keys); err != nil {
		return err
	}
	if h.ctl, err = listenControl(h); err != nil {
		return err
	}
	c := Contract{Version: 1, ID: h.stage.ID, Root: h.stage.Root, TmuxLabel: h.stage.Label, TogoHome: h.stage.TogoHome}
	c.SSH.Address = "127.0.0.1"
	c.SSH.Port = h.ssh.Port()
	c.SSH.User = SSHUser
	c.SSH.UserKey = keys.UserKeyPEM()
	c.SSH.HostKeys = []string{keys.HostKeyLine()}
	c.Control.URL = h.ctl.url()
	c.Control.Token = h.ctl.token
	c.Env = map[string]string{
		"TOGO_E2E_KEY":           base64.StdEncoding.EncodeToString([]byte(c.SSH.UserKey)),
		"TOGO_E2E_HOSTKEYS":      keys.HostFingerprint(),
		"TOGO_E2E_USER":          c.SSH.User,
		"TOGO_E2E_ADDRESS":       c.SSH.Address,
		"TOGO_E2E_PORT":          strconv.Itoa(c.SSH.Port),
		"TOGO_E2E_CONTROL_URL":   c.Control.URL,
		"TOGO_E2E_CONTROL_TOKEN": c.Control.Token,
	}
	c.RealAgent = h.real
	h.contract = c
	return nil
}

// Stop ends everything: the SSH server, the control endpoint, the staged
// daemon and tmux server, then removes the sandbox. It is safe to call twice.
func (h *Host) Stop() { h.shutdown() }

func (h *Host) shutdown() {
	h.downOnce.Do(func() {
		if h.ssh != nil {
			h.ssh.Close()
		}
		if h.ctl != nil {
			h.ctl.close()
		}
		teardown(h.run, h.stage, h.logf)
		if h.lock != nil {
			h.lock.Close()
		}
		if err := os.RemoveAll(h.stage.Root); err != nil {
			h.logf("removing %s: %v", h.stage.Root, err)
		}
	})
}

// teardown stops the staged daemon and tmux server. It tolerates a sandbox
// that was only partly made.
func teardown(r *Runner, st *Stage, logf func(string, ...any)) {
	stopDaemon(st.TogoHome)
	stopAgentProcesses(st)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd, err := r.Tmux(ctx, "kill-server")
	if err != nil {
		logf("tmux kill-server: %v", err)
		return
	}
	_ = cmd.Run() // "no server running" is the normal outcome when nothing started
	// The helper's taps end when the panes do, just after the server, and
	// write their counters until then: the folder is removed after them.
	stopProcesses(st.Root)
}
