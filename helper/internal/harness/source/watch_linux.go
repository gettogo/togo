//go:build linux

package source

import (
	"errors"
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const inotifyMask = unix.IN_MODIFY | unix.IN_CLOSE_WRITE | unix.IN_ATTRIB |
	unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO |
	unix.IN_DELETE_SELF | unix.IN_MOVE_SELF

const inotifyStructural = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM |
	unix.IN_MOVED_TO | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_Q_OVERFLOW

// inotifyWatcher watches files and folders with one inotify descriptor. A
// folder's watch reports writes to the files in it as well. It tells the
// hub, never anything else, what changed.
type inotifyWatcher struct {
	notify func(fsEvent)
	f      *os.File // nonblocking, so Close unblocks the reader
	fd     int
	mu     sync.Mutex
	closed bool
	wd     map[string]int
	path   map[int]string
	done   chan struct{}
}

func newKernel(notify func(fsEvent)) (kernel, error) {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return nil, err
	}
	w := &inotifyWatcher{
		f: os.NewFile(uintptr(fd), "inotify"), fd: fd,
		wd: map[string]int{}, path: map[int]string{},
		notify: notify, done: make(chan struct{}),
	}
	go w.loop()
	return w, nil
}

func (w *inotifyWatcher) Set(paths []string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false, os.ErrClosed
	}
	want := make(map[string]bool, len(paths))
	changed := false
	for _, p := range paths {
		want[p] = true
		if _, ok := w.wd[p]; ok {
			continue
		}
		wd, err := unix.InotifyAddWatch(w.fd, p, inotifyMask)
		switch {
		case err == nil:
			// Two paths to one inode share a descriptor: keep the first.
			if old, dup := w.path[wd]; dup && old != p {
				continue
			}
			w.wd[p], w.path[wd] = wd, p
			changed = true
		case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.ENOMEM):
			return changed, err
		}
		// Anything else (gone, no permission, not a file): skipped.
	}
	for p, wd := range w.wd {
		if !want[p] {
			_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
			delete(w.wd, p)
			delete(w.path, wd)
			changed = true
		}
	}
	return changed, nil
}

func (w *inotifyWatcher) loop() {
	defer close(w.done)
	buf := make([]byte, 16<<10)
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			return
		}
		var evs []fsEvent
		w.mu.Lock()
		for off := 0; off+unix.SizeofInotifyEvent <= n; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			name := ""
			if ev.Len > 0 {
				end := min(off+unix.SizeofInotifyEvent+int(ev.Len), n)
				name = strings.TrimRight(string(buf[off+unix.SizeofInotifyEvent:end]), "\x00")
			}
			off += unix.SizeofInotifyEvent + int(ev.Len)
			structural := ev.Mask&inotifyStructural != 0
			if ev.Mask&unix.IN_Q_OVERFLOW != 0 {
				evs = append(evs, fsEvent{structural: true}) // no path: everyone looks
				continue
			}
			p, ok := w.path[int(ev.Wd)]
			if ev.Mask&(unix.IN_IGNORED|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
				w.forget(int(ev.Wd), ev.Mask&unix.IN_IGNORED == 0)
				structural = true
			}
			if ok {
				evs = append(evs, fsEvent{path: p, name: name, structural: structural})
			}
		}
		w.mu.Unlock()
		for _, ev := range evs { // outside the lock: the hub calls Set
			w.notify(ev)
		}
	}
}

// forget drops a watch whose file was removed or moved, so Set adds the
// path again if something new stands there. Callers hold mu.
func (w *inotifyWatcher) forget(wd int, remove bool) {
	p, ok := w.path[wd]
	if !ok {
		return
	}
	if remove && !w.closed {
		_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
	}
	delete(w.path, wd)
	delete(w.wd, p)
}

func (w *inotifyWatcher) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()
	err := w.f.Close() // frees every watch and unblocks the reader
	<-w.done
	return err
}
