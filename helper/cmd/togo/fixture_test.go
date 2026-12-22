package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon/daemontest"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
)

// A daemon restart must leave both tmux and the agent's server running.
// Their lifetime belongs to the test, not to any one of its daemons.
var fixtureRoot string

const fixtureOwner = "togo-fixture-owner"

// A hard go test timeout skips both t.Cleanup and the rest of TestMain.
// A copy of the test binary owns the private directories. EOF reaches it
// even when the tests panic or time out. Nothing scans the machine.
func runWithFixtures(m *testing.M) int {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	guard := exec.Command(exe, "-test.run=^TestFixtureOwner$")
	guard.Args[0] = fixtureOwner
	guard.Stderr = os.Stderr
	in, err := guard.StdinPipe()
	if err != nil {
		panic(err)
	}
	out, err := guard.StdoutPipe()
	if err != nil {
		panic(err)
	}
	if err := guard.Start(); err != nil {
		panic(err)
	}
	r := bufio.NewReader(out)
	line, err := r.ReadString('\n')
	if err != nil {
		panic("fixture owner did not start")
	}
	fixtureRoot = strings.TrimSpace(line)
	code := m.Run()
	in.Close()
	log, _ := io.ReadAll(r)
	if err := guard.Wait(); err != nil {
		fmt.Fprintf(os.Stderr, "fixture cleanup: %v\n%s", err, log)
		return 1
	}
	return code
}

// TestFixtureOwner only runs in the separate copy. A directory still here
// means a test never finished cleaning up. Fail the package as well as
// collecting what that test started.
func TestFixtureOwner(t *testing.T) {
	if os.Args[0] != fixtureOwner {
		return
	}
	root, err := os.MkdirTemp("/tmp", "tgc")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(root)
	_, _ = io.Copy(io.Discard, os.Stdin)
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var homes []string
	for _, d := range dirs {
		if d.IsDir() {
			t.Errorf("fixture %s outlived its test", d.Name())
			homes = append(homes, filepath.Join(root, d.Name()))
		}
	}
	if len(homes) > 0 {
		// A detached daemon may still be taking its lock and publishing its PID.
		// This path runs only on a timeout or an already failed cleanup.
		time.Sleep(time.Second)
		endFixtures(t, homes...)
	}
	if err := os.Remove(root); err != nil {
		t.Error(err)
	}
}

// Keep the paths short enough for a daemon socket and a tmux socket.
func fixtureDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(fixtureRoot, "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { endFixtures(t, dir) })
	return dir
}

// The two-host tests keep both sockets apart from both daemon homes.
// Stop writers first, then terminals, then any independent servers.
func endFixtures(t *testing.T, dirs ...string) {
	t.Helper()
	clean := true
	for _, dir := range dirs {
		if daemontest.Running(dir) {
			daemontest.Stop(t, dir)
			if daemontest.Running(dir) {
				t.Error("fixture daemon still holds its lock")
				clean = false
			}
		}
	}
	for _, dir := range dirs {
		sockets, _ := filepath.Glob(filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()), "*"))
		for _, path := range sockets {
			if !endTmux(t, path) {
				clean = false
			}
		}
	}
	for _, dir := range dirs {
		records, _ := filepath.Glob(filepath.Join(dir, "run", "harness", "*.json"))
		for _, path := range records {
			if !endAgentServer(t, dir, path) {
				clean = false
			}
		}
	}
	if clean {
		for _, dir := range dirs {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		}
	}
}

type fixtureProcess struct {
	PID   int
	Birth string
}

// fixtureEnd is longer than the engine gives an agent's server to end
// before it kills it (serverReady, eight seconds): one still there after
// it is a leak, one that ends within it is only slow.
const fixtureEnd = 12 * time.Second

func (p fixtureProcess) stopped(t *testing.T) bool {
	for limit := time.Now().Add(fixtureEnd); time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
		if b, err := procs.Birth(p.PID); err != nil || b != p.Birth {
			return true
		}
	}
	t.Errorf("fixture process %d is still running", p.PID)
	return false
}

func endAgentServer(t *testing.T, home, path string) bool {
	// Read only the identity for the exit check. Forget validates the saved
	// record, the process group and kernel birth before it stops the server.
	var rec struct{ Server *fixtureProcess }
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &rec) != nil {
		t.Error("cannot check the fixture endpoint")
		return false
	}
	if rec.Server == nil {
		return true
	}
	e := engine.New(engine.Config{TogoHome: home})
	e.Forget(strings.TrimSuffix(filepath.Base(path), ".json"))
	return rec.Server.stopped(t)
}

func endTmux(t *testing.T, path string) bool {
	// tmux may leave a socket after kill-server. Address this socket only.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "-S", path, "display-message", "-p", "#{pid}").Output()
	if err != nil {
		if tmuxtest.StaleSocket(path) {
			return true
		}
		t.Errorf("cannot identify fixture tmux: %v", err)
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid < 2 {
		t.Error("no fixture tmux pid")
		return false
	}
	birth, err := procs.Birth(pid)
	if err != nil {
		t.Errorf("cannot identify fixture tmux pid %d: %v", pid, err)
		return false
	}
	// The helper's tap of a pane is the server's child: it outlives the
	// server by its last write under the home.
	kids := slices.DeleteFunc(tmuxtest.Tree(pid), func(p procs.Identity) bool { return p.PID == pid })
	_ = exec.CommandContext(ctx, "tmux", "-S", path, "kill-server").Run()
	if !(fixtureProcess{pid, birth}).stopped(t) {
		return false
	}
	tmuxtest.Reap(kids, 5*time.Second)
	return true
}
