// Package e2e runs the crash and misuse scenarios against the real helper
// binary: a built cmd/togo, started exactly as a host starts it, driven over
// the framed JSON-RPC stream with raw bytes.
//
// The misuse half (oversized, malformed, duplicate and out-of-order input on
// the wire) is here now. The kill half follows the plan's order: once the
// terminal-session and delivery work lands, the store trial's kill tests get
// carried over against this same started helper.
package e2e

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"crypto/rand"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

var (
	builtMu  sync.Mutex
	builtDir string
	builtBin string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtDir != "" {
		os.RemoveAll(builtDir)
	}
	os.Exit(code)
}

// baseEnv is the inherited environment with the harness's own switches
// removed: TOGO_WORKSPACE exported in somebody's shell must not flip a
// switch-off daemon on, and the e2e pins belong to this process only.
func baseEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TOGO_WORKSPACE=") || strings.HasPrefix(kv, "TOGO_E2E_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// togoBinary builds cmd/togo once for the package's tests.
func togoBinary(t *testing.T) string {
	t.Helper()
	builtMu.Lock()
	defer builtMu.Unlock()
	if builtBin != "" {
		return builtBin
	}
	dir, err := os.MkdirTemp("", "e2e-bin-")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "togo")
	if out, err := exec.Command("go", "build", "-o", bin, "../../../cmd/togo").CombinedOutput(); err != nil {
		t.Fatalf("go build cmd/togo: %v\n%s", err, out)
	}
	builtDir, builtBin = dir, bin
	return bin
}

// helper is one started `togo serve --stdio`, with an empty home of its own.
// The home may hold a detached daemon it started for want of a socket; the
// cleanup asks that daemon to exit when idle, then removes the home.
type helper struct {
	t          *testing.T
	cmd        *exec.Cmd
	in         io.Writer // frames in
	raw        *os.File  // write side, for half-closes
	out        *os.File  // read side of the helper's stdout
	home       string
	cmdNonce   string   // keeps every commandId this helper sends unique
	frameLimit int      // when set, every frame must stay this small
	pend       [][]byte // event frames read while waiting for another id
}

// startHelper starts serve --stdio against an isolated $TOGO_HOME. serve
// tries the daemon socket first; with an empty home it starts the daemon in
// front of it, which is exactly what a real host does on first use.
func startHelper(t *testing.T) *helper {
	return startHelperBase(t, nil)
}

// stop kills the started child, ends the home's daemon for good, and
// releases the pipes.
func (h *helper) stop() {
	if h.cmd.Process != nil {
		h.cmd.Process.Kill()
	}
	h.raw.Close()
	h.out.Close()
	h.cmd.Wait()
	h.quiesceDaemon()
	if os.Getenv("TOGO_E2E_HOME") == "" {
		os.RemoveAll(h.home)
	}
}

// quiesceDaemon ends the home's daemon politely and proves it ended. A
// daemon that ignores the request is killed by pid file while the home
// (and its pid file) still exist; one that survives even that fails the
// case instead of leaking quietly into the next.
func (h *helper) quiesceDaemon() {
	if !socketAnswers(h.home) {
		return // nothing was ever listening here
	}
	shutdownDaemonBest(h.home)
	if awaitLockRelease(h.home, 10*time.Second) {
		return
	}
	killDaemon(h.home)
	if awaitLockRelease(h.home, 5*time.Second) {
		return
	}
	h.t.Errorf("a daemon in %s outlived its home's cleanup", h.home)
}

