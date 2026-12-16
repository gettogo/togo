// The daemon's side of the workspace store: what survives a restart, what a
// switch-off daemon leaves alone, what a damaged store file does to a daemon
// that tries to open it, and what the daemon's own lock and log say.
// Every case drives the real daemon; the stream cases live in
// workspace_test.go.
package e2e

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

const switchOn = "TOGO_WORKSPACE=1"

// TestStoreSurvivesDaemonRestart puts a daemon down the polite way and
// brings it back over the same home: the drafts written before are whole
// after, read through a fresh serve on the same daemon socket's home.
func TestStoreSurvivesDaemonRestart(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	sent := "carried across the restart"
	assertAccepted(t, h.draftPut(t, conv, gen, "2", sent))
	shutdownDaemon(t, h.home)
	// hash after the clean shutdown: its checkpoint folds the write-ahead
	// log into the main file, which is the daemon's doing, not the
	// restart's.
	before := fileSHA(t, workspaceDB(h.home))
	startDaemon(t, h.home, switchOn)
	b := startIn(t, h.home, []string{switchOn})
	_, _ = b.helloCaps(t, `"workspace.v1"`)
	b.openWorkspace(t, 0)
	pages := b.snapshotPages(t)
	if !strings.Contains(joinPages(pages), sent) {
		t.Fatalf("the draft is missing after daemon restart: %s", pages[0])
	}
	if after := fileSHA(t, workspaceDB(h.home)); after != before {
		t.Fatalf("restart changed the store file: %s -> %s", before, after)
	}
}

// TestSwitchOffDaemonLeavesTheStoreAlone restarts a home whose store exists
// with the switch off: no capability, method not found, and the file bytes
// exactly as they were.
func TestSwitchOffDaemonLeavesTheStoreAlone(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	assertAccepted(t, h.draftPut(t, conv, gen, "2", "written while on"))
	shutdownDaemon(t, h.home)
	before := fileSHA(t, workspaceDB(h.home))
	startDaemon(t, h.home) // no switch
	b := startIn(t, h.home, nil)
	res, _ := b.helloCaps(t, `"workspace.v1"`)
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			t.Fatalf("a switch-off daemon offered the workspace stream: %v", caps)
		}
	}
	b.send(t, `{"jsonrpc":"2.0","id":61,"method":"workspace.open","params":{"features":[],"maxFrame":8192}}`)
	b.wantError(t, rpc.CodeMethodNotFound, "61")
	b.send(t, `{"jsonrpc":"2.0","id":62,"method":"agents.list","params":{}}`)
	b.wantResult(t, "62")
	if after := fileSHA(t, workspaceDB(h.home)); after != before {
		t.Fatalf("the switch-off daemon touched the store: %s -> %s", before, after)
	}
	// The main file is one witness; the write-ahead log is the other.
	// A daemon that never opened the store leaves no log at all.
	assertNoStoreWrites(t, h.home)
}

