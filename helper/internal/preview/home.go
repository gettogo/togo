// Package preview brings up and down a private Togo helper for a demo:
// up starts a built togo daemon with the workspace switched on against
// its own home folder, tmux label, socket and disposable projects, seats
// stand-in agent sessions that show realistic work, and prints the one
// JSON line a client needs to dial in; down takes exactly what the
// sandbox's marker file names apart again and works even after the
// launcher was killed.
//
// Visibility, discovered by reading the source: a pane becomes a
// workspace conversation only when the daemon itself created it - a
// managed session is a tmux session on the daemon's label named
// s_<10 base32> carrying a valid @togo_bib option (session/service.go
// listManaged), so jobs are seated through the daemon's own
// session.create RPC. With the workspace on, serveAll serves every
// managed session whether or not an app opened it, and the pi feed is
// file-followed: with no process evidence its watcher takes the newest
// journal file written after the session began, so journals are seeded
// after session.create, into the HOME the daemon's tmux server passes
// down to panes.
package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Options is what a preview run needs from its caller.
type Options struct {
	// TogoBin is the built helper the preview runs; required.
	TogoBin string
	// PiBin is a stand-in agent answering to `pi --version` with a
	// version the pi adapter accepts; required.
	PiBin string
	// Root is where the sandbox lives; default a fresh /tmp folder,
	// short enough that <home>/run/togo.sock stays inside the
	// 103-byte socket path limit.
	Root string
	// Label overrides the private tmux label; it always keeps the
	// togo-test- prefix so the shared stale-server sweep understands it.
	Label string
	// StandinBin is the journal stand-in linked as omp and opencode;
	// without it only pi jobs can be seated.
	StandinBin string
	// Jobs overrides the twenty-job plan (tests seat one).
	Jobs []Job
	// NoSweep leaves older crashed previews alone (for tests).
	NoSweep bool
	// Log receives progress lines; nil is silent.
	Log func(string, ...any)
}

// Job is one stand-in session in the seeding plan.
type Job struct {
	Agent   string
	Project string
	// Turns is how many worked turns the seeded journal carries.
	Turns int
	// Special makes this job one of the demo's named states; "" seats
	// an ordinary finished conversation.
	Special string
}

// Preview is a running preview: the sandbox it owns, its live daemon
// connection and the job list its conversations must show.
type Preview struct {
	root     string
	home     string // the HOME panes and agents live under
	togoHome string // TOGO_HOME: the daemon's own state folder
	bin      string // staged binaries (the pi stand-in lives here)
	label    string // the private tmux label
	socket   string // the daemon's control socket
	pid      int    // the daemon's process id
	marker   string // where the contract file lives
	conn     *client
	jobs     []Job
	created  []string  // session ids the daemon made for the jobs
	started  time.Time // when Up began, before any slow step
	log      func(string, ...any)
}

// stageBin copies a binary into the sandbox under a fixed name; the
// daemon's pane PATH then resolves agent names to the staged stand-ins.
func stageBin(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o755)
}

// Contract is what a client needs to reach the preview, and what up
// prints as its ready line.
type Contract struct {
	Sandbox   string            `json:"sandbox"`
	TogoHome  string            `json:"togo_home"`
	Label     string            `json:"tmux_label"`
	Socket    string            `json:"daemon_socket"`
	Workspace bool              `json:"workspace"`
	Jobs      []Job             `json:"jobs"`
	Env       map[string]string `json:"env"`
}

// Root is the sandbox folder Down takes apart.
func (p *Preview) Root() string { return p.root }

// markerFile is the sandbox's contract on disk: down and the sweep read
// it to find exactly what to stop, and nothing else.
type markerFile struct {
	Version  int
	PID      int
	Launcher int
	Label    string
	Home     string
	TogoHome string
	Root     string
	Socket   string
	Started  time.Time
}

// homeDir is the HOME folder the marker recorded.
func (m *markerFile) homeDir() string { return m.Home }

