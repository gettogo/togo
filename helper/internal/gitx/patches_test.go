package gitx_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/gitx"
)

func TestPatchesUseTheProjectAndOneCommit(t *testing.T) {
	dir := newRepo(t)
	for _, p := range []string{"other", "app/file", "app/deleted", "app/moved", "app/data", "app/extra", "app/sub/child", "app/*.go", "app/other.go"} {
		write(t, dir, p, "original "+p+"\n")
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "base")
	head := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
	write(t, dir, "app/file", "staged\n")
	git(t, dir, "add", "app/file")
	write(t, dir, "app/file", "staged\nworking\n")
	git(t, dir, "rm", "-q", "app/deleted")
	git(t, dir, "mv", "app/moved", "app/new name")
	write(t, dir, "app/data", "binary\x00bytes")
	for _, p := range []string{"other", "app/new", "app/extra", "app/*.go", "app/other.go", "app/sub/child"} {
		write(t, dir, p, "edited "+p+"\n")
	}
	var g gitx.Git
	base, patches, err := g.Patches(t.Context(), filepath.Join(dir, "app"), []string{
		"file", "deleted", "data", "new name", "new", "*.go", "sub", "../other", filepath.Join(dir, "other"), filepath.Join(dir, "app", "extra"),
	}, 1<<20, 4<<20)
	if err != nil || base != head || len(patches) != 6 {
		t.Fatalf("base %q, patches %v, err %v", base, patches, err)
	}
	for name, part := range map[string]string{
		"file":    "-original app/file\n+staged\n+working\n",
		"deleted": "deleted file mode", "data": "Binary files", "new name": "rename from app/moved", "*.go": "+edited app/*.go",
		filepath.Join(dir, "app", "extra"): "+edited app/extra",
	} {
		if !strings.Contains(patches[name], part) {
			t.Errorf("%s: missing %q in %q", name, part, patches[name])
		}
	}
}

func TestPatchIsWholeOrAbsent(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "source", "start\n")
	git(t, dir, "add", "source")
	git(t, dir, "commit", "-qm", "base")
	write(t, dir, "source", strings.Repeat(strings.Repeat("&", 120)+"\n", 5000)+"end")
	var g gitx.Git
	for _, limit := range []int{1 << 20, gitx.MaxOutput} {
		_, patches, err := g.Patches(t.Context(), dir, []string{"source"}, limit, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := patches["source"]
		if limit == gitx.MaxOutput {
			if ok {
				t.Fatal("kept a clipped patch")
			}
		} else if strings.Count(p, "\n+&") != 5000 || !strings.Contains(p, "+end\n\\ No newline at end of file") {
			t.Fatalf("incomplete patch, %d bytes", len(p))
		}
	}
}
