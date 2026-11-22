package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"start"}, {"start", "--togo"}, {"start", "--togo", "x", "extra"}} {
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
