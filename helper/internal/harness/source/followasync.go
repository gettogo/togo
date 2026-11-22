package source

import (
	"sync"

	"github.com/gettogo/togo/helper/internal/harness"
)

// SaveFollowedAsync is SaveFollowed done off the caller's goroutine, for
// callers that hold a session's lock. One goroutine, running only while
// something is pending, writes the newest value of each (session, name) in
// the order it was handed over. FlushFollowed waits for the writes (the
// helper's exit and a session's unload call it, so what was handed over
// before a restart is on disk); RemoveFollows cancels the ones still
// pending for its session, and a write in progress finishes before it
// removes the files, so a removed session's file is never recreated.
func SaveFollowedAsync(env harness.Env, name, value string) {
	follows.put(env, name, value)
}

// FlushFollowed returns when every write handed to SaveFollowedAsync before
// the call has been done or cancelled.
func FlushFollowed() { follows.flush() }

type followKey struct{ session, name string }

type followWrite struct {
	env   harness.Env
	value string
	gen   uint64 // the session's removal count when it was handed over
}

type followWriter struct {
	mu      sync.Mutex
	idle    *sync.Cond
	pending map[followKey]followWrite
	order   []followKey
	running bool
	removed map[string]uint64 // session -> times RemoveFollows ran
	io      sync.Mutex        // held for each file write and each removal
}

var follows = newFollowWriter()

func newFollowWriter() *followWriter {
	w := &followWriter{pending: map[followKey]followWrite{}, removed: map[string]uint64{}}
	w.idle = sync.NewCond(&w.mu)
	return w
}

func (w *followWriter) put(env harness.Env, name, value string) {
	k := followKey{env.SessionID, name}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.pending[k]; !ok {
		w.order = append(w.order, k)
	}
	w.pending[k] = followWrite{env: env, value: value, gen: w.removed[env.SessionID]}
	if !w.running {
		w.running = true
		go w.run()
	}
}

func (w *followWriter) run() {
	for {
		w.mu.Lock()
		if len(w.order) == 0 {
			w.running = false
			w.idle.Broadcast()
			w.mu.Unlock()
			return
		}
		k := w.order[0]
		w.order = w.order[1:]
		job := w.pending[k]
		delete(w.pending, k)
		w.mu.Unlock()

		w.io.Lock()
		w.mu.Lock()
		cancelled := w.removed[k.session] != job.gen
		w.mu.Unlock()
		if !cancelled {
			SaveFollowed(job.env, k.name, job.value)
		}
		w.io.Unlock()
	}
}

func (w *followWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.running {
		w.idle.Wait()
	}
}

// cancel drops what is pending for session and makes the write that was
// already taken a no-op; the caller then removes the files under io.
func (w *followWriter) cancel(session string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.removed[session]++
	kept := w.order[:0]
	for _, k := range w.order {
		if k.session == session {
			delete(w.pending, k)
			continue
		}
		kept = append(kept, k)
	}
	w.order = kept
}
