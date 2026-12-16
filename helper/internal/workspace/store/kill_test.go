package store

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The kill tests run the store in a child process and kill it with SIGKILL
// at a named step inside a transaction, or at a random moment while it
// works, then reopen the file and check that every change happened whole
// or not at all.

const (
	envKillDir   = "TOGO_STORE_KILL_DIR"
	envKillOp    = "TOGO_STORE_KILL_OP"
	envKillPoint = "TOGO_STORE_KILL_POINT"
	envKillArg   = "TOGO_STORE_KILL_ARG"
)

// childOptions gives every process its own ID space, as the daemon's
// random IDs would.
func childOptions(dir string) Options {
	opts, _ := testOptions(dir)
	pid := os.Getpid()
	opts.NewID = func() string { return fmt.Sprintf("p%d-%d", pid, childIDs.Add(1)) }
	return opts
}

// childIDs is shared by every store a process opens, as random IDs would be.
var childIDs atomic.Int64

func TestKillChild(t *testing.T) {
	dir := os.Getenv(envKillDir)
	if dir == "" {
		t.Skip("run by the kill tests")
	}
	point, arg := os.Getenv(envKillPoint), os.Getenv(envKillArg)
	if os.Getenv(envKillOp) == "restore" {
		// No open first: closing a store folds its log in, and the restore
		// must cope with a log a crash left behind.
		stepHook = func(name string) {
			if name == point {
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
				select {}
			}
		}
		_, err := Restore(ctx, childOptions(dir), arg)
		fmt.Fprintln(os.Stderr, "returned:", err)
		os.Exit(0)
	}
	s, err := Open(ctx, childOptions(dir))
	if err != nil {
		os.Exit(3)
	}
	arm := func() {
		stepHook = func(name string) {
			if name == point {
				// The signal goes to the process, not this thread: wait for it here.
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
				select {}
			}
		}
	}
	var opErr error
	switch os.Getenv(envKillOp) {
	case "accept":
		arm()
		_, opErr = s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "hello"}})
	case "claim":
		s.Recover(ctx)
		arm()
		_, opErr = s.Claim(ctx, ClaimRequest{EffectID: arg, Mark: Mark{"transcript", "f1", 10}, Correlation: "hello"})
	case "terminal-sent", "terminal-failed":
		s.Recover(ctx)
		if _, err := s.Claim(ctx, ClaimRequest{EffectID: arg, Mark: Mark{TerminalFeed, "generation", 0}, Correlation: "terminal"}); err != nil {
			t.Fatal(err)
		}
		arm()
		outcome := TerminalSent
		if os.Getenv(envKillOp) == "terminal-failed" {
			outcome = TerminalFailed
		}
		opErr = s.RecordDispatch(ctx, arg, outcome)
	case "await":
		s.Recover(ctx)
		if _, err := s.Claim(ctx, ClaimRequest{EffectID: arg, Mark: Mark{"transcript", "f1", 10}, Correlation: "hello", Proof: "anchor"}); err != nil {
			t.Fatal(err)
		}
		arm()
		opErr = s.RecordDispatch(ctx, arg, Sent)
	case "withdraw":
		arm()
		_, opErr = s.WithdrawPrompt(ctx, arg)
	case "recover-now":
		arm()
		_, opErr = s.Recover(ctx)
	case "proof":
		arm()
		opErr = s.RecordReading(ctx, Reading{ConversationID: "c1", Feed: "transcript", Identity: "f1", From: 10, To: 20,
			Evidence: []Evidence{{Correlation: "hello", Position: 15}}})
	case "resolve":
		s.Recover(ctx)
		arm()
		_, opErr = s.Accept(ctx, "phone", "k7", Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: "k1",
			ReceiptRev: arg, Decision: "send_again"})
	case "walcommit":
		arm()
		_, opErr = s.Accept(ctx, "phone", "k3", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "only in the log"}})
	case "move":
		arm()
		opErr = s.RecordReading(ctx, Reading{ConversationID: "c1", Feed: "transcript", Identity: "f1", From: 20, To: 30,
			Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2},
				{Native: "q1-run", Phase: "waiting", StartedAt: time2}},
			Requests: []RequestUpdate{{RunNative: "q1-run", MovedFrom: "u1", Native: "q1", Question: "Run the tests?",
				ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	case "merge":
		arm()
		opErr = s.RecordReading(ctx, Reading{ConversationID: "c1", Conversation: &ConversationUpdate{Native: "real"}})
	case "busy":
		s.Recover(ctx)
		busyLoop(s)
	}
	// Reaching here means the step never came; say why for the parent.
	fmt.Fprintln(os.Stderr, "returned:", opErr)
	os.Exit(0)
}

