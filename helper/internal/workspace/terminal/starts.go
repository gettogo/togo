package terminal

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"
)

// On Linux the wall start of a process is worked out from the clock at
// each read, and moves when the clock is set. The generation, the owner of
// queued text and the marks of sends are all made from the start, and
// must not move while the process runs. Starts keeps, for each pid, the
// start first read for the process with that birth, and gives it back for
// as long as the birth is the same: across a restart and an update of the
// helper too, as it is kept in a file. The first read after an update is
// what the earlier helper read unless the clock was set in between.
//
// An entry outlives its process, through any number of restarts: the pid
// may be given to another process whose wall start reads the same, and
// only the entry of the first one tells that its start must be another.

// maxStarts bounds the file far above the agents a machine runs. Past it
// the entry with the oldest start goes first, of those not looked up in
// this process: a running agent is looked up at every tick, and a pid
// given again much later does not read the same start as one that long
// gone. A variable for tests.
var maxStarts = 4096

// Starts is the start kept for each agent process.
type Starts struct {
	mu   sync.Mutex
	path string
	read bool
	by   map[string]kept
	seen map[string]bool
}

type kept struct {
	Birth   string    `json:"birth"`
	Started time.Time `json:"started"`
}

// NewStarts keeps the starts in the file at path; "" keeps them for this
// process only.
func NewStarts(path string) *Starts {
	return &Starts{path: path, by: map[string]kept{}, seen: map[string]bool{}}
}

// Of is inc with the start kept for its process. A process with another
// birth than the one kept for its pid is another process: it gets its own
// start, never the same one, so its generation is a new one even when the
// clock reads the same.
func (s *Starts) Of(inc Incarnation) Incarnation {
	if inc.Birth == "" || inc.PID <= 0 || inc.Started.IsZero() {
		return inc
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	key := strconv.Itoa(inc.PID)
	s.seen[key] = true
	k, ok := s.by[key]
	if ok && k.Birth == inc.Birth {
		inc.Started = k.Started
		return inc
	}
	if ok && !inc.Started.After(k.Started) {
		inc.Started = k.Started.Add(time.Nanosecond)
	}
	s.by[key] = kept{Birth: inc.Birth, Started: inc.Started}
	s.trim()
	s.save()
	return inc
}

// trim drops the entries past maxStarts, oldest start first, sparing
// those looked up in this process while others are left.
func (s *Starts) trim() {
	if len(s.by) <= maxStarts {
		return
	}
	keys := make([]string, 0, len(s.by))
	for key := range s.by {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int {
		if s.seen[a] != s.seen[b] {
			if s.seen[a] {
				return 1
			}
			return -1
		}
		return s.by[a].Started.Compare(s.by[b].Started)
	})
	for _, key := range keys[:len(keys)-maxStarts] {
		delete(s.by, key)
	}
}

// load reads the file once. One that cannot be read now is read again at
// the next look, and nothing is written over it meanwhile; one that is
// not whole is replaced.
func (s *Starts) load() {
	if s.read || s.path == "" {
		return
	}
	b, err := os.ReadFile(s.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	s.read = true
	var by map[string]kept
	if err == nil && json.Unmarshal(b, &by) == nil {
		for key, k := range by {
			if _, taken := s.by[key]; !taken {
				s.by[key] = k
			}
		}
	}
}

// save replaces the file whole, so a crash leaves the old one or the new
// one. A write that fails leaves the old file: an entry made since is kept
// in this process only.
func (s *Starts) save() {
	if s.path == "" || !s.read {
		return
	}
	b, err := json.Marshal(s.by)
	if err != nil || os.MkdirAll(filepath.Dir(s.path), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), filepath.Base(s.path)+".*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), s.path) != nil {
		os.Remove(tmp.Name())
	}
}
