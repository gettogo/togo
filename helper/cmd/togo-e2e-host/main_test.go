package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"start"}, {"start", "--togo"}, {"start", "--togo", "x", "extra"},
		{"start", "--togo", "x", "--approval-ttl", "soon"}, {"start", "--togo", "x", "--approval-ttl", "0s"}, {"start", "--togo", "x", "--approval-ttl", "-3s"}} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), args, &out, &errOut); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
		if out.Len() != 0 {
			t.Errorf("run(%q) wrote to stdout: %q", args, out.String())
		}
		if !strings.Contains(strings.ToLower(errOut.String()), "usage") {
			t.Errorf("run(%q) printed no usage: %q", args, errOut.String())
		}
	}
}

func TestStartRejectsMissingBinary(t *testing.T) {
	var out, errOut bytes.Buffer
	t.Setenv("TOGO_TEST_NO_SWEEP", "1")
	if code := run(context.Background(), []string{"start", "--togo", "/nonexistent/togo"}, &out, &errOut); code != 1 {
		t.Errorf("code = %d, want 1", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want nothing before the contract", out.String())
	}
}

// The tool is test tooling: the helper binary a release ships must not link
// it, and the release build compiles only ./cmd/togo.
func TestNotPartOfTheShippedHelper(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../togo").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "e2ehost") {
		t.Error("cmd/togo depends on the e2ehost package")
	}
	build, err := os.ReadFile("../../internal/release/build.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(build), `"./cmd/togo"`) || strings.Contains(string(build), "e2e") {
		t.Error("the release build no longer names ./cmd/togo alone")
	}
}

func TestReadyFileHoldsTheContractLine(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	togo := filepath.Join(t.TempDir(), "togo")
	if out, err := exec.Command("go", "build", "-o", togo, "../togo").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	t.Setenv("TOGO_TEST_NO_SWEEP", "1")
	ready := filepath.Join(t.TempDir(), "ready.json")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"start", "--togo", togo, "--ready-file", ready}, &out, &errOut)
	}()
	var data []byte
	deadline := time.Now().Add(30 * time.Second)
	for {
		var err error
		if data, err = os.ReadFile(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no ready file; stderr %q", errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	fi, _ := os.Stat(ready)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("ready file mode = %v", fi.Mode().Perm())
	}
	var c map[string]any
	if err := json.Unmarshal(data, &c); err != nil || c["version"] != float64(1) || c["env"] == nil {
		t.Fatalf("ready file = %q (%v)", data, err)
	}
	if leftovers, _ := filepath.Glob(ready + ".*"); len(leftovers) != 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
	// stdout carries the same single line.
	if strings.TrimSpace(out.String()) != strings.TrimSpace(string(data)) {
		t.Errorf("stdout %q differs from the ready file %q", out.String(), data)
	}
}

func TestRealAgentFlags(t *testing.T) {
	t.Setenv("TOGO_TEST_NO_SWEEP", "1")
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"start", "--togo", "x", "--real-model", "openrouter/a/b"}, &out, &errOut); code != 2 {
		t.Errorf("--real-model alone: code = %d, want 2", code)
	}
	// The key is unset: refuse, name the variable, print nothing on stdout.
	t.Setenv("OPENROUTER_API_KEY", "")
	bin := filepath.Join(t.TempDir(), "togo")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"start", "--togo", bin, "--real-agent", "opencode"}, &out, &errOut); code != 1 {
		t.Errorf("no key: code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "OPENROUTER_API_KEY") || out.Len() != 0 {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}
