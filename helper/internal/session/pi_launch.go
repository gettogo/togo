package session

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

type piLaunches struct {
	enabled atomic.Bool
	files   sync.Map
}

// EnablePiLaunchFiles opts the workspace daemon into naming the initial
// transcript of a new Pi. Never persist this choice in the restore command.
func (s *Service) EnablePiLaunchFiles() { s.pi.enabled.Store(true) }

// PiLaunchFile is only a candidate for the first file. After /new at the
// desk it says nothing about what the same process is editing now.
func (s *Service) PiLaunchFile(id string) string {
	v, _ := s.pi.files.Load(id)
	path, _ := v.(string)
	return path
}

func (s *Service) newPiFile(agent, dir string, run Launch) (Launch, string) {
	if agent != "pi" || !s.pi.enabled.Load() || !filepath.IsAbs(s.Home) ||
		os.Getenv("PI_CODING_AGENT_DIR") != "" || os.Getenv("PI_CODING_AGENT_SESSION_DIR") != "" {
		return run, ""
	}
	// Only options we know leave the initial session choice to Pi.
	for args := run.Args; len(args) > 0; args = args[2:] {
		if len(args) < 2 || (args[0] != "--model" && args[0] != "--thinking" && args[0] != "--provider") || strings.HasPrefix(args[1], "-") {
			return run, ""
		}
	}
	cwd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return run, ""
	}
	// Match Pi's getDefaultSessionDir so --continue still finds the file.
	folder := "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimPrefix(cwd, "/")) + "--"
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	name := fmt.Sprintf("%s_%x-%x-%x-%x-%x.jsonl", strings.Replace(s.now().UTC().Format("2006-01-02T15-04-05.000Z"), ".", "-", 1), id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	path := filepath.Join(s.Home, ".pi", "agent", "sessions", folder, name)
	args := append(slices.Clone(run.Args), "--session", path)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) || validateArgs(args) != nil {
		return run, ""
	}
	run.Args = args
	return run, path
}
