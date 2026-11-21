//go:build linux || darwin

package source

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// notified is the bound for a change to reach the follower when the timed
// look is set to an hour: only the watcher can meet it.
const notified = 250 * time.Millisecond

const ceiling = 30 * time.Second

func hourly(open func() (watcher, error)) tuning {
	return tuning{poll: time.Hour, glob: time.Hour, open: open}
}

type feed struct{ ch chan harness.Record }

// follow starts a source and returns its records; stop ends it and waits.
func follow(t *testing.T, spec_ json.RawMessage, env harness.Env, tu tuning) (feed, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(withTuning(context.Background(), tu))
	f := feed{make(chan harness.Record, 256)}
	done := make(chan error, 1)
	go func() {
		done <- File{kind: spec.KindJSONL}.Watch(ctx, harness.SourceSpec{Name: "chat", Raw: spec_}, env, func(r harness.Record) { f.ch <- r })
	}()
	return f, func() {
		cancel()
		select {
		case <-done:
		case <-time.After(ceiling):
			t.Fatal("follow did not stop")
		}
	}
}

// next waits for a record and returns how long after since it arrived.
func (f feed) next(t *testing.T, since time.Time) time.Duration {
	t.Helper()
	select {
	case <-f.ch:
		return time.Since(since)
	case <-time.After(ceiling):
		t.Fatal("no record")
		return 0
	}
}

func tmpEnv(t *testing.T) (harness.Env, string) {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return harness.Env{SessionID: "s_abcdefghij", Cwd: d, Vars: map[string]string{}}, d
}

