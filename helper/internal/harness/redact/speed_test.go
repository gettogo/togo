package redact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// corpus is every recorded session in the repository, line by line.
func corpus(tb testing.TB) []string {
	tb.Helper()
	var out []string
	root := filepath.Join("..", "..", "..", "..")
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == "apps") {
			return filepath.SkipDir
		}
		switch filepath.Ext(path) {
		case ".jsonl", ".sse", ".ndjson":
			b, err := os.ReadFile(path)
			if err == nil {
				out = append(out, strings.Split(string(b), "\n")...)
			}
		}
		return nil
	})
	if len(out) < 1000 {
		tb.Fatalf("only %d recorded lines found", len(out))
	}
	return out
}

func plainProse() string {
	return strings.Repeat("an earlier answer that explains the change in plain words, ", 200)
}

func benchString(b *testing.B, f func(string) string, texts []string) {
	n := 0
	for _, s := range texts {
		n += len(s)
	}
	b.SetBytes(int64(n))
	for i := 0; i < b.N; i++ {
		for _, s := range texts {
			f(s)
		}
	}
}

func BenchmarkStringRecorded(b *testing.B)    { benchString(b, String, corpus(b)) }
func BenchmarkOldStringRecorded(b *testing.B) { benchString(b, oldString, corpus(b)) }
func BenchmarkStringProse(b *testing.B)       { benchString(b, String, []string{plainProse()}) }
func BenchmarkOldStringProse(b *testing.B)    { benchString(b, oldString, []string{plainProse()}) }
