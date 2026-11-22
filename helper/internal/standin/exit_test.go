package standin

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// runsUntilExit starts run, types EXIT and reports whether run returned while
// its context and its input were still open: the agent ended itself.
func runsUntilExit(t *testing.T, run func(ctx context.Context, in io.Reader, out io.Writer) error) {
	t.Helper()
	in, w := io.Pipe()
	defer w.Close()
	screen := &lockedBuffer{}
	done := make(chan error, 1)
	go func() { done <- run(t.Context(), in, screen) }()
	waitFor(t, "the screen", func() bool { return screen.String() != "" })
	io.WriteString(w, "EXIT\r")
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the agent did not end after EXIT")
	}
}

func TestOMPExitsOnEXIT(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "work")
	os.MkdirAll(cwd, 0o755)
	runsUntilExit(t, func(ctx context.Context, in io.Reader, out io.Writer) error {
		a := &OMP{Home: t.TempDir(), Cwd: cwd, TTY: "ttys042", In: in, Out: out, Size: func() (int, int) { return 24, 100 }}
		return a.Run(ctx)
	})
}

func TestOpenCodeExitsOnEXIT(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "work")
	os.MkdirAll(cwd, 0o755)
	runsUntilExit(t, func(ctx context.Context, in io.Reader, out io.Writer) error {
		a := &OpenCode{Home: t.TempDir(), Cwd: cwd, TogoSession: "s_test", In: in, Out: out, Size: func() (int, int) { return 24, 100 }}
		return a.Run(ctx)
	})
}
