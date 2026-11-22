package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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

func writeText(t *testing.T, s Service, text string) {
	t.Helper()
	if err := writeFile0644(s.Path(), []byte(text)); err != nil {
		t.Fatal(err)
	}
}

func TestServiceBinaryEscapes(t *testing.T) {
	odd := filepath.Join(t.TempDir(), `a&b<c%d$e "q" f`, "togo")
	writeExe(t, odd)
	for _, m := range []Manager{Launchd, Systemd} {
		s, _ := newTestService(t, m)
		s.Exe = odd
		content, _ := s.render()
		if err := writeFile0644(s.Path(), content); err != nil {
			t.Fatal(err)
		}
		f, err := s.BinaryFinding()
		if err != nil || f.Kind != BinaryOK || f.Program != odd {
			t.Errorf("manager %d: got %+v, %v", m, f, err)
		}
	}
	if got := plistProgram([]byte("<key>ProgramArguments</key><array><string>/a&amp;b/&lt;c&gt;/togo</string>")); got != "/a&b/<c>/togo" {
		t.Errorf("plist = %q", got)
	}
	if got := unitProgram("[Service]\nExecStart=\"/a b/100%%/$$x/togo\" daemon\n"); got != "/a b/100%/$x/togo" {
		t.Errorf("unit = %q", got)
	}
}

func TestServiceBinaryCellarAndSymlinks(t *testing.T) {
	prefix := t.TempDir()
	cellar := filepath.Join(prefix, "Cellar", "togo", "1.2.3", "bin", "togo")
	writeExe(t, cellar)
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	binLink := filepath.Join(prefix, "bin", "togo")
	if err := os.Symlink(cellar, binLink); err != nil {
		t.Fatal(err)
	}
	optLink := filepath.Join(prefix, "opt", "togo")
	if err := os.Symlink(filepath.Join(prefix, "Cellar", "togo", "1.2.3"), optLink); err != nil {
		t.Fatal(err)
	}
	for _, named := range []string{binLink, filepath.Join(optLink, "bin", "togo")} {
		for _, m := range []Manager{Launchd, Systemd} {
			s, _ := newTestService(t, m)
			s.Exe = cellar
			old := s
			old.Exe = named
			content, _ := old.render()
			if err := writeFile0644(s.Path(), content); err != nil {
				t.Fatal(err)
			}
			if f, err := s.BinaryFinding(); err != nil || f.Kind != BinaryOK {
				t.Errorf("%s manager %d: got %+v, %v", named, m, f, err)
			}
		}
	}
}

// Paths that differ only in case are one file on a case-insensitive volume;
// sameFile compares the files, not the strings.
func TestSameFileIgnoresPathSpelling(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "togo")
	writeExe(t, p)
	if !sameFile(p, filepath.Join(dir, ".", "togo")) {
		t.Error("same path not equal")
	}
	other := filepath.Join(dir, "other")
	writeExe(t, other)
	if sameFile(p, other) {
		t.Error("different files equal")
	}
}

func TestServiceBinaryUnknownForResetsAndContinuations(t *testing.T) {
	s, _ := newTestService(t, Systemd)
	for _, text := range []string{
		"[Service]\nExecStart=\"/a/togo\" daemon\nExecStart=\n",
		"[Service]\nExecStart=\"/a/togo\" \\\n  daemon\n",
		"[Service]\nExecStart=\n",
		"not a unit",
	} {
		writeText(t, s, text)
		f, err := s.BinaryFinding()
		if err != nil || f.Kind != BinaryUnknown {
			t.Errorf("%q: got %+v, %v", text, f, err)
		}
	}
	m, _ := newTestService(t, Launchd)
	writeText(t, m, "not a plist")
	if f, err := m.BinaryFinding(); err != nil || f.Kind != BinaryUnknown {
		t.Errorf("plist: got %+v, %v", f, err)
	}
}

func TestServiceRewrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		m       Manager
		missing bool
		want    [][]string
	}{
		{"systemd reloads, never restarts", Systemd, true, [][]string{{"systemctl", "--user", "daemon-reload"}}},
		{"launchd reloads a job with a missing binary", Launchd, true, [][]string{
			{"launchctl", "bootout", "gui/501/" + Label}, {"launchctl", "bootstrap", "gui/501", ""}}},
		{"launchd leaves a job running another binary", Launchd, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := newTestService(t, tc.m)
			r.loaded = true
			dir := t.TempDir()
			s.Exe = filepath.Join(dir, "new", "togo")
			writeExe(t, s.Exe)
			old := s
			old.Exe = filepath.Join(dir, "old", "togo")
			if !tc.missing {
				writeExe(t, old.Exe)
			}
			content, _ := old.render()
			if err := writeFile0644(s.Path(), content); err != nil {
				t.Fatal(err)
			}
			if err := s.Rewrite(context.Background()); err != nil {
				t.Fatal(err)
			}
			got := r.mutating()
			if len(got) != len(tc.want) {
				t.Fatalf("calls = %v, want %v", got, tc.want)
			}
			for i, w := range tc.want {
				if w[len(w)-1] == "" {
					w = append(slices.Clone(w[:len(w)-1]), s.Path())
				}
				if !slices.Equal(got[i], w) {
					t.Errorf("call %d = %v, want %v", i, got[i], w)
				}
			}
			if f, _ := s.BinaryFinding(); f.Kind != BinaryOK {
				t.Errorf("file still names %+v", f)
			}
			// Current already: nothing more to do.
			r.calls = nil
			if err := s.Rewrite(context.Background()); err != nil || len(r.mutating()) != 0 {
				t.Errorf("second rewrite: %v %v", err, r.mutating())
			}
		})
	}
	s, _ := newTestService(t, Launchd)
	if err := s.Rewrite(context.Background()); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("err = %v", err)
	}
}
