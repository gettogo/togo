package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// blockRecord makes the next record write fail by putting a folder where
// its temporary file goes. It returns a function that clears the way.
func blockRecord(t *testing.T, s *Store) func() {
	t.Helper()
	tmp := s.recordPath() + ".tmp"
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return func() { os.RemoveAll(tmp) }
}

// A claim whose record cannot be written gives no permission to dispatch,
// and no claim is allowed until a record write succeeds again.
func TestAClaimWhoseRecordCannotBeWrittenIsRefused(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	f := newFeed(s, "c1")
	send(t, s, "k1", "go")
	unblock := blockRecord(t, s)
	res, err := s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, s, "k1"), Mark: f.mark(), Correlation: "go"})
	if !errors.Is(err, ErrUnavailable) || res.Claimed {
		t.Fatalf("claim without a record: %+v, %v", res, err)
	}
	must[Receipt](t)(s.Accept(ctx, "phone", "k2", Send{ConversationID: "c2", Generation: "g1", Mode: "queue", Content: &Content{Text: "other"}}))
	if _, err := s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, s, "k2"), Mark: f.mark(), Correlation: "other"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a later claim while the record is broken: %v", err)
	}
	unblock()
	if !claim(t, s, effectOf(t, s, "k2"), newFeed(s, "c2"), "other").Claimed {
		t.Fatal("claims did not resume once the record could be written")
	}
	s = reopen(t, s)
	recovered(t, s)
	if st, _ := receipt(t, s, "k1"); st != "uncertain" {
		t.Fatalf("the claim made without a record: %s", st)
	}
}

func TestAClaimWhoseRecordCannotBeFlushedIsRefused(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	send(t, s, "k1", "go")
	saved := syncRecord
	t.Cleanup(func() { syncRecord = saved })
	syncRecord = func(*os.File) error { return errors.New("flush failed") }
	res, err := s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, s, "k1"), Mark: newFeed(s, "c1").mark(), Correlation: "go"})
	if !errors.Is(err, ErrUnavailable) || res.Claimed {
		t.Fatalf("claim with an unflushed record: %+v, %v", res, err)
	}
}

func TestOpenFailsWhenTheRecordCannotBeWritten(t *testing.T) {
	s, _ := openTest(t)
	opts := s.opts
	s.Close()
	if err := os.Mkdir(filepath.Join(opts.Dir, recordName+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(opts.Dir, recordName+".tmp", "x"), nil, 0o600)
	if _, err := Open(ctx, opts); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("open without a record: %v", err)
	}
}

// A torn or missing record proves nothing, so the file is treated as if it
// had gone back in time.
func TestATornOrMissingRecordStartsANewEpoch(t *testing.T) {
	for name, damage := range map[string]func(path string){
		"torn":    func(p string) { b, _ := os.ReadFile(p); os.WriteFile(p, b[:len(b)/2], 0o600) },
		"empty":   func(p string) { os.WriteFile(p, nil, 0o600) },
		"altered": func(p string) { b, _ := os.ReadFile(p); b[4] ^= 1; os.WriteFile(p, b, 0o600) },
		"missing": func(p string) { os.Remove(p) },
	} {
		s, _ := openTest(t)
		epoch, opts := s.Epoch(), s.opts
		s.Close()
		damage(filepath.Join(opts.Dir, recordName))
		s2 := must[*Store](t)(Open(ctx, opts))
		if s2.Epoch() == epoch {
			t.Errorf("%s record: the epoch was kept", name)
		}
		s2.Close()
	}
}