// busyLoop plays a client and an adapter at once: it sends, claims,
// dispatches, proves and resolves until it is killed.
func busyLoop(s *Store) {
	for i := 0; ; i++ {
		id := fmt.Sprintf("k%d-%d", os.Getpid(), i)
		text := "t" + id
		var pos int64
		s.read.QueryRow(`SELECT position FROM source WHERE conversation = 'c1'`).Scan(&pos)
		if r, err := s.ReadReceipt(ctx, lastUncertain(s)); err == nil && i%3 == 0 {
			s.Accept(ctx, "phone", "r"+id, Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: r.ID,
				ReceiptRev: r.Rev, Decision: "send_again"})
		}
		s.Accept(ctx, "phone", id, Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: text}})
		work, _ := s.Select(ctx, 1)
		for _, w := range work {
			if res, _ := s.Claim(ctx, ClaimRequest{EffectID: w.EffectID, Mark: Mark{"transcript", "f1", pos}, Correlation: w.Text}); res.Claimed {
				s.RecordDispatch(ctx, w.EffectID, Sent)
				s.RecordReading(ctx, Reading{ConversationID: "c1", Feed: "transcript", Identity: "f1", From: pos, To: pos + 10,
					Evidence: []Evidence{{Correlation: w.Text, Position: pos + 5}}})
			}
		}
	}
}

func lastUncertain(s *Store) string {
	var id string
	s.read.QueryRow(`SELECT id FROM command WHERE state = 'uncertain' AND resolution = '' AND op = 'send' ORDER BY rowid DESC LIMIT 1`).Scan(&id)
	return id
}

// runChild starts the child and waits for it to die by SIGKILL. With a
// delay the parent kills it; otherwise the named point must do so.
func runChild(t *testing.T, dir, op, point, arg string, delay time.Duration) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKillChild$")
	cmd.Env = append(os.Environ(), envKillDir+"="+dir, envKillOp+"="+op, envKillPoint+"="+point, envKillArg+"="+arg)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if delay > 0 {
		time.Sleep(delay)
		cmd.Process.Signal(syscall.SIGKILL)
	}
	err := cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("%s at %s: child was not killed: %v: %s", op, point, err, stderr.String())
	}
}