// socketAnswers reports whether anything is listening on the home socket.
func socketAnswers(home string) bool {
	c, err := net.DialTimeout("unix", daemon.SocketPath(home), 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// startHelperEnv starts serve with extra environment variables, so the
// workspace switch (TOGO_WORKSPACE=1) reaches the daemon serve starts.
func startHelperEnv(t *testing.T, env ...string) *helper {
	return startHelperBase(t, append([]string{"TOGO_WORKSPACE=1"}, env...))
}

// startServeIn starts a second serve over an existing home whose daemon may
// already run; serve starts one itself when the socket is empty.
func startServeIn(t *testing.T, home string) *helper {
	return startIn(t, home, []string{"TOGO_WORKSPACE=1"})
}

// pinnedHomes remembers which pinned directories the current process has
// cleared, keyed by path to the *testing.T that claimed it: -count=2 runs
// each test again with a fresh *testing.T, so the second pass clears too.
var pinnedHomes sync.Map

// pinnedSerial numbers pinned homes so every homeFor call lands on its own
// directory, daemon and socket.
var pinnedSerial atomic.Uint64

// homeFor returns a usable home: TOGO_E2E_HOME/<test-name>[-suffix] when
// pinned - one stable, inspectable directory per case, cleared the first
// time this process claims it, so pinned mode is re-runnable and a store
// damaged by one case (schema 999, chmod) never poisons another. Otherwise
// a fresh temporary directory.
func homeFor(t *testing.T, suffix ...string) string {
	t.Helper()
	tail := ""
	if len(suffix) > 0 {
		tail = "-" + strings.Join(suffix, "-")
	}
	if base := os.Getenv("TOGO_E2E_HOME"); base != "" {
		// A test may call homeFor twice for two daemons of its own (the
		// v1 comparison does); the serial keeps their homes, sockets and
		// stores apart, the way separate MkdirTemp calls do unpinned.
		serial := pinnedSerial.Add(1)
		home := filepath.Join(base, strings.ReplaceAll(t.Name(), "/", "-")+tail+"-"+itoa(int(serial)))
		if err := os.RemoveAll(home); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		pinnedHomes.Store(home, any(t))
		return home
	}
	h, err := os.MkdirTemp("", "e2e-home"+tail+"-")
	if err != nil {
		t.Fatal(err)
	}
	// temp homes go back to TMPDIR even when the case fails: a failed
	// cleanup registration inside a helper would not run past t.Fatal.
	t.Cleanup(func() { os.RemoveAll(h) })
	return h
}

// shutdownDaemon asks the home's daemon to exit when idle and waits for its
// socket to fall silent.
func shutdownDaemon(t *testing.T, home string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := daemon.RequestShutdown(ctx, daemon.SocketPath(home),
		wire.ShutdownParams{Reason: "e2e restart", When: wire.ShutdownIdle}); err != nil {
		t.Fatalf("shutdown %s: %v", home, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, _, err := daemon.ConnectVersion(ctx, daemon.SocketPath(home), func() error {
			return errNoSpawn
		}, 0)
		if err != nil {
			break // socket silent: no listener answers
		}
		c.Close()
		time.Sleep(100 * time.Millisecond)
	}
	// Socket silence is not the end. The daemon removes its pid file first
	// and only then stores accepted hooks, checkpoints the log and releases
	// the lock, so the pid file going away proves nothing. Holding the lock
	// proves it: once a fresh flock lands, the old daemon is done with the
	// store, and hashes or restarts taken now see the final file.
	if awaitLockRelease(home, 10*time.Second) {
		return
	}
	t.Fatal("daemon still held the store lock long after its socket fell silent")
}

// awaitLockRelease blocks up to budget until no daemon holds the home's
// lock: true means the store and lock are free for the next case.
func awaitLockRelease(home string, budget time.Duration) bool {
	deadline := time.Now().Add(budget)
	for {
		if takeReleaseLock(home) == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// takeReleaseLock grabs and gives back the daemon lock file: acquiring it
// means no daemon is mid-shutdown on this home.
func takeReleaseLock(home string) error {
	if _, err := os.Stat(filepath.Dir(daemon.LockPath(home))); err != nil {
		return nil // the run directory is gone: no daemon can hold it now
	}
	f, err := os.OpenFile(daemon.LockPath(home), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return nil
}

var errNoSpawn = daemonError("spawn disabled")

type daemonError string

func (e daemonError) Error() string { return string(e) }

// startDaemon starts the home's daemon directly, with the test's own
// environment additions, and waits until it has finished building. Build
// is what opens the workspace store, and a stream that greets before the
// attach negotiates without the workspace stream forever, so every helper must wait
// for it. The daemon keeps running after this returns; the cleanup at the
// end of the test ends it.
func startDaemon(t *testing.T, home string, env ...string) {
	t.Helper()
	bin := togoBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	env = append(env, "TOGO_TEST_AWAKE_OFF=1")
	_, _, err := daemon.ConnectVersion(ctx, daemon.SocketPath(home), func() error {
		cmd := exec.Command(bin, "daemon")
		cmd.Env = append(baseEnv(), append(env, "TOGO_HOME="+home)...)
		os.MkdirAll(filepath.Join(home, "log"), 0o700)
		if dlog, derr := os.OpenFile(filepath.Join(home, "log", "daemon-test.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); derr == nil {
			cmd.Stderr = dlog
			cmd.Stdout = dlog
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		// The daemon outlives this call on purpose; the end-of-test
		// cleanup stops it by pid.
		go func() { _ = cmd.Wait() }()
		return nil
	}, 30*time.Second)
	if err != nil {
		t.Fatalf("start daemon in %s: %v", home, err)
	}
	t.Cleanup(func() { killDaemon(home) })
	daemonBuilt(t, home, slices.Contains(env, "TOGO_WORKSPACE=1"))
}

// daemonBuilt waits until the daemon answers agents.list: its request
// queue holds every method until the build - and with it the workspace
// store attach - is done. A daemon that was asked for the workspace stream is then
// greeted once more offering it, so the next real stream negotiates with
// the store already open (negotiation freezes at hello).
func daemonBuilt(t *testing.T, home string, wantsStream bool) {
	t.Helper()
	c, _, err := daemon.ConnectVersion(context.Background(), daemon.SocketPath(home),
		func() error { return errNoSpawn }, 0)
	if err != nil {
		t.Fatalf("daemon socket for %s: %v", home, err)
	}
	defer c.Close()
	ask := func(conn net.Conn, id, frame string) []byte {
		t.Helper()
		if werr := rpc.WriteFrame(conn, []byte(frame)); werr != nil {
			t.Fatalf("frame to daemon: %v", werr)
		}
		for {
			_ = conn.SetDeadline(time.Now().Add(90 * time.Second))
			p, rerr := rpc.ReadFrame(conn)
			if rerr != nil {
				t.Fatalf("daemon reply: %v", rerr)
			}
			if strings.Contains(string(p), `"id":`+id) {
				return p
			}
		}
	}
	ask(c, "9001", `{"jsonrpc":"2.0","id":9001,"method":"hello","params":{"protocol":1,"client":{"name":"e2e-ready","version":"1"}}}`)
	ask(c, "9003", `{"jsonrpc":"2.0","id":9003,"method":"agents.list","params":{}}`)
	if !wantsStream {
		return
	}
	// a greeted stream negotiates once and for all: ask about the workspace stream on
	// a fresh connection, the way the next real client will.
	c2, _, err := daemon.ConnectVersion(context.Background(), daemon.SocketPath(home),
		func() error { return errNoSpawn }, 0)
	if err != nil {
		t.Fatalf("daemon socket for %s: %v", home, err)
	}
	defer c2.Close()
	p := ask(c2, "9002", `{"jsonrpc":"2.0","id":9002,"method":"hello","params":{"protocol":1,"client":{"name":"e2e-ready","version":"1"},"capabilities":["workspace.v1"]}}`)
	if !strings.Contains(string(p), "workspace.v1") {
		t.Logf("e2e: daemon in %s is built but does not offer the workspace stream (damaged store?)", home)
	}
}

// killDaemon ends the home's daemon by pid file, if it is still running.
func killDaemon(home string) {
	b, err := os.ReadFile(daemon.PIDPath(home))
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	// Wait for the kill to land: the store lock and the socket outlive a
	// dead process only until the kernel reaps it, and the next daemon
	// starts the moment they are free.
	for i := 0; i < 150; i++ {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// daemonPID reads the pid the daemon wrote for this home.
func daemonPID(t *testing.T, home string) int {
	t.Helper()
	b, err := os.ReadFile(daemon.PIDPath(home))
	if err != nil {
		t.Fatalf("no daemon pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func itoa(n int) string { return strconv.Itoa(n) }

// workspaceDB returns the store path inside a home.
func workspaceDB(home string) string {
	return filepath.Join(home, "workspace", "workspace.db")
}

// startHelperBase is startHelper with an environment; kept internal so
// startHelperEnv can add the workspace switch. The daemon starts first and
// is waited on: serve would start it too, but then the first hello can
// negotiate before the build attaches the store, and that stream never
// gets the workspace stream on this run.
func startHelperBase(t *testing.T, env []string) *helper {
	t.Helper()
	if testing.Short() {
		t.Skip("e2e: real-binary tests need a build")
	}
	home := homeFor(t)
	startDaemon(t, home, env...)
	return startIn(t, home, env)
}

// startIn starts serve over an existing home.
func startIn(t *testing.T, home string, env []string) *helper {
	t.Helper()
	bin := togoBinary(t)
	in, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "serve", "--stdio", "--log")
	cmd.Env = append(baseEnv(), append(env, "TOGO_HOME="+home)...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	in.Close()
	out.Close()
	nonce := make([]byte, 4)
	rand.Read(nonce)
	h := &helper{t: t, cmd: cmd, in: inW, raw: inW, out: outR, home: home,
		cmdNonce: hex.EncodeToString(nonce)}
	t.Cleanup(func() {
		if os.Getenv("TOGO_E2E_KEEP") != "" {
			t.Logf("e2e home kept at %s", home)
			h.cmd.Process.Kill()
			h.raw.Close()
			h.out.Close()
			return
		}
		h.stop()
	})
	return h
}

func shutdownDaemonBest(home string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	daemon.RequestShutdown(ctx, daemon.SocketPath(home),
		wire.ShutdownParams{Reason: "e2e cleanup", When: wire.ShutdownIdle})
}
