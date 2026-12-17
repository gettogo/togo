package preview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/rpc"
	"golang.org/x/sys/unix"
)

// Up starts the preview: sweep dead previews, make a fresh sandbox
// folder (exclusively: an existing one is refused), lay out its fixed
// folders and write its marker before anything starts, stage the
// stand-ins, start the daemon detached with an environment of its own,
// seat the jobs through the daemon's own session.create, and return.
// Any failure after the marker exists takes down what this run started
// and removes the folder this run made; a failure before it removes
// only that folder. The caller owns the returned Preview and must Down
// it.
func Up(ctx context.Context, opt Options) (*Preview, error) {
	started := time.Now()
	if opt.TogoBin == "" || opt.PiBin == "" || opt.PreviewBin == "" {
		return nil, fmt.Errorf("preview: PreviewBin, TogoBin and PiBin are required")
	}
	jobs := jobsOf(opt)
	for i, job := range jobs {
		if !validSpecial(job.Special) {
			return nil, fmt.Errorf("job %d: unknown special %q", i, job.Special)
		}
	}
	if hasNonPi(jobs) && opt.StandinBin == "" {
		return nil, fmt.Errorf("preview: omp and opencode jobs need StandinBin")
	}
	tmuxBin, err := findTmux()
	if err != nil {
		return nil, err
	}
	if !opt.NoSweep {
		sweepDead(opt.Log)
	}
	root, made, err := makeRoot(opt.Root)
	if err != nil {
		return nil, err
	}
	logf(opt.Log, "made the sandbox folder %s", root)
	p := &Preview{log: opt.Log, started: started, made: made, jobs: jobs}
	if err := p.layout(root); err != nil {
		return nil, p.removeMade(err)
	}
	if err := p.mkdir(); err != nil {
		return nil, p.removeMade(err)
	}
	run, err := newRun()
	if err != nil {
		return nil, p.removeMade(err)
	}
	p.m.Run, p.m.Launcher, p.m.Started = run, os.Getpid(), started
	if err := writeMarker(p.m); err != nil {
		return nil, p.removeMade(err)
	}
	// From here on the marker names everything: every failure unwinds
	// through the same verified teardown down uses.
	if err := p.stage(opt); err != nil {
		return nil, p.unwind(err)
	}
	p.env = helperEnv(&p.m, tmuxBin)
	if err := p.startDaemon(ctx, opt.PreviewBin, opt.TogoBin); err != nil {
		return nil, p.unwind(err)
	}
	logf(p.log, "the helper answers on %s", p.socket)
	cl, err := openWorkspace(ctx, p.socket)
	if err != nil {
		return nil, p.unwind(err)
	}
	p.conn = cl
	logf(p.log, "seating %d jobs", len(jobs))
	if err := seat(ctx, p, jobs); err != nil {
		return nil, p.unwind(err)
	}
	return p, nil
}

// makeRoot makes the sandbox folder, exclusively: a fresh name under the
// real /tmp, or the one asked for if it does not exist yet. It returns
// the folder as made, so nothing but this folder is ever removed on a
// failure.
func makeRoot(want string) (string, os.FileInfo, error) {
	var root string
	if want == "" {
		dir, err := os.MkdirTemp(tmpRoot(), sandboxPrefix)
		if err != nil {
			return "", nil, err
		}
		root = dir
	} else {
		r, err := canonRoot(want)
		if err != nil {
			return "", nil, err
		}
		if err := os.Mkdir(r, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return "", nil, fmt.Errorf("%s already exists: up makes its own sandbox folder and never uses one it did not make", want)
			}
			return "", nil, err
		}
		root = r
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", nil, err
	}
	return root, info, nil
}

// removeMade removes the sandbox folder after a failure before anything
// started, and only if it is still the very folder this run made.
func (p *Preview) removeMade(cause error) error {
	now, err := os.Lstat(p.root)
	if err != nil || !os.SameFile(now, p.made) || now.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w; %s is no longer the folder this run made and stays", cause, p.root)
	}
	if err := os.RemoveAll(p.root); err != nil {
		return fmt.Errorf("%w; removing %s: %v", cause, p.root, err)
	}
	logf(p.log, "removed %s", p.root)
	return cause
}

