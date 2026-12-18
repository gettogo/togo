package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The helper remembers which conversation a session followed under
// run/follow-<id>.json and run/follow-<id>.<name>.json beside the
// manifest. A restore with resume goes back to it, so it is kept while
// the session can be restored. A restore without resume starts a new
// conversation under the old id: the records are moved aside to
// <record>.aside before the new process starts, removed once it has, and
// moved back when it could not start. A helper killed in between leaves
// the aside files, which the next restore of the session settles first.

// asideSuffix marks a record moved aside: the helper's readers take only
// names ending in .json.
const asideSuffix = ".aside"

// CanRestore reports whether session id ended with a restart and can be
// restored. It is the one answer for whoever decides to keep what the
// session followed.
func (s *Service) CanRestore(ctx context.Context, id string) (bool, error) {
	if s.Manifest == nil {
		return false, nil
	}
	_, err := s.restorableEntry(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// WhileEnded runs fn under the service lock, which a restore holds from
// raising the count of starts until tmux made the new one, unless the
// record counts a start of id after upTo: then what is named by the id
// belongs to that one and fn does not run. restorable is CanRestore's
// answer, true when it cannot tell. Without a lock file fn runs as it is.
func (s *Service) WhileEnded(ctx context.Context, id string, upTo int, fn func(restorable bool)) error {
	run := func() error {
		if s.Manifest != nil {
			entries, err := s.Manifest.All()
			if err != nil {
				return err
			}
			for _, e := range entries {
				if e.ID == id && e.Run > upTo {
					return nil
				}
			}
		}
		can, err := s.CanRestore(ctx, id)
		fn(can || err != nil)
		return nil
	}
	if s.LockFile == "" {
		return run()
	}
	return withLock(ctx, s.LockFile, run)
}

// followRecords lists session id's records, or its aside ones; nil when
// the id is not a plain name.
func (s *Service) followRecords(id string, aside bool) []string {
	if s.Manifest == nil || id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return nil
	}
	base := filepath.Join(filepath.Dir(s.Manifest.Path), "run", "follow-"+id)
	suffix := ""
	if aside {
		suffix = asideSuffix
	}
	out, _ := filepath.Glob(base + ".*.json" + suffix)
	if _, err := os.Lstat(base + ".json" + suffix); err == nil {
		out = append(out, base+".json"+suffix)
	}
	return out
}

// moveFollowsAside moves the records aside for a fresh start.
func (s *Service) moveFollowsAside(id string) {
	for _, p := range s.followRecords(id, false) {
		_ = os.Rename(p, p+asideSuffix)
	}
}

// settleFollows ends a fresh start: started, the aside records are
// removed; not started, they are moved back.
func (s *Service) settleFollows(id string, started bool) {
	for _, p := range s.followRecords(id, true) {
		if started {
			_ = os.Remove(p)
		} else {
			_ = os.Rename(p, strings.TrimSuffix(p, asideSuffix))
		}
	}
}

// recoverFollows settles aside records an interrupted restore left: one
// whose record was written since is stale, the others go back.
func (s *Service) recoverFollows(id string) {
	for _, p := range s.followRecords(id, true) {
		if _, err := os.Lstat(strings.TrimSuffix(p, asideSuffix)); err == nil {
			_ = os.Remove(p)
		} else {
			_ = os.Rename(p, strings.TrimSuffix(p, asideSuffix))
		}
	}
}

// forgetFollows removes every record of a session that is gone for good.
func (s *Service) forgetFollows(id string) {
	for _, p := range append(s.followRecords(id, false), s.followRecords(id, true)...) {
		_ = os.Remove(p)
	}
}
