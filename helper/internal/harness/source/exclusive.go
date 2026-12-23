package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// droppedAskEvery is how long a file the session left is not asked about
// again while it does not change: a lookup of open files costs a process
// listing.
func droppedAskEvery() time.Duration { return 10 * globEvery }

// maxHeldCandidates bounds the files asked about when a session has none.
const maxHeldCandidates = 20

// Verdict is what the process evidence says about a candidate file.
type Verdict int

const (
	Unknown Verdict = iota // nobody holds it, or attribution is unavailable
	Mine                   // a process of the session's own tree holds it
	Foreign                // held by processes outside the tree, or the tree is unknown
)

// Attribute sorts paths by who holds them open. Without a Procs, or for a
// path nobody holds, the verdict is Unknown (absent from the map).
func Attribute(ctx context.Context, env harness.Env, paths []string) map[string]Verdict {
	out, _ := attribute(ctx, env, paths)
	return out
}

// attribute is Attribute, with whether the lookup failed: a path is then
// absent for want of an answer, not for want of a holder.
func attribute(ctx context.Context, env harness.Env, paths []string) (out map[string]Verdict, failed bool) {
	out = map[string]Verdict{}
	if env.Procs == nil || len(paths) == 0 {
		return out, false
	}
	held, err := env.Procs.Holders(ctx, paths)
	if err != nil || len(held) == 0 {
		return out, err != nil
	}
	own := map[int]bool{}
	for _, p := range env.Procs.Tree(ctx) {
		own[p] = true
	}
	for path, pids := range held {
		out[path] = Foreign
		for _, p := range pids {
			if own[p] {
				out[path] = Mine
				break
			}
		}
	}
	return out, false
}

