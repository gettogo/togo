package source

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// fsEvent is one change the kernel reported.
type fsEvent struct {
	path       string // the watched path: a file, or the folder holding the change
	name       string // the entry in the folder that changed, when known
	structural bool   // created, removed, renamed (or events were lost)
}

// kernel is one inotify instance or kqueue. The hub owns the only one.
type kernel interface {
	// Set makes paths the watched set; paths that do not exist are
	// skipped. changed says a watch was added or dropped. An error means
	// the system is out of watches or descriptors.
	Set(paths []string) (changed bool, err error)
	Close() error
}

// hub shares one kernel watcher among all followers in the process: the
// per-user limit on inotify instances (often 128) is shared with the
// user's editors and tail -f, so a follower per session must not use one
// each. It is made when the first follower attaches and closed when the
// last one leaves, so an idle helper holds no descriptor. A follower's
// interest is the set of paths it gave to Set; a kernel watch exists for
// as long as any follower is interested in it.
type hub struct {
	open func(notify func(fsEvent)) (kernel, error)
	mu   sync.Mutex
	k    kernel
	subs map[*hubSub]struct{}
	gen  uint64 // counts kernel watches added or dropped
}

// sharedHub serves every follower in the process.
var sharedHub = &hub{open: newKernel}

// hubSub is one follower's view of the hub; it is a watcher.
type hubSub struct {
	h          *hub
	paths      map[string]bool // under h.mu
	dirty      bool            // under h.mu: a structural change reached this follower
	gen        uint64          // under h.mu
	closed     bool            // under h.mu
	wake       chan struct{}
	structural atomic.Bool
}

func (h *hub) attach() (watcher, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.k == nil {
		k, err := h.open(h.notify)
		if err != nil {
			return nil, err
		}
		h.k = k
		h.subs = map[*hubSub]struct{}{}
	}
	s := &hubSub{h: h, paths: map[string]bool{}, gen: h.gen, wake: make(chan struct{}, 1)}
	h.subs[s] = struct{}{}
	return s, nil
}

// notify hands an event to the followers that asked for its path. A write
// to a file in a folder reaches only the followers of that file; a
// creation, removal or rename reaches those watching the folder too.
func (h *hub) notify(ev fsEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	child := ""
	if ev.name != "" {
		child = filepath.Join(ev.path, ev.name)
	}
	for s := range h.subs {
		var hit bool
		switch {
		case ev.path == "":
			hit = true // events were lost
		case child == "":
			hit = s.paths[ev.path]
		case ev.structural:
			hit = s.paths[ev.path] || s.paths[child]
		default:
			hit = s.paths[child]
		}
		if !hit {
			continue
		}
		if ev.structural {
			s.structural.Store(true)
			s.dirty = true
		}
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// refresh gives the kernel the union of every follower's paths. Callers
// hold h.mu.
func (h *hub) refresh() error {
	seen := map[string]bool{}
	var all []string
	for s := range h.subs {
		for p := range s.paths {
			if !seen[p] {
				seen[p] = true
				all = append(all, p)
			}
		}
	}
	changed, err := h.k.Set(all)
	if changed {
		h.gen++
	}
	return err
}

func (s *hubSub) Wake() <-chan struct{} { return s.wake }
func (s *hubSub) Structural() bool      { return s.structural.Swap(false) }

func (s *hubSub) Set(paths []string) (bool, error) {
	h := s.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.closed || h.k == nil {
		return false, os.ErrClosed
	}
	next := make(map[string]bool, len(paths))
	for _, p := range paths {
		next[p] = true
	}
	same := len(next) == len(s.paths)
	for p := range next {
		same = same && s.paths[p]
	}
	if !same || s.dirty {
		// Only a change of interest or of what stands at a path can
		// change the kernel's set; a plain write cannot.
		s.paths, s.dirty = next, false
		if err := h.refresh(); err != nil {
			return false, err
		}
	}
	changed := !same || s.gen != h.gen
	s.gen = h.gen
	return changed, nil
}

// Close removes this follower's interest. The kernel watcher is closed
// with the last follower.
func (s *hubSub) Close() error {
	h := s.h
	h.mu.Lock()
	if s.closed {
		h.mu.Unlock()
		return nil
	}
	s.closed = true
	delete(h.subs, s)
	var k kernel
	if len(h.subs) == 0 {
		k, h.k = h.k, nil
	} else {
		_ = h.refresh()
	}
	h.mu.Unlock()
	// Closed outside the lock: the kernel's reader may be waiting in notify.
	if k != nil {
		return k.Close()
	}
	return nil
}
