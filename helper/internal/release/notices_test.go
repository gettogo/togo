package release

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// noticesFixture compiles a tiny program that links gopkg.in/yaml.v3 with
// the real go toolchain, and returns the binary plus the module directory a
// go list -m resolution runs in. yaml.v3 is in the module cache on every
// machine that builds the helper, so the build needs no network.
func noticesFixture(t *testing.T) (bin, dir string) {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal("no go toolchain on PATH")
	}
	dir = t.TempDir()
	files := map[string]string{
		"go.mod":  "module noticestest\n\ngo 1.26.0\n\ntoolchain go1.26.10\n\nrequire gopkg.in/yaml.v3 v3.0.1\n",
		"main.go": "package main\n\nimport (\n\t\"gopkg.in/yaml.v3\"\n)\n\nfunc main() {\n\t_ = yaml.NewDecoder(nil)\n}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin = filepath.Join(dir, "tiny")
	// -mod=mod lets the commands write go.sum from the module cache;
	// GONOSUMDB=* GOPROXY=off keeps both off the network. The warm go
	// list first records the module graph in go.sum, which the build
	// alone would not.
	env := append(os.Environ(), "GOFLAGS=-mod=mod", "GONOSUMDB=*", "GOPROXY=off")
	for _, args := range [][]string{{"list", "-m", "all"}, {"build", "-o", bin, "."}} {
		cmd := exec.Command(goBin, args...)
		cmd.Dir = dir
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", args, err, out)
		}
	}
	return bin, dir
}

func hostTarget() Target { return Target{runtime.GOOS, runtime.GOARCH} }

func yamlModule(t *testing.T, mods []LinkedModule) LinkedModule {
	t.Helper()
	for _, m := range mods {
		if m.Path == "gopkg.in/yaml.v3" && m.Version == "v3.0.1" {
			return m
		}
	}
	t.Fatalf("go list did not resolve gopkg.in/yaml.v3 v3.0.1 from %+v", mods)
	return LinkedModule{}
}

// TestNoticesRenderRealBinary links a real module into a tiny binary and
// checks that its build info resolves, the rendered text holds the module
// and its licence, carries no host paths, and is stable across runs.
func TestNoticesRenderRealBinary(t *testing.T) {
	bin, dir := noticesFixture(t)
	c := Config{ModuleDir: dir, SourceDateEpoch: 1700000000}
	ctx := context.Background()

	mods, err := LinkedModules(ctx, c, hostTarget(), bin)
	if err != nil {
		t.Fatal(err)
	}
	yamlModule(t, mods)

	var texts [][]byte
	for range 2 {
		text, err := Notices(ctx, c, hostTarget(), bin)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, text)
	}
	if !bytes.Equal(texts[0], texts[1]) {
		t.Error("two renders differ")
	}
	text := string(texts[0])
	for _, want := range []string{
		"module gopkg.in/yaml.v3 v3.0.1\n",
		"Permission is hereby granted", // yaml.v3's MIT licence text
	} {
		if !strings.Contains(text, want) {
			t.Errorf("notices lack %q:\n%s", want, text)
		}
	}
	// The text is content-addressed from module path, version and licence
	// bytes only: no host paths, no timestamps, no build settings.
	if strings.Contains(text, dir) || strings.Contains(text, os.TempDir()) {
		t.Errorf("notices carry a host path:\n%s", text)
	}
}

// TestNoticesFailClosedWithoutLicence renames the licence away in the
// module's cache directory: the render must fail naming the module.
func TestNoticesFailClosedWithoutLicence(t *testing.T) {
	bin, dir := noticesFixture(t)
	c := Config{ModuleDir: dir, SourceDateEpoch: 1700000000}
	mods, err := LinkedModules(context.Background(), c, hostTarget(), bin)
	if err != nil {
		t.Fatal(err)
	}
	m := yamlModule(t, mods)
	names, err := licenceFiles(m.Dir)
	if err != nil || len(names) == 0 {
		t.Fatalf("module cache holds no licence file: %v", err)
	}
	// yaml.v3 ships several root licence files; move them all aside. The
	// moved names stay hidden, so they never match the candidate rule
	// themselves. Module cache directories are read-only, so make room
	// for the renames.
	if err := os.Chmod(m.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := func(name string) string { return filepath.Join(m.Dir, "."+name+".moved") }
	for _, name := range names {
		if err := os.Rename(filepath.Join(m.Dir, name), moved(name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, name := range names {
			if err := os.Rename(moved(name), filepath.Join(m.Dir, name)); err != nil {
				t.Fatalf("restoring %s: %v", name, err)
			}
		}
		if err := os.Chmod(m.Dir, 0o555); err != nil {
			t.Fatalf("restoring module cache mode: %v", err)
		}
	})
	_, err = Notices(context.Background(), c, hostTarget(), bin)
	if err == nil || !strings.Contains(err.Error(), "gopkg.in/yaml.v3") {
		t.Fatalf("err = %v, want the module named", err)
	}
}

// TestRenderNoticesChecksLayout pins the text layout and the root-only
// licence rule without a build: header line, verbatim licence bytes, a
// "---" separator between modules, and no file from a subdirectory.
func TestRenderNoticesChecksLayout(t *testing.T) {
	root := t.TempDir()
	mod := filepath.Join(root, "example.com", "mod")
	if err := os.MkdirAll(filepath.Join(mod, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p, body string) {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(mod, "LICENSE"), "MIT text, no trailing newline")
	write(filepath.Join(mod, "LICENSE-GO"), "extra licence\n")
	write(filepath.Join(mod, "sub", "LICENSE"), "decoy under a subdirectory\n")
	if err := os.MkdirAll(filepath.Join(root, "example.com", "bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	mods := []LinkedModule{
		{Path: "example.com/a", Version: "v1.0.0", Dir: mod},
		{Path: "example.com/bare", Version: "v2.0.0", Dir: filepath.Join(root, "example.com", "bare")},
	}
	if _, err := renderNotices(mods); err == nil || !strings.Contains(err.Error(), "example.com/bare") {
		t.Fatalf("err = %v, want the bare module named", err)
	}
	text, err := renderNotices(mods[:1])
	if err != nil {
		t.Fatal(err)
	}
	want := "module example.com/a v1.0.0\nMIT text, no trailing newline\nextra licence\n"
	if string(text) != want {
		t.Errorf("render = %q, want %q", text, want)
	}
}
