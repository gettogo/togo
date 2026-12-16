package source

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// watcher reports that something in a set of files and folders changed. It
// never says what: the followers read the files themselves, so a lost or
// spurious event costs one look and nothing else. The timed look in
// pollWatch stays as the safety net for file systems that report nothing
// (network mounts), lost events and platforms with no watcher.
type watcher interface {
	// Set makes paths the watched set, adding what is new and closing what
	// is gone. A path that does not exist is skipped: its folder is
	// watched instead. changed says the set differs from the last call.
	// An error (watch limit, descriptor limit) means the caller should
	// fall back to timed looks.
	Set(paths []string) (changed bool, err error)
	// Wake receives a value when something changed. It holds at most one.
	Wake() <-chan struct{}
	// Structural reports, and clears, that a file or folder was created,
	// removed or renamed since the last call, as opposed to written to.
	Structural() bool
	// Close ends the watcher and releases every descriptor.
	Close() error
}

// errNoWatcher is what a platform without file notification returns.
var errNoWatcher = errors.New("file change notification is not available on this platform")

// coalesce is how long a change waits for more before the files are read,
// so an agent streaming records costs one read per window, not per write.
const coalesce = 20 * time.Millisecond

// maxGlobDirs caps the folders watched for a glob with a wildcard in its
// folder part; the timed look covers the rest.
const maxGlobDirs = 64

// Notify turns on file change notification. A test that runs followers
// under testing/synctest turns it off before it starts: a goroutine
// waiting in the kernel is not blocked as far as synctest can tell, so its
// clock would never advance. Set it once, before any follower runs.
var Notify = true

// tuning lets a test set the timed looks and the watcher for one loop
// without touching package state that other loops read.
type tuning struct {
	poll, glob time.Duration
	open       func() (watcher, error)
	scanned    func() // called each time a folder scan runs (tests count it)
}

type tuneKey struct{}

func withTuning(ctx context.Context, t tuning) context.Context {
	return context.WithValue(ctx, tuneKey{}, t)
}

func tuningOf(ctx context.Context) tuning {
	t, _ := ctx.Value(tuneKey{}).(tuning)
	if t.poll <= 0 {
		t.poll = PollEvery
	}
	if t.glob <= 0 {
		t.glob = globEvery
	}
	if t.open == nil {
		t.open = sharedHub.attach
		if !Notify {
			t.open = func() (watcher, error) { return nil, errNoWatcher }
		}
	}
	return t
}

var noWatcherLog sync.Once

// pollWatch runs step until ctx ends: at once, on every timed look
// (PollEvery) and shortly after a change in what targets names. step is
// told whether the change was structural, and so is targets, which names
// what to watch: it need not look at the disk again after a plain write. With targets nil, or when the
// watcher cannot be had, only the timed look runs. Nothing here holds a
// lock while it waits. Once the first step succeeds, what the files held
// when the watch began has been emitted: the runner's first read
// (harness.FirstRead).
func pollWatch(ctx context.Context, targets func(structural bool) []string, step func(structural bool) error) error {
	tu := tuningOf(ctx)
	first := true
	var w watcher
	if targets != nil {
		var err error
		if w, err = tu.open(); err != nil {
			fellBack(err, tu.poll)
			w = nil
		}
	}
	defer func() {
		if w != nil {
			w.Close()
		}
	}()
	tick := time.NewTicker(tu.poll)
	defer tick.Stop()
	structural, again := false, 0
	for {
		if err := step(structural); err != nil {
			return err
		}
		if first {
			first = false
			harness.FirstRead(ctx)
		}
		look := structural
		structural = false
		var wake <-chan struct{}
		if w != nil {
			changed, err := w.Set(targets(look))
			switch {
			case err != nil:
				fellBack(err, tu.poll)
				w.Close()
				w = nil
			case changed && again < 3:
				// A new watch missed what happened before it existed:
				// look once more now it is in place.
				again++
				structural = true
				continue
			default:
				wake = w.Wake()
			}
		}
		again = 0
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-wake:
			pause := time.NewTimer(coalesce)
			select {
			case <-ctx.Done():
				pause.Stop()
				return nil
			case <-pause.C:
			}
			select {
			case <-wake:
			default:
			}
			structural = w.Structural()
		}
	}
}

func fellBack(err error, every time.Duration) {
	if errors.Is(err, errNoWatcher) {
		return // not an event: this platform, or a test, has none
	}
	noWatcherLog.Do(func() {
		log.Printf("harness: file change notification unavailable (%v); looking for changes every %s", err, every)
	})
}

// pacedTargets wraps a function that scans the disk for what to watch. It
// runs it on the first call, after a structural change and every `every`,
// and otherwise returns the last answer, so a stream of writes to a known
// file costs no folder scan. extra is added fresh to every answer.
func pacedTargets(scan func() []string, every time.Duration, scanned func(), extra func() []string) func(bool) []string {
	var last []string
	var at time.Time
	return func(structural bool) []string {
		if last == nil || structural || time.Since(at) >= every {
			last, at = scan(), time.Now()
			if last == nil {
				last = []string{}
			}
			if scanned != nil {
				scanned()
			}
		}
		if extra == nil {
			return last
		}
		return append(append([]string(nil), last...), extra()...)
	}
}

// nearestDir is the closest existing folder at or above dir.
func nearestDir(dir string) string {
	for {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return dir
		}
		dir = up
	}
}

// fileTargets is what to watch to see a file written, replaced or created:
// the file, and its folder (or the nearest one that exists).
func fileTargets(p string) []string {
	return []string{nearestDir(filepath.Dir(p)), p}
}

// globTargets is what to watch to see a glob gain a file: its folder, or
// the folders its folder part matches, and the nearest existing folder
// above the first wildcard so a folder that appears later is noticed.
func globTargets(pattern string, env harness.Env) []string {
	pattern = Expand(pattern, home(env))
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(Expand(env.Cwd, home(env)), pattern)
	}
	dir := filepath.Dir(pattern)
	i := strings.IndexAny(dir, "*?[")
	if i < 0 {
		return []string{nearestDir(dir)}
	}
	out := []string{nearestDir(filepath.Dir(dir[:i] + "x"))}
	ds, _ := filepath.Glob(dir)
	for _, d := range ds {
		if len(out) >= maxGlobDirs {
			break
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}
