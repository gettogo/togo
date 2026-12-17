package watch

import "github.com/gettogo/togo/helper/internal/starts"

// useStarts follows reg, the registry of the starts of session ids: a
// start that ends takes the watcher's state of the session with it, so a
// later start is watched afresh, its first screen included.
func (w *Watcher) useStarts(reg *starts.Registry) {
	if reg == nil {
		reg = starts.New()
	}
	w.starts = reg
	reg.Own(w.ended)
}

func (w *Watcher) ended(id string, _ int) {
	w.mu.Lock()
	delete(w.sessions, id)
	w.mu.Unlock()
}
