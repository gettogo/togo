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

// Up starts the preview: sweep dead previews, lay out a fresh sandbox,
// start the daemon detached with the workspace on against the sandbox
// home and label, seat the jobs through the daemon's own session.create,
// and return once the daemon answers a workspace hello on its socket.
// The caller owns the returned Preview and must Down it (SIGTERM/SIGINT
// on the launcher runs Down).
func Up(ctx context.Context, opt Options) (*Preview, error) {
	started := time.Now()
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
	// /tmp is a symlink to /private/tmp on the Mac. Everything downstream
	// - the socket paths, the marker, tmux's TMPDIR - must use one
	// canonical name or teardown and sweep keep disagreeing about which
	// folder a sandbox is.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	} else if dir, err := filepath.EvalSymlinks(filepath.Dir(root)); err == nil {
		root = filepath.Join(dir, filepath.Base(root))
	}
	p := &Preview{log: opt.Log, started: started}
	if !opt.NoSweep {
		sweepDead(opt.Log, root)
	}
	if err := p.layout(root); err != nil {
		return nil, err
	}
	if err := guardSandbox(root); err != nil {
		return nil, err
	}
	if err := p.mkdir(); err != nil {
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
	daemonLog, err := os.OpenFile(filepath.Join(p.root, "daemon.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer daemonLog.Close()
	// Without the caller's own tmux in it.
	daemonEnv := append(killEnv(p.root),
		"HOME="+p.home, "TOGO_HOME="+p.togoHome, "TOGO_TMUX_LABEL="+p.label,
		"TMUX_TMPDIR="+p.root, "TOGO_WORKSPACE=1", "TOGO_TEST_AWAKE_OFF=1",
		"PATH="+p.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var daemonCmd *exec.Cmd
	start := func() error {
		daemonCmd = exec.Command(opt.TogoBin, "daemon")
		daemonCmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		daemonCmd.Env = daemonEnv
		daemonCmd.Stderr = daemonLog
		return daemonCmd.Start()
	}
	conn, err := daemon.Connect(ctx, p.socket, start, 90*time.Second)
	if err != nil {
		// Connect calls start once; if the daemon started but never
		// greeted, it is ours and it must not outlive this failure.
		p.reap()
		return nil, err
	}
	defer conn.Close()
	if daemonCmd != nil && daemonCmd.Process != nil {
		go func() { _ = daemonCmd.Wait() }()
	}
	cl, err := openWorkspace(ctx, p.socket)
	if err != nil {
		p.abort()
		return nil, err
	}
	p.conn = cl
	p.readPid()
	if err := p.writeMarker(); err != nil {
		p.abort()
		return nil, err
	}
	jobs := opt.Jobs
	if len(jobs) == 0 {
		jobs = DefaultJobs()
	}
	p.jobs = jobs
	if err := seat(ctx, p, jobs); err != nil {
		p.abort()
		return nil, err
	}
	logf(p.log, "preview up on %s (label %s)", p.socket, p.label)
	return p, nil
}

// Contract is what a client needs to dial the preview: everything to
// reach it and nothing it has to guess.
func (p *Preview) Contract() Contract {
	env := map[string]string{
		"TOGO_HOME": p.togoHome, "TOGO_TMUX_LABEL": p.label,
		"TOGO_WORKSPACE": "1", "HOME": p.home,
	}
	return Contract{Sandbox: p.root, TogoHome: p.togoHome, Label: p.label,
		Socket: p.socket, Workspace: true, Jobs: p.jobs, Env: env}
}

// WaitReady polls the workspace view until every seated session has at
// least one message - a bare conversation sitting in loading is not a
// row a window could show - and names the jobs still empty when the
// budget runs out. Someone waiting on this is waiting to open a
// window, so the budget is two minutes, not eight.
func (p *Preview) WaitReady(ctx context.Context) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		counts, err := p.messagesOf()
		if err != nil {
			return err
		}
		var missing []string
		for i, id := range p.created {
			if counts[id] == 0 && i < len(p.jobs) {
				missing = append(missing, fmt.Sprintf("%s/%s %q",
					p.jobs[i].Agent, p.jobs[i].Project, Stories[i].Title))
			}
		}
		if len(missing) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("preview: no messages yet for %d of %d jobs: %v",
				len(missing), len(p.created), strings.Join(missing, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// WatchDaemon returns when the preview's daemon stops answering on its
// socket, so a launcher blocked waiting for a signal also unblocks when
// someone else downed the sandbox out from under it.
func (p *Preview) WatchDaemon(ctx context.Context) error {
	for {
		if !socketAnswers(p.socket) {
			return fmt.Errorf("daemon stopped answering on %s", p.socket)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// projectDir is the folder the job's agent runs in: the project folder
// itself, because the engine names a project after the last folder of
// the cwd, so every job of atlas must work in projects/atlas. pi desks
// in one folder share one behavior file; seat serializes them.
func (p *Preview) projectDir(job Job) (string, error) {
	dir := filepath.Join(p.home, "projects", job.Project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// mkdir creates the sandbox's fixed folders.
func (p *Preview) mkdir() error {
	for _, name := range ProjectNames {
		if err := os.MkdirAll(filepath.Join(p.home, "projects", name), 0o755); err != nil {
			return err
		}
	}
	for _, dir := range []string{p.togoHome, filepath.Join(p.togoHome, "run"), p.bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// readPid records the daemon pid from the sandbox's own pidfile; the
// daemon writes it before it answers anything.
func (p *Preview) readPid() {
	if p.pid > 0 {
		return
	}
	if raw, err := os.ReadFile(daemon.PIDPath(p.togoHome)); err == nil {
		fmt.Sscanf(string(raw), "%d", &p.pid)
	}
}

// abort takes the whole preview apart when a bring-up step fails after
// the daemon started, so a failed up never leaves a preview running with
// nobody owning it.
func (p *Preview) abort() {
	if p.conn != nil {
		p.conn.c.Close()
	}
	p.reap()
}

// reap runs the same verified teardown Down uses, for the sandbox Up is
// bringing up and therefore owns.
func (p *Preview) reap() {
	m := markerFile{Version: 1, Label: labelFor(filepath.Base(p.root)),
		Home: p.home, TogoHome: p.togoHome, Root: p.root, Socket: p.socket,
		Started: p.started}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_ = stopDaemon(ctx, &m)
	stopStrays(&m)
	killTmux(&m)
	if guardSandbox(m.Root) == nil {
		_ = os.RemoveAll(m.Root)
	}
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

// launcherLives reports whether the preview's own launcher is still
// running. A bare pid check is not enough - pids are recycled - so the
// process must also have started no later than the marker was written
// (the marker is written by the launcher itself, after startup) and no
// earlier than ten minutes before it, which a recycled long-lived
// process never satisfies. ps lstart is local-zone, English under
// LC_ALL=C, and parsed accordingly.
func launcherLives(m *markerFile) bool {
	if m.Launcher <= 0 || syscall.Kill(m.Launcher, 0) != nil {
		return false
	}
	cmd := exec.Command("ps", "-p", strconv.Itoa(m.Launcher), "-o", "lstart=,command=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	fields := strings.Fields(string(out))
	if len(fields) < 6 {
		return false
	}
	started, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006",
		strings.Join(fields[:5], " "), time.Local)
	if err != nil {
		return false
	}
	return !started.After(m.Started.Add(time.Minute)) &&
		!started.Before(m.Started.Add(-10*time.Minute))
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

// sweepDead reaps previews nobody owns any more: a folder is touched
// only when it carries this user's own valid marker, is a plain folder
// rather than a link, and its launcher AND its daemon are both gone.
// A folder with no marker - someone else's tgp-* guess, a sandbox whose
// teardown was itself interrupted - is only named, never removed,
// because nothing inside a marker-less folder is provably ours.
func sweepDead(log func(string, ...any), mine string) {
	dirs, _ := filepath.Glob(filepath.Join("/tmp", sandboxPrefix+"*"))
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() ||
			info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			continue
		}
		if mine != "" {
			if same, err := os.Lstat(mine); err == nil && os.SameFile(info, same) {
				continue // the folder this very up just created
			}
		}
		m, err := readMarker(dir)
		if err != nil {
			logf(log, "leaving marker-less folder %s: %v", dir, err)
			continue
		}
		if launcherLives(m) || daemonAt(m, currentDaemonPid(m)) {
			continue
		}
		logf(log, "sweeping dead preview %s", m.Root)
		if err := Down(context.Background(), m.Root); err != nil {
			logf(log, "sweep %s: %v", m.Root, err)
		}
	}
}
