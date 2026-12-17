package preview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/rpc"
)

// Up starts the preview: sweep older crashed previews, lay out a fresh
// sandbox, start the daemon detached with the workspace on against the
// sandbox home and label, seat the jobs through the daemon's own
// session.create, and return once the daemon answers hello on its
// socket. The caller must Down what Up returns.
func Up(ctx context.Context, opt Options) (*Preview, error) {
	if opt.TogoBin == "" || opt.PiBin == "" {
		return nil, fmt.Errorf("preview: TogoBin and PiBin are required")
	}
	root := opt.Root
	if root == "" {
		dir, err := os.MkdirTemp("/tmp", sandboxPrefix)
		if err != nil {
			return nil, err
		}
		root = dir
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if !opt.NoSweep {
		sweepDead(opt.Log)
	}
	p := &Preview{log: opt.Log}
	if err := p.layout(root); err != nil {
		return nil, err
	}
	for _, name := range ProjectNames {
		if err := os.MkdirAll(filepath.Join(p.home, "projects", name), 0o755); err != nil {
			return nil, err
		}
	}
	for _, dir := range []string{p.togoHome, p.bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Join(p.togoHome, "run"), 0o700); err != nil {
		return nil, err
	}
	if err := stageBin(opt.PiBin, filepath.Join(p.bin, "pi")); err != nil {
		return nil, err
	}
	if opt.StandinBin != "" {
		for _, name := range []string{"omp", "opencode"} {
			if err := stageBin(opt.StandinBin, filepath.Join(p.bin, name)); err != nil {
				return nil, err
			}
		}
	} else if hasNonPi(jobsOf(opt)) {
		return nil, fmt.Errorf("preview: omp and opencode jobs need StandinBin")
	}
	daemonLog, err := os.OpenFile(filepath.Join(root, "daemon.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer daemonLog.Close()
	daemonEnv := append(os.Environ(),
		"HOME="+p.home, "TOGO_HOME="+p.togoHome, "TOGO_TMUX_LABEL="+p.label,
		"TMUX_TMPDIR="+p.root, "TOGO_WORKSPACE=1", "TOGO_TEST_AWAKE_OFF=1",
		"PATH="+p.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := func() error {
		cmd := exec.Command(opt.TogoBin, "daemon")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Env = daemonEnv
		cmd.Stderr = daemonLog
		return cmd.Start()
	}
	conn, err := daemon.Connect(ctx, p.socket, start, 90*time.Second)
	if err != nil {
		return nil, err
	}
	conn.Close()
	cl, err := openWorkspace(ctx, p.socket)
	if err != nil {
		p.abort()
		return nil, err
	}
	p.conn = cl
	if raw, err := os.ReadFile(daemon.PIDPath(p.togoHome)); err == nil {
		fmt.Sscanf(string(raw), "%d", &p.pid)
	}
	if err := p.writeMarker(); err != nil {
		p.abort()
		return nil, err
	}
	jobs := opt.Jobs
	if len(jobs) == 0 {
		jobs = DefaultJobs()
	}
	if err := seat(ctx, cl, p, jobs); err != nil {
		p.abort()
		return nil, err
	}
	p.jobs = jobs
	logf(p.log, "preview up on %s (label %s)", p.socket, p.label)
	return p, nil
}

// Contract is the ready line's content: everything a client needs to
// dial this preview and nothing it has to guess.
func (p *Preview) Contract() Contract {
	env := map[string]string{
		"TOGO_HOME": p.togoHome, "TOGO_TMUX_LABEL": p.label,
		"TOGO_WORKSPACE": "1", "HOME": p.home,
	}
	return Contract{Sandbox: p.root, TogoHome: p.togoHome, Label: p.label,
		Socket: p.socket, Workspace: true, Jobs: p.jobs, Env: env}
}

// WaitReady polls the workspace view until every seated job shows its
// conversation, so a caller can trust the ready line the moment it
// prints. The engine serves managed sessions in small rounds on a
// minute scale, so the poll gets a generous budget.
func (p *Preview) WaitReady(ctx context.Context) error {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		seen, err := p.conversationsSeen()
		if err != nil {
			return err
		}
		if seen >= len(p.jobs) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("preview: %d of %d sessions surfaced in time", seen, len(p.jobs))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// projectDir returns a job's project folder inside the sandbox.
func (p *Preview) projectDir(name string) (string, error) {
	dir := filepath.Join(p.home, "projects", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// stageBin copies a binary into the sandbox under a fixed name and
// marks it executable; the pane PATH then resolves agents to it.
func stageBin(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0o755); err != nil {
		return err
	}

	return nil
}

// abort takes back the daemon Up started when a later step fails, so a
// failed bring-up never leaves a preview running with nobody owning it.
func (p *Preview) abort() {
	if p.conn != nil {
		p.conn.c.Close()
	}
	if p.pid > 0 && syscall.Kill(p.pid, 0) == nil {
		_ = syscall.Kill(-p.pid, syscall.SIGTERM)
		if !waitLockFree(p.togoHome, 15*time.Second) && syscall.Kill(p.pid, 0) == nil {
			_ = syscall.Kill(-p.pid, syscall.SIGKILL)
			waitLockFree(p.togoHome, 10*time.Second)
		}
	}
	_ = exec.Command("tmux", "-L", p.label, "kill-server").Run()
	_ = os.RemoveAll(p.root)
}

// openWorkspace completes the handshake on a fresh connection, retrying
// while the daemon finishes attaching its workspace store: the socket
// answers hello from the moment it binds, but workspace routes exist
// only once the store is open, and a too-early call is answered
// "method not found".
func openWorkspace(ctx context.Context, socket string) (*client, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		c, err := daemon.Connect(ctx, socket, func() error {
			return errNoDaemon
		}, 2*time.Second)
		if err == nil {
			cl, err := helloWorkspace(c)
			if err == nil {
				return cl, nil
			}
			c.Close()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("workspace handshake: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

var errNoDaemon = errors.New("daemon not up")

// launcherLives reports whether the preview's own launcher process is
// still running. A bare pid kill-check is not enough: pids are recycled
// fast enough for a dead preview to look owned by someone else, so the
// process must have started when the marker says the launcher did.
func launcherLives(m *markerFile) bool {
	if m.Launcher <= 0 || syscall.Kill(m.Launcher, 0) != nil {
		return false
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(m.Launcher), "-o", "lstart=").Output()
	if err != nil {
		return false
	}
	started, err := time.Parse("Mon Jan _2 15:04:05 2006", strings.TrimSpace(string(out)))
	if err != nil {
		return false
	}
	return m.Started.Sub(started) < 30*time.Second && started.Sub(m.Started) < 30*time.Second
}

// socketAnswers greets the daemon on its socket: a live preview is one
// whose daemon still answers hello. It opens nothing; a probe must not
// look like a client.
func socketAnswers(socket string) bool {
	c, err := net.Dial("unix", socket)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	probe := `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"togo-preview-probe","version":"0"},"capabilities":[]}}`
	if rpc.WriteFrame(c, []byte(probe)) != nil {
		return false
	}
	_, err = rpc.ReadFrame(c)
	return err == nil
}

// sweepDead tears down previews whose launcher is gone (a demo killed
// mid-run leaves its sandbox behind) or whose daemon no longer greets:
// the next up clears them rather than stacking sandboxes.
func sweepDead(log func(string, ...any)) {
	dirs, _ := filepath.Glob(filepath.Join("/tmp", sandboxPrefix+"*"))
	for _, dir := range dirs {
		m, err := readMarker(dir)
		if err != nil {
			// A marker-less folder is a sandbox whose bring-up died
			// before the marker was written, or whose teardown was
			// itself killed. It belongs to no running preview, so an
			// old one goes; a fresh one might still be mid-setup.
			if info, err := os.Stat(dir); err == nil && time.Since(info.ModTime()) > time.Hour {
				logf(log, "sweeping marker-less sandbox %s", dir)
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if launcherLives(m) && socketAnswers(m.Socket) {
			continue
		}
		logf(log, "sweeping dead preview %s", dir)
		if err := Down(context.Background(), dir); err != nil {
			logf(log, "sweep %s: %v", dir, err)
		}
	}
}
