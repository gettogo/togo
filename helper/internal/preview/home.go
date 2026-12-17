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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Options is what a preview run needs from its caller.
type Options struct {
	// TogoBin is the built helper the preview runs; required.
	TogoBin string
	// PreviewBin is togo-preview itself, which starts the helper through
	// its launch step; required.
	PreviewBin string
	// PiBin is a stand-in agent answering to `pi --version` with a
	// version the pi adapter accepts; required.
	PiBin string
	// Root is the sandbox folder to make: a new name directly in /tmp
	// starting with tgp-, short enough for the socket path budget. Up
	// makes it itself and refuses one that exists. Default: a fresh one.
	Root string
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
	root      string
	home      string            // the HOME panes and agents live under
	togoHome  string            // TOGO_HOME: the daemon's own state folder
	bin       string            // staged binaries (the pi stand-in lives here)
	label     string            // the private tmux label
	socket    string            // the daemon's control socket
	m         markerFile        // the derived layout, as the marker records it
	made      os.FileInfo       // the sandbox folder as this run made it
	env       map[string]string // the helper's whole environment
	child     *os.Process       // the launch step this run started
	childDone chan struct{}     // closed once that child is reaped
	conn      *client
	jobs      []Job
	created   []string  // session ids the daemon made for the jobs
	started   time.Time // when Up began, before any slow step
	log       func(string, ...any)
}

// stageBin copies a binary into the sandbox under a fixed name; the
// daemon's pane PATH then resolves agent names to the staged stand-ins.
func stageBin(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o755)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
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

// labelFor is the tmux label of a sandbox: its folder name, which starts
// with the preview prefix. It stays as short as the folder because it is
// the socket file name under TMUX_TMPDIR, and that path shares the
// 103-byte budget macOS gives every Unix socket.
func labelFor(root string) string {
	base := filepath.Base(root)
	if strings.HasPrefix(base, sandboxPrefix) {
		return base
	}
	return sandboxPrefix + base
}

// sandboxPrefix starts both sandbox folder names and labels.
const sandboxPrefix = "tgp-"

// layout fixes every path inside the sandbox from its folder and refuses
// the sandbox before anything starts if either Unix socket path - the
// daemon's or tmux's own - would not fit in the 103 bytes macOS allows.
func (p *Preview) layout(root string) error {
	m := layoutOf(root)
	p.m = m
	p.root, p.home, p.togoHome, p.bin = m.Root, m.Home, m.TogoHome, m.Bin
	p.socket, p.label = m.Socket, m.Label
	for _, path := range []string{m.Socket, m.tmuxSocket()} {
		if len(path) > maxSocketPath {
			return fmt.Errorf("%s: socket path is %d bytes but macOS Unix sockets allow %d; run the preview with --root under a shorter folder", path, len(path), maxSocketPath)
		}
	}
	return nil
}

// maxSocketPath is the byte budget macOS gives a Unix socket path.
const maxSocketPath = 103

// logf writes through the caller's sink, or not at all.
func logf(fn func(string, ...any), format string, args ...any) {
	if fn != nil {
		fn(format, args...)
	}
}
