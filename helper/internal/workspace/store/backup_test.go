package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestARestoredFileGetsANewEpochAndSetsWorkAside(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k1", "claimed")
	send(t, s, "k2", "queued")
	backup := filepath.Join(t.TempDir(), "copy.db")
	if err := s.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(backup); info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %o", info.Mode().Perm())
	}
	old, oldCursor := s.Epoch(), must[string](t)(s.Head(ctx))
	opts := s.opts
	s.Close()
	r := must[*Store](t)(Restore(ctx, opts, backup))
	defer r.Close()
	if r.Epoch() == old {
		t.Fatal("restored file kept its epoch")
	}
	if st, _ := receipt(t, r, "k2"); st != "withdrawn" {
		t.Fatalf("queued work after restore: %s", st)
	}
	if st, _ := receipt(t, r, "k1"); st != "uncertain" {
		t.Fatalf("claimed work after restore: %s", st)
	}
	if _, err := r.Follow(ctx, FollowRequest{After: oldCursor}); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("old cursor after restore: %v", err)
	}
}

// A file put back underneath the helper, without Restore, is noticed by its
// older incarnation and treated the same way.
func TestAFileRolledBackUnderneathGetsANewEpoch(t *testing.T) {
	s, _ := openTest(t)
	backup := filepath.Join(t.TempDir(), "copy.db")
	must[struct{}](t)(struct{}{}, s.Backup(ctx, backup))
	s = reopen(t, s)
	epoch, opts := s.Epoch(), s.opts
	s.Close()
	putBack(t, backup, filepath.Join(opts.Dir, dbName))
	s2 := must[*Store](t)(Open(ctx, opts))
	defer s2.Close()
	if s2.Epoch() == epoch {
		t.Fatal("a rolled back file kept its epoch")
	}
}

// Migration copies a file that holds data before changing it.
func TestMigrationCopiesTheFileFirst(t *testing.T) {
	saved := migrations
	t.Cleanup(func() { migrations = saved })
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	opts := s.opts
	s.Close()
	migrations = append(append([]string{}, saved...), `ALTER TABLE conversation ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;`)
	s2 := must[*Store](t)(Open(ctx, opts))
	defer s2.Close()
	copyPath := filepath.Join(opts.Dir, dbName+".v"+strconv.Itoa(len(saved))+".bak")
	v, err := opts.schemaVersionOf(ctx, copyPath)
	if err != nil || v != len(saved) {
		t.Fatalf("copy version %d, %v", v, err)
	}
	var pinned int
	if err := s2.read.QueryRow(`SELECT pinned FROM conversation WHERE id = 'c1'`).Scan(&pinned); err != nil {
		t.Fatalf("migrated column: %v", err)
	}
	if s2.Epoch() != s.Epoch() {
		t.Fatal("a lossless migration changed the epoch")
	}
}

// With the disk full nothing is accepted or
// announced, reads keep working and the store writes again once there is room.
func TestAFullDiskAcceptsNothingAndKeepsReads(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	var pages int64
	s.db.QueryRow(`PRAGMA page_count`).Scan(&pages)
	if _, err := s.db.Exec(`PRAGMA max_page_count = ` + strconv.FormatInt(pages, 10)); err != nil {
		t.Fatal(err)
	}
	head := must[string](t)(s.Head(ctx))
	_, err := s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "queue",
		Content: &Content{Text: strings.Repeat("secret words ", 4000)}})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatal("the error carries message text")
	}
	if h, _ := s.Head(ctx); h != head {
		t.Fatal("a failed commit announced an event")
	}
	if _, err := s.ReadReceipt(ctx, "k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("receipt after a failed commit: %v", err)
	}
	if _, err := s.Snapshot(ctx, SnapshotRequest{}); err != nil {
		t.Fatalf("read with a full disk: %v", err)
	}
	s.db.Exec(`PRAGMA max_page_count = 1073741823`)
	if r := send(t, s, "k1", "now there is room"); r.State != "accepted" {
		t.Fatalf("after space returned: %+v", r)
	}
}

