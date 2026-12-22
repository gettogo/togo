package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/daemon/daemontest"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
)

// stopInto runs a daemon on home and stops it, and returns once it is in
// its exit steps: its socket is closed, its lock and pid file are not, and
// they stay so for hold.
func stopInto(t *testing.T, home string, hold time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	finishing, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_ = daemon.Run(ctx, daemon.Config{
			Home:   home,
			Info:   rpc.HelperInfo{Version: "test"},
			Build:  func(context.Context) (rpc.Handler, error) { return handoffHandler{}, nil },
			Finish: func() { close(finishing); time.Sleep(hold) },
		})
	}()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(30 * time.Second)
	for !daemonAccepting(home) {
		if time.Now().After(deadline) {
			t.Fatal("daemon did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-finishing
}

func setServeWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := serveWait
	serveWait = d
	t.Cleanup(func() { serveWait = old })
}

// A daemon on its way out has closed its socket and holds its lock for
// seconds more. serve waits for the next one, which offers the chat.
func TestServeWaitsForARestartingDaemon(t *testing.T) {
	home := shortHome(t)
	useBuiltDaemon(t, home)
	stopInto(t, home, 8*time.Second)
	var out, errOut bytes.Buffer
	code := runContext(context.Background(), []string{"serve", "--stdio", "--log"}, nil, frames(t, helloRequest), &out, &errOut)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	if caps := helloCapabilities(t, &out); !slices.Contains(caps, "harness.v1") {
		t.Fatalf("capabilities = %q, want harness.v1", caps)
	}
}

// The lock stays held and no daemon answers: serve ends in failure, which
// a client retries, and never answers without the chat.
func TestServeFailsWhenARestartNeverEnds(t *testing.T) {
	home := shortHome(t)
	release, err := sockd.Lock(daemon.LockPath(home))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.WriteFile(daemon.PIDPath(home), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setServeWait(t, 3*time.Second)
	var out, errOut bytes.Buffer
	begin := time.Now()
	code := runContext(context.Background(), []string{"serve", "--stdio"}, nil, frames(t, helloRequest), &out, &errOut)
	if code != exitError || out.Len() != 0 {
		t.Fatalf("code=%d stdout=%q, want %d and no reply", code, out.String(), exitError)
	}
	if waited := time.Since(begin); waited < 3*time.Second {
		t.Errorf("gave up after %v, before the bound", waited)
	}
	msg := errOut.String()
	if !strings.Contains(msg, "togo doctor") || strings.Count(msg, "\n") != 1 {
		t.Errorf("stderr = %q, want one line saying what to do", msg)
	}
	for _, raw := range []string{"dial", "unix", ".sock", home} {
		if strings.Contains(msg, raw) {
			t.Errorf("stderr = %q contains %q", msg, raw)
		}
	}
}

// Nothing here can run a daemon (the program ends before it takes the
// lock): the terminal is served without one, and without a long wait.
func TestServeFallsBackWhenNoDaemonCanRun(t *testing.T) {
	home := shortHome(t)
	broken := filepath.Join(t.TempDir(), "togo")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	useDaemonBinary(t, broken)
	setServeWait(t, 60*time.Second)
	var out, errOut bytes.Buffer
	begin := time.Now()
	code := runContext(context.Background(), []string{"serve", "--stdio"}, nil, frames(t, helloRequest), &out, &errOut)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	if caps := helloCapabilities(t, &out); !slices.Equal(caps, capabilities) {
		t.Errorf("capabilities = %q, want %q", caps, capabilities)
	}
	if waited := time.Since(begin); waited > 30*time.Second {
		t.Errorf("fell back only after %v", waited)
	}
	if daemontest.Running(home) {
		t.Error("a daemon runs")
	}
}
