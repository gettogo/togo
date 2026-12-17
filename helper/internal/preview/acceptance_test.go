package preview

// Acceptance for the preview launcher: up brings a private helper that
// shows its waiting question in the workspace view; up runs twice in a
// row; a killed launcher is swept by the next up; down leaves no
// sandbox, no processes, no tmux server; and the installed helper plus
// the owner's tmux servers are unchanged across a run. This builds real
// binaries and drives real tmux, so it belongs to the e2e-test job, not
// the -race test job.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestUpShowsAWaitingQuestionThenDownCleansEverything is the board's
// first goal end to end, run twice in a row, with a decoy process each
// time: a sleep whose command line carries the sandbox path - exactly
// the bystander (editor, grep, shell) a text-matching cleanup would
// kill by mistake. It must outlive the teardown.
func TestUpShowsAWaitingQuestionThenDownCleansEverything(t *testing.T) {
	f := buildAll(t)
	for attempt := 1; attempt <= 2; attempt++ {
		r, pid := f.runUp(t, 1)
		if r.Sandbox == "" || r.Socket == "" || r.Label == "" {
			t.Fatalf("attempt %d: incomplete ready line %+v", attempt, r)
		}
		if err := waitForSnapshot(r.Sandbox); err != nil {
			t.Errorf("attempt %d: %v", attempt, err)
		}
		// tail, not sleep: every sleep argument must be numeric, and a
		// decoy that exits at once proves nothing about the teardown.
		decoy := exec.Command("tail", "-f", filepath.Join(r.Sandbox, "marker.json"))
		if err := decoy.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = decoy.Wait() }()
		f.down(t, r.Sandbox)
		if syscall.Kill(decoy.Process.Pid, 0) != nil {
			t.Errorf("attempt %d: teardown killed the decoy bystander pid %d", attempt, decoy.Process.Pid)
		}
		// End the decoy before the cleanliness scan: its own command
		// line names the sandbox path, which is exactly the bystander
		// pattern the scan looks for.
		_ = decoy.Process.Kill()
		_ = decoy.Wait()
		assertGone(t, r)
		t.Logf("attempt %d clean, decoy pid %d survived (launcher pid %d)", attempt, decoy.Process.Pid, pid)
	}
}

// TestKilledLauncherLeavesServedPreview kills the launcher with
// SIGKILL while its daemon is healthy. The preview keeps serving - the
// daemon answers - and a later down still clears every trace: a crash
// is not a reason to sweep a live daemon out from under a client.
func TestKilledLauncherLeavesServedPreview(t *testing.T) {
	f := buildAll(t)
	r, pid := f.runUp(t, 1)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill launcher: %v", err)
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(r.Sandbox); err != nil {
		t.Fatalf("expected the killed launcher to leave %s behind: %v", r.Sandbox, err)
	}
	dpid := daemonPidOf(t, r.Sandbox)
	if err := syscall.Kill(dpid, 0); err != nil {
		t.Errorf("daemon pid %d should still serve after the launcher died: %v", dpid, err)
	}
	f.down(t, r.Sandbox)
	assertGone(t, r)
}

