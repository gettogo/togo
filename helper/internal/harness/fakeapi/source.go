package fakeapi

import (
	"os"
	"path/filepath"
	"runtime"
)

// sourceDir is helper/internal, where the recorded answers and the
// adapters' files live. Tests find it from the working directory. A program
// built from this checkout (the app end-to-end stand-in) runs elsewhere, so
// it falls back to the place this file was compiled from.
func sourceDir() string {
	dir, _ := os.Getwd()
	for d := dir; d != "/" && d != "."; d = filepath.Dir(d) {
		if filepath.Base(d) == "internal" && filepath.Base(filepath.Dir(d)) == "helper" {
			return d
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		// <helper>/internal/harness/fakeapi/source.go
		return filepath.Join(filepath.Dir(file), "..", "..")
	}
	return filepath.Join(dir, "..", "..", "..")
}

// UseV2 makes the server answer as OpenCode 2.x: its routes are under /api
// (apiroutes2.go).
func (s *APIServer) UseV2() { s.v2 = newV2State() }

// IsV2 reports a server that answers as OpenCode 2.x.
func (s *APIServer) IsV2() bool { return s.v2 != nil }

// FileSize is the size of the file at path, 0 when it is not there.
func FileSize(path string) int64 { return fileSize(path) }

// ReadLines returns the whole lines written to the file at path after
// off, and where the next read starts.
func ReadLines(path string, off int64) ([][]byte, int64) { return readLines(path, off) }