// underRoot reports whether p sits inside the sandbox folder, which is
// everything the preview may lawfully touch.
func (m *markerFile) underRoot(p string) bool {
	return p == m.Root || strings.HasPrefix(p, m.Root+string(os.PathSeparator))
}

// labelFor keeps the tmux label as short as the sandbox folder itself,
// because the label is the socket file name under TMUX_TMPDIR and that
// path shares the 103-byte budget macOS gives every Unix socket.
func labelFor(root string) string {
	base := filepath.Base(root)
	if strings.HasPrefix(base, sandboxPrefix) {
		return base
	}
	return sandboxPrefix + base
}

// sandboxPrefix starts both sandbox folder names and labels.
const sandboxPrefix = "tgp-"

// layout fixes every folder inside the sandbox and refuses the sandbox
// before anything starts if either Unix socket path - the daemon's or
// tmux's own - would not fit in the 103 bytes macOS allows.
func (p *Preview) layout(root string) error {
	p.root = root
	p.home = filepath.Join(root, "home")
	p.togoHome = filepath.Join(root, "togo")
	p.bin = filepath.Join(root, "bin")
	p.marker = filepath.Join(root, "marker.json")
	p.socket = filepath.Join(p.togoHome, "run", "togo.sock")
	p.label = labelFor(filepath.Base(root))
	tmuxSocket := filepath.Join(root, fmt.Sprintf("tmux-%d", os.Getuid()), p.label)
	for _, path := range []string{p.socket, tmuxSocket} {
		if len(path) > maxSocketPath {
			return fmt.Errorf("%s: socket path is %d bytes but macOS Unix sockets allow %d; run the preview with --root under a shorter folder", path, len(path), maxSocketPath)
		}
	}
	return nil
}

// maxSocketPath is the byte budget macOS gives a Unix socket path.
const maxSocketPath = 103

// writeMarker records the contract; down reads it back, so every stop
// after a kill is driven by this file and by nothing a live process
// remembers.
func (p *Preview) writeMarker() error {
	m := markerFile{Version: 1, PID: p.pid, Launcher: os.Getpid(),
		Label: labelFor(filepath.Base(p.root)), Home: p.home,
		TogoHome: p.togoHome, Root: p.root, Socket: p.socket, Started: p.started}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := p.marker + ".new"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.marker)
}

// readMarker loads a sandbox's contract and refuses a marker whose label
// is not the preview family: a stop is only ever allowed on a sandbox
// this tool recognises as its own.
func readMarker(root string) (*markerFile, error) {
	// /tmp is a symlink to /private/tmp on the Mac, and the sweep walks
	// one name while the marker records the other: resolve before
	// comparing, or every sandbox looks foreign.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	raw, err := os.ReadFile(filepath.Join(root, "marker.json"))
	if err != nil {
		return nil, fmt.Errorf("%s: not a preview sandbox: %w", root, err)
	}
	var m markerFile
	if err := json.Unmarshal(raw, &m); err != nil || m.Version != 1 ||
		!previewLabel(m.Label) || filepath.Clean(m.Root) != filepath.Clean(root) {
		return nil, fmt.Errorf("%s: unreadable or foreign marker", root)
	}
	m.Root = filepath.Clean(m.Root)
	// Everything a stop may touch must live inside the sandbox the
	// marker sits in, and the label must be the one this folder names:
	// a marker that points its daemon home or tmux label at someone
	// else's folders is refused, not obeyed.
	if m.Label != labelFor(filepath.Base(m.Root)) ||
		!m.underRoot(m.Home) || !m.underRoot(m.TogoHome) || !m.underRoot(m.Socket) {
		return nil, fmt.Errorf("%s: marker points outside its sandbox", m.Root)
	}
	return &m, nil
}

func previewLabel(label string) bool {
	return strings.HasPrefix(label, sandboxPrefix) && len(label) > len(sandboxPrefix)
}

// logf writes through the caller's sink, or not at all.
func logf(fn func(string, ...any), format string, args ...any) {
	if fn != nil {
		fn(format, args...)
	}
}

var _ = context.Background
