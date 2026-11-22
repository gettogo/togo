package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
)

func TestStartDaemonVia(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		managed    bool
		runnerErr  error
		up         bool
		wantDetach bool
		wantLog    bool
		wantArgv   []string
	}{
		{"unmanaged detaches", false, nil, false, true, false, nil},
		{"managed asks the manager", true, nil, true, false, false, []string{"launchctl", "kickstart", "gui/501/" + daemon.Label}},
		{"manager refusal falls back to detach", true, errors.New("refused"), false, true, false, []string{"launchctl", "kickstart", "gui/501/" + daemon.Label}},
		{"manager accepts but nothing binds", true, nil, false, true, true, []string{"launchctl", "kickstart", "gui/501/" + daemon.Label}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := managedStartWait
			managedStartWait = 80 * time.Millisecond
			t.Cleanup(func() { managedStartWait = old })
			var argv []string
			var svc *daemon.Service
			if tc.managed {
				svc = &daemon.Service{Manager: daemon.Launchd, Home: t.TempDir(), UID: 501, Run: func(_ context.Context, a []string) error {
					argv = slices.Clone(a)
					return tc.runnerErr
				}}
			}
			detached := false
			var logs []string
			err := startDaemonVia(ctx, "/h", svc, func(string) error { detached = true; return nil },
				func() bool { return tc.up },
				func(f string, a ...any) { logs = append(logs, f) })
			if err != nil {
				t.Fatal(err)
			}
			if detached != tc.wantDetach {
				t.Errorf("detached = %v, want %v", detached, tc.wantDetach)
			}
			if (len(logs) > 0) != tc.wantLog {
				t.Errorf("logs = %v, want log = %v", logs, tc.wantLog)
			}
			if !slices.Equal(argv, tc.wantArgv) {
				t.Errorf("argv = %v, want %v", argv, tc.wantArgv)
			}
		})
	}
}

// A service file naming a removed binary: launchd accepts a kickstart and
// cannot run it, so the daemon is started directly without asking.
func TestStartDaemonViaRemovedBinary(t *testing.T) {
	home := t.TempDir()
	gone := filepath.Join(home, "removed", "togo")
	svc := daemon.Service{Manager: daemon.Launchd, Home: home, TogoHome: filepath.Join(home, ".togo"), Exe: gone, UID: 501,
		Run: func(context.Context, []string) error { return nil }}
	if err := svc.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	svc.Run = func(_ context.Context, a []string) error { calls = append(calls, slices.Clone(a)); return nil }
	detached := false
	var logged string
	err := startDaemonVia(context.Background(), "/h", &svc, func(string) error { detached = true; return nil },
		func() bool { return false },
		func(f string, a ...any) { logged = f })
	if err != nil || !detached {
		t.Fatalf("err %v detached %v", err, detached)
	}
	if len(calls) != 0 {
		t.Errorf("manager was called: %v", calls)
	}
	if !strings.Contains(logged, "togo service install") {
		t.Errorf("log %q", logged)
	}
}
