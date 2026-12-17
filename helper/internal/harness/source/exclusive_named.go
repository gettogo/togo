package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/gettogo/togo/helper/internal/harness"
)

// followNamed follows the one file an adapter named outright, because the
// agent itself says which file the session uses (omp's terminal record):
// no guessing among the folder's files. A file not written yet is waited
// for.
func followNamed(ctx context.Context, name, pattern, header string, env harness.Env, emit func(harness.Record)) error {
	p, err := Confine(pattern, env)
	if err != nil {
		return err
	}
	saveFollow(env, p)
	// The agent's word is evidence: a session that only guessed this file
	// lets go of it, and no other takes it by its times.
	claimSure(env.SessionID, p)
	defer releaseClaim(env.SessionID, p)
	// The session looks at the folder: no neighbour there is alone.
	dir := presenceKey(filepath.Dir(p))
	arrive(dir, env.SessionID)
	defer leave(dir, env.SessionID)
	t := &tail{path: p, name: name, header: header, replay: true}
	return pollWatch(ctx, pacedTargets(func() []string { return fileTargets(p) }, tuningOf(ctx).glob, tuningOf(ctx).scanned, nil), func(bool) error {
		if err := t.poll(emit); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}
