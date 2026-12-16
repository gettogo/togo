// The store file itself: what a damaged, newer or read-only store file does
// to a daemon that opens it, and the helpers that read the file back.
package e2e

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/gettogo/togo/helper/internal/workspace/store"

	"github.com/gettogo/togo/helper/internal/rpc"
)

// TestTextFileWhereTheStoreShouldBe hands the daemon a file that is not a
// database. The daemon runs v1 work normally, does not offer the stream, and
// never edits the file; doctor says in plain words the schema is unreadable.
func TestTextFileWhereTheStoreShouldBe(t *testing.T) {
	home := homeFor(t, "txt")
	if err := os.MkdirAll(filepath.Join(home, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "this file is a grocery list, not a database\nmilk, eggs, bread\n"
	dbPath := workspaceDB(home)
	if err := os.WriteFile(dbPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	res, _ := h.helloCaps(t, `"workspace.v1"`)
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			t.Fatalf("daemon attached a store from a text file: %v", caps)
		}
	}
	h.send(t, `{"jsonrpc":"2.0","id":81,"method":"agents.list","params":{}}`)
	h.wantResult(t, "81")
	h.send(t, `{"jsonrpc":"2.0","id":82,"method":"workspace.open","params":{"features":[],"maxFrame":8192}}`)
	h.wantError(t, rpc.CodeMethodNotFound, "82")
	if got := fileSHA(t, dbPath); got != sha256hex([]byte(body)) {
		t.Fatalf("the daemon rewrote the grocery list: %s", got)
	}
	if d := doctorText(t, home); !strings.Contains(d, "schema cannot be read") {
		t.Fatalf("doctor did not say the store is unreadable:\n%s", d)
	}
}

// TestEmptyStoreFileGetsMigrated: an empty file is the daemon's to fill.
func TestEmptyStoreFileGetsMigrated(t *testing.T) {
	home := homeFor(t, "empty")
	if err := os.MkdirAll(filepath.Join(home, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := workspaceDB(home)
	if err := os.WriteFile(dbPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	res, _ := h.helloCaps(t, `"workspace.v1"`)
	found := false
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the daemon did not adopt the empty file it migrated: %v", caps)
	}
	h.openWorkspace(t, 0)
	h.snapshot(t) // the migrated schema answers: whole, empty, served
	if fileSHA(t, dbPath) == sha256hex(nil) {
		t.Fatal("the store file is still the empty file")
	}
	// And the migrated file takes a real draft: the daemon steps aside,
	// the store API (which starts conversations without routes) writes
	// one, and a fresh daemon serves it.
	shutdownDaemon(t, home)
	conv, _ := seedStore(t, home, "migrated in")
	startDaemon(t, home, switchOn)
	b := startIn(t, home, []string{switchOn})
	_, _ = b.helloCaps(t, `"workspace.v1"`)
	b.openWorkspace(t, 0)
	if !strings.Contains(joinPages(b.snapshotPages(t)), "migrated in") {
		t.Fatal("the migrated store did not serve the draft")
	}
	_ = conv
}

// TestNewerSchemaStoreIsLeftAlone marks the store file as written by a
// newer helper: the daemon refuses it byte for byte, offers no stream, and
// creates no side files.
func TestNewerSchemaStoreIsLeftAlone(t *testing.T) {
	home := homeFor(t)
	seedStore(t, home, "seeded for the newer test")
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	_, _ = h.helloCaps(t, `"workspace.v1"`)
	h.openWorkspace(t, 0)
	h.snapshot(t)
	shutdownDaemon(t, home)

	db, err := sql.Open("sqlite", workspaceDB(home))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 999`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	pragma := fileSHA(t, workspaceDB(home))

	startDaemon(t, home, switchOn)
	b := startIn(t, home, []string{switchOn})
	res, _ := b.helloCaps(t, `"workspace.v1"`)
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			t.Fatalf("daemon attached a store it cannot understand: %v", caps)
		}
	}
	if after := fileSHA(t, workspaceDB(home)); after != pragma {
		t.Fatalf("the newer-schema file changed under a daemon that refused it: %s -> %s", pragma, after)
	}
	// A daemon that reads the version and refuses may let sqlite make
	// an empty log; it may not put a single frame in it.
	assertNoStoreWrites(t, home)
	for _, n := range homeFiles(t, home) {
		if !strings.HasPrefix(n, "workspace/") {
			continue
		}
		switch n {
		case "workspace/workspace.db", "workspace/workspace.lock", "workspace/workspace.serial",
			// sqlite makes the write-ahead log and its shared-memory
			// index the moment any connection reads a WAL database; the
			// promise above is the database bytes, which this daemon
			// left alone.
			"workspace/workspace.db-shm", "workspace/workspace.db-wal":
		default:
			t.Fatalf("the refused store grew a side file it did not need: %s", n)
		}
	}
	if d := doctorText(t, home); !strings.Contains(d, "does not serve it") {
		t.Fatalf("doctor did not report the un-served store:\n%s", d)
	}
}

// TestReadOnlyStoreFileServesNoStoreUntilFixed: the store file is there but
// the daemon may not write it, so it runs without the stream and says so in
// its log; granting the write and restarting brings the stream up. (A folded
// directory mode proves nothing on this filesystem: APFS lets the owner
// create files in a 0500 folder.)

// TestReadOnlyStoreFileServesNoStoreUntilFixed: the store file is there but
// the daemon may not write it, so it runs without the stream and says so in
// its log; granting the write and restarting brings the stream up. (A folded
// directory mode proves nothing on this filesystem: APFS lets the owner
// create files in a 0500 folder.)
func TestReadOnlyStoreFileServesNoStoreUntilFixed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads and writes 0444 files whatever their mode")
	}
	home := homeFor(t)
	seedStore(t, home, "seed under lock")
	if err := os.Chmod(workspaceDB(home), 0o444); err != nil {
		t.Fatal(err)
	}
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	res, _ := h.helloCaps(t, `"workspace.v1"`)
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			t.Fatalf("a daemon that cannot write the store offered the stream: %v", caps)
		}
	}
	h.send(t, `{"jsonrpc":"2.0","id":91,"method":"agents.list","params":{}}`)
	h.wantResult(t, "91")
	if l := daemonLog(t, home); !strings.Contains(l, "workspace unavailable") {
		t.Fatalf("the daemon never said why the stream is off:\n%s", l)
	}

	if err := os.Chmod(workspaceDB(home), 0o644); err != nil {
		t.Fatal(err)
	}
	shutdownDaemon(t, home)
	startDaemon(t, home, switchOn)
	b := startIn(t, home, []string{switchOn})
	_, _ = b.helloCaps(t, `"workspace.v1"`)
	b.openWorkspace(t, 0)
	// The conversation seeded while the file was writable is whole again,
	// and the stream wrote once more: the snapshot after a fresh draft shows
	// both.
	conv, gen := b.snapshotConversation(t)
	if conv == "" {
		t.Fatal("the seeded conversation did not come back")
	}
	_ = gen
	assertAccepted(t, b.draftPutFor(t, conv, "writable again"))
}

// TestCrashDuringCommandAcceptsItOnce SIGKILLs the daemon at each of a
// spread of delays after a large draft is sent, so the crash lands on both
// sides of the commit: a snapshot taken after the restart and before the
// replay shows the marker when the commit had already landed (a committed
// hit) and shows nothing when it had not (an uncommitted hit). The same
// command id is then replayed, and the marker must appear exactly once in
// the whole snapshot - once per side hit, and both sides must be reached
// across the delays, or the case proves nothing about one of them.

// seedStore writes a conversation and its drafts straight into the store
// file while no daemon has it locked. The daemon advertises no delivery
// routes yet, so a start over the wire is refused; this is how a stream
// test gets a conversation to work on, since the store API does not gate
// starts.
func seedStore(t *testing.T, home string, texts ...string) (conv, gen string) {
	t.Helper()
	var st *store.Store
	var err error
	for i := 0; i < 60; i++ {
		st, err = store.Open(context.Background(), store.Options{
			Dir: filepath.Join(home, "workspace"),
			Now: time.Now,
			NewID: func() string {
				b := make([]byte, 12)
				rand.Read(b)
				return hex.EncodeToString(b)
			},
		})
		if err == nil || !errors.Is(err, store.ErrLocked) {
			break
		}
		// a daemon that just asked to stop may still be releasing the lock
		// when its socket already went silent.
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("seed open: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	uniq := func() string {
		b := make([]byte, 6)
		rand.Read(b)
		return hex.EncodeToString(b)
	}
	r, err := st.Accept(ctx, "e2e-seed", "c-seed-start-"+uniq(), store.Start{
		ProjectID: "p-e2e", Agent: "claude", Route: "terminal",
	})
	if err != nil || r.ConversationID == "" || r.Generation == "" {
		t.Fatalf("seed start: receipt %+v err %v", r, err)
	}
	conv, gen = r.ConversationID, r.Generation
	for i, text := range texts {
		if _, err := st.Accept(ctx, "e2e-seed", fmt.Sprintf("c-seed-d%d-%s", i, uniq()), store.DraftPut{
			ConversationID: conv, Generation: gen, DraftRev: strconv.Itoa(i + 1), Text: text,
		}); err != nil {
			t.Fatalf("seed draft %d: %v", i+1, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatalf("seed close: %v", err)
	}
	return conv, gen
}

// workspaceSeeded is workspaceReady over a home whose store already holds
// one conversation with a "the seed draft" entry: the conversation cases
// build on it.
func workspaceSeeded(t *testing.T) (*helper, map[string]any, string, string) {
	t.Helper()
	home := homeFor(t)
	conv, gen := seedStore(t, home, "the seed draft")
	startDaemon(t, home, "TOGO_WORKSPACE=1")
	h := startIn(t, home, []string{"TOGO_WORKSPACE=1"})
	res, _ := h.helloCaps(t, `"workspace.v1"`)
	caps, _ := res["capabilities"].([]any)
	found := false
	for _, c := range caps {
		if c == "workspace.v1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("daemon with a healthy seeded store did not offer the stream: %v", caps)
	}
	return h, h.openWorkspace(t, 0), conv, gen
}

// workspaceReady starts a switch-on helper, greets offering workspace.v1
// and opens the stream.
func workspaceReady(t *testing.T) (*helper, map[string]any) {
	t.Helper()
	h := startHelperEnv(t)
	res, _ := h.helloCaps(t, `"workspace.v1"`)
	caps, _ := res["capabilities"].([]any)
	found := false
	for _, c := range caps {
		if c == "workspace.v1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("daemon did not offer workspace.v1: %v", caps)
	}
	return h, h.openWorkspace(t, 0)
}

// nextID counts request ids per helper; ids are chosen so each test can
// tell at a glance which call a stray answer belongs to.

// assertNoStoreWrites proves no daemon wrote the store: sqlite may let a
// reader make the write-ahead log, but a frame in it - past its 32-byte
// header - is a commit nobody promised.
func assertNoStoreWrites(t *testing.T, home string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, "workspace", "workspace.db-wal"))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	if len(b) > 32 {
		t.Fatalf("the daemon wrote %d bytes of frames into the write-ahead log", len(b)-32)
	}
}

func sha256hex(b []byte) string {
	// fileSHA hashes through the same function the store tests trust.
	return fileSHABytes(b)
}

// draftTexts pulls the draft texts for one conversation out of snapshot
// pages, in the order the daemon stored them.

// snapshotConversation returns the one conversation id a snapshot holds,
// empty when there is none.
func (h *helper) snapshotConversation(t *testing.T) (conv, gen string) {
	t.Helper()
	for _, p := range h.snapshotPages(t) {
		var r struct {
			Result struct {
				Items []struct {
					Kind       string `json:"kind"`
					ID         string `json:"id"`
					Generation string `json:"generation"`
				} `json:"items"`
			} `json:"result"`
		}
		if json.Unmarshal(p, &r) != nil {
			continue
		}
		for _, it := range r.Result.Items {
			if it.Kind == "conversation" {
				return it.ID, it.Generation
			}
		}
	}
	return "", ""
}

// draftPutFor writes rev 2 of a conversation known only by id: it reads
// the generation off the last snapshot itself.
func (h *helper) draftPutFor(t *testing.T, conv, text string) []byte {
	t.Helper()
	_, gen := h.snapshotConversation(t)
	return h.draftPut(t, conv, gen, "2", text)
}

// daemonLog reads the log the harness daemons write (their stderr goes
// there), where store failures are said in plain words.
func daemonLog(t *testing.T, home string) string {
	t.Helper()
	for _, name := range []string{"daemon-test.log", "daemon.log"} {
		if b, err := os.ReadFile(filepath.Join(home, "log", name)); err == nil {
			return string(b)
		}
	}
	return ""
}

// doctorText runs togo doctor for a home and returns all of its output.
func doctorText(t *testing.T, home string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, togoBinary(t), "doctor")
	cmd.Env = append(baseEnv(), "TOGO_HOME="+home, "TOGO_TEST_AWAKE_OFF=1", "TOGO_WORKSPACE=1")
	b, err := cmd.CombinedOutput()
	_ = err // doctor's exit code reports findings, the test reads the words
	return string(b)
}

// homeFiles lists every path under a home, relative, sorted. Socket files
// are named, never read.
func homeFiles(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(home, p)
		if err != nil {
			return err
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// fileSHA hashes a file; missing files hash as "absent".
func fileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "absent"
		}
		t.Fatal(err)
	}
	return fileSHABytes(b)
}

func fileSHABytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// startHelperBase is startHelper with an environment; kept internal so
// startHelperEnv can add the workspace switch. The daemon starts first and
// is waited on: serve would start it too, but then the first hello can
// negotiate before the build attaches the store, and that stream never
// gets the stream on this run.
