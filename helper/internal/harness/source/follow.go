package source

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// VarTogoHome is the helper's own folder (~/.togo); a session's followed
// file is remembered under its run folder.
const VarTogoHome = "togo_home"

// VarTTY is the terminal device of the session's pane (/dev/ttys011), when
// the helper knows it.
const VarTTY = "tty"

// VarPaneStarted is when the process in the session's pane started (RFC
// 3339). Restarting the agent respawns the pane, often on a device another
// terminal used: a file named after the device that is older than this is
// a previous occupant's.
const VarPaneStarted = "pane_started"

// VarPaneCommand is the command the session's pane was started or last
// respawned with, as tmux prints it: the agent's arguments are in it.
const VarPaneCommand = "pane_command"

// VarPanePID is the process tmux started in the session's pane.
const VarPanePID = "pane_pid"

// VarPanePath is the folder the session's pane is in now (tmux's
// pane_current_path). An agent can move itself away from the folder the
// session was made in: omp started in the home folder works from the
// temp folder.
const VarPanePath = "pane_path"

// followFile is where a session's followed file is remembered, "" when the
// environment has no folder or the id is not a plain name.
func followFile(env harness.Env) string {
	home, id := env.Vars[VarTogoHome], env.SessionID
	if home == "" || id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return ""
	}
	return filepath.Join(home, "run", "follow-"+id+".json")
}

// saveFollow remembers the file a session follows, on evidence or by
// exclusion, so that after a helper restart it goes back to it: proven, as
// a record of an earlier helper, which holds only the path, is not. An
// empty path forgets it. Best effort.
func saveFollow(env harness.Env, path string) {
	p := followFile(env)
	if p == "" {
		return
	}
	b, _ := json.Marshal(struct {
		Path   string `json:"path"`
		Proven bool   `json:"proven,omitempty"`
	}{path, path != ""})
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// FollowedFile returns the path a file watcher remembered, if any. The
// caller must still confine it to the session's allowed paths.
func FollowedFile(env harness.Env) string {
	path, _ := followed(env)
	return path
}

// followed is FollowedFile with what the record says of it: proven, or
// only a path, as an earlier helper wrote it (see rule).
func followed(env harness.Env) (string, recordKind) {
	p := followFile(env)
	if p == "" {
		return "", noRecord
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", noRecord
	}
	var v struct {
		Path   string `json:"path"`
		Proven bool   `json:"proven"`
	}
	if json.Unmarshal(b, &v) != nil {
		_ = os.Remove(p) // torn or not ours: forgotten
		return "", noRecord
	}
	switch {
	case v.Path == "":
		return "", noRecord
	case v.Proven:
		return v.Path, proven
	}
	return v.Path, pathOnly
}

// SaveFollowed remembers, under the name of the thing followed, which
// conversation a session's mapper follows (a database row, not a file), so
// a helper restart goes back to it: run/follow-<session>.<name>.json, 0600.
// An empty value forgets it. Best effort.
func SaveFollowed(env harness.Env, name, value string) {
	p := followFile(env)
	if p == "" || name == "" || name != filepath.Base(name) {
		return
	}
	p = strings.TrimSuffix(p, ".json") + "." + name + ".json"
	if value == "" {
		_ = os.Remove(p)
		return
	}
	b, _ := json.Marshal(struct {
		ID string `json:"id"`
	}{value})
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// maxFollowFile is the most a followed file may hold: what the helper
// writes is far smaller.
const maxFollowFile = 1 << 20

var errTooBig = errors.New("followed file too big")

// readBounded reads a followed file, refusing one over maxFollowFile.
func readBounded(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFollowFile+1))
	if err == nil && len(b) > maxFollowFile {
		err = errTooBig
	}
	return b, err
}

// LoadFollowed returns what SaveFollowed remembered, "" when nothing.
func LoadFollowed(env harness.Env, name string) string {
	p := followFile(env)
	if p == "" || name == "" || name != filepath.Base(name) {
		return ""
	}
	p = strings.TrimSuffix(p, ".json") + "." + name + ".json"
	b, err := readBounded(p)
	if err != nil {
		if errors.Is(err, errTooBig) {
			_ = os.Remove(p) // not ours: forgotten
		}
		return ""
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &v) != nil {
		_ = os.Remove(p) // torn or not ours: forgotten
		return ""
	}
	return v.ID
}

// FollowSessions lists the sessions that have something remembered under
// togoHome's run folder, with when it was last written.
func FollowSessions(togoHome string) map[string]time.Time {
	ents, err := os.ReadDir(filepath.Join(togoHome, "run"))
	if togoHome == "" || err != nil {
		return nil
	}
	out := map[string]time.Time{}
	for _, e := range ents {
		rest, ok := strings.CutPrefix(e.Name(), "follow-")
		if !ok || !strings.HasSuffix(rest, ".json") {
			continue
		}
		id, _, _ := strings.Cut(strings.TrimSuffix(rest, ".json"), ".")
		info, err := e.Info()
		if id == "" || err != nil {
			continue
		}
		if t := info.ModTime(); t.After(out[id]) {
			out[id] = t
		}
	}
	return out
}

// RemoveFollows forgets everything a removed session followed.
func RemoveFollows(togoHome, id string) {
	follows.cancel(id)
	follows.io.Lock()
	defer follows.io.Unlock()
	p := followFile(harness.Env{SessionID: id, Vars: map[string]string{VarTogoHome: togoHome}})
	if p == "" {
		return
	}
	_ = os.Remove(p)
	more, _ := filepath.Glob(strings.TrimSuffix(p, ".json") + ".*.json")
	for _, m := range more {
		_ = os.Remove(m)
	}
}

// nameStamp matches the creation time in the file names of OMP and Pi:
// 2026-11-12T15-57-52-145Z_<id>.jsonl.
var nameStamp = regexp.MustCompile(`^(\d{4}-\d\d-\d\d)T(\d\d)-(\d\d)-(\d\d)-(\d{3})Z_`)

// birth is when a file was created: the stamp in its name when it has one,
// else the file system's birth time where it keeps one (statx on Linux).
// Zero when unknown.
func birth(path string, st os.FileInfo) time.Time {
	if m := nameStamp.FindStringSubmatch(filepath.Base(path)); m != nil {
		if t, err := time.Parse("2006-01-02T15:04:05.000Z", m[1]+"T"+m[2]+":"+m[3]+":"+m[4]+"."+m[5]+"Z"); err == nil {
			return t
		}
	}
	return pathBirth(path, st)
}
