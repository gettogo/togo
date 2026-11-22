package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func writeExe(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestServiceBinaryFinding(t *testing.T) {
	for _, m := range []Manager{Launchd, Systemd} {
		name := map[Manager]string{Launchd: "launchd", Systemd: "systemd"}[m]
		t.Run(name+" no file", func(t *testing.T) {
			s, _ := newTestService(t, m)
			f, err := s.BinaryFinding()
			if err != nil || f.Kind != BinaryNoService {
				t.Fatalf("got %+v, %v", f, err)
			}
		})
		t.Run(name+" matching binary", func(t *testing.T) {
			s, _ := newTestService(t, m)
			s.Exe = filepath.Join(t.TempDir(), "bin dir", "togo")
			writeExe(t, s.Exe)
			content, _ := s.render()
			if err := writeFile0644(s.Path(), content); err != nil {
				t.Fatal(err)
			}
			f, err := s.BinaryFinding()
			if err != nil || f.Kind != BinaryOK || f.Program != s.Exe {
				t.Fatalf("got %+v, %v", f, err)
			}
		})
		t.Run(name+" removed binary", func(t *testing.T) {
			s, _ := newTestService(t, m)
			gone := filepath.Join(t.TempDir(), "old", "togo")
			old := s
			old.Exe = gone
			content, _ := old.render()
			if err := writeFile0644(s.Path(), content); err != nil {
				t.Fatal(err)
			}
			s.Exe = filepath.Join(t.TempDir(), "togo")
			writeExe(t, s.Exe)
			f, err := s.BinaryFinding()
			if err != nil || f.Kind != BinaryMissing || f.Program != gone {
				t.Fatalf("got %+v, %v", f, err)
			}
		})
		t.Run(name+" other existing binary", func(t *testing.T) {
			s, _ := newTestService(t, m)
			other := filepath.Join(t.TempDir(), "other", "togo")
			writeExe(t, other)
			old := s
			old.Exe = other
			content, _ := old.render()
			if err := writeFile0644(s.Path(), content); err != nil {
				t.Fatal(err)
			}
			s.Exe = filepath.Join(t.TempDir(), "togo")
			writeExe(t, s.Exe)
			f, err := s.BinaryFinding()
			if err != nil || f.Kind != BinaryOther || f.Program != other {
				t.Fatalf("got %+v, %v", f, err)
			}
		})
	}
}

func TestServiceBinarySymlinkIsTheSameBinary(t *testing.T) {
	s, _ := newTestService(t, Systemd)
	dir := t.TempDir()
	real := filepath.Join(dir, "real", "togo")
	writeExe(t, real)
	link := filepath.Join(dir, "bin", "togo")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	old := s
	old.Exe = link
	content, _ := old.render()
	if err := writeFile0644(s.Path(), content); err != nil {
		t.Fatal(err)
	}
	s.Exe = real
	if f, _ := s.BinaryFinding(); f.Kind != BinaryOK {
		t.Fatalf("got %+v", f)
	}
}

func TestServiceBinaryUnreadableFile(t *testing.T) {
	s, _ := newTestService(t, Launchd)
	if err := writeFile0644(s.Path(), []byte("not a plist")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BinaryFinding(); err == nil {
		t.Fatal("want an error for a file with no program")
	}
}