// unwind takes apart what this run started, once the marker exists.
func (p *Preview) unwind(cause error) error {
	if p.conn != nil {
		p.conn.c.Close()
	}
	p.stopChild()
	logf(p.log, "bring-up failed: %v", cause)
	m, err := checkLayout(p.root)
	if err != nil {
		return fmt.Errorf("%w; the sandbox could not be checked and stays: %v", cause, err)
	}
	if m.Run != p.m.Run {
		return fmt.Errorf("%w; %s holds another run now and stays", cause, p.root)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := teardown(ctx, m, p.made, p.log); err != nil {
		return fmt.Errorf("%w; taking it down failed too (%v): run togo-preview down --sandbox %s", cause, err, p.root)
	}
	return cause
}

// stage copies the stand-ins into the sandbox's bin folder.
func (p *Preview) stage(opt Options) error {
	logf(p.log, "staging the stand-in agents in %s", p.bin)
	if err := stageBin(opt.PiBin, filepath.Join(p.bin, "pi")); err != nil {
		return fmt.Errorf("staging the pi stand-in: %w", err)
	}
	if opt.StandinBin != "" {
		for _, name := range []string{"omp", "opencode"} {
			if err := stageBin(opt.StandinBin, filepath.Join(p.bin, name)); err != nil {
				return fmt.Errorf("staging the %s stand-in: %w", name, err)
			}
		}
	}
	return nil
}

// startDaemon starts the helper detached in its own session, with the
// sandbox's environment only, through the launch step (launch.go), and
// waits until it greets on its socket. The child's handle is kept so a
// failed bring-up can stop and reap it.
func (p *Preview) startDaemon(ctx context.Context, previewBin, togoBin string) error {
	logf(p.log, "starting the helper")
	daemonLog, err := os.OpenFile(filepath.Join(p.root, "daemon.log"),
		os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer daemonLog.Close()
	start := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		cmd := exec.Command(previewBin, "launch", "--sandbox", p.root, "--run", p.m.Run, "--togo", togoBin)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Env = envList(p.env)
		cmd.Dir = p.home
		cmd.Stderr = daemonLog
		if err := cmd.Start(); err != nil {
			return err
		}
		p.child, p.childDone = cmd.Process, make(chan struct{})
		go func(done chan struct{}) { _ = cmd.Wait(); close(done) }(p.childDone)
		return nil
	}
	conn, err := daemon.Connect(ctx, p.socket, start, 90*time.Second)
	if err != nil {
		return fmt.Errorf("the helper did not start: %w", err)
	}
	conn.Close()
	return nil
}

// stopChild stops and reaps the helper this run started, if it still
// runs: the launch is called off first, so a step not yet past its check
// refuses on its own.
func (p *Preview) stopChild() {
	if p.child == nil {
		return
	}
	_ = callOff(&p.m)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		select {
		case <-p.childDone:
			return
		default:
		}
		// Not reaped yet, so the pid is still this child's: its whole
		// group once while it leads its session, else the child alone.
		if sid, err := unix.Getsid(p.child.Pid); err == nil && sid == p.child.Pid {
			_ = syscall.Kill(-p.child.Pid, sig)
		} else {
			_ = p.child.Signal(sig)
		}
		select {
		case <-p.childDone:
			return
		case <-time.After(10 * time.Second):
		}
	}
}

// Contract is what a client needs to dial the preview, and to start the
// same helper again by hand: the environment is exactly the helper's.
func (p *Preview) Contract() Contract {
	env := make(map[string]string, len(p.env))
	for k, v := range p.env {
		env[k] = v
	}
	return Contract{Sandbox: p.root, TogoHome: p.togoHome, Label: p.label,
		Socket: p.socket, Workspace: true, Jobs: p.jobs, Env: env}
}

// WatchDaemon returns when the preview's daemon stops answering on its
// socket, so a launcher blocked waiting for a signal also unblocks when
// someone else downed the sandbox out from under it.
func (p *Preview) WatchDaemon(ctx context.Context) error {
	for {
		if !socketAnswers(p.socket) {
			return fmt.Errorf("the helper stopped answering on %s", p.socket)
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
// the cwd, so every job of atlas must work in projects/atlas.
func (p *Preview) projectDir(job Job) string {
	return filepath.Join(p.home, "projects", job.Project)
}

// mkdir creates the sandbox's fixed folders inside the folder this run
// made; none of them may exist yet.
func (p *Preview) mkdir() error {
	for _, dir := range []string{p.home, p.togoHome, p.m.run(), p.bin, p.m.tmpDir(),
		filepath.Join(p.home, "projects")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	for _, name := range ProjectNames {
		if err := os.Mkdir(filepath.Join(p.home, "projects", name), 0o755); err != nil {
			return err
		}
	}
	return nil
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
			cl, herr := helloWorkspace(c)
			if herr == nil {
				return cl, nil
			}
			c.Close()
			err = herr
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

// socketAnswers greets the daemon on its socket: a live preview is one
// whose daemon still answers hello. It opens nothing; a probe must not
// look like a client.
func socketAnswers(socket string) bool {
	c, err := net.DialTimeout("unix", socket, 2*time.Second)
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

// Run is this preview's identity; DownRun takes only this run down.
func (p *Preview) Run() string { return p.m.Run }