// TestV1ClientSeesExactlyWhatItSawBefore is the byte-for-byte promise: the
// same v1-only frame sequence answered by a switch-off daemon and by a
// switch-on daemon, plus the promise that the switch only ever adds files
// under the workspace folder.
func TestV1ClientSeesExactlyWhatItSawBefore(t *testing.T) {
	v1Sequence := func(t *testing.T, env []string) ([]string, string) {
		t.Helper()
		home := homeFor(t, "v1")
		startDaemon(t, home, env...)
		h := startIn(t, home, env)
		var frames []string
		h.send(t, `{"jsonrpc":"2.0","id":71,"method":"hello","params":{"protocol":1,"client":{"name":"v1-golden","version":"1"}}}`)
		frames = append(frames, string(h.wantResult(t, "71")))
		h.send(t, `{"jsonrpc":"2.0","id":72,"method":"agents.list","params":{}}`)
		frames = append(frames, string(h.wantResult(t, "72")))
		h.send(t, `{"jsonrpc":"2.0","id":73,"method":"local.workspace","params":{}}`)
		if p, _ := h.drain(t, "73"); true {
			frames = append(frames, string(p))
		}
		return frames, home
	}
	golden, goldenHome := v1Sequence(t, nil)
	// stop the daemons so the home trees settle before listing.
	shutdownDaemon(t, goldenHome)

	after, afterHome := v1Sequence(t, []string{switchOn})
	// Before comparing a single byte, prove the switch reached the
	// daemon: it must offer the workspace stream on a fresh greeting, and it must
	// have created the workspace folder. Without this the case could
	// silently compare two switch-off daemons.
	if !streamOffered(t, afterHome) {
		t.Fatalf("the switch-on daemon never offered the workspace stream")
	}
	if streamOffered(t, goldenHome) {
		t.Fatalf("a switch-off daemon offered the workspace stream")
	}
	shutdownDaemon(t, afterHome)

	for i := range golden {
		if golden[i] != after[i] {
			t.Fatalf("frame %d differs:\ngolden %s\nswitch %s", i+1, golden[i], after[i])
		}
	}
	g, a := homeFiles(t, goldenHome), homeFiles(t, afterHome)
	var aRest []string
	workspaceFiles := 0
	for _, n := range a {
		if strings.HasPrefix(n, "workspace/") {
			workspaceFiles++
			continue
		}
		aRest = append(aRest, n)
	}
	if workspaceFiles == 0 {
		t.Fatal("the switch-on daemon stored nothing under workspace/")
	}
	if strings.Join(g, "\n") != strings.Join(aRest, "\n") {
		t.Fatalf("the switch added or moved home files:\ngolden %v\nswitch %v", g, aRest)
	}
}

// TestCrashDuringCommandAcceptsItOnce SIGKILLs the daemon at each of a
// spread of delays after a large draft is sent, so the crash lands on both
// sides of the commit: a snapshot taken after the restart and before the
// replay shows the marker when the commit had already landed (a committed
// hit) and shows nothing when it had not (an uncommitted hit). The same
// command id is then replayed, and the marker must appear exactly once in
// the whole snapshot - once per side hit, and both sides must be reached
// across the delays, or the case proves nothing about one of them. Each
// round logs its delay and side; when the two sides' boundary sits between
// delays far apart, finer delays are inserted between them and tried too.
func TestCrashDuringCommandAcceptsItOnce(t *testing.T) {
	marker := "CRASHMARK-4413"
	filler := strings.Repeat("k", 600_000)
	committed, uncommitted := 0, 0
	// A time.Duration literal is nanoseconds without its unit: every delay
	// here is spelled in milliseconds, none bare.
	delays := []time.Duration{0, 2 * time.Millisecond, 5 * time.Millisecond, 10 * time.Millisecond,
		20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond, 200 * time.Millisecond}
	type hit struct {
		delay     time.Duration
		committed bool
	}
	var hits []hit
	// killOne runs one round: crash after delay, restart, name the side the
	// kill landed on, replay the id and require the marker exactly once.
	killOne := func(i int, delay time.Duration) {
		// A fresh home per delay, so each round crashes its own store and
		// its own command id.
		h, _, conv, gen := workspaceSeeded(t)
		params := `{"commandId":"c-crash-` + itoa(i) + `","op":"draft.put","conversationId":"` + conv +
			`","generation":"` + gen + `","draftRev":"2","text":"` + marker + filler + `"}`
		h.send(t, `{"jsonrpc":"2.0","id":99,"method":"workspace.command","params":`+params+`}`)
		time.Sleep(delay)
		pid := daemonPID(t, h.home)
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		// Wait for the kill to land before respawning: a daemon still tearing
		// down holds its pid file, and the new one defers to it on purpose.
		for j := 0; j < 100; j++ {
			if syscall.Kill(pid, 0) != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}

		startDaemon(t, h.home, switchOn)
		b := startIn(t, h.home, []string{switchOn})
		_, _ = b.helloCaps(t, `"workspace.v1"`)
		b.openWorkspace(t, 0)
		// Before the replay: the marker already here means the commit landed
		// before the kill.
		side := "uncommitted"
		hitCommitted := strings.Count(joinPages(b.snapshotPages(t)), marker) > 0
		if hitCommitted {
			committed++
			side = "committed"
		} else {
			uncommitted++
		}
		hits = append(hits, hit{delay, hitCommitted})
		t.Logf("delay %v: kill landed %s", delay, side)
		assertAccepted(t, b.command(t, params)) // the replayed id
		if n := strings.Count(joinPages(b.snapshotPages(t)), marker); n != 1 {
			t.Fatalf("delay %v: the crashed draft landed %d times, want exactly 1", delay, n)
		}
	}
	for i := 0; i < len(delays); i++ {
		killOne(i, delays[i])
		if i+1 != len(delays) {
			continue // finer delays go in only once the ladder is done
		}
		// Where the change of sides sits between delays far apart, put more
		// delays inside that gap.
		lastUn, firstCom := -1, -1
		for k, x := range hits {
			if !x.committed {
				lastUn = k
			}
			if x.committed && firstCom < 0 {
				firstCom = k
			}
		}
		if lastUn < 0 || firstCom < 0 {
			continue // one side was never hit; the final check names it
		}
		lo, hi := hits[lastUn].delay, hits[firstCom].delay
		if hi > 4*lo+10*time.Millisecond {
			for f := 1; f <= 3; f++ {
				delays = append(delays, lo+(hi-lo)*time.Duration(f)/4)
			}
			t.Logf("sides changed between %v and %v: adding %v, %v and %v", lo, hi,
				lo+(hi-lo)/4, lo+(hi-lo)/2, lo+3*(hi-lo)/4)
		}
	}
	if committed == 0 || uncommitted == 0 {
		t.Errorf("the delays reached only one side of the commit: %d committed, %d uncommitted",
			committed, uncommitted)
	}
}

