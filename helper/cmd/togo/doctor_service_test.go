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

func serviceFor(t *testing.T, m daemon.Manager, exe string) daemon.Service {
	t.Helper()
	home := t.TempDir()
	return daemon.Service{Manager: m, Home: home, TogoHome: filepath.Join(home, ".togo"), Exe: exe, UID: 501,
		Run: func(context.Context, []string) error { return nil }}
}

func TestServiceDoctorCheck(t *testing.T) {
	// Launchd only: a systemd Install would reach the real loginctl on Linux.
	// The unit file is covered in internal/daemon.
	for _, m := range []daemon.Manager{daemon.Launchd} {
		dir := t.TempDir()
		have := filepath.Join(dir, "togo")
		if err := os.WriteFile(have, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		gone := filepath.Join(dir, "removed", "togo")

		if c := serviceDoctorCheckFor(context.Background(), serviceFor(t, m, have)); c != nil {
			t.Errorf("no service file: got %+v, want no line", c)
		}

		old := serviceFor(t, m, gone)
		cur := old
		cur.Exe = have
		install(t, old)
		c := serviceDoctorCheckFor(context.Background(), cur)
		if c == nil || c.Name != "service" || c.Status != doctor.StatusWarn {
			t.Fatalf("missing binary: got %+v", c)
		}
		if !strings.Contains(c.Detail, gone) || !strings.Contains(c.Fix, "togo service install") {
			t.Errorf("detail %q fix %q", c.Detail, c.Fix)
		}

		install(t, cur)
		c = serviceDoctorCheckFor(context.Background(), cur)
		if c == nil || c.Status != doctor.StatusOK {
			t.Errorf("matching: got %+v", c)
		}
	}
}

func install(t *testing.T, s daemon.Service) {
	t.Helper()
	// Install writes the file through the fake runner only; it never reaches
	// launchctl or systemctl.
	if err := s.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// scripts/install.sh rewrites the service file when status prints this line.
func TestServiceStatusNamesAnotherBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOGO_HOME", filepath.Join(home, ".togo"))
	oldRunner := serviceRunner
	serviceRunner = func(context.Context, []string) error { return nil }
	t.Cleanup(func() { serviceRunner = oldRunner })
	svc := daemon.Service{Manager: daemon.Launchd, Home: home, TogoHome: filepath.Join(home, ".togo"),
		Exe: filepath.Join(home, "removed", "togo"), UID: 501, Run: serviceRunner}
	install(t, svc)
	var out, errb strings.Builder
	if code := runService(context.Background(), []string{"status"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), serviceOtherBinary+": "+svc.Exe) {
		t.Errorf("status = %q", out.String())
	}
}
