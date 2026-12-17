package preview

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestKilledMidBringUpIsClearedByDown kills the launcher with SIGKILL at
// several moments of the bring-up - marker written, helper started,
// agents' tmux server up - and demands that down clears everything each
// time: the marker exists before anything starts, so nothing can run
// without a sandbox that names it.
func TestKilledMidBringUpIsClearedByDown(t *testing.T) {
	f := buildAll(t)
	for _, moment := range []string{"marker.json", "togo/run/daemon.pid", "tmux-" + strconv.Itoa(os.Getuid())} {
		root := freshName(t)
		l := f.startUp(t, 1, nil, "--root", root)
		at := filepath.Join(root, moment)
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Lstat(at); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never appeared", at)
			}
		}
		if err := syscall.Kill(l.pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		<-l.done
		f.down(t, root)
		assertGone(t, &readyLine{Sandbox: root, Label: filepath.Base(root)})
	}
}

// TestDownKeepsTheSandboxWhileItsTmuxRuns runs down first without tmux
// in PATH and then with a tmux that fails: both must refuse, say so and
// keep the sandbox; a real down afterwards clears it.
func TestDownKeepsTheSandboxWhileItsTmuxRuns(t *testing.T) {
	f := buildAll(t)
	r, _ := f.runUp(t, 1)
	empty := t.TempDir()
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{empty, broken} {
		cmd := exec.Command(f.bin, "down", "--sandbox", r.Sandbox)
		cmd.Env = []string{"PATH=" + dir, "HOME=" + os.Getenv("HOME")}
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("down with PATH=%s succeeded:\n%s", dir, out)
		}
		if !strings.Contains(string(out), "tmux") {
			t.Errorf("down did not say the tmux server still runs:\n%s", out)
		}
		if _, err := os.Stat(filepath.Join(r.Sandbox, "marker.json")); err != nil {
			t.Fatalf("down removed the sandbox while its tmux server ran: %v", err)
		}
	}
	f.down(t, r.Sandbox)
	assertGone(t, r)
}

// TestCallerEnvironmentStaysOut starts the preview from a hostile
// environment - Pi pointed elsewhere, an API key, a foreign TOGO_HOME and
// tmux session - and demands that seeding still works, the contract and
// the helper carry none of it, and down clears everything.
func TestCallerEnvironmentStaysOut(t *testing.T) {
	f := buildAll(t)
	nowhere := filepath.Join(t.TempDir(), "nowhere")
	hostile := map[string]string{
		"PI_CODING_AGENT_DIR": nowhere, "PI_CODING_AGENT_SESSION_DIR": nowhere,
		"ANTHROPIC_API_KEY": "sk-preview-hostile-test", "TOGO_HOME": nowhere,
		"TMUX": nowhere + ",1,0", "TMUX_TMPDIR": nowhere, "TOGO_TMUX_LABEL": "tgp-hostile",
	}
	env := os.Environ()
	for k, v := range hostile {
		env = append(env, k+"="+v)
	}
	l := f.startUp(t, 2, env)
	r := l.waitReady(t)
	for k, v := range r.Env {
		if strings.Contains(v, nowhere) || v == hostile[k] {
			t.Errorf("the contract carries the caller's %s=%s", k, v)
		}
	}
	if !strings.HasPrefix(r.Env["PATH"], filepath.Join(r.Sandbox, "bin")+":") || r.Env["TMUX_TMPDIR"] != r.Sandbox {
		t.Errorf("contract env %v cannot start the helper again", r.Env)
	}
	if seen := procEnv(t, daemonPidOf(t, r.Sandbox)); strings.Contains(seen, "sk-preview-hostile-test") ||
		strings.Contains(seen, nowhere) {
		t.Errorf("the helper inherited the caller's environment")
	}
	if _, err := os.Stat(nowhere); !os.IsNotExist(err) {
		t.Errorf("something was written to the caller's Pi folder %s", nowhere)
	}
	f.down(t, r.Sandbox)
	assertGone(t, r)
}

// procEnv is a process's environment as the system shows it to its owner.
func procEnv(t *testing.T, pid int) string {
	t.Helper()
	if runtime.GOOS == "linux" {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	out, err := exec.Command("ps", "-E", "-ww", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
