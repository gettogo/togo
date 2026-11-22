//go:build linux || darwin

package source

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// closeBound is how long one Close may take. Closing an inotify descriptor
// waits in the kernel for its watches to be freed, which can take a while
// on a loaded machine, but it must end: a Close that waits for the next
// event would wait here for ever.
const closeBound = 5 * time.Second

// watcherGoroutines lists the goroutines running the kernel watchers or a
// follower's Close.
func watcherGoroutines() []string {
	var buf []byte
	for n := 1 << 16; ; n *= 2 {
		buf = make([]byte, n)
		if got := runtime.Stack(buf, true); got < n {
			buf = buf[:got]
			break
		}
	}
	var out []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "source.(*inotifyWatcher)") || strings.Contains(g, "source.(*kqueueWatcher)") ||
			strings.Contains(g, "source.(*hubSub).Close") {
			out = append(out, g)
		}
	}
	return out
}

// settled waits until no watcher goroutine runs and the descriptor count
// is back at fds.
func settled(t *testing.T, fds int) {
	t.Helper()
	deadline := time.Now().Add(ceiling)
	for {
		g := watcherGoroutines()
		if len(g) == 0 && openFDs(t) <= fds {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("descriptors %d -> %d; watcher goroutines still running:\n%s", fds, openFDs(t), strings.Join(g, "\n\n"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// closeWithin runs Close and marks the test failed if it errs or does not
// return in time. It may run on any goroutine.
func closeWithin(t *testing.T, what string, close func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("%s: close: %v", what, err)
		}
	case <-time.After(closeBound):
		t.Errorf("%s: Close has not returned after %s:\n%s", what, closeBound, strings.Join(watcherGoroutines(), "\n\n"))
	}
}

// writeUntil appends to p and touches files in its folder until stop is
// closed. It runs on its own goroutine, so it reports nothing.
func writeUntil(stop <-chan struct{}, p string, pause time.Duration) {
	for n := 0; ; n++ {
		select {
		case <-stop:
			return
		default:
		}
		if fh, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = fh.WriteString("{\"n\":1}\n")
			_ = fh.Close()
		}
		_ = os.WriteFile(filepath.Join(filepath.Dir(p), fmt.Sprintf("t%d", n%4)), nil, 0o600)
		if pause > 0 {
			time.Sleep(pause)
		}
	}
}

// A kernel watcher with watches in place and no event pending closes at
// once, twice is harmless, and nothing of it is left running.
func TestKernelCloseWithNoEventPending(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a.jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fds := openFDs(t)
	for i := 0; i < 20; i++ {
		k, err := newKernel(func(fsEvent) {})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.Set([]string{d, p}); err != nil {
			t.Fatal(err)
		}
		closeWithin(t, fmt.Sprintf("watcher %d", i), k.Close)
		closeWithin(t, fmt.Sprintf("watcher %d again", i), k.Close)
		if t.Failed() {
			return
		}
		if _, err := k.Set([]string{d}); err == nil {
			t.Fatal("Set after Close succeeded")
		}
	}
	settled(t, fds)
}

// Close while events arrive, from two goroutines at once, returns and
// leaves nothing behind.
func TestKernelCloseDuringEvents(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a.jsonl")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fds := openFDs(t)
	for i := 0; i < 20; i++ {
		heard := make(chan struct{}, 1)
		k, err := newKernel(func(fsEvent) {
			select {
			case heard <- struct{}{}:
			default:
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.Set([]string{d, p}); err != nil {
			t.Fatal(err)
		}
		stop := make(chan struct{})
		var writer sync.WaitGroup
		writer.Add(1)
		go func() { defer writer.Done(); writeUntil(stop, p, 0) }()
		select { // events are flowing
		case <-heard:
		case <-time.After(ceiling):
			t.Fatal("no event reached the watcher")
		}
		var closers sync.WaitGroup
		for range 2 {
			closers.Add(1)
			go func() { defer closers.Done(); closeWithin(t, "concurrent close", k.Close) }()
		}
		closers.Wait()
		close(stop)
		writer.Wait()
		if t.Failed() {
			return
		}
	}
	settled(t, fds)
}

// Followers attaching and leaving the shared hub while files change: the
// last one to leave closes the kernel watcher, none of them waits for an
// event to do it, and the others keep being told about changes.
func TestHubAttachAndLeaveWhileFilesChange(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a.jsonl")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fds := openFDs(t)
	h := &hub{open: newKernel}
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() { defer writer.Done(); writeUntil(stop, p, 200*time.Microsecond) }()
	// One follower stays for the whole run and must keep hearing writes.
	stay, err := h.attach()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stay.Set([]string{d, p}); err != nil {
		t.Fatal(err)
	}
	var followers sync.WaitGroup
	for g := range 4 {
		followers.Add(1)
		go func() {
			defer followers.Done()
			for i := 0; i < 25; i++ {
				w, err := h.attach()
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := w.Set([]string{d, p}); err != nil {
					t.Error(err)
				}
				closeWithin(t, fmt.Sprintf("follower %d.%d", g, i), w.Close)
			}
		}()
	}
	followers.Wait()
	select { // a wake from before the others left does not count
	case <-stay.Wake():
	default:
	}
	deadline := time.Now().Add(ceiling)
	for heard := false; !heard; {
		select {
		case <-stay.Wake():
			heard = true
		case <-time.After(10 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("the follower that stayed hears no writes after the others left")
			}
		}
	}
	closeWithin(t, "last follower", stay.Close)
	close(stop)
	writer.Wait()
	h.mu.Lock()
	open := h.k != nil
	h.mu.Unlock()
	if open {
		t.Fatal("the hub still holds a kernel watcher after the last follower left")
	}
	// Many hubs opened and closed in turn, each closed by its only follower.
	for i := 0; i < 50; i++ {
		w, err := (&hub{open: newKernel}).attach()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Set([]string{d, p}); err != nil {
			t.Fatal(err)
		}
		closeWithin(t, fmt.Sprintf("hub %d", i), w.Close)
		if t.Failed() {
			return
		}
	}
	settled(t, fds)
}
