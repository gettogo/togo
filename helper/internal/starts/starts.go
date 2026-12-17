// Package starts owns the starts of a session id. A session keeps its id
// when it is restored, so the helper can hold state of two processes under
// one id: the one that went and the one that runs now. Each start has a
// number (session.Session.Run): 1 at create, one more at each restore,
// kept in the session record and the tmux option @togo_run; a session of
// an earlier helper has none and counts as 0.
//
// What it owns, per id: the newest start known, the highest start ended,
// whether the newest is still starting (begun, not yet confirmed by tmux,
// a listing or a publish) and a lock that orders everything that happens
// to the id. A start that ended never comes back, nor does an earlier one.
// Letting go is always "up to start n", never "by id". Begin and a later
// start observed end every start before it, so the owners are told of an
// end only for the newest start known or a later one: when an end
// function runs, nothing of a later start exists yet, and what it holds
// by id is all of the starts that ended.
//
// Who calls what:
//   - session.Service: Begin before it prepares a start (endpoint, tmux),
//     Confirm once tmux created it, End when it failed, Forget when the
//     person removes the session or dismisses it.
//   - watch: Mark before each listing, Listed for each session listed,
//     Shown for each it tapped, Gone for each open id the listing
//     missed; it announces the removals Gone says are owed.
//   - hub: Under around numbering a session event, Shown once one is
//     sent; End for a removal, Paid once one is sent. A removal is owed
//     for the id from the first start shown until one is sent.
//   - engine: Under around installing a session.
//   - Owners of per-id state (hub, watcher, engine, approvals, push
//     reminders, the daemon's own maps, the workspace worker) register an
//     end function with Own; End calls them, in the order they registered,
//     each start once.
//
// An end has two halves. The end function registered with Own is the
// mark: it runs while the id is held and touches memory only, under locks
// that are never held across a wait. It may not take the pane, call tmux,
// wait for a connection, a process or another goroutine, nor take a lock
// that somebody holds while waiting for those. What it holds by id it
// detaches there, the exact handle (a session, an endpoint's generation, a
// waiting question), and what is slow it hands that handle to a clean of
// its own, which runs after the id is let go and touches only the handle.
// Where the old start and the next share a name (a port, a file), the
// clean checks that the thing is still the ended start's and lets go of it
// in one step under the lock its replacement takes, never by the id alone.
//
// Lock order: the id's lock comes first; the owners' locks (hub.pubMu,
// hub.mu, engine.mu, the approval store's) after it; r.mu last, held only
// for the map and counters and never while calling out. So:
//   - An end function, and a function given to Under, must not call the
//     registry for the same id, nor wait for a goroutine that does.
//   - Nobody calls Begin, Confirm, Failed, Observe, Under, End, Gone or
//     Forget while holding a lock an end function takes. Current, Is,
//     Shown, Paid and Open take only r.mu and may be called from anywhere; the
//     workspace worker uses only those, as whoever holds an id may wait,
//     through the pane, on that worker.
package starts

import "sync"

// Verdict is what the registry says of a start someone came across.
type Verdict int

const (
	// Current: the newest start known, not ended.
	Current Verdict = iota
	// Late: a later start of the id is known.
	Late
	// Dead: the start has ended.
	Dead
)

// Start names one start of a session id.
type Start struct {
	ID  string
	Run int
}

// Registry is safe for concurrent use. The zero value is not; call New.
type Registry struct {
	mu     sync.Mutex
	owners []func(id string, upTo int)
	ids    map[string]*idState
	scans  uint64
	// dropped is the highest forgotAt of an id forgotten and dropped: an
	// id not known is refused to a read begun at or before it, as it may
	// be one of those.
	dropped uint64
}

type idState struct {
	lock  sync.Mutex
	users int // goroutines holding or waiting for lock, under r.mu
	// newest is the highest start known, ended the highest ended (-1 for
	// none); known is false until a start was begun, observed or ended.
	newest, ended int
	known         bool
	// starting: newest was begun and not yet confirmed. seen is r.scans
	// when it was last confirmed, observed or listed. failed: its start
	// failed in a way that leaves open whether tmux made it, at r.scans
	// failedAt.
	starting, failed bool
	seen, failedAt   uint64
	// owed: a start of the id was shown (confirmed by its creator,
	// published or tapped) and no removal was sent since. The debt is the
	// id's, not a start's: a later start, a failed listing, a failed
	// restore or a kill leaves it, and only a removal really sent pays it
	// (Paid).
	owed bool
	// forgotten: Forget ended the id at r.scans forgotAt. It comes back
	// only when a listing begun after that shows it, and is dropped once a
	// listing begun after it missed it and no removal is owed.
	forgotten bool
	forgotAt  uint64
}

