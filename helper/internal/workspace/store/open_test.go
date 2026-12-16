package store

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenCreatesPrivateFilesAndAnEpoch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	opts, _ := testOptions(dir)
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, dbName): 0o600, filepath.Join(dir, lockName): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", filepath.Base(path), got, want)
		}
	}
	if s.HostID() != "h1" || s.Epoch() == "" {
		t.Fatalf("host %q epoch %q", s.HostID(), s.Epoch())
	}
}

func TestOpenMigratesAnEmptyFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, dbName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opts, _ := testOptions(dir)
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != latestVersion() {
		t.Fatalf("user_version %d, %v", v, err)
	}
}

func TestEpochSurvivesARestart(t *testing.T) {
	s, _ := openTest(t)
	epoch := s.Epoch()
	s = reopen(t, s)
	if s.Epoch() != epoch {
		t.Fatalf("epoch changed on restart: %s -> %s", epoch, s.Epoch())
	}
}

func TestOpenRefusesANewerSchemaAndLeavesItUntouched(t *testing.T) {
	s, _ := openTest(t)
	opts := s.opts
	if _, err := s.db.Exec(`PRAGMA user_version=99`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	path := filepath.Join(opts.Dir, dbName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, opts); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("got %v, want ErrNewerSchema", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("a newer database was modified")
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		if wal, _ := os.ReadFile(path + "-wal"); len(wal) > 0 {
			t.Fatal("a newer database gained a write-ahead log")
		}
	}
}

func TestASecondWriterInTheSameProcessIsRefused(t *testing.T) {
	s, _ := openTest(t)
	if _, err := Open(ctx, s.opts); !errors.Is(err, ErrLocked) {
		t.Fatalf("got %v, want ErrLocked", err)
	}
}

// The lock belongs to the open file, so another process is refused too, and
// the store opens again once that process is gone.
func TestASecondWriterInAnotherProcessIsRefused(t *testing.T) {
	if dir := os.Getenv("TOGO_STORE_HOLD_LOCK"); dir != "" {
		opts, _ := testOptions(dir)
		if _, err := Open(ctx, opts); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("open\n")
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestASecondWriterInAnotherProcessIsRefused$")
	cmd.Env = append(os.Environ(), "TOGO_STORE_HOLD_LOCK="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	line := make([]byte, 5)
	if _, err := out.Read(line); err != nil || string(line) != "open\n" {
		t.Fatalf("child did not open the store: %q %v", line, err)
	}
	opts, _ := testOptions(dir)
	if _, err := Open(ctx, opts); !errors.Is(err, ErrLocked) {
		t.Fatalf("got %v, want ErrLocked", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("open after the other writer died: %v", err)
	}
	s.Close()
}

// A folder name with URI syntax in it must name that folder and no other,
// for the database, the read-only check, a backup and a restore.
func TestAFolderNameWithURICharactersOpensThatFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, `it's 100% ?mode=ro#x`)
	opts, _ := testOptions(dir)
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	seedConversation(t, s, "c1")
	backup := filepath.Join(dir, `copy 50%?#'.db`)
	if err := s.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for _, name := range []string{dbName, `copy 50%?#'.db`} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatalf("files outside the folder: %d entries in its parent", len(entries))
	}
	r, err := Restore(ctx, opts, backup)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.ReadReceipt(ctx, "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read after restore: %v", err)
	}
	var n int
	r.read.QueryRow(`SELECT COUNT(*) FROM conversation`).Scan(&n)
	if n != 1 {
		t.Fatalf("restored %d conversations", n)
	}
}
