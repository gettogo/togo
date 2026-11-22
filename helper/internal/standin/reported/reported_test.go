package reported

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadFallsBackToTheDefault(t *testing.T) {
	home := t.TempDir()
	if got := Read(home, "omp", "18.21.0"); got != "18.21.0" {
		t.Errorf("no file: %q", got)
	}
	os.MkdirAll(filepath.Dir(Path(home, "omp")), 0o700)
	for _, bad := range []string{"", "nonsense", "1.2", "1.2.3\n4.5.6", "../../x"} {
		os.WriteFile(Path(home, "omp"), []byte(bad), 0o600)
		if got := Read(home, "omp", "18.21.0"); got != "18.21.0" {
			t.Errorf("file %q: read %q, want the default", bad, got)
		}
	}
}

func TestWriteThenReadPerAgentAndClear(t *testing.T) {
	home := t.TempDir()
	if err := Write(home, "omp", "99.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := Write(home, "opencode", "2.9.1-beta.2"); err != nil {
		t.Fatal(err)
	}
	if got := Read(home, "omp", "d"); got != "99.0.0" {
		t.Errorf("omp = %q", got)
	}
	if got := Read(home, "opencode", "d"); got != "2.9.1-beta.2" {
		t.Errorf("opencode = %q", got)
	}
	if err := Write(home, "omp", ""); err != nil {
		t.Fatal(err)
	}
	if got := Read(home, "omp", "d"); got != "d" {
		t.Errorf("after clearing, omp = %q", got)
	}
	if err := Write(home, "omp", ""); err != nil {
		t.Errorf("clearing twice: %v", err)
	}
}

func TestWriteRefusesWhatIsNotAVersion(t *testing.T) {
	for _, bad := range []string{"x", "1.2", "1.2.3.4", "1.2.3 ", "v1.2.3", "1.2.3/../x"} {
		if err := Write(t.TempDir(), "omp", bad); err == nil {
			t.Errorf("Write(%q) succeeded", bad)
		}
	}
	if err := Write(t.TempDir(), "claude", "1.2.3"); err == nil {
		t.Error("Write accepted an agent the stand-in is not")
	}
}
