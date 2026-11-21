//go:build darwin

package source

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

const vnodeFlags = unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_DELETE |
	unix.NOTE_RENAME | unix.NOTE_ATTRIB | unix.NOTE_REVOKE

// kqueueWatcher watches files and folders with one kqueue. A kqueue
// reports a folder's entries changing but not a file inside being written,
// so files are watched themselves and a folder only for creation and
// removal.
type kqueueWatcher struct {
	kq         int
	mu         sync.Mutex
	closed     bool
	fds        map[string]int
	byFD       map[int]watched
	wake       chan struct{}
	structural atomic.Bool
	done       chan struct{}
}

type watched struct {
	path string
	dir  bool
}

func newPlatformWatcher() (watcher, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(kq)
	user := unix.Kevent_t{Ident: 0, Filter: unix.EVFILT_USER, Flags: unix.EV_ADD | unix.EV_CLEAR}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{user}, nil, nil); err != nil {
		unix.Close(kq)
		return nil, err
	}
	w := &kqueueWatcher{
		kq: kq, fds: map[string]int{}, byFD: map[int]watched{},
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go w.loop()
	return w, nil
}

func (w *kqueueWatcher) Wake() <-chan struct{} { return w.wake }
func (w *kqueueWatcher) Structural() bool      { return w.structural.Swap(false) }

func (w *kqueueWatcher) Set(paths []string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false, os.ErrClosed
	}
	want := make(map[string]bool, len(paths))
	changed := false
	for _, p := range paths {
		want[p] = true
		if _, ok := w.fds[p]; ok {
			continue
		}
		fd, err := unix.Open(p, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			if errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) {
				return changed, err
			}
			continue // gone or unreadable: skipped
		}
		var st unix.Stat_t
		_ = unix.Fstat(fd, &st)
		ev := unix.Kevent_t{
			Ident: uint64(fd), Filter: unix.EVFILT_VNODE,
			Flags: unix.EV_ADD | unix.EV_CLEAR, Fflags: vnodeFlags,
		}
		if _, err := unix.Kevent(w.kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
			unix.Close(fd)
			if errors.Is(err, unix.ENOMEM) || errors.Is(err, unix.ENOSPC) {
				return changed, err
			}
			continue
		}
		w.fds[p] = fd
		w.byFD[fd] = watched{path: p, dir: st.Mode&unix.S_IFMT == unix.S_IFDIR}
		changed = true
	}
	for p := range w.fds {
		if !want[p] {
			w.drop(p)
			changed = true
		}
	}
	return changed, nil
}

// drop closes a watch; closing the descriptor removes its kevent. Callers
// hold mu.
func (w *kqueueWatcher) drop(p string) {
	fd := w.fds[p]
	unix.Close(fd)
	delete(w.fds, p)
	delete(w.byFD, fd)
}

func (w *kqueueWatcher) loop() {
	defer close(w.done)
	events := make([]unix.Kevent_t, 64)
	for {
		n, err := unix.Kevent(w.kq, nil, events, nil)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return
		}
		sig, structural := false, false
		for _, ev := range events[:n] {
			if ev.Filter == unix.EVFILT_USER {
				return
			}
			sig = true
			w.mu.Lock()
			item, ok := w.byFD[int(ev.Ident)]
			if ok {
				switch {
				case ev.Fflags&(unix.NOTE_DELETE|unix.NOTE_RENAME|unix.NOTE_REVOKE) != 0:
					// The file at this path was replaced or removed:
					// Set watches what stands there now.
					w.drop(item.path)
					structural = true
				case item.dir && ev.Fflags&unix.NOTE_WRITE != 0:
					structural = true
				}
			}
			w.mu.Unlock()
		}
		if structural {
			w.structural.Store(true)
		}
		if sig {
			select {
			case w.wake <- struct{}{}:
			default:
			}
		}
	}
}

func (w *kqueueWatcher) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()
	trigger := unix.Kevent_t{Ident: 0, Filter: unix.EVFILT_USER, Fflags: unix.NOTE_TRIGGER}
	_, _ = unix.Kevent(w.kq, []unix.Kevent_t{trigger}, nil, nil)
	<-w.done
	w.mu.Lock()
	for p := range w.fds {
		w.drop(p)
	}
	w.mu.Unlock()
	return unix.Close(w.kq)
}