// New returns an empty registry.
func New() *Registry {
	// Listings count from 1, so a Forget before the first one is still
	// after a read that carries no mark.
	return &Registry{ids: map[string]*idState{}, scans: 1}
}

// Own registers end, called with every start of an id that ends: upTo is
// the highest start of id that ended, and everything at or below it goes.
// Register owners before the helper serves sessions.
func (r *Registry) Own(end func(id string, upTo int)) {
	r.mu.Lock()
	r.owners = append(r.owners, end)
	r.mu.Unlock()
}

// acquire takes id's lock and returns its state and the release.
func (r *Registry) acquire(id string) (*idState, func()) {
	r.mu.Lock()
	st := r.ids[id]
	if st == nil {
		st = &idState{ended: -1}
		r.ids[id] = st
	}
	st.users++
	r.mu.Unlock()
	st.lock.Lock()
	return st, func() {
		st.lock.Unlock()
		r.mu.Lock()
		st.users--
		r.mu.Unlock()
	}
}

// endLocked ends every start of id up to n not ended yet and tells the
// owners. The caller holds id's lock.
func (r *Registry) endLocked(id string, st *idState, n int) bool {
	if n <= st.ended {
		return false
	}
	r.mu.Lock()
	st.ended, st.known = n, true
	if st.newest <= n {
		st.newest, st.starting = n, false
	}
	owners := r.owners
	r.mu.Unlock()
	for _, end := range owners {
		end(id, n)
	}
	return true
}

// Begin records start n of id, which is about to be prepared: everything
// before it ends now, before anything of n exists. n is starting until
// Confirm, a listing or a publish shows it; until then a listing that
// misses it does not end it. It reports false, and begins nothing, for a
// number already used: each number is used once.
func (r *Registry) Begin(id string, n int) bool {
	st, release := r.acquire(id)
	defer release()
	if n <= st.ended || st.known && n <= st.newest {
		return false
	}
	r.endLocked(id, st, n-1)
	r.mu.Lock()
	st.newest, st.known, st.starting, st.forgotten = n, true, true, false
	st.failed = false
	r.mu.Unlock()
	return true
}

// Confirm records that tmux created start n of id: it is shown, so a
// removal of the id is owed from now on.
func (r *Registry) Confirm(id string, n int) {
	if r.Observe(id, n) == Current {
		r.Shown(id, n)
	}
}

// Failed records that preparing start n of id failed, perhaps after tmux
// made it (a call that timed out). It is not ended yet: a listing begun
// after this that shows it confirms it, one that misses it ends it.
func (r *Registry) Failed(id string, n int) {
	st, release := r.acquire(id)
	defer release()
	r.mu.Lock()
	defer r.mu.Unlock()
	if st.newest == n && st.starting {
		st.failed, st.failedAt = true, r.scans
	}
}

// Shown records that start n of id was published or tapped: someone
// outside the helper may know of it, so a removal of the id is owed until
// one is sent. It takes only r.mu, so a function given to Under may call
// it.
func (r *Registry) Shown(id string, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.ids[id]; st != nil && st.newest == n {
		st.owed = true
	}
}

// Paid records that a removal of start n of id was sent, which pays what
// was owed unless a later start is known. Only the sender calls it, once
// the removal is on its way; one that is dropped pays nothing. It takes
// only r.mu.
func (r *Registry) Paid(id string, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.ids[id]; st != nil && n >= st.newest {
		st.owed = false
	}
}

// Observe takes start n of id, seen in a look-up or a publish, and says
// whether it is current, late or dead. A later start than the newest
// known replaces it: the earlier ones end. A forgotten id stays dead to
// it, and so does an id not known once a forgotten one was dropped: only
// a listing begun later can show that one lives (Listed).
func (r *Registry) Observe(id string, n int) Verdict {
	return r.Listed(id, n, 0)
}

