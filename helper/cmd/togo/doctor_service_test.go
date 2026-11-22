package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/doctor"
)

func serviceFor(t *testing.T, m daemon.Manager, home, exe string) daemon.Service {
	t.Helper()
	return daemon.Service{Manager: m, Home: home, TogoHome: filepath.Join(home, ".togo"), Exe: exe, UID: 501,
		Run: func(context.Context, []string) error { return nil }}
}

// writeServiceFile writes a service file by hand. Service.Install would run
// the real loginctl through the systemd path on Linux, so tests never use it
// for a systemd service.
func writeServiceFile(t *testing.T, s daemon.Service, exe string) {
	t.Helper()
	var text string
	if s.Manager == daemon.Systemd {
		text = "[Service]\nExecStart=\"" + exe + "\" daemon\n"
	} else {
		text = "<plist><dict><key>ProgramArguments</key><array><string>" + exe + "</string><string>daemon</string></array></dict></plist>\n"
	}
	if err := os.MkdirAll(filepath.Dir(s.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path(), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServiceDoctorCheck(t *testing.T) {
	for _, m := range []daemon.Manager{daemon.Launchd, daemon.Systemd} {
		dir := t.TempDir()
		have := filepath.Join(dir, "togo")
		if err := os.WriteFile(have, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		gone := filepath.Join(dir, "removed", "togo")
		s := serviceFor(t, m, t.TempDir(), have)

		if c := serviceDoctorCheckFor(context.Background(), s); c != nil {
			t.Errorf("no service file: got %+v, want no line", c)
		}
		writeServiceFile(t, s, gone)
		c := serviceDoctorCheckFor(context.Background(), s)
		if c == nil || c.Name != "service" || c.Status != doctor.StatusWarn {
			t.Fatalf("missing binary: got %+v", c)
		}
		if !strings.Contains(c.Detail, gone) || !strings.Contains(c.Detail, "does not start at login") || !strings.Contains(c.Fix, "togo service install") {
			t.Errorf("detail %q fix %q", c.Detail, c.Fix)
		}
		writeServiceFile(t, s, have)
		if c = serviceDoctorCheckFor(context.Background(), s); c == nil || c.Status != doctor.StatusOK {
			t.Errorf("matching: got %+v", c)
		}
	}
}

// scripts/install.sh rewrites the service file when status prints this line.
// userService() uses the manager of this OS, so the file is written for it.
func TestServiceStatusNamesAnotherBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOGO_HOME", filepath.Join(home, ".togo"))
	oldRunner := serviceRunner
	serviceRunner = func(context.Context, []string) error { return nil }
	t.Cleanup(func() { serviceRunner = oldRunner })
	gone := filepath.Join(home, "removed", "togo")
	writeServiceFile(t, serviceFor(t, daemon.DefaultManager, home, gone), gone)
	var out, errb strings.Builder
	if code := runService(context.Background(), []string{"status"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), serviceOtherBinary+": "+gone) {
		t.Errorf("status = %q", out.String())
	}
}

func TestServiceInstallWriteOnlyKeepsDaemonRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOGO_HOME", filepath.Join(home, ".togo"))
	var calls [][]string
	oldRunner := serviceRunner
	serviceRunner = func(_ context.Context, a []string) error { calls = append(calls, a); return nil }
	t.Cleanup(func() { serviceRunner = oldRunner })
	gone := filepath.Join(home, "removed", "togo")
	writeServiceFile(t, serviceFor(t, daemon.DefaultManager, home, gone), gone)
	var out, errb strings.Builder
	if code := runService(context.Background(), []string{"install", "--write-only"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	for _, c := range calls {
		if strings.Contains(strings.Join(c, " "), "restart") || strings.Contains(strings.Join(c, " "), "kickstart") {
			t.Errorf("stopped or started the service: %v", c)
		}
	}
	data, _ := os.ReadFile(serviceFor(t, daemon.DefaultManager, home, gone).Path())
	if strings.Contains(string(data), gone) {
		t.Error("file still names the removed binary")
	}
}
