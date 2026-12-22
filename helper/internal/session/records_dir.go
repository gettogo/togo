package session

import (
	"context"
	"path/filepath"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/procs"
)

// settling is how long after its start a session's folder may still read as
// the tmux server's own. The creation time is in whole seconds.
const settling = 3 * time.Second

// serverFolder is the folder the tmux server runs in. A variable for tests.
var serverFolder = procs.WorkingDir

// RecordsDir is where to look for the records of the agent of sess, just
// seen for the first time, when its current folder does not say: the folder
// its pane was started in. It is "" when the current folder stands.
//
// Until a new pane's process enters its folder, tmux reads the folder as
// empty or as the server's own, and who learns of a session then would look
// in the wrong place for good. Any other folder is where the pane is.
//
// It is a hint for finding records and nothing else: what is done in a
// session is done in Cwd, and fails when that is not known.
func (s *Service) RecordsDir(ctx context.Context, sess Session) string {
	if !sess.Managed || sess.Cwd != "" && s.now().Sub(sess.CreatedAt) >= settling {
		return ""
	}
	dir, server, err := s.Tmux.StartFolder(ctx, sess.ID)
	if err != nil || dir == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real // as tmux gives the current one
	}
	if sess.Cwd == "" {
		return dir
	}
	if sess.Cwd == dir {
		return ""
	}
	if own, err := serverFolder(ctx, server); err != nil || own != sess.Cwd {
		return ""
	}
	return dir
}
