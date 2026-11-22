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
		_ = pollWatch(ctx, func(bool) []string { return nil }, func(bool) error { steps.Add(1); return nil })
	}()
	began := time.Now()
	for i := 0; i < 1000; i++ {
		select {
		case b.ch <- struct{}{}:
		default:
		}
		time.Sleep(100 * time.Microsecond)
	}
	lasted := time.Since(began)
	cancel()
	<-done
	// At most one look per window, however many changes arrive in it. How
	// long a thousand short sleeps last depends on the machine, so the
	// bound is the windows that fit in the burst, not a fixed count.
	most := int32(lasted/coalesce) + 3
	if n := steps.Load(); n > most {
		t.Fatalf("%d looks for a burst of 1000 changes over %s, want at most %d", n, lasted, most)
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
	appendLine(t, filepath.Join(d, "fa.jsonl"), `{"n":1}`)
	runtime.GC()
	fds, gos := openFDs(t), runtime.NumGoroutine()
	for i := 0; i < 5; i++ {
		f, stop := follow(t, globSpec(filepath.Join(d, "*.jsonl")), env, realWatcher())
		func() {
			defer stop()
			f.next(t, time.Now())
			appendLine(t, filepath.Join(d, "fa.jsonl"), `{"n":2}`)
			f.next(t, time.Now())
		}()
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

// fakeKernel records the set the hub gives it.
type fakeKernel struct {
	set    map[string]bool
	closed bool
	notify func(fsEvent)
}

func (f *fakeKernel) Set(paths []string) (bool, error) {
	f.set = map[string]bool{}
	for _, p := range paths {
		f.set[p] = true
	}
	return true, nil
}
func (f *fakeKernel) Close() error { f.closed = true; return nil }

func newFakeHub() (*hub, *[]*fakeKernel) {
	var made []*fakeKernel
	h := &hub{open: func(n func(fsEvent)) (kernel, error) {
		k := &fakeKernel{notify: n}
		made = append(made, k)
		return k, nil
	}}
	return h, &made
}

func woken(w watcher) bool {
	select {
	case <-w.Wake():
		return true
	default:
		return false
	}
}

func TestHubSharesOneKernelAndKeepsWatchesWhileInterested(t *testing.T) {
	h, made := newFakeHub()
	a, _ := h.attach()
	b, _ := h.attach()
	if len(*made) != 1 {
		t.Fatalf("%d kernel watchers for two followers", len(*made))
	}
	k := (*made)[0]
	a.Set([]string{"/d", "/d/x", "/d/y"})
	b.Set([]string{"/d", "/d/x"})
	if len(k.set) != 3 {
		t.Fatalf("set %v", k.set)
	}
	// A write to /d/x wakes both, one to /d/y only a.
	k.notify(fsEvent{path: "/d", name: "x"})
	if !woken(a) || !woken(b) {
		t.Fatal("a follower of /d/x was not woken")
	}
	k.notify(fsEvent{path: "/d", name: "y"})
	if woken(b) {
		t.Fatal("follower of /d/x woken by a write to /d/y")
	}
	if !woken(a) {
		t.Fatal("follower of /d/y not woken")
	}
	// a leaves: only b's interest stays, and the watcher with it.
	a.Close()
	if len(k.set) != 2 || !k.set["/d/x"] || k.closed {
		t.Fatalf("after a closed: %v closed=%v", k.set, k.closed)
	}
	if _, err := a.Set([]string{"/d"}); err == nil {
		t.Fatal("a closed follower can still set watches")
	}
	b.Close()
	if !k.closed {
		t.Fatal("kernel watcher left open after the last follower")
	}
	c, err := h.attach() // the next follower gets a fresh one
	if err != nil || len(*made) != 2 {
		t.Fatalf("attach after close: %v, %d made", err, len(*made))
	}
	c.Close()
}

func TestHubStructuralChangeReachesFolderWatchers(t *testing.T) {
	h, made := newFakeHub()
	a, _ := h.attach()
	a.Set([]string{"/d"})
	(*made)[0].notify(fsEvent{path: "/d", name: "new", structural: true})
	if !woken(a) || !a.Structural() || a.Structural() {
		t.Fatal("structural flag must be set once and cleared by reading")
	}
	(*made)[0].notify(fsEvent{path: "/d", name: "new"}) // a plain write in the folder
	if woken(a) {
		t.Fatal("a plain write to an unknown file woke a folder follower")
	}
	a.Close()
}

func TestWatchTwoFollowersOneFile(t *testing.T) {
	env, d := tmpEnv(t)
	p := filepath.Join(d, "a.jsonl")
	appendLine(t, p, `{"n":1}`)
	fds := openFDs(t)
	f1, stop1 := follow(t, pathSpec(p), env, realWatcher())
	f2, stop2 := follow(t, pathSpec(p), env, realWatcher())
	f1.next(t, time.Now())
	f2.next(t, time.Now())
	start := time.Now()
	appendLine(t, p, `{"n":2}`)
	for _, f := range []feed{f1, f2} {
		if got := f.next(t, start); got > notified {
			t.Fatalf("took %s", got)
		}
	}
	stop1()
	start = time.Now()
	appendLine(t, p, `{"n":3}`)
	if got := f2.next(t, start); got > notified {
		t.Fatalf("second follower after the first left: %s", got)
	}
	stop2()
	deadline := time.Now().Add(ceiling)
	for {
		sharedHub.mu.Lock()
		idle := sharedHub.k == nil
		sharedHub.mu.Unlock()
		if idle && openFDs(t) <= fds {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("kernel watcher idle=%v, descriptors %d -> %d", idle, fds, openFDs(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWatchWritesDoNotRescanFolder(t *testing.T) {
	env, d := tmpEnv(t)
	p := filepath.Join(d, "a.jsonl")
	appendLine(t, p, `{"n":0}`)
	var scans atomic.Int32
	tu := realWatcher()
	tu.scanned = func() { scans.Add(1) }
	f, stop := follow(t, globSpec(filepath.Join(d, "*.jsonl")), env, tu)
	defer stop()
	f.next(t, time.Now())
	for i := 0; i < 5; i++ { // the start-up looks (a new watch is looked at again) are over
		appendLine(t, p, `{"n":1}`)
		f.next(t, time.Now())
	}
	before := scans.Load()
	if before == 0 {
		t.Fatal("the scan hook never ran")
	}
	for i := 0; i < 30; i++ {
		appendLine(t, p, `{"n":2}`)
		f.next(t, time.Now())
	}
	if got := scans.Load(); got != before {
		t.Fatalf("%d folder scans for 30 writes to a known file", got-before)
	}
	// A new file is structural: it is scanned for and found.
	b := filepath.Join(d, "b.jsonl")
	appendLine(t, b, `{"n":3}`)
	for got := (harness.Record{}); got.File != b; {
		select {
		case got = <-f.ch: // records of a.jsonl may still be queued
		case <-time.After(ceiling):
			t.Fatal("the new file was not followed")
		}
	}
	// The record is emitted inside the look, a moment before the scan.
	for deadline := time.Now().Add(ceiling); scans.Load() == before; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a new file did not cause a scan")
		}
	}
}

func TestGlobTargetsFolderLimit(t *testing.T) {
	env, d := tmpEnv(t)
	for i := 0; i < maxGlobDirs+20; i++ {
		if err := os.Mkdir(filepath.Join(d, "d"+string(rune('a'+i/26))+string(rune('a'+i%26))), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(globTargets(filepath.Join(d, "*", "x.jsonl"), env)); got != maxGlobDirs {
		t.Fatalf("%d folders watched, want %d", got, maxGlobDirs)
	}
}
