package source

import (
	"errors"
	"os"

	"github.com/gettogo/togo/helper/internal/harness"
)

// sightings is what a watch may guess from: files as they were when nobody
// but the session could have written them, and those a process outside it
// holds.
type sightings struct {
	// files are those a guess may take, each as last seen while only the
	// session could have written it. One that is otherwise now holds what
	// may be another's work and is not guessed at.
	files map[string]sighting
	// held are those an outside process held when last asked. A lookup that
	// failed, and a file that changed between being listed and being asked
	// about, leave it held.
	held map[string]bool
	// missing counts the looks in a row that found a file deleted.
	missing map[string]int
	// asked: the file of an earlier helper's record was judged once.
	asked bool
}

// sighting is a file as seen; first says it was there at the first look or
// appeared across a gap, not only named by an earlier helper's record.
type sighting struct {
	match
	first bool
}

// look is what one look can say of the time since another: files are the
// folder's then, nil when the session was not alone at both; gap says the
// looks between had no process data.
type look struct {
	files map[string]match
	gap   bool
}

// appeared reports whether path came to be across a gap.
func (l look) appeared(path string) bool {
	_, had := l.files[path]
	return l.gap && l.files != nil && !had
}

// stillListed reports whether the folder holds what was listed before,
// each file unchanged; false when it cannot be listed again.
func stillListed(pattern string, env harness.Env, was []match) bool {
	now, err := globAll(pattern, env)
	if err != nil || len(now) != len(was) {
		return false
	}
	listed := make(map[string]match, len(was))
	for _, m := range was {
		listed[m.path] = m
	}
	for _, m := range now {
		if o, ok := listed[m.path]; !ok || !m.unchanged(o) {
			return false
		}
	}
	return true
}

func newSightings() *sightings {
	return &sightings{files: map[string]sighting{}, held: map[string]bool{}, missing: map[string]int{}}
}

func (m match) unchanged(o match) bool { return m.size == o.size && m.mtime.Equal(o.mtime) }

func (s *sightings) has(path string) bool { _, ok := s.files[path]; return ok }

// same reports whether m is as it was last seen fit for a guess.
func (s *sightings) same(m match) bool {
	f, ok := s.files[m.path]
	return ok && f.unchanged(m)
}

func (s *sightings) first(m match) bool { return s.same(m) && s.files[m.path].first }

// judge takes in the verdict v on m and returns what counts. lost says the
// lookup of holders failed. What changed in m since is the session's when
// nobody held it and m was as last seen at the other end of since.
func (s *sightings) judge(m match, v Verdict, lost bool, since look) Verdict {
	was := s.held[m.path]
	if was && v == Unknown {
		if fi, err := os.Stat(m.path); lost || err != nil || fi.Size() != m.size || !fi.ModTime().Equal(m.mtime) {
			return Foreign
		}
	}
	if v == Foreign {
		s.held[m.path] = true
		return v
	}
	delete(s.held, m.path)
	if was {
		return v
	}
	if since.appeared(m.path) {
		s.files[m.path] = sighting{m, true}
	} else if old, had := since.files[m.path]; had && s.same(old) {
		s.keep(m)
	}
	return v
}

// keep has a file that may be guessed at be so as m is.
func (s *sightings) keep(m match) {
	if f, ok := s.files[m.path]; ok {
		s.files[m.path] = sighting{m, f.first}
	}
}

// recorded lets the file an earlier helper's record names be guessed at as
// it is at the first look that finds the session alone, unless another
// process holds it then.
func (s *sightings) recorded(m match, v Verdict) {
	if !s.asked && v != Foreign && !s.has(m.path) {
		s.files[m.path] = sighting{m, false}
	}
	s.asked = true
}

// gone forgets the files that two looks in a row found deleted: a new one
// there is another. A file a program replaces may be missing for one.
func (s *sightings) gone(all []match) {
	there := make(map[string]bool, len(all))
	for _, m := range all {
		there[m.path] = true
	}
	check := func(p string) {
		if there[p] {
			delete(s.missing, p)
			return
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			delete(s.missing, p)
			return
		}
		if s.missing[p]++; s.missing[p] == 2 {
			delete(s.files, p)
			delete(s.held, p)
			delete(s.missing, p)
		}
	}
	for p := range s.files {
		check(p)
	}
	for p := range s.held {
		if !s.has(p) {
			check(p)
		}
	}
}