// watchGlobExclusive is watchGlob for a folder several sessions share,
// and with agents the person started outside Togo. Which file the session
// follows is decided by rule (exclusive_rule.go) and nothing else: this
// gathers what the rule needs at each look, takes the file it allows, and
// reads only that.
func watchGlobExclusive(ctx context.Context, name, pattern, header string, env harness.Env, emit func(harness.Record)) error {
	if !strings.ContainsAny(pattern, "*?[") {
		return followNamed(ctx, name, pattern, header, env, emit)
	}
	started := time.Now()
	created, _ := time.Parse(time.RFC3339, env.Vars["created"])
	id := env.SessionID
	dir := presenceKey(filepath.Dir(Expand(pattern, home(env))))
	arrive(dir, id)
	defer leave(dir, id)
	tails := map[string]*tail{} // the one file followed, for the watch targets
	var cur *tail
	var how ruling
	// curRec: what the session's own record says of cur.
	var curRec recordKind
	// held: cur was taken because the session's own process held it.
	held := false
	// dropped holds the files left for a newer one: one is taken back on
	// evidence, or when it grew by a whole record while the session was
	// alone (resumed).
	dropped := map[string]*leftFile{}
	type asked struct {
		at    time.Time
		mtime time.Time
	}
	askedDropped := map[string]asked{} // when a dropped file was last put to the process view
	var curAsked asked                 // when cur was last put to the process view
	var judged match                   // cur as the last look judged it
	seen := newSightings()
	readable := false // the last look allowed reading cur, taken tentatively
	// The launch path counts as evidence until the session proves another
	// file, also before a helper restart (its record).
	launch := argFile(env)
	remembered, record := followed(env)
	launched := false
	setLaunch := func(path string) {
		launch = path
		// A record of the file the helper itself started the agent on is
		// no /new: a pane that names another was respawned since.
		launched = launch != "" && (record != proven || samePath(remembered, launch) || samePath(remembered, env.Vars[VarLaunchFile]))
		if launched {
			claimSure(id, launch)
		}
	}
	setLaunch(launch)
	// A pane that could not be read is not one without a launch path: it
	// is asked again at each look until it answers, while the session
	// waits for a file or follows the one the helper remembers.
	paneUnread := env.PaneVars != nil && env.Vars[VarTTY] == ""
	var paneAsked time.Time
	paneStarted, _ := time.Parse(time.RFC3339Nano, env.Vars[VarPaneStarted])
	askPane := func() {
		vars := env.PaneVars(ctx)
		if vars[VarTTY] == "" {
			return
		}
		paneUnread = false
		if t, err := time.Parse(time.RFC3339Nano, vars[VarPaneStarted]); err == nil {
			paneStarted = t
		}
		named := argFile(harness.Env{Vars: map[string]string{VarPaneCommand: vars[VarPaneCommand]}})
		if named == "" || samePath(named, launch) {
			return
		}
		if launch != "" {
			releaseClaim(id, launch)
		}
		setLaunch(named)
	}
	defer func() {
		if launch != "" {
			releaseClaim(id, launch)
		}
		if cur != nil {
			releaseClaim(id, cur.path)
		}
	}()
	// alone: every look since one that found the session alone did too;
	// sizes are the files as the last such look found them.
	alone := false
	var sizes map[string]match
	// seenArrivals: the folder's arrival count at the last look.
	var seenArrivals int
	// gap: the last look had no process data; before the first look is one
	// too. before holds the files as they were before it, none before the
	// first look; nil once a neighbour was seen.
	looked, gap := false, true
	before := map[string]match{}
	var lastGlob time.Time
	every := tuningOf(ctx).glob
	tu := tuningOf(ctx)
	targets := pacedTargets(func() []string { return globTargets(pattern, env) }, every, tu.scanned, func() []string {
		out := make([]string, 0, len(tails))
		for p := range tails {
			out = append(out, p)
		}
		return out
	})
	drop := func() {
		releaseClaim(id, cur.path)
		delete(tails, cur.path)
		cur, held = nil, false
		saveFollow(env, "")
	}
	take := func(m match, r ruling, byHold bool, rec recordKind) {
		if cur != nil {
			releaseClaim(id, cur.path)
			delete(tails, cur.path)
			var size int64
			if fi, err := os.Stat(cur.path); err == nil {
				size = fi.Size()
			}
			dropped[cur.path] = &leftFile{size: size, at: time.Now()}
		}
		delete(dropped, m.path)
		// A tentative file is read only as far as a judgement saw it.
		cur = &tail{path: m.path, name: name, header: header, replay: true, capped: r == tentative, capAt: m.size}
		tails[m.path], judged, readable = cur, m, true
		how, held, curRec, curAsked = r, byHold, rec, asked{}
		if r != tentative {
			curRec = proven
			saveFollow(env, m.path)
			if launched && !samePath(m.path, launch) {
				// A file proven since: the launch path is only an
				// earlier conversation now.
				launched = false
				releaseClaim(id, launch)
			}
		}
	}
	return pollWatch(ctx, targets, func(bool) error {
		if time.Since(lastGlob) >= every || (cur == nil && env.Procs == nil) {
			lastGlob = time.Now()
			if paneUnread && (cur == nil || how == tentative || launched && samePath(cur.path, launch)) && time.Since(paneAsked) >= every {
				paneAsked = time.Now()
				askPane()
			}
			// Presence and size count every match: a file that falls out
			// of the newest MaxGlobFiles and back did not appear.
			all, err := globAll(pattern, env)
			if err != nil {
				return err
			}
			seen.gone(all)
			// Alone: no other session looks at the folder and, with a
			// process view, no other agent of the kind works in it. A look
			// without process data is not alone. One that arrived and left
			// since the last look ends the interval too.
			n := arrivals(dir)
			nowAlone := !othersLook(dir, id)
			if n != seenArrivals {
				seenArrivals, sizes = n, nil
				if looked {
					before = nil
				}
			}
			looked = true
			failed := false
			if nowAlone && env.Procs != nil {
				others, err := env.Procs.Others(ctx, []string{env.Agent}, env.Cwd)
				nowAlone, failed = err == nil && !others, err != nil
			}
			prev := sizes
			wasAlone := alone && prev != nil
			// A look that finds the session alone anew says so only of the
			// time after it asked. What was written since it listed the
			// folder may be another's, so the folder as it is now is what
			// later looks compare with, and what the session writes next is
			// told from that.
			if nowAlone && !wasAlone {
				if all, n, nowAlone, err = listAlone(dir, id, pattern, env, n); err != nil {
					return err
				}
				if n != seenArrivals {
					seenArrivals, before = n, nil // a neighbour was seen
				}
			}
			// The cap is for guesses: the file followed, the launch path and
			// the remembered one are looked at wherever they are.
			ms := all[:min(len(all), MaxGlobFiles)]
			for _, m := range all[len(ms):] {
				if cur != nil && m.path == cur.path || launched && samePath(m.path, launch) ||
					cur == nil && remembered != "" && samePath(m.path, remembered) {
					ms = append(ms[:len(ms):len(ms)], m)
				}
			}
			alone, sizes = nowAlone, nil
			if alone {
				sizes = make(map[string]match, len(all))
				for _, m := range all {
					sizes[m.path] = m
				}
			}
			// since: the files at the other end of the time the session was
			// alone, or was on both sides of a gap; nil when it was not.
			since := look{gap: gap}
			if alone && gap {
				since.files = before
			} else if alone && wasAlone {
				since.files = prev
			}
			if gap = failed; !failed {
				before = sizes // nil when not alone
			}
			// written: it appeared, or grew by a whole record, between two
			// looks that both found the session alone, the first with no
			// other process holding it.
			written := func(m match) bool {
				if !alone || !wasAlone || seen.held[m.path] {
					return false
				}
				old, ok := prev[m.path]
				return !ok || (m.size > old.size && endsLine(m.path, m.size))
			}
			records := othersRecords(env)
			facts := func(m match, rec recordKind, w bool) fileFacts {
				bornLate := !m.born.IsZero() && !created.IsZero() && !m.born.Before(created.Add(-2*time.Second))
				return fileFacts{Launch: launched && samePath(m.path, launch), Record: rec, Written: w, BornLate: bornLate,
					SinceStart: !paneStarted.IsZero() && m.mtime.After(paneStarted),
					Others:     othersFile(id, m.path) || records[filepath.Clean(m.path)]}
			}
			// A file given to another session is let go, also when that
			// session has let go of it since.
			if cur != nil && !owns(id, cur.path) {
				drop()
			}
			type cand struct {
				m    match
				f    fileFacts
				rank int
			}
			var cands []cand
			var paths []string
			var mine *cand // the file followed now, judged like any other
			askedMine := false
			for i, m := range ms {
				if cur != nil && m.path == cur.path {
					mine = &cand{m: m, f: facts(m, curRec, written(m))}
					// Who holds it is asked while it is tentative, when it
					// changed, and now and then: a process listing costs.
					if how == tentative || m.mtime.After(curAsked.mtime) || time.Since(curAsked.at) >= droppedAskEvery() {
						curAsked = asked{time.Now(), m.mtime}
						paths = append(paths, m.path)
						askedMine = true
					}
					continue
				}
				isLaunch := launched && samePath(m.path, launch)
				rec := noRecord
				if cur == nil && remembered != "" && samePath(m.path, remembered) {
					rec = record
				}
				left, wasLeft := dropped[m.path]
				w := written(m) && (!wasLeft || resumed(left, m))
				if wasLeft && rec == noRecord && !isLaunch {
					// A file left behind stays newer than the watch for ever;
					// ask about it again only when it changed or after a while.
					if a, ok := askedDropped[m.path]; ok && !m.mtime.After(a.mtime) && time.Since(a.at) < droppedAskEvery() {
						continue
					}
					askedDropped[m.path] = asked{time.Now(), m.mtime}
				}
				// With no file yet, an agent that was already writing before
				// the watch began (a helper restart) is found by who holds it.
				known := env.Procs != nil && cur == nil && i < maxHeldCandidates
				if !(isLaunch || rec != noRecord || w || seen.has(m.path) || since.appeared(m.path) || known || m.mtime.After(started)) {
					continue
				}
				cands = append(cands, cand{m: m, f: facts(m, rec, w)})
				paths = append(paths, m.path)
			}
			// Whether its own process still holds the file followed decides
			// whether another file can be its /new: asked afresh when one
			// competes.
			if mine != nil && !askedMine && len(cands) > 0 {
				curAsked = asked{time.Now(), mine.m.mtime}
				paths = append(paths, mine.m.path)
				askedMine = true
			}
			verdicts, lost := attribute(ctx, env, paths)
			// A look cut off by the watch's end knows nothing of who holds
			// what: it takes no file, and writes no record of one for a
			// session that may be removed.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// settle completes the facts of a file put to the process view:
			// a guess counts only for the file as it was judged before.
			settle := func(c *cand) {
				c.f.Held = seen.judge(c.m, verdicts[c.m.path], lost, since)
				if c.f.Record == pathOnly {
					if alone {
						seen.recorded(c.m, c.f.Held)
					}
					if !seen.same(c.m) {
						c.f.Record = noRecord
					}
				}
				c.f.First = seen.first(c.m)
			}
			s := sessionFacts{Launched: launched, Alone: alone, HeldTail: cur != nil && held}
			if mine != nil {
				if askedMine {
					held = verdicts[mine.m.path] == Mine
					settle(mine)
					if how != tentative && mine.f.Held == Foreign {
						seen.keep(judged)
					}
				}
				judged = mine.m
				r := rule(s, mine.f)
				switch {
				case r == evidence || r == excluded:
					if how == tentative && (r == excluded || claimSure(id, cur.path)) {
						how, curRec = r, proven // its next write while alone proves it
						saveFollow(env, cur.path)
					}
				case r == unread && (how != tentative || mine.f.Held == Foreign || mine.f.Others):
					drop()
				}
				// A tentative file the rule no longer allows, because the
				// session is not alone or a neighbour may have written to it
				// since, waits unread; one it allows is read as far as this
				// judgement saw it.
				if cur != nil {
					cur.capped, readable = how == tentative, how != tentative || r == tentative
					if readable {
						cur.capAt = mine.m.size
					}
				}
				s.HeldTail = cur != nil && held
			}
			var allowed []cand
			for _, c := range cands {
				settle(&c)
				switch rule(s, c.f) {
				case evidence:
					c.rank = 2
					if c.f.Held == Mine {
						c.rank = 0
					} else if c.f.Launch {
						c.rank = 1
					}
				case excluded:
					c.rank = 3
				case tentative:
					if cur != nil {
						continue
					}
					c.rank = 4
				default:
					continue
				}
				allowed = append(allowed, c)
			}
			// Evidence first, the newest file first within a kind.
			sort.SliceStable(allowed, func(i, j int) bool { return allowed[i].rank < allowed[j].rank })
			for _, c := range allowed {
				r := rule(s, c.f)
				var ok bool
				if r == evidence {
					ok = claimSure(id, c.m.path)
				} else {
					ok = claimOwn(id, c.m.path)
				}
				if ok {
					take(c.m, r, c.f.Held == Mine, c.f.Record)
					break
				}
			}
		}
		// A tentative file is read only while the session is alone, and
		// what was read is delivered only while the session follows it.
		if cur != nil && (how != tentative || alone && readable) {
			path := cur.path
			err := cur.poll(func(r harness.Record) { deliver(id, path, func() { emit(r) }) })
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

// presenceKey names a folder the same way whether it is reached through a
// link or not, also before it exists.
func presenceKey(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	if r, err := filepath.EvalSymlinks(filepath.Dir(dir)); err == nil {
		return filepath.Join(r, filepath.Base(dir))
	}
	return filepath.Clean(dir)
}

// leftFile is a file the session left: its size then and when.
type leftFile struct {
	size int64
	at   time.Time
}

// droppedGrace is how long after leaving a file its growth is not taken
// for a resume: the agent may still finish writing the conversation it
// just left. What it writes then becomes part of the size to grow past.
func droppedGrace() time.Duration { return 3 * globEvery }

// resumed reports whether a file the session left grew past its size
// then by at least one whole record (it ends in a newline): a touch, or a
// sync tool rewriting the file as it was, is not a resume.
func resumed(left *leftFile, m match) bool {
	if m.mtime.Before(left.at.Add(droppedGrace())) {
		// Written within the grace after leaving, whenever seen.
		left.size = max(left.size, m.size)
		return false
	}
	return m.size > left.size && endsLine(m.path, m.size)
}

// endsLine reports whether the file of the given size ends in a newline.
func endsLine(path string, size int64) bool {
	f, err := os.Open(path)
	if err != nil || size <= 0 {
		return false
	}
	defer f.Close()
	b := make([]byte, 1)
	_, err = f.ReadAt(b, size-1)
	return err == nil && b[0] == '\n'
}
