package terminal

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// Starts is the start kept for each agent process.
type Starts struct {
	mu   sync.Mutex
	path string
	read bool
	by   map[string]kept
}

type kept struct {
	Birth   string    `json:"birth"`
	Started time.Time `json:"started"`
}

// NewStarts keeps the starts in the file at path; "" keeps them for this
// process only.
func NewStarts(path string) *Starts { return &Starts{path: path, by: map[string]kept{}} }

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
	k, ok := s.by[key]
	if ok && k.Birth == inc.Birth {
		inc.Started = k.Started
		return inc
	}
	if ok && !inc.Started.After(k.Started) {
		inc.Started = k.Started.Add(time.Nanosecond)
	}
	s.by[key] = kept{Birth: inc.Birth, Started: inc.Started}
	s.save()
	return inc
}

// Forget drops what is kept for pids no longer running as kept.
func (s *Starts) Forget(running func(pid int, birth string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	n := len(s.by)
	for key, k := range s.by {
		if pid, err := strconv.Atoi(key); err != nil || !running(pid, k.Birth) {
			delete(s.by, key)
		}
	}
	if len(s.by) != n {
		s.save()
	}
}

func (s *Starts) load() {
	if s.read || s.path == "" {
		return
	}
	s.read = true
	if b, err := os.ReadFile(s.path); err == nil {
		var by map[string]kept
		if json.Unmarshal(b, &by) == nil {
			for key, k := range by {
				if _, taken := s.by[key]; !taken {
					s.by[key] = k
				}
			}
		}
	}
}

// save replaces the file whole. A failure costs only a start read again
// after a restart, which is the same unless the clock was set meanwhile.
func (s *Starts) save() {
	if s.path == "" {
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