// TestFollowSurvivesRecordStorm follows from a cursor taken before 40
// near-max drafts: the daemon must reset the follower rather than drop
// records, and the snapshot afterwards must hold every one of them.
func TestFollowSurvivesRecordStorm(t *testing.T) {
	home := homeFor(t)
	// 40 conversations, so the 40 near-floor drafts update 40 different
	// records: forty revisions of one conversation are forty overwrites
	// of one record, and one record fits any frame.
	convs, gens := make([]string, 0, 40), make([]string, 0, 40)
	for i := range 40 {
		conv, gen := seedStore(t, home, "seed-"+itoa(i))
		convs, gens = append(convs, conv), append(gens, gen)
	}
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	h.helloCaps(t, `"workspace.v1"`)
	minFrame := h.floorOf(t)
	h.openWorkspace(t, minFrame)
	h.frameLimit = minFrame

	// Write the backlog first, subscribe second: at subscribe time the
	// batch after the cursor is ten frames wide, and the follower's very
	// first read cannot build it inside one frame (read.go says an over
	// MaxBytes batch is an error, not a short batch).
	base := h.snapshot(t)
	text := strings.Repeat("s", minFrame/4)
	seen := make([]string, 0, 40)
	for i := range 40 {
		sent := "STORMMARK-" + itoa(i) + " " + text
		seen = append(seen, "STORMMARK-"+itoa(i)+" ")
		assertAccepted(t, h.draftPut(t, convs[i], gens[i], "2", sent))
	}
	// follow returns only after the daemon's confirmation, which the
	// daemon writes before the follower starts, so the reset below can
	// only arrive after the ack.
	h.follow(t, jsonString(cursorOf(t, base)))

	// The over-frame backlog is refused whole: nothing of it may arrive
	// as a batch before the reset sends the client to re-snapshot.
	gotReset := false
	for i := 0; i < 120 && !gotReset; i++ {
		ps := string(h.recv(t))
		if strings.Contains(ps, `"reset":"`) {
			gotReset = true
			break
		}
		if strings.Contains(ps, `"put":[{`) {
			t.Fatalf("a partial batch arrived before the reset: %.120s", ps)
		}
	}
	if !gotReset {
		t.Fatal("a 40-record over-frame backlog reset no follower")
	}
	all := joinPages(h.snapshotPages(t))
	for _, m := range seen {
		// the trailing space keeps STORMMARK-1 from matching STORMMARK-10
		// through -19 in the count.
		if n := strings.Count(all, m); n != 1 {
			t.Fatalf("storm record %sappears %d times after the reset", m, n)
		}
	}
}

