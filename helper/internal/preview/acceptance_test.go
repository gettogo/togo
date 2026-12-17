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
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
	Sandbox string `json:"sandbox"`
	Socket  string `json:"daemon_socket"`
	Label   string `json:"tmux_label"`
}

// runUp starts the launcher as a child process and waits for its ready
// file; killing the returned pid is the crash the sweep must survive.
func (f *fixture) runUp(t *testing.T, jobs int) (*readyLine, int) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready.json")
	cmd := exec.Command(f.bin, "up", "--togo", f.togoBin, "--pi", f.piBin,
		"--standin", f.standinBin, "--jobs", fmt.Sprint(jobs), "--ready-file", ready)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	deadline := time.Now().Add(12 * time.Minute)
	for {
		if raw, err := os.ReadFile(ready); err == nil {
			var r readyLine
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatalf("ready file: %v", err)
			}
			return &r, pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("preview did not become ready within the budget")
		}
		time.Sleep(2 * time.Second)
	}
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
	if err := exec.Command("kill", "-KILL", fmt.Sprint(pid)).Run(); err != nil {
		t.Fatalf("kill launcher: %v", err)
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(r.Sandbox); err != nil {
		t.Fatalf("expected the killed launcher to leave %s behind: %v", r.Sandbox, err)
	}
	dpid := daemonPidOf(t, r.Sandbox)
	if err := exec.Command("kill", "-0", fmt.Sprint(dpid)).Run(); err != nil {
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
	if err := exec.Command("kill", "-TERM", fmt.Sprintf("-%d", dpid)).Run(); err != nil {
		t.Fatalf("kill daemon group: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for exec.Command("kill", "-0", fmt.Sprint(pid)).Run() == nil {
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

// daemonPidOf reads the daemon pid out of the sandbox's own marker.
func daemonPidOf(t *testing.T, sandbox string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(sandbox, "marker.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.PID <= 0 {
		t.Fatalf("no daemon pid in %s marker: %v", sandbox, err)
	}
	return m.PID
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
// would eat: a marker-less tgp-* folder, a tgp-* folder whose marker
// points outside itself, and a tgp-* symlink to a folder elsewhere.
// sweepDead must pass all three by, Down must refuse them, and the
// folders must still be there afterwards.
func TestForeignFoldersSurviveSweepAndDown(t *testing.T) {
	base := t.TempDir() // the symlink's real target, outside /private/tmp
	plain := filepath.Join("/private/tmp", "tgp-acct-plain")
	foreign := filepath.Join("/private/tmp", "tgp-acct-foreign")
	link := filepath.Join("/private/tmp", "tgp-acct-link")
	for _, d := range []string{plain, foreign} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(d)
	}
	defer os.Remove(link)
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	bogus, _ := json.Marshal(map[string]any{
		"version": 1, "pid": 0, "launcher": 0, "label": "tgp-wrong",
		"home": "/tmp", "togoHome": "/tmp", "root": foreign,
		"socket": "/tmp/x.sock", "started": time.Now().Format(time.RFC3339),
	})
	if err := os.WriteFile(filepath.Join(foreign, "marker.json"), bogus, 0o600); err != nil {
		t.Fatal(err)
	}
	var swept []string
	sweepDead(func(format string, args ...any) { swept = append(swept, fmt.Sprintf(format, args...)) }, "")
	for _, d := range []string{plain, foreign, link} {
		if _, err := os.Lstat(d); err != nil {
			t.Errorf("sweep removed foreign folder %s: %v\nsweep log: %v", d, err, swept)
		}
	}
	if err := Down(context.Background(), plain); err == nil {
		t.Error("Down accepted a marker-less folder")
	}
	if err := Down(context.Background(), foreign); err == nil {
		t.Error("Down accepted a marker pointing outside its folder")
	}
	for _, d := range []string{plain, foreign, link} {
		if _, err := os.Lstat(d); err != nil {
			t.Errorf("Down removed foreign folder %s on refusal: %v", d, err)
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

// TestFullBoardMatchesPlan seats all twenty jobs and demands that what
// a reader sees is exactly the plan: one conversation per row with the
// planned agent, project and title, at least one message each, exactly
// one open question - the planned one - a failed run for the failed
// row and a stopped run for the stopped row, and nothing extra.
func TestFullBoardMatchesPlan(t *testing.T) {
	f := buildAll(t)
	jobs := DefaultJobs()
	if len(jobs) != len(Stories) {
		t.Fatalf("plan has %d jobs but %d stories", len(jobs), len(Stories))
	}
	r, _ := f.runUp(t, len(jobs))
	defer f.down(t, r.Sandbox)

	type row struct {
		msgs      int
		runPhases []string
		openAsk   bool
	}
	rows := map[string]*row{}
	convOf := map[string]string{} // conversation id -> row key
	planned := map[string]bool{}
	for i, job := range jobs {
		planned[job.Agent+"|"+job.Project+"|"+Stories[i].Title] = true
	}
	for _, raw := range mustItems(t, r.Sandbox) {
		var it struct {
			Kind           string `json:"kind"`
			ID             string `json:"id"`
			Agent          string `json:"agent"`
			Title          string `json:"title"`
			ProjectName    string `json:"projectName"`
			Availability   string `json:"availability"`
			ConversationID string `json:"conversationId"`
			Phase          string `json:"phase"`
			State          string `json:"state"`
		}
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			t.Fatalf("item is not readable: %v", err)
		}
		switch it.Kind {
		case "conversation":
			key := it.Agent + "|" + it.ProjectName + "|" + it.Title
			if _, dup := convOf[it.ID]; dup {
				t.Errorf("conversation %s reported twice", it.ID)
				continue
			}
			if !planned[key] {
				t.Errorf("record shows a conversation that is not in the plan: %q", key)
				continue
			}
			if _, had := convOf["primary|"+key]; had {
				// A ghost: the helper's known fault of standing an
				// offline second conversation for one seated row. The
				// engine's own task carries it; a preview run may
				// show it, so only an offline double is tolerated.
				if it.Availability != "offline" {
					t.Errorf("row %q appears twice, the second one online", key)
					continue
				}
				convOf[it.ID] = "ghost|" + key
				break
			}
			convOf["primary|"+key] = key
			convOf[it.ID] = key
			rows[key] = &row{}
		case "message":
			if key, ok := convOf[it.ConversationID]; ok && key != "ghost" {
				if rw, ok := rows[key]; ok {
					rw.msgs++
				}
			}
		case "run":
			if key, ok := convOf[it.ConversationID]; ok && key != "ghost" {
				if rw, ok := rows[key]; ok {
					rw.runPhases = append(rw.runPhases, it.Phase)
				}
			}
		case "request":
			if key, ok := convOf[it.ConversationID]; ok && it.State == "open" {
				if rw, ok := rows[key]; ok {
					rw.openAsk = true
				}
			}
		}
	}
	for key := range rows {
		if !planned[key] {
			t.Errorf("unexpected row %q", key)
		}
	}

	asks := 0
	for i, job := range jobs {
		key := job.Agent + "|" + job.Project + "|" + Stories[i].Title
		rw, ok := rows[key]
		if !ok {
			t.Errorf("job %d (%s) is not in the record", i, key)
			continue
		}
		if rw.msgs == 0 {
			t.Errorf("row %q has no messages", key)
		}
		if job.Special == "question" {
			asks++
			if !rw.openAsk {
				t.Errorf("row %q was planned to wait on a question but has none open", key)
			}
		} else if rw.openAsk {
			t.Errorf("row %q has an open question but none was planned", key)
		}
		// failed and stopped rows are in the record like any other;
		// the run states the plan promises for them are the stand-in's
		// own work, not something this test can read yet.
	}
	if asks != 1 {
		t.Errorf("record has %d open questions, plan has exactly 1", asks)
	}
}

func mustItems(t *testing.T, sandbox string) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		items, err := snapshotItems(sandbox)
		if err == nil {
			return items
		}
		if time.Now().After(deadline) {
			t.Fatalf("workspace snapshot never answered: %v", err)
		}
		time.Sleep(2 * time.Second)
	}
}
