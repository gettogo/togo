package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The stand-in is test tooling: the helper binary a release ships must not
// link it, and the release build compiles only ./cmd/togo.
func TestNotPartOfTheShippedHelper(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../togo").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "internal/standin") {
		t.Error("cmd/togo depends on the standin package")
	}
	build, err := os.ReadFile("../../internal/release/build.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(build), `"./cmd/togo"`) || strings.Contains(string(build), "standin") {
		t.Error("the release build no longer names ./cmd/togo alone")
	}
}