// TestConnectAndVanishLeavesNoTrace: half-open and hello-then-close
// streams must not pile up streams, followers or file descriptors.
func TestConnectAndVanishLeavesNoTrace(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	pid := daemonPID(t, h.home)
	before := openFDs(t, pid)

	for i := range 50 {
		c, err := net.Dial("unix", daemonSocket(h.home))
		if err != nil {
			t.Fatal(err)
		}
		if i%5 == 0 { // a quarter say hello, then vanish mid-negotiation
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			if rpc.WriteFrame(c, []byte(`{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"gone","version":"1"}}}`)) == nil {
				_, _ = c.Read(make([]byte, 1))
			}
		}
		c.Close()
	}
	time.Sleep(500 * time.Millisecond)

	// lsof may be missing (openFDs -1): the descriptor gate alone is
	// skipped then, never the vanished-clients stream itself.
	if after := openFDs(t, pid); before >= 0 && after >= 0 {
		if grown := after - before; grown > 5 {
			t.Fatalf("50 vanished clients left %d extra descriptors on the daemon", grown)
		}
	}
	b := startIn(t, h.home, []string{switchOn})
	_, _ = b.helloCaps(t, `"workspace.v1"`)
	b.openWorkspace(t, 0)
	assertAccepted(t, b.draftPut(t, conv, gen, "2", "daemon untroubled"))
}

// TestStoreLockRefusesASecondWriter: the daemon owns the store file; a
// second program that tries to open it the same way is refused at once,
// and the daemon does not care.
func TestStoreLockRefusesASecondWriter(t *testing.T) {
	h, _ := workspaceReady(t)
	_, err := store.Open(context.Background(), store.Options{
		Dir:   filepath.Join(h.home, "workspace"),
		Now:   time.Now,
		NewID: func() string { return "second-writer-probe" },
	})
	if !errors.Is(err, store.ErrLocked) {
		t.Fatalf("a second writer got %v, want ErrLocked", err)
	}
	b := startIn(t, h.home, []string{switchOn})
	_, _ = b.helloCaps(t, `"workspace.v1"`)
	b.openWorkspace(t, 0)
	b.snapshot(t)
}

// TestDoctorReportsTheServedStore: the health report says, in plain words,
// that the daemon serves the store it opened.
func TestDoctorReportsTheServedStore(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	assertAccepted(t, h.draftPut(t, conv, gen, "2", "reported whole"))
	d := doctorText(t, h.home)
	if !strings.Contains(d, "workspace") || !strings.Contains(d, "the daemon serves it") {
		t.Fatalf("the workspace line is missing from doctor:\n%s", d)
	}
}

// streamOffered dials the home's daemon on a fresh connection and reports
// whether a hello offering workspace.v1 gets the capability back.
func streamOffered(t *testing.T, home string) bool {
	t.Helper()
	conn, err := net.Dial("unix", daemonSocket(home))
	if err != nil {
		return false
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := rpc.WriteFrame(conn, []byte(`{"jsonrpc":"2.0","id":9100,"method":"hello","params":{"protocol":1,"client":{"name":"e2e-workspace stream","version":"1"},"capabilities":["workspace.v1"]}}`)); err != nil {
		t.Fatal(err)
	}
	for {
		p, err := rpc.ReadFrame(conn)
		if err != nil {
			return false
		}
		if bytes.Contains(p, []byte(`"id":9100`)) {
			return bytes.Contains(p, []byte("workspace.v1"))
		}
	}
}

func openFDs(t *testing.T, pid int) int {
	t.Helper()
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		return -1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, lsof, "-p", itoa(pid), "-Fn").Output()
	if err != nil && len(out) == 0 {
		return -1 // a vanished pid: the gate's premise died with it
	}
	n := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "f") {
			n++
		}
	}
	return n
}

func daemonSocket(home string) string { return daemon.SocketPath(home) }
