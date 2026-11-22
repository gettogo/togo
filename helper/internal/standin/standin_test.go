package standin

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/adapters/omp"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/standin/reported"
)

func run(name string, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = Run(context.Background(), name, args, nil, &o, &e)
	return code, o.String(), e.String()
}

// The version line is what the omp adapter's version check reads, and the
// version is in the range it accepts.
func TestOMPVersionSatisfiesTheAdapter(t *testing.T) {
	a, err := spec.Parse(omp.AdapterFile())
	if err != nil {
		t.Fatalf("adapter: %v", err)
	}
	code, out, _ := run("/x/y/omp", "--version")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := strings.Join(a.Harness.Version, " "); got != "omp --version" {
		t.Fatalf("the adapter asks %q", got)
	}
	m := a.Harness.Pattern
	if re := compile(t, m); re == nil || re.FindStringSubmatch(out) == nil {
		t.Fatalf("the adapter's pattern %q does not read %q", m, out)
	}
	if out != "omp/"+OMPVersion+"\n" {
		t.Errorf("version output = %q", out)
	}
}

func TestOMPAnswersTheHelpersQueries(t *testing.T) {
	for _, args := range [][]string{{"models", "ls", "--json"}, {"config", "list", "--json"}, {"ps", "--json"}} {
		code, out, _ := run("omp", args...)
		if code != 0 || !strings.HasPrefix(strings.TrimSpace(out), "{") {
			t.Errorf("omp %v = %d %q", args, code, out)
		}
	}
	if code, _, _ := run("omp", "--mode", "rpc", "--no-session"); code == 0 {
		t.Error("rpc mode claims to work")
	}
}

func TestUnknownAgentNameFails(t *testing.T) {
	code, _, errOut := run("/bin/claude", "--version")
	if code == 0 || !strings.Contains(errOut, "claude") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

// The host can set the version a stand-in reports, per agent, for the
// helper's version check.
func TestReportedVersionReplacesTheDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := reported.Write(home, "omp", "20.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := reported.Write(home, "opencode", "2.9.0"); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run("/x/omp", "--version"); out != "omp/20.1.0\n" {
		t.Errorf("omp --version = %q", out)
	}
	if _, out, _ := run("/x/opencode", "--version"); out != "2.9.0\n" {
		t.Errorf("opencode --version = %q", out)
	}
	reported.Write(home, "omp", "")
	if _, out, _ := run("/x/omp", "--version"); out != "omp/"+OMPVersion+"\n" {
		t.Errorf("after clearing, omp --version = %q", out)
	}
}
