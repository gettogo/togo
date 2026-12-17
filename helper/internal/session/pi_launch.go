package session

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type piLaunches struct {
	files sync.Map
}

// PiLaunchFile is only a candidate for the first file. After /new at the
// desk it says nothing about what the same process is editing now.
func (s *Service) PiLaunchFile(id string) string {
	v, _ := s.pi.files.Load(id)
	path, _ := v.(string)
	return path
}

// piChoices are Pi's options (0.73.1, pi --help) that choose the session
// or start none that is kept: with any of them the person's choice
// stands.
var piChoices = map[string]bool{
	"--continue": true, "-c": true, "--resume": true, "-r": true, "--session": true, "--fork": true,
	"--session-dir": true, "--no-session": true, "--print": true, "-p": true, "--mode": true,
	"--export": true, "--list-models": true, "--help": true, "-h": true, "--version": true, "-v": true,
}

// piCommands are Pi's subcommands, which start no session.
var piCommands = map[string]bool{"install": true, "remove": true, "uninstall": true, "update": true, "list": true, "config": true}

// piDirsMoved reports whether Pi keeps its sessions somewhere else than
// ~/.pi/agent/sessions. The Pi adapter reads only that folder, so a file
// named elsewhere would not be followed: such a Pi is left to choose.
func piDirsMoved(run Launch) bool {
	for _, k := range []string{"PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"} {
		if os.Getenv(k) != "" || run.Env[k] != "" {
			return true
		}
	}
	return false
}

// newPiFile names the file a fresh Pi writes its conversation to, so the
// session follows it on its own word and never by elimination among the
// folder's files. Every fresh Pi Togo starts goes through here
// (prepareRun). The person's own choice of session is left as it is, and
// so is the stored command, which keeps the person's arguments only.
func (s *Service) newPiFile(agent, dir string, run Launch) (Launch, string) {
	if agent != "pi" || !filepath.IsAbs(s.Home) || piDirsMoved(run) {
		return run, ""
	}
	if !piOwnChoice(run.Args) {
		return run, ""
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

// knownPiFile is the conversation file the helper last followed for a Pi
// session (run/follow-<id>.json beside the manifest), when it followed it
// on evidence and it is one of Pi's own files that still exists; ""
// otherwise, as an earlier helper's record may be a guess.
func (s *Service) knownPiFile(e ManifestEntry) string {
	if e.Agent != "pi" || s.Manifest == nil || !filepath.IsAbs(s.Home) || piDirsMoved(Launch{}) {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(s.Manifest.Path), "run", "follow-"+e.ID+".json"))
	if err != nil || len(b) > 64<<10 {
		return ""
	}
	var v struct {
		Path   string `json:"path"`
		Proven bool   `json:"proven"`
	}
	if json.Unmarshal(b, &v) != nil || !v.Proven || !filepath.IsAbs(v.Path) || filepath.Ext(v.Path) != ".jsonl" {
		return ""
	}
	p, err := filepath.EvalSymlinks(filepath.Clean(v.Path))
	if err != nil {
		return ""
	}
	root := filepath.Join(s.Home, ".pi", "agent", "sessions")
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	if rel, err := filepath.Rel(root, p); err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return p
}

// piOwnChoice reports whether Pi's arguments leave the session to Pi:
// none chooses one, ends the options, or runs a subcommand.
func piOwnChoice(args []string) bool {
	for i, a := range args {
		name, _, _ := strings.Cut(a, "=")
		if piChoices[name] || a == "--" || (i == 0 && piCommands[a]) {
			return false
		}
	}
	return true
}

// forgetFollows removes what the helper remembers of the conversation a
// session followed (run/follow-<id>.json and run/follow-<id>.*.json beside
// the manifest), for a session started fresh under its old id.
func (s *Service) forgetFollows(id string) {
	if s.Manifest == nil || id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return
	}
	base := filepath.Join(filepath.Dir(s.Manifest.Path), "run", "follow-"+id)
	_ = os.Remove(base + ".json")
	more, _ := filepath.Glob(base + ".*.json")
	for _, m := range more {
		_ = os.Remove(m)
	}
}
