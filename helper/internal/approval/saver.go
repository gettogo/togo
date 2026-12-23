package approval

import (
	"context"
	"errors"
	"sync"
	"time"
)

// keepWait bounds how long a first key waits for its doubt on disk: a
// stalled disk refuses the answer rather than hold the pane.
var keepWait = 5 * time.Second

var errSlowDisk = errors.New("approval: the disk did not take the request in time")

// saver writes the open approvals from one goroutine, keeping only the
// latest version, so no caller waits for the disk while holding the
// store's lock: a slow or full disk delays the file, never an answer.
type saver struct {
	logf  func(string, ...any)
	write func(path string, b []byte) error

	mu      sync.Mutex
	idle    *sync.Cond
	path    string
	latest  []byte
	waiting bool // latest is not written yet
	busy    bool // the writing goroutine runs
	written uint64
	failed  error // the last write's error, nil when it succeeded
	ver     uint64
}

func newSaver(logf func(string, ...any)) *saver {
	v := &saver{logf: logf, write: writeKept}
	v.idle = sync.NewCond(&v.mu)
	return v
}

// put replaces what is to be written; b nil removes the file.
func (v *saver) put(path string, b []byte) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.put1(path, b)
}

func (v *saver) put1(path string, b []byte) uint64 {
	v.ver++
	v.path, v.latest, v.waiting = path, b, true
	if !v.busy {
		v.busy = true
		go v.run()
	}
	return v.ver
}

// queue puts b in line to be written and returns its version. Versions
// only grow and the writer writes the latest, so an older one is never
// written over a newer one.
func (v *saver) queue(path string, b []byte) uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.put1(path, b)
}

// wait waits for version ver, or a later one, on disk, for keepWait at
// most.
func (v *saver) wait(ctx context.Context, ver uint64) error {
	done := make(chan error, 1)
	go func() {
		v.mu.Lock()
		for v.written < ver {
			v.idle.Wait()
		}
		err := v.failed
		v.mu.Unlock()
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(keepWait):
		return errSlowDisk
	}
}

func (v *saver) run() {
	v.mu.Lock()
	for v.waiting {
		path, b, write, ver := v.path, v.latest, v.write, v.ver
		v.waiting = false
		v.mu.Unlock()
		err := write(path, b)
		if err != nil {
			v.logf("approval: the open requests could not be kept for a restart: %v", err)
		}
		v.mu.Lock()
		v.written, v.failed = ver, err
		v.idle.Broadcast()
	}
	v.busy = false
	v.idle.Broadcast()
	v.mu.Unlock()
}

// flush waits until the latest version is written.
func (v *saver) flush() {
	if v == nil {
		return
	}
	v.mu.Lock()
	for v.busy || v.waiting {
		v.idle.Wait()
	}
	v.mu.Unlock()
}

// Flush waits until the open approvals are on disk, for a clean shutdown.
// The checks of restored approvals begun in New can change them, so it
// waits for those too. What is known now is written first: a check can
// wait for its pane, and the caller may not wait that long.
func (s *Store) Flush() {
	s.saver.flush()
	s.checks.Wait()
	s.saver.flush()
}