// consistent checks what must hold after any crash, once Recover has run.
func consistent(t *testing.T, s *Store) {
	t.Helper()
	var check string
	if err := s.read.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Fatalf("integrity check: %s %v", check, err)
	}
	rows, err := s.read.Query(`SELECT c.id, c.state, e.state FROM command c JOIN effect e ON e.command = c.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string][]string{"queued": {"accepted"}, "applied": {"applied"}, "uncertain": {"uncertain"},
		"withdrawn": {"withdrawn"}, "claimed": nil}
	for rows.Next() {
		var id, receipt, effect string
		rows.Scan(&id, &receipt, &effect)
		ok := false
		for _, w := range want[effect] {
			ok = ok || w == receipt
		}
		if !ok {
			t.Fatalf("command %s: receipt %s with effect %s", id, receipt, effect)
		}
	}
	var orphans int
	s.read.QueryRow(`SELECT COUNT(*) FROM command c WHERE c.op = 'send' AND c.state <> 'refused'
		AND NOT EXISTS (SELECT 1 FROM message m WHERE m.id = c.message)`).Scan(&orphans)
	if orphans > 0 {
		t.Fatalf("%d sends without their message", orphans)
	}
	var n, lo, hi, h int64
	s.read.QueryRow(`SELECT COUNT(*), COALESCE(MIN(cursor), 0), COALESCE(MAX(cursor), 0) FROM event`).Scan(&n, &lo, &hi)
	h, _ = head(ctx, s.read)
	if n > 0 && (hi != h || n != hi-lo+1) {
		t.Fatalf("events %d from %d to %d, head %d", n, lo, hi, h)
	}
	var pos int64
	s.read.QueryRow(`SELECT COALESCE(MAX(position), 0) FROM source`).Scan(&pos)
	if pos%10 != 0 {
		t.Fatalf("source position %d is not a whole reading", pos)
	}
}

func killSetup(t *testing.T, op string) (dir, arg string) {
	t.Helper()
	dir = t.TempDir()
	s := must[*Store](t)(Open(ctx, childOptions(dir)))
	defer s.Close()
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 10, Reading{})
	if op == "accept" {
		return dir, ""
	}
	if op == "recover-now" {
		nowSend(t, s, "k1")
		return dir, ""
	}
	send(t, s, "k1", "hello")
	if op == "terminal-sent" || op == "terminal-failed" || op == "claim" || op == "await" || op == "withdraw" {
		return dir, effectOf(t, s, "k1")
	}
	claim(t, s, effectOf(t, s, "k1"), f, "hello")
	s.RecordDispatch(ctx, effectOf(t, s, "k1"), Sent)
	if op == "proof" {
		return dir, ""
	}
	s.RecordDispatch(ctx, effectOf(t, s, "k1"), Ambiguous)
	return dir, must[Receipt](t)(s.ReadReceipt(ctx, "k1")).Rev
}

var killPoints = map[string][]string{
	"terminal-sent": {"commit", "committed"}, "terminal-failed": {"commit", "committed"},
	"await":       {"commit", "committed"},
	"withdraw":    {"commit", "committed"},
	"recover-now": {"commit", "committed"},
	"accept":      {"accept.lookup", "accept.written", "commit", "committed"},
	"claim":       {"claim.loaded", "claim.written", "commit", "committed"},
	"proof":       {"proof.source", "proof.records", "proof.applied", "proof.settled", "commit", "committed"},
	"resolve":     {"accept.lookup", "resolve.original", "accept.written", "commit", "committed"},
}

// Each operation is killed at every step, and the file afterwards holds
// either the whole change or none of it.
func TestAKillBetweenAnyTwoStepsLeavesAWholeChangeOrNone(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	kills := 0
	for _, op := range []string{"accept", "claim", "await", "terminal-sent", "terminal-failed", "proof", "resolve", "withdraw", "recover-now"} {
		for _, point := range killPoints[op] {
			dir, arg := killSetup(t, op)
			runChild(t, dir, op, point, arg, 0)
			kills++
			s := must[*Store](t)(Open(ctx, childOptions(dir)))
			if op == "terminal-sent" || op == "terminal-failed" {
				recovered(t, s)
				want := "uncertain"
				if point == "committed" {
					want = map[string]string{"terminal-sent": "applied", "terminal-failed": "withdrawn"}[op]
				}
				if got := effectState(t, s, "k1"); got != want {
					t.Fatal(op, point, got, want)
				}
				consistent(t, s)
				s.Close()
				continue
			}
			if op == "await" {
				recovered(t, s)
				r := must[Receipt](t)(s.ReadReceipt(ctx, "k1"))
				if (r.Reason == AwaitingAgent) != (point == "committed") || len(must[[]Work](t)(s.Select(ctx, 10))) != 0 {
					t.Fatal(point, r.State, r.Reason)
				}
				s.Close()
				continue
			}
			if op == "withdraw" || op == "recover-now" {
				want := map[bool]string{true: "withdrawn", false: "queued"}[point == "committed"]
				if got := effectState(t, s, "k1"); got != want {
					t.Fatalf("%s killed at %s: %s, want %s", op, point, got, want)
				}
				consistent(t, s)
			}
			recovered(t, s)
			if op == "recover-now" && effectState(t, s, "k1") != "withdrawn" {
				t.Fatal("now revived after restart")
			}
			consistent(t, s)
			committed := point == "committed"
			switch op {
			case "accept":
				_, err := s.ReadReceipt(ctx, "k1")
				if (err == nil) != committed {
					t.Fatalf("accept killed at %s: receipt present %v", point, err == nil)
				}
				r := send(t, s, "k1", "hello")
				var effects int
				s.read.QueryRow(`SELECT COUNT(*) FROM effect WHERE command = 'k1'`).Scan(&effects)
				if r.State != "accepted" || effects != 1 {
					t.Fatalf("after retry: %+v with %d effects", r, effects)
				}
			case "claim":
				want := map[bool]string{true: "uncertain", false: "queued"}[committed]
				if st := effectState(t, s, "k1"); st != want {
					t.Fatalf("claim killed at %s: %s, want %s", point, st, want)
				}
			case "proof":
				var pos int64
				s.read.QueryRow(`SELECT position FROM source`).Scan(&pos)
				st, _ := receipt(t, s, "k1")
				if committed != (pos == 20) || committed != (st == "applied") {
					t.Fatalf("proof killed at %s: position %d, receipt %s", point, pos, st)
				}
			case "resolve":
				_, err := s.ReadReceipt(ctx, "k7")
				k1 := must[Receipt](t)(s.ReadReceipt(ctx, "k1"))
				if (err == nil) != committed || (k1.Resolution != "") != committed {
					t.Fatalf("resolve killed at %s: retry %v, resolution %q", point, err == nil, k1.Resolution)
				}
			}
			s.Close()
		}
	}
	t.Logf("%d kills at named steps", kills)
}

// A busy process killed at random moments always leaves a consistent file,
// and nothing it left uncertain is ever queued again.
func TestRandomKillsLeaveAConsistentFile(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	rounds := 30
	if v, err := strconv.Atoi(os.Getenv("TOGO_STORE_KILL_ROUNDS")); err == nil {
		rounds = v
	}
	seed := uint64(time.Now().UnixNano())
	rng := rand.New(rand.NewPCG(seed, 1))
	dir, _ := killSetup(t, "accept")
	for range rounds {
		runChild(t, dir, "busy", "", "", time.Duration(20+rng.IntN(150))*time.Millisecond)
		s := must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		consistent(t, s)
		s.Close()
	}
	s := must[*Store](t)(Open(ctx, childOptions(dir)))
	defer s.Close()
	var sends, applied, uncertain int
	s.read.QueryRow(`SELECT COUNT(*), SUM(state = 'applied'), SUM(state = 'uncertain') FROM command WHERE op IN ('send', 'delivery.resolve')`).
		Scan(&sends, &applied, &uncertain)
	t.Logf("seed %d: %d random kills, %d sends and retries, %d applied, %d uncertain", seed, rounds, sends, applied, uncertain)
}

// A restore killed at any step leaves either the old history whole,
// including commits only its log held, or the restored copy under a new
// epoch with nothing it had queued selectable. Never the copy under the
// old epoch.
func TestARestoreKilledAtAnyStepLeavesOneHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, point := range []string{"restore.staged", "restore.checkpointed", "restore.renamed", "committed"} {
		dir := t.TempDir()
		backup := filepath.Join(t.TempDir(), "copy.db")
		s := must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		send(t, s, "k1", "go")
		must[struct{}](t)(struct{}{}, s.Backup(ctx, backup))
		claim(t, s, effectOf(t, s, "k1"), f, "go")
		f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "go", Position: 5}}})
		epoch := s.Epoch()
		s.Close()
		runChild(t, dir, "walcommit", "committed", "", 0)
		runChild(t, dir, "restore", point, backup, 0)
		s = must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		consistent(t, s)
		if _, err := os.Stat(filepath.Join(dir, dbName+stagedSuffix)); !os.IsNotExist(err) {
			t.Fatalf("%s: a staged copy survived the next open", point)
		}
		_, logged := s.ReadReceipt(ctx, "k3")
		k1, _ := receipt(t, s, "k1")
		// The first commit in a restore is the staged copy's, before the rename.
		restored := point == "restore.renamed"
		switch {
		case !restored && (s.Epoch() != epoch || logged != nil || k1 != "applied"):
			t.Fatalf("%s: old history changed: epoch kept %v, logged commit %v, k1 %s", point, s.Epoch() == epoch, logged, k1)
		case restored && (s.Epoch() == epoch || logged == nil || k1 != "withdrawn"):
			t.Fatalf("%s: restored copy: new epoch %v, logged commit present %v, k1 %s", point, s.Epoch() != epoch, logged == nil, k1)
		}
		if work := must[[]Work](t)(s.Select(ctx, 10)); restored && len(work) != 0 {
			t.Fatalf("%s: restored work is selectable: %+v", point, work)
		}
		s.Close()
	}
}

// A move of a request killed at any step leaves it whole in one run or the
// other, with the answer waiting for it either still queued or withdrawn.
func TestARequestMoveKilledAtAnyStepIsWholeOrNotAtAll(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, point := range []string{"proof.source", "move.request", "proof.records", "commit", "committed"} {
		dir := t.TempDir()
		s := must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		f.read(t, 10, Reading{})
		q := openRequest(t, f, "q1")
		f.read(t, 9, Reading{})
		answer(t, s, "a1", q, "once")
		s.Close()
		runChild(t, dir, "move", point, "", 0)
		s = must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		consistent(t, s)
		var native, state string
		var n int
		s.read.QueryRow(`SELECT u.native, q.state FROM request q JOIN run u ON u.id = q.run WHERE q.id = ?`, q).Scan(&native, &state)
		s.read.QueryRow(`SELECT COUNT(*) FROM request`).Scan(&n)
		a1, _ := receipt(t, s, "a1")
		moved := point == "committed"
		switch {
		case n != 1:
			t.Fatalf("%s: %d requests", point, n)
		case moved && (native != "q1-run" || state != "open" || a1 != "withdrawn"):
			t.Fatalf("%s: moved request in %s, %s, answer %s", point, native, state, a1)
		case !moved && (native != "u1" || state != "claimed" || a1 != "accepted"):
			t.Fatalf("%s: unmoved request in %s, %s, answer %s", point, native, state, a1)
		}
		s.Close()
	}
}

// A merge killed at any step leaves both conversations as they were or
// the merge whole.
func TestAMergeKilledAtAnyStepIsWholeOrNotAtAll(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, point := range []string{"merge.moved", "commit", "committed"} {
		dir := t.TempDir()
		s := must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		named(t, s, "c0", "real", "g0")
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		f.read(t, 10, Reading{})
		q := openRequest(t, f, "q1")
		f.read(t, 9, Reading{})
		send(t, s, "k1", "go")
		s.Close()
		runChild(t, dir, "merge", point, "", 0)
		s = must[*Store](t)(Open(ctx, childOptions(dir)))
		recovered(t, s)
		consistent(t, s)
		var superseded, request, effect, message string
		s.read.QueryRow(`SELECT superseded_by FROM conversation WHERE id = 'c1'`).Scan(&superseded)
		s.read.QueryRow(`SELECT conversation FROM request WHERE id = ?`, q).Scan(&request)
		s.read.QueryRow(`SELECT conversation FROM effect WHERE command = 'k1'`).Scan(&effect)
		s.read.QueryRow(`SELECT m.conversation FROM message m JOIN command c ON c.message = m.id WHERE c.id = 'k1'`).Scan(&message)
		want := "c1"
		if point == "committed" {
			want = "c0"
		}
		if (superseded != "") != (want == "c0") || request != want || effect != want || message != want {
			t.Fatalf("%s: superseded by %q, request in %s, work in %s, message in %s", point, superseded, request, effect, message)
		}
		s.Close()
	}
}