// The last SQLite connection can still be closing its WAL when the
// next helper gets the workspace lock. Hold its exclusive lock across
// the first schema read, then release it within the configured wait.
func TestReopenWaitsForTheSchemaLock(t *testing.T) {
	opts, _ := testOptions(t.TempDir())
	opts.BusyTimeout = 5 * time.Second
	s := must[*Store](t)(Open(ctx, opts))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	other := must[*sql.DB](t)(sql.Open("sqlite", fileURI(filepath.Join(opts.Dir, dbName))))
	defer other.Close()
	other.SetMaxOpenConns(1)
	if _, err := other.Exec(`PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	time.AfterFunc(100*time.Millisecond, func() { released <- other.Close() })
	reopened, err := Open(ctx, opts)
	if err == nil {
		defer reopened.Close()
	}
	if releaseErr := <-released; releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Another program holding a write transaction makes writes fail as
// unavailable after the busy timeout. Reads keep working.
func TestALockedDatabaseRefusesWritesAndKeepsReads(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	other, err := sql.Open("sqlite", fileURI(filepath.Join(s.opts.Dir, dbName)))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	conn, err := other.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	put := DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "x"}
	if _, err := s.Accept(ctx, "p", "k1", put); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want ErrUnavailable", err)
	}
	if _, err := s.Snapshot(ctx, SnapshotRequest{}); err != nil {
		t.Fatalf("read while locked: %v", err)
	}
	conn.ExecContext(ctx, `ROLLBACK`)
	if _, err := s.Accept(ctx, "p", "k1", put); err != nil {
		t.Fatalf("write after the lock was released: %v", err)
	}
}

// putBack copies a file over the stopped store by hand, the way a person
// restoring from another backup tool would.
func putBack(t *testing.T, src, dst string) {
	t.Helper()
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(dst + suffix)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatal(err)
	}
}

// A file put back by hand from a copy taken earlier in the same run of the
// helper is still noticed, by its older newest batch.
func TestAFilePutBackFromTheSameRunGetsANewEpoch(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "go")
	backup := filepath.Join(t.TempDir(), "copy.db")
	must[struct{}](t)(struct{}{}, s.Backup(ctx, backup))
	claim(t, s, effectOf(t, s, "k1"), f, "go")
	f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "go", Position: 1}}})
	epoch, opts := s.Epoch(), s.opts
	s.Close()
	putBack(t, backup, filepath.Join(opts.Dir, dbName))
	s2 := must[*Store](t)(Open(ctx, opts))
	defer s2.Close()
	recovered(t, s2)
	if s2.Epoch() == epoch {
		t.Fatal("a file put back from the same run kept its epoch")
	}
	if work := must[[]Work](t)(s2.Select(ctx, 10)); len(work) != 0 {
		t.Fatalf("an applied send is selectable again: %+v", work)
	}
}

// A file written by the first layout is copied, brought forward and keeps
// its records and epoch. Its conversations were never declared, so they
// offer nothing until their source says again what the agent can do.
func TestAVersionOneFileIsBroughtForward(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 4, Reading{Messages: []SourceMessage{{Key: "m", Author: "agent", State: "complete", Body: "kept"}}})
	epoch, opts := s.Epoch(), s.opts
	s.Close()
	// Take the file back to the first layout.
	db, err := sql.Open("sqlite", fileURI(filepath.Join(opts.Dir, dbName)))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`ALTER TABLE request DROP COLUMN picks`, `ALTER TABLE request DROP COLUMN unanswerable`, `DROP TABLE file_change`, `DROP INDEX messages_by_run`,
		`DROP TABLE project_mark`, `DROP INDEX one_online`, `DROP INDEX last_ended`, `DROP TABLE project_name`,
		`DROP TABLE split`, `DROP TABLE generation_end`, `DROP INDEX conversation_native`, `ALTER TABLE conversation DROP COLUMN native`,
		`ALTER TABLE conversation DROP COLUMN superseded_by`, `ALTER TABLE source DROP COLUMN generation`, `ALTER TABLE source DROP COLUMN serial`,
		`ALTER TABLE conversation DROP COLUMN offered`, `ALTER TABLE conversation DROP COLUMN history`,
		`ALTER TABLE conversation DROP COLUMN history_reason`, `ALTER TABLE request DROP COLUMN decision`,
		`ALTER TABLE request DROP COLUMN choice`, `DROP TABLE past_ask`, `ALTER TABLE request DROP COLUMN occurrence`, `ALTER TABLE request DROP COLUMN form`, `ALTER TABLE conversation DROP COLUMN title_source`, `ALTER TABLE conversation DROP COLUMN subject`, `ALTER TABLE conversation DROP COLUMN subject_first`,
		`ALTER TABLE run DROP COLUMN session`, `ALTER TABLE run DROP COLUMN start`,
		`ALTER TABLE request DROP COLUMN session`, `ALTER TABLE request DROP COLUMN start`, `PRAGMA user_version = 1`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s2 := must[*Store](t)(Open(ctx, opts))
	defer s2.Close()
	if v, err := opts.schemaVersionOf(ctx, filepath.Join(opts.Dir, dbName+".v1.bak")); err != nil || v != 1 {
		t.Fatalf("copy before migration: version %d, %v", v, err)
	}
	if s2.Epoch() != epoch {
		t.Fatal("the migration changed the epoch")
	}
	src := must[[]SourceState](t)(s2.Sources(ctx, "c1"))
	if len(src) != 1 || src[0].Position != 4 {
		t.Fatalf("sources after migration %+v", src)
	}
	if got := conversationActions(t, s2, "c1"); len(got) != 0 {
		t.Fatalf("an undeclared conversation offers %v", got)
	}
}