// TestDoublyDeadPreviewIsSweptByNextUp stops the daemon (its process
// group gets a SIGTERM; the launcher watches the socket and exits
// itself), leaving launcher and daemon both gone with the marker still
// written. The next up must sweep that sandbox completely.
func TestDoublyDeadPreviewIsSweptByNextUp(t *testing.T) {
	f := buildAll(t)
	r, pid := f.runUp(t, 1)
	dpid := daemonPidOf(t, r.Sandbox)
	if err := syscall.Kill(-dpid, syscall.SIGTERM); err != nil {
		t.Fatalf("stop the daemon's group: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("launcher did not exit after its daemon stopped")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if _, err := os.Stat(r.Sandbox); err != nil {
		t.Fatalf("doubly-dead sandbox %s should wait for the next sweep: %v", r.Sandbox, err)
	}
	r2, _ := f.runUp(t, 1)
	if _, err := os.Stat(r.Sandbox); !os.IsNotExist(err) {
		t.Errorf("next up did not sweep the doubly-dead sandbox %s", r.Sandbox)
	}
	if out, err := exec.Command("ps", "-axo", "pid=,command=").Output(); err == nil &&
		strings.Contains(string(out), r.Sandbox) {
		t.Errorf("swept preview left processes:\n%s", strings.Join(grepLines(string(out), r.Sandbox), "\n"))
	}
	f.down(t, r2.Sandbox)
	assertGone(t, r2)
}

// daemonPidOf reads the daemon pid out of the sandbox's own pidfile.
func daemonPidOf(t *testing.T, sandbox string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(sandbox, "togo", "run", "daemon.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		t.Fatalf("no daemon pid in %s: %v", sandbox, err)
	}
	return pid
}

// TestInstalledHelperUntouched proves the preview never reaches into
// the owner's real helper or tmux servers: the recursive folder picture
// of ~/.togo and the tmux session list are identical across a run.
func TestInstalledHelperUntouched(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(home, ".togo")
	if _, err := os.Stat(installed); err != nil {
		t.Skip("no installed helper on this machine")
	}
	before := folderPicture(installed)
	serversBefore := ownerTmuxServers()
	f := buildAll(t)
	r, _ := f.runUp(t, 1)
	f.down(t, r.Sandbox)
	assertGone(t, r)
	if after := folderPicture(installed); after != before {
		t.Errorf("installed helper changed across a preview run:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if after := ownerTmuxServers(); after != serversBefore {
		t.Errorf("owner's tmux servers changed across a preview run:\nbefore:\n%s\nafter:\n%s", serversBefore, after)
	}
}

// TestForeignFoldersSurviveSweepAndDown plants decoys a sloppy cleanup
// would eat, each under a name of its own: a marker-less tgp-* folder, a
// tgp-* folder whose marker points outside itself, and a tgp-* link to a
// folder elsewhere. The sweep must pass all three by, Down must refuse
// them, and they must still be there afterwards. The test removes only
// what it made.
func TestForeignFoldersSurviveSweepAndDown(t *testing.T) {
	base := t.TempDir() // the link's real target, outside /tmp
	keep := filepath.Join(base, "keep")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain, err := os.MkdirTemp(tmpRoot(), "tgp-acct-plain-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(plain)
	foreign, err := os.MkdirTemp(tmpRoot(), "tgp-acct-foreign-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(foreign)
	link := freshName(t)
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(link)
	bogus, _ := json.Marshal(map[string]any{
		"version": markerVersion, "launcher": 0, "label": filepath.Base(foreign),
		"home": "/tmp", "togoHome": "/tmp", "bin": "/tmp", "root": foreign,
		"socket": "/tmp/x.sock", "started": time.Now().Format(time.RFC3339),
	})
	if err := os.WriteFile(filepath.Join(foreign, "marker.json"), bogus, 0o600); err != nil {
		t.Fatal(err)
	}
	var swept []string
	sweepDead(func(format string, args ...any) { swept = append(swept, fmt.Sprintf(format, args...)) })
	for _, d := range []string{plain, foreign, link, keep} {
		if _, err := os.Lstat(d); err != nil {
			t.Errorf("sweep removed %s: %v\nsweep log: %v", d, err, swept)
		}
	}
	for _, d := range []string{plain, foreign, link} {
		if err := Down(context.Background(), d, nil); err == nil {
			t.Errorf("Down accepted %s", d)
		}
	}
	for _, d := range []string{plain, foreign, link, keep, filepath.Join(foreign, "marker.json")} {
		if _, err := os.Lstat(d); err != nil {
			t.Errorf("Down removed %s on refusal: %v", d, err)
		}
	}
}

// folderPicture is a stable recursive picture of paths with sizes and
// modification times. The installed daemon's own hook log may grow
// during the check - that is the owner's live helper logging, and the
// preview logs only inside its sandbox - so that one file is recorded
// as seen, not as bytes.
func folderPicture(root string) string {
	var sb strings.Builder
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "log/hook.log" {
			fmt.Fprintf(&sb, "%s hooklog-seen\n", rel)
			return nil
		}
		fmt.Fprintf(&sb, "%s %d %d\n", rel, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	return sb.String()
}

// ownerTmuxServers lists the tmux servers visible from the default tmux
// folder, keeping preview labels in view on purpose: if a preview
// server ever leaked there, this test would see it change.
func ownerTmuxServers() string {
	out, err := exec.Command("tmux", "list-sessions").CombinedOutput()
	if err != nil {
		return "none: " + strings.TrimSpace(string(out))
	}
	return strings.TrimSpace(string(out))
}
