package detect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

func recordedEdit(t *testing.T, name string) (string, wire.FileEdit) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "claude", "edits", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Path, Old, New, Content string
		All, Write              bool
	}
	if j, err := os.ReadFile(filepath.Join("testdata", "claude", "edits", name+".json")); err == nil {
		if err := json.Unmarshal(j, &in); err != nil {
			t.Fatal(err)
		}
	}
	if in.Write {
		return string(b), wire.WriteOf(in.Path, in.Content)
	}
	return string(b), wire.EditOf(in.Path, in.Old, in.New, in.All)
}

// Each recorded file dialog of Claude Code 2.1.347, against the edit its
// tool call made: tied only where the drawn change is all of that edit.
func TestClaudeEditOnRecordedDialogs(t *testing.T) {
	for name, want := range map[string]Shown{
		"ed1": ShownWhole, "ed2": ShownWhole, "ed3": ShownWhole, "ed5": ShownWhole, "ed6": ShownUnread, "wr1": ShownWhole,
		// Every occurrence replaced, a file overwritten, a long new file
		// scrolled away.
		"ed4": ShownNot, "wr3": ShownNot, "wr2": ShownUnread,
	} {
		screen, e := recordedEdit(t, name)
		got, change := ClaudeEdit(screen, e)
		if got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
		if _, drawn, _ := ClaudeChange(screen); got == ShownWhole && change != drawn {
			t.Errorf("%s: the change %q is not what is drawn", name, change)
		}
	}
}

// Another edit of the same file, which the prompt's fingerprint cannot
// tell apart, is never taken for the one drawn.
func TestClaudeEditTakesNoOtherEdit(t *testing.T) {
	screen, e := recordedEdit(t, "ed2")
	for _, other := range []wire.FileEdit{
		wire.EditOf(e.Path, "beta", "BETA", false),
		wire.EditOf(e.Path, "beta\ngamma", "BETA\nGAMMA", false),
		wire.EditOf(e.Path, "beta\ngamma", "BETA\nGAMMA\nextra ", false),
		wire.EditOf("/work/proj/other/notes.txt.bak", "beta\ngamma", "BETA\nGAMMA\nextra", false),
		wire.WriteOf(e.Path, "beta"),
	} {
		if got, _ := ClaudeEdit(screen, other); got == ShownWhole {
			t.Errorf("%+v taken for the dialog", other)
		}
	}
	// A line of the drawn change differs from what the edit makes.
	changed := strings.Replace(screen, " 4 +extra", " 4 +extras", 1)
	if got, _ := ClaudeEdit(changed, e); got == ShownWhole {
		t.Error("a changed drawing taken for the edit")
	}
}

// A file dialog's fingerprint covers its change, every space of it; any
// other prompt's fingerprint is as it was.
func TestAFileDialogFingerprintCoversItsChange(t *testing.T) {
	screen, _ := recordedEdit(t, "ed1")
	p, _ := Detect(screen)
	q, _ := Detect(strings.Replace(screen, " 2 +BETA", " 2 +  BETA", 1))
	r, _ := Detect(strings.Replace(screen, " 2 +BETA", " 2 +BETTER", 1))
	if p.Fingerprint == q.Fingerprint || p.Fingerprint == r.Fingerprint || p.Fingerprint == OldFingerprint(p) {
		t.Fatal("edits of one file share a fingerprint")
	}
	if OldFingerprint(p) != OldFingerprint(q) {
		t.Fatal("the old fingerprint changed")
	}
	for _, path := range []string{"testdata/claude/real-bash-wrapped-path.txt", "testdata/claude/edit-permission.txt"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := Detect(string(b)); !ok || p.Fingerprint != OldFingerprint(p) {
			t.Fatalf("%s: fingerprint changed", path)
		}
	}
}
