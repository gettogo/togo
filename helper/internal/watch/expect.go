package watch

// Expect registers a session the helper just started, by session.create
// or session.restore, with its start (session.Session.Run), before the
// session is published and before a tap attaches. A session that dies
// before any listing saw it is then announced removed once all the same,
// as that start: without it a restored session whose earlier start was
// the only one watched, or a new one never listed, would show as running
// for good. It waits for a reconcile in progress, so a listing taken
// before the start cannot use it up.
func (w *Watcher) Expect(id string, run int) {
	w.reconciling.Lock()
	defer w.reconciling.Unlock()
	e := w.entry(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	if run >= e.run {
		e.run, e.expected = run, true
	}
}
