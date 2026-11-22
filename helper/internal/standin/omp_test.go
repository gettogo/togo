package standin

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a screen the test reads while the agent writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startOMP(t *testing.T) (a *OMP, keys io.Writer, screen *lockedBuffer, stop func()) {
	t.Helper()
	home := t.TempDir()
	cwd := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	in, w := io.Pipe()
	screen = &lockedBuffer{}
	a = &OMP{Home: home, Cwd: cwd, TTY: "ttys042", In: in, Out: screen, Size: func() (int, int) { return 24, 100 }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	stop = func() {
		cancel()
		w.Close()
		<-done
	}
	t.Cleanup(stop)
	return a, w, screen, stop
}

func sessionLines(t *testing.T, a *OMP) string {
	t.Helper()
	rec, err := os.ReadFile(filepath.Join(a.Home, ".omp", "agent", "terminal-sessions", "ttys042"))
	if err != nil {
		return ""
	}
	parts := strings.Split(string(rec), "\n")
	if len(parts) < 2 {
		return ""
	}
	b, _ := os.ReadFile(parts[1])
	return string(b)
}

func TestOMPEchoesAPrompt(t *testing.T) {
	a, keys, screen, _ := startOMP(t)
	waitFor(t, "the input line", func() bool { return strings.Contains(screen.String(), "╰─") })
	if sessionLines(t, a) != "" {
		t.Fatal("a session file exists before the first prompt")
	}
	io.WriteString(keys, "\x1b[200~hello there\x1b[201~")
	waitFor(t, "the pasted text in the input line", func() bool { return strings.Contains(screen.String(), "╰─ hello there") })
	io.WriteString(keys, "\r")
	waitFor(t, "the reply on screen", func() bool { return strings.Contains(screen.String(), "Echo: hello there") })
	waitFor(t, "the session file to hold both records", func() bool {
		s := sessionLines(t, a)
		return strings.Contains(s, `"text":"hello there"`) && strings.Contains(s, `"text":"Echo: hello there"`)
	})
	// The first prompt created omp's terminal record for the pane's tty,
	// naming the folder it ran in.
	rec, _ := os.ReadFile(filepath.Join(a.Home, ".omp", "agent", "terminal-sessions", "ttys042"))
	if !strings.HasPrefix(string(rec), a.Cwd+"\n") {
		t.Errorf("terminal record = %q", rec)
	}
}

func TestOMPSlowPromptWorksThenAnswers(t *testing.T) {
	a, keys, screen, _ := startOMP(t)
	io.WriteString(keys, "SLOW 2\r")
	waitFor(t, "the working marker", func() bool { return strings.Contains(screen.String(), "Working") })
	waitFor(t, "the prompt in the session file", func() bool { return strings.Contains(sessionLines(t, a), `"text":"SLOW 2"`) })
	if strings.Contains(sessionLines(t, a), "Echo: SLOW 2") {
		t.Error("the reply was written before the delay ended")
	}
	waitFor(t, "the reply", func() bool { return strings.Contains(sessionLines(t, a), `"text":"Echo: SLOW 2"`) })
}

func TestOMPPrintWritesNumberedLines(t *testing.T) {
	_, keys, screen, _ := startOMP(t)
	io.WriteString(keys, "PRINT 30\r")
	waitFor(t, "the last line and the reply", func() bool {
		s := screen.String()
		return strings.Contains(s, "line 30") && strings.Contains(s, "Printed 30 lines")
	})
	if !strings.Contains(screen.String(), "line 1\r\n") {
		t.Error("the first line was not printed")
	}
}

func TestOMPIgnoresEnterOnAnEmptyLine(t *testing.T) {
	a, keys, screen, _ := startOMP(t)
	waitFor(t, "the input line", func() bool { return strings.Contains(screen.String(), "╰─") })
	io.WriteString(keys, "\r\r")
	io.WriteString(keys, "x\r")
	waitFor(t, "the one reply", func() bool { return strings.Contains(sessionLines(t, a), "Echo: x") })
	if n := strings.Count(sessionLines(t, a), `"role":"user"`); n != 1 {
		t.Errorf("%d user records, want 1", n)
	}
}