// Listed is Observe for start n of id shown by a listing begun at mark
// (Mark). A forgotten id comes back only from a listing begun after it
// was forgotten; one begun before is refused however late it arrives.
func (r *Registry) Listed(id string, n int, mark uint64) Verdict {
	st, release := r.acquire(id)
	defer release()
	return r.observeLocked(id, st, n, mark)
}

// Under is Observe that holds id's lock while fn runs, so no start of id
// begins or ends meanwhile. fn must keep to the lock order above.
func (r *Registry) Under(id string, n int, fn func(Verdict)) {
	st, release := r.acquire(id)
	defer release()
	fn(r.observeLocked(id, st, n, 0))
}

// observeLocked is Listed; mark 0 is a read that is not a listing.
func (r *Registry) observeLocked(id string, st *idState, n int, mark uint64) Verdict {
	r.mu.Lock()
	refused := st.forgotten && (mark <= st.forgotAt || n < st.newest) ||
		!st.known && r.dropped > 0 && mark <= r.dropped
	if st.forgotten && !refused {
		// A listing begun after the Forget shows it: it lives after all.
		st.forgotten = false
		st.ended = min(st.ended, n-1)
	}
	r.mu.Unlock()
	switch {
	case refused, n <= st.ended:
		return Dead
	case st.known && n < st.newest:
		return Late
	}
	if st.known && n > st.newest {
		r.endLocked(id, st, n-1)
	}
	r.mu.Lock()
	st.newest, st.known, st.starting, st.failed, st.seen = n, true, false, false, r.scans
	r.mu.Unlock()
	return Current
}

// End ends every start of id up to n and tells the owners. It reports
// whether it ended anything: each start ends once.
func (r *Registry) End(id string, n int) bool {
	st, release := r.acquire(id)
	defer release()
	return r.endLocked(id, st, n)
}

// Mark starts a listing; call it before the listing is taken and give
// its value to Listed and Gone.
func (r *Registry) Mark() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scans++
	return r.scans
}

// Gone takes a listing, begun at mark, that did not show id. The newest
// start of id ends unless it is still starting (a failed one only until a
// listing begun after the failure) or was seen after the listing began.
// It returns the newest start, whether it ended now, and whether a
// removal of it is owed: the id has no live start and one of its starts
// was shown since the last removal sent. That is asked again at each
// listing until the removal is sent (Paid). A forgotten id that such a
// listing, begun after the Forget, missed is dropped once nothing is owed.
func (r *Registry) Gone(id string, mark uint64) (n int, ended, owed bool) {
	st, release := r.acquire(id)
	defer release()
	provisioned := st.starting && (!st.failed || st.failedAt >= mark)
	if st.known && st.newest > st.ended && !provisioned && st.seen < mark {
		ended = r.endLocked(id, st, st.newest)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	owed = st.known && st.owed && st.newest <= st.ended
	if st.forgotten && !st.owed && mark > st.forgotAt && st.users == 1 && r.ids[id] == st {
		delete(r.ids, id)
		r.dropped = max(r.dropped, st.forgotAt)
	}
	return st.newest, ended, owed
}

// Forget ends every start of id: the person removed the session or
// dismissed it, and it does not come back unless a listing begun after
// this shows it. A look-up or listing taken before finds it dead, also
// once the id was dropped (Gone).
func (r *Registry) Forget(id string) {
	st, release := r.acquire(id)
	defer release()
	r.endLocked(id, st, max(st.newest, 0))
	r.mu.Lock()
	st.forgotten, st.forgotAt = true, r.scans
	r.mu.Unlock()
}

// Current returns the newest start of id and whether it is alive.
func (r *Registry) Current(id string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ids[id]
	if st == nil || !st.known {
		return 0, false
	}
	return st.newest, st.newest > st.ended
}

// Is says what start n of id is without observing it: Dead when it
// ended, Late when a later one is known, else Current (also for an id the
// registry does not know, and for a start later than the newest, which an
// Observe would make current). It takes only r.mu.
func (r *Registry) Is(id string, n int) Verdict {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ids[id]
	switch {
	case st == nil || !st.known:
		return Current
	case n <= st.ended:
		return Dead
	case n < st.newest:
		return Late
	}
	return Current
}

// Open lists the ids a listing that misses them concerns: those with a
// start that has not ended, whose removal is owed or that were forgotten.
func (r *Registry) Open() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for id, st := range r.ids {
		if st.known && (st.newest > st.ended || st.owed || st.forgotten) {
			out = append(out, id)
		}
	}
	return out
}