func appendLine(t *testing.T, p, line string) {
	t.Helper()
	fh, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	if _, err := fh.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

func pathSpec(p string) json.RawMessage { b, _ := json.Marshal(map[string]string{"path": p}); return b }
func globSpec(p string) json.RawMessage { b, _ := json.Marshal(map[string]string{"glob": p}); return b }

func realWatcher() tuning { return hourly(nil) }

func TestWatchAppendArrivesBeforeTimedLook(t *testing.T) {
	env, d := tmpEnv(t)
	p := filepath.Join(d, "a.jsonl")
	appendLine(t, p, `{"n":1}`)
	f, stop := follow(t, pathSpec(p), env, realWatcher())
	defer stop()
	f.next(t, time.Now()) // the replay
	for i := 2; i < 5; i++ {
		start := time.Now()
		appendLine(t, p, `{"n":2}`)
		if got := f.next(t, start); got > notified {
			t.Fatalf("append %d took %s, want under %s", i, got, notified)
		} else {
			t.Logf("append %d reached the follower in %s", i, got)
		}
	}
}

func TestWatchTruncateAndRename(t *testing.T) {
	env, d := tmpEnv(t)
	p := filepath.Join(d, "a.jsonl")
	appendLine(t, p, `{"n":1}`)
	appendLine(t, p, `{"n":2}`)
	f, stop := follow(t, pathSpec(p), env, realWatcher())
	defer stop()
	f.next(t, time.Now())

	start := time.Now()
	if err := os.WriteFile(p, []byte("{\"n\":3}\n"), 0o600); err != nil { // truncates
		t.Fatal(err)
	}
	if got := f.next(t, start); got > notified {
		t.Fatalf("truncate took %s", got)
	}

	// A replacement by rename, twice: the watch must follow the new file.
	for i := 0; i < 2; i++ {
		tmp := filepath.Join(d, "new.tmp")
		if err := os.WriteFile(tmp, []byte("{\"n\":4}\n{\"n\":5}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		start = time.Now()
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
		if got := f.next(t, start); got > notified {
			t.Fatalf("rename %d took %s", i, got)
		}
		start = time.Now()
		appendLine(t, p, `{"n":6}`)
		if got := f.next(t, start); got > notified {
			t.Fatalf("append after rename %d took %s", i, got)
		}
	}
}

func TestWatchGlobGainsFile(t *testing.T) {
	env, d := tmpEnv(t)
	f, stop := follow(t, globSpec(filepath.Join(d, "*.jsonl")), env, realWatcher())
	defer stop()
	time.Sleep(100 * time.Millisecond) // the follower's first look is over
	start := time.Now()
	appendLine(t, filepath.Join(d, "new.jsonl"), `{"n":1}`)
	if got := f.next(t, start); got > notified {
		t.Fatalf("new file took %s", got)
	}
	start = time.Now()
	appendLine(t, filepath.Join(d, "new.jsonl"), `{"n":2}`)
	if got := f.next(t, start); got > notified {
		t.Fatalf("append took %s", got)
	}
}

func TestWatchGlobGainsFileInNewFolder(t *testing.T) {
	env, d := tmpEnv(t)
	f, stop := follow(t, globSpec(filepath.Join(d, "sub", "*.jsonl")), env, realWatcher())
	defer stop()
	time.Sleep(100 * time.Millisecond)
	if err := os.Mkdir(filepath.Join(d, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	appendLine(t, filepath.Join(d, "sub", "x.jsonl"), `{"n":1}`)
	// The folder did not exist when the follower looked: it is noticed
	// through the nearest folder above it, then the file is read.
	f.next(t, start)
}

type failing struct{}

func (failing) Set([]string) (bool, error) { return false, errors.New("no space left") }
func (failing) Wake() <-chan struct{}      { return nil }
func (failing) Structural() bool           { return false }
func (failing) Close() error               { return nil }

func TestWatchFallsBackToTimedLook(t *testing.T) {
	cases := map[string]func() (watcher, error){
		"cannot open":   func() (watcher, error) { return nil, errors.New("too many instances") },
		"limit reached": func() (watcher, error) { return failing{}, nil },
	}
	for name, open := range cases {
		t.Run(name, func(t *testing.T) {
			env, d := tmpEnv(t)
			p := filepath.Join(d, "a.jsonl")
			appendLine(t, p, `{"n":1}`)
			f, stop := follow(t, pathSpec(p), env, tuning{poll: 30 * time.Millisecond, glob: time.Hour, open: open})
			defer stop()
			f.next(t, time.Now())
			start := time.Now()
			appendLine(t, p, `{"n":2}`)
			if got := f.next(t, start); got > 5*time.Second {
				t.Fatalf("timed look took %s", got)
			}
		})
	}
}

// burst is a watcher that reports a change a thousand times in 100 ms.
type burst struct{ ch chan struct{} }

func (b burst) Set([]string) (bool, error) { return false, nil }
func (b burst) Wake() <-chan struct{}      { return b.ch }
func (b burst) Structural() bool           { return false }
func (b burst) Close() error               { return nil }

func TestWatchBurstIsCoalesced(t *testing.T) {
	b := burst{make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(withTuning(context.Background(), hourly(func() (watcher, error) { return b, nil })))
	var steps atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = pollWatch(ctx, func() []string { return nil }, func(bool) error { steps.Add(1); return nil })
	}()
	for i := 0; i < 1000; i++ {
		select {
		case b.ch <- struct{}{}:
		default:
		}
		time.Sleep(100 * time.Microsecond)
	}
	cancel()
	<-done
	// One window is 20 ms, so a 100+ ms burst is a handful of looks.
	if n := steps.Load(); n > 15 {
		t.Fatalf("%d looks for one burst", n)
	}
}

func openFDs(t *testing.T) int {
	t.Helper()
	for _, dir := range []string{"/proc/self/fd", "/dev/fd"} {
		if es, err := os.ReadDir(dir); err == nil {
			return len(es)
		}
	}
	t.Skip("cannot count descriptors")
	return 0
}

func TestWatchLeavesNothingBehind(t *testing.T) {
	env, d := tmpEnv(t)
	for i := 0; i < 5; i++ {
		appendLine(t, filepath.Join(d, "f"+string(rune('a'+i))+".jsonl"), `{"n":1}`)
	}
	runtime.GC()
	fds, gos := openFDs(t), runtime.NumGoroutine()
	for i := 0; i < 5; i++ {
		f, stop := follow(t, globSpec(filepath.Join(d, "*.jsonl")), env, realWatcher())
		f.next(t, time.Now())
		appendLine(t, filepath.Join(d, "fa.jsonl"), `{"n":2}`)
		f.next(t, time.Now())
		stop()
	}
	deadline := time.Now().Add(ceiling)
	for {
		if openFDs(t) <= fds && runtime.NumGoroutine() <= gos {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("descriptors %d -> %d, goroutines %d -> %d", fds, openFDs(t), gos, runtime.NumGoroutine())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
