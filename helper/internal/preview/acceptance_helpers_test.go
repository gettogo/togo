package preview

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	bin        string // the built togo-preview
	togoBin    string
	piBin      string
	standinBin string
}

func buildAll(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	mod := os.Getenv("GO_MODULE_ROOT")
	if mod == "" {
		mod = filepath.Join("..", "..")
	}
	builds := []struct{ out, pkg string }{
		{"togo", "./cmd/togo"},
		{"pi", "./cmd/togo/testdata/pi"},
		{"togo-standin", "./cmd/togo-standin"},
		{"togo-preview", "./cmd/togo-preview"},
	}
	for _, b := range builds {
		out := filepath.Join(dir, b.out)
		cmd := exec.Command("go", "build", "-o", out, b.pkg)
		cmd.Dir = mod
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", b.pkg, err, out)
		}
	}
	return &fixture{
		bin:        filepath.Join(dir, "togo-preview"),
		togoBin:    filepath.Join(dir, "togo"),
		piBin:      filepath.Join(dir, "pi"),
		standinBin: filepath.Join(dir, "togo-standin"),
	}
}

type readyLine struct {
	Sandbox string            `json:"sandbox"`
	Socket  string            `json:"daemon_socket"`
	Label   string            `json:"tmux_label"`
	Env     map[string]string `json:"env"`
}

// launch is a launcher started as a child process.
type launch struct {
	pid   int
	proc  *os.Process
	ready string
	done  chan struct{}
}

// signal signals the launcher through its handle, which never reaches
// another process once the launcher is gone.
func (l *launch) signal(sig os.Signal) { _ = l.proc.Signal(sig) }

// sandbox finds the folder this launcher made: the one whose marker
// names it as the launcher.
func (l *launch) sandbox(t *testing.T) string {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		dirs, _ := filepath.Glob(filepath.Join(tmpRoot(), sandboxPrefix+"*"))
		for _, dir := range dirs {
			raw, err := os.ReadFile(filepath.Join(dir, "marker.json"))
			var m markerFile
			if err == nil && json.Unmarshal(raw, &m) == nil && m.Launcher == l.pid {
				return dir
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the launcher never wrote its marker")
		}
	}
}

// startUp starts the launcher with extra arguments and, when env is not
// nil, that whole environment instead of the test's.
func (f *fixture) startUp(t *testing.T, jobs int, env []string, extra ...string) *launch {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready.json")
	args := append([]string{"up", "--togo", f.togoBin, "--pi", f.piBin,
		"--standin", f.standinBin, "--jobs", fmt.Sprint(jobs), "--ready-file", ready}, extra...)
	cmd := exec.Command(f.bin, args...)
	cmd.Env = env
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	l := &launch{pid: cmd.Process.Pid, proc: cmd.Process, ready: ready, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(l.done) }()
	return l
}

// waitReady waits for the launcher's ready file.
func (l *launch) waitReady(t *testing.T) *readyLine {
	t.Helper()
	deadline := time.Now().Add(12 * time.Minute)
	for {
		if raw, err := os.ReadFile(l.ready); err == nil {
			var r readyLine
			if json.Unmarshal(raw, &r) == nil {
				return &r
			}
		}
		select {
		case <-l.done:
			t.Fatalf("the launcher exited before it was ready")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("preview did not become ready within the budget")
		}
		time.Sleep(time.Second)
	}
}

// runUp starts the launcher and waits until it is ready; killing the
// returned pid is the crash the sweep must survive.
func (f *fixture) runUp(t *testing.T, jobs int) (*readyLine, *launch) {
	t.Helper()
	l := f.startUp(t, jobs, nil)
	return l.waitReady(t), l
}

func (f *fixture) down(t *testing.T, sandbox string) {
	t.Helper()
	out, err := exec.Command(f.bin, "down", "--sandbox", sandbox).CombinedOutput()
	if err != nil {
		t.Fatalf("down %s: %v\n%s", sandbox, err, out)
	}
}

// assertGone proves nothing of the sandbox survives: no folder, no
// process carrying it in its command line, no tmux server under its
// label.
func assertGone(t *testing.T, r *readyLine) {
	t.Helper()
	if _, err := os.Stat(r.Sandbox); !os.IsNotExist(err) {
		t.Errorf("sandbox %s survived down", r.Sandbox)
	}
	if out, err := exec.Command("ps", "-axo", "pid=,command=").Output(); err == nil &&
		strings.Contains(string(out), r.Sandbox) {
		t.Errorf("processes still carry sandbox %s:\n%s", r.Sandbox,
			strings.Join(grepLines(string(out), r.Sandbox), "\n"))
	}
	tmux := exec.Command("tmux", "-L", r.Label, "list-sessions")
	tmux.Env = append(os.Environ(), "TMUX_TMPDIR="+r.Sandbox)
	if out, err := tmux.CombinedOutput(); err == nil {
		t.Errorf("tmux server %s still alive: %s", r.Label, out)
	}
}

func grepLines(haystack, needle string) []string {
	var hits []string
	for _, line := range strings.Split(haystack, "\n") {
		if strings.Contains(line, needle) {
			hits = append(hits, strings.TrimSpace(line))
		}
	}
	return hits
}

// snapshotItems asks the sandbox daemon, over its own socket, for the
// raw items of the whole workspace snapshot, page by page.
func snapshotItems(sandbox string) ([]string, error) {
	c, err := net.Dial("unix", filepath.Join(sandbox, "togo", "run", "togo.sock"))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	cl, err := helloWorkspace(c)
	if err != nil {
		return nil, err
	}
	var raws []string
	page := ""
	for {
		params := map[string]any{"view": "snapshot"}
		if page != "" {
			params["page"] = page
		}
		var out struct {
			Items []json.RawMessage `json:"items"`
			Next  string            `json:"next"`
		}
		if err := cl.call("workspace.read", params, &out); err != nil {
			return nil, err
		}
		for _, raw := range out.Items {
			raws = append(raws, string(raw))
		}
		if out.Next == "" {
			return raws, nil
		}
		page = out.Next
	}
}

// waitForSnapshot demands the waiting question in the workspace view: a
// conversation and an open request item sitting on its run.
func waitForSnapshot(sandbox string) error {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		items, err := snapshotItems(sandbox)
		if err == nil {
			var conv, request bool
			for _, raw := range items {
				if strings.Contains(raw, `"kind":"conversation"`) {
					conv = true
				}
				if strings.Contains(raw, `"kind":"request"`) {
					request = true
				}
			}
			if conv && request {
				return nil
			}
			return fmt.Errorf("snapshot lacks the waiting question: %d items", len(items))
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("workspace snapshot never answered: %v", err)
		}
		time.Sleep(3 * time.Second)
	}
}
