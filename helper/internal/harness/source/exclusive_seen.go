package source

import (
	"errors"
	"os"
)

// outsiders is what a watch saw of processes outside the session holding
// files of the folder.
type outsiders struct {
	// before holds each file one was seen holding as it was judged before
	// that, zero when never: what changed since may be the other's work.
	before map[string]match
	// held are those it held when last asked. A lookup that failed, and a
	// file that changed between being listed and being asked about, leave
	// it held.
	held map[string]bool
	// missing counts the looks in a row that found a file deleted.
	missing map[string]int
}

func newOutsiders() *outsiders {
	return &outsiders{before: map[string]match{}, held: map[string]bool{}, missing: map[string]int{}}
}

// judge takes in the verdict v on m, last judged as before, and returns
// what counts. lost says the lookup of holders failed.
func (o *outsiders) judge(m, before match, v Verdict, lost bool) Verdict {
	if v == Unknown && o.held[m.path] {
		if lost {
			return Foreign
		}
		if fi, err := os.Stat(m.path); err != nil || fi.Size() != m.size || !fi.ModTime().Equal(m.mtime) {
			return Foreign
		}
	}
	if v != Foreign {
		delete(o.held, m.path)
		return v
	}
	o.before[m.path], o.held[m.path] = before, true
	return v
}

// gone forgets the files that two looks in a row found deleted, and returns
// them. A file a program replaces may be missing for one.
func (o *outsiders) gone(all []match) []string {
	there := make(map[string]bool, len(all))
	for _, m := range all {
		there[m.path] = true
	}
	var out []string
	for p := range o.before {
		if _, err := os.Lstat(p); there[p] || !errors.Is(err, os.ErrNotExist) {
			delete(o.missing, p)
			continue
		}
		if o.missing[p]++; o.missing[p] == 2 {
			delete(o.before, p)
			delete(o.held, p)
			delete(o.missing, p)
			out = append(out, p)
		}
	}
	return out
}
