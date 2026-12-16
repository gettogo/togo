package release

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Build against the helper's own go.mod and go.sum. The helper links
// uuid on every target and uuid has no module requirements of its own.
func noticesFixture(t *testing.T, c Config, pin string) (bin, version string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	const program = `package main

import "github.com/google/uuid"

func main() { println(uuid.NewString()) }
`
	if err := os.WriteFile(src, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), c.goBin(), args...)
		cmd.Dir = c.ModuleDir
		cmd.Env = buildEnv(os.Environ(), hostTarget(), c.SourceDateEpoch, pin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	bin = filepath.Join(dir, "tiny")
	run("build", "-mod=readonly", "-o", bin, src)
	return bin, run("list", "-m", "-f", "{{.Version}}", "github.com/google/uuid")
}

func hostTarget() Target { return Target{runtime.GOOS, runtime.GOARCH} }

// TestNoticesRenderRealBinary links a real module into a tiny binary and
// checks that its build info resolves, the rendered text holds the module
// and its licence, carries no host paths, and is stable across runs.
func TestNoticesRenderRealBinary(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	c := Config{ModuleDir: "../..", SourceDateEpoch: 1700000000}
	pin, err := Toolchain(c.ModuleDir)
	if err != nil {
		t.Fatal(err)
	}
	bin, version := noticesFixture(t, c, pin)
	ctx := t.Context()

	mods, err := LinkedModules(ctx, c, hostTarget(), bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 1 || mods[0].Path != "github.com/google/uuid" || mods[0].Version != version {
		t.Fatalf("linked modules = %+v, want github.com/google/uuid %s", mods, version)
	}
	licence, err := os.ReadFile(filepath.Join(mods[0].Dir, "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}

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
		"Go " + pin + "\nLICENSE\n", "The Go Authors",
		"module github.com/google/uuid " + version + "\nLICENSE\n" + string(licence),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("notices lack %q:\n%s", want, text)
		}
	}
	// The text is content-addressed from module path, version and licence
	// bytes only: no host paths, no timestamps, no build settings.
	if strings.Contains(text, mods[0].Dir) || strings.Contains(text, os.TempDir()) {
		t.Errorf("notices carry a host path:\n%s", text)
	}
}

// Exercise missing and empty files only in a private fixture. The Go
// module cache is shared with every other build on the machine.
func TestNoticesFailClosedWithoutLicence(t *testing.T) {
	dir := t.TempDir()
	mods := []LinkedModule{{Path: "example.com/m", Version: "v1.0.0", Dir: dir}}
	licence := filepath.Join(dir, "LICENSE")
	if err := os.WriteFile(licence, []byte("fixture licence"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := renderNotices(mods); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(licence); err != nil {
		t.Fatal(err)
	}
	if _, err := renderNotices(mods); err == nil || !strings.Contains(err.Error(), mods[0].Path) {
		t.Fatalf("missing module licence: %v", err)
	}
	if err := os.WriteFile(licence, []byte("  "), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := renderNotices(mods); err == nil {
		t.Fatal("accepted an empty licence")
	}
}

func TestGoNoticeRequiresTheToolchainsLicense(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "NOTICE"), []byte("another file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := goNotice(dir, "go1.2.3"); err == nil || !strings.Contains(err.Error(), "LICENSE") {
		t.Fatalf("missing Go licence: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "LICENSE"), []byte("Go terms"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := goNotice(dir, "go1.2.3")
	if err != nil || string(got) != "Go go1.2.3\nLICENSE\nGo terms\n" {
		t.Fatalf("Go notice = %q, %v", got, err)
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
	want := "module example.com/a v1.0.0\nLICENSE\nMIT text, no trailing newline\nLICENSE-GO\nextra licence\n"
	if string(text) != want {
		t.Errorf("render = %q, want %q", text, want)
	}
}
