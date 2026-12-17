package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeGoFile writes n newline-terminated lines into path under root, creating
// directories as needed, and returns the repo-root-relative slash path.
func writeGoFile(t *testing.T, root, rel string, n int) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for range n {
		b.WriteString("package p\n")
	}
	if err := os.WriteFile(full, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeList writes the allowlist file at list with the given lines.
func writeList(t *testing.T, root string, lines ...string) string {
	t.Helper()
	list := filepath.Join(root, "scripts", "file-size-allowlist.txt")
	if err := os.MkdirAll(filepath.Dir(list), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(list, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return list
}

// fixture builds a throwaway tree: root/helper plus a scripts/ dir, returning
// the root and the list path.
func fixture(t *testing.T) (root, list string) {
	t.Helper()
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	list = writeList(t, root, "# empty ratchet")
	return root, list
}

func TestNewFileOverLimitFails(t *testing.T) {
	root, list := fixture(t)
	writeGoFile(t, root, "helper/new.go", 501)

	err := run(root, list)
	if err == nil {
		t.Fatal("expected failure for unlisted 501-line file")
	}
	want := "over the limit: helper/new.go 501 lines"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("message %q does not contain %q", err.Error(), want)
	}
}

func TestListedFileGrownFails(t *testing.T) {
	root, list := fixture(t)
	writeList(t, root, "# ratchet", "510 helper/grown.go")
	writeGoFile(t, root, "helper/grown.go", 520)

	err := run(root, list)
	if err == nil {
		t.Fatal("expected failure for listed file grown 510 -> 520")
	}
	msg := err.Error()
	for _, want := range []string{"helper/grown.go", "520", "510"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q does not contain %q", msg, want)
		}
	}
}

func TestListedFileUnderLimitMustLeaveList(t *testing.T) {
	root, list := fixture(t)
	writeList(t, root, "# ratchet", "505 helper/shrunk.go")
	writeGoFile(t, root, "helper/shrunk.go", 400)

	err := run(root, list)
	if err == nil {
		t.Fatal("expected failure for listed file now under 500")
	}
	want := "must leave the list: helper/shrunk.go 400 lines"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("message %q does not contain %q", err.Error(), want)
	}
}

func TestListedFileGoneFails(t *testing.T) {
	root, list := fixture(t)
	writeList(t, root, "# ratchet", "600 helper/deleted.go")

	err := run(root, list)
	if err == nil {
		t.Fatal("expected failure for listed file that no longer exists")
	}
	if !strings.Contains(err.Error(), "listed file is gone: helper/deleted.go") {
		t.Fatalf("message %q does not name the gone file", err.Error())
	}
}

func TestCompliantTreePasses(t *testing.T) {
	root, list := fixture(t)
	// An over-500 file listed at its exact current size, a listed file that
	// shrank but stayed over the limit, and an under-500 unlisted file.
	writeGoFile(t, root, "helper/big.go", 510)
	writeGoFile(t, root, "helper/mediump.go", 505)
	writeGoFile(t, root, "helper/small.go", 300)
	writeList(t, root, "# ratchet", "510 helper/big.go", "505 helper/mediump.go")

	if err := run(root, list); err != nil {
		t.Fatalf("expected pass, got: %v", err)
	}
}
