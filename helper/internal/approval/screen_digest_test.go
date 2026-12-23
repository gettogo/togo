package approval

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestScreenDigestSurvivesRestartOnlyForTheSameScreen(t *testing.T) {
	path := keptPath(t)
	if got, err := screenDigest(path, "ab", "c", false); err == nil || got != "" {
		t.Fatal("restoring a missing key succeeded")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("a restore created a folder")
	}
	first, err := screenDigest(path, "ab", "c", true)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := hex.DecodeString(first); len(b) != 32 || err != nil {
		t.Fatal("unexpected digest format")
	}
	for name, mode := range map[string]os.FileMode{filepath.Dir(path): os.ModeDir | 0o700, path + ".screen-key": 0o600} {
		if fi, err := os.Stat(name); err != nil || fi.Mode() != mode {
			t.Fatal("screen key or folder has the wrong permissions")
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the approvals file was used for key storage")
	}
	for _, create := range []bool{false, true} {
		if again, err := screenDigest(path, "ab", "c", create); err != nil || again != first {
			t.Fatal("the original screen no longer matches")
		}
	}
	for _, tc := range []struct{ path, session, fingerprint string }{
		{path, "ab", "d"},
		{path, "a", "bc"},
		{path, "other", "c"},
		{keptPath(t), "ab", "c"},
	} {
		if got, err := screenDigest(tc.path, tc.session, tc.fingerprint, true); err != nil || got == first {
			t.Fatal("screen digest was not scoped to its installation, session and prompt")
		}
	}
}

func TestScreenDigestNeverReplacesADamagedKey(t *testing.T) {
	path := keptPath(t)
	if _, err := screenDigest(path, "s", "prompt", true); err != nil {
		t.Fatal(err)
	}
	key := path + ".screen-key"
	for _, n := range []int{0, 32, 64, 65} {
		damaged := make([]byte, n)
		if err := os.WriteFile(key, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, create := range []bool{false, true} {
			if got, err := screenDigest(path, "s", "prompt", create); err == nil || got != "" {
				t.Fatal("a damaged screen key was used")
			}
		}
		if b, err := os.ReadFile(key); err != nil || !bytes.Equal(b, damaged) {
			t.Fatal("a damaged key file was overwritten")
		}
	}
}

func TestScreenDigestRequiresPrivateFiles(t *testing.T) {
	path := keptPath(t)
	if _, err := screenDigest(path, "s", "prompt", true); err != nil {
		t.Fatal(err)
	}
	refuse := func(path string) {
		t.Helper()
		for _, create := range []bool{false, true} {
			if got, err := screenDigest(path, "s", "prompt", create); err == nil || got != "" {
				t.Fatal("the key was used despite an unsafe link or permissions")
			}
		}
	}
	key := path + ".screen-key"
	if err := os.Symlink(key, path+".other.screen-key"); err != nil {
		t.Fatal(err)
	}
	refuse(path + ".other")
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	refuse(path)
	if err := os.Chmod(key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	refuse(path)
}

func TestScreenDigestConcurrentCreation(t *testing.T) {
	path := keptPath(t)
	results := make(chan string, 8)
	for range cap(results) {
		go func() {
			d, err := screenDigest(path, "s", "prompt", true)
			if err != nil {
				t.Error(err)
			}
			results <- d
		}()
	}
	var first string
	for range cap(results) {
		got := <-results
		if first == "" {
			first = got
		}
		if got == "" || got != first {
			t.Error("two first uses did not agree")
		}
	}
}
