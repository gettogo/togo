package preview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
)

// A sandbox has one fixed layout, derived from its folder name alone:
//
//	<root>                 /tmp/tgp-<name>, made by up itself
//	<root>/home            HOME of the helper and its agents
//	<root>/togo            TOGO_HOME, with run/ holding the socket,
//	                       pidfile and store lock
//	<root>/bin             the staged stand-in binaries
//	<root>/tmp             TMPDIR of the helper
//	<root>/marker.json     the marker, written before anything starts
//	<root>/launch.json     the helper's pid and start time (launch.go)
//	<root>/launch.off      a teardown called the launch off
//	<root>/tmux-<uid>/<label>  the private tmux server's socket
//
// Down, the sweep and every failure path check the whole layout before
// they read a pid or open a lock: each part must be a real folder or
// file of this user and no link, and the marker must name exactly the
// derived values.

// markerVersion is the layout this code writes and accepts.
const markerVersion = 2

// markerFile is the sandbox's contract on disk. Only Launcher and Started
// are not derived from the folder; everything else must equal layoutOf.
type markerFile struct {
	Version  int
	Launcher int
	Label    string
	Home     string
	TogoHome string
	Bin      string
	Root     string
	Socket   string
	Started  time.Time
}

// layoutOf derives every path of a sandbox from its folder.
func layoutOf(root string) markerFile {
	togo := filepath.Join(root, "togo")
	return markerFile{Version: markerVersion, Label: labelFor(root),
		Home: filepath.Join(root, "home"), TogoHome: togo, Bin: filepath.Join(root, "bin"),
		Root: root, Socket: filepath.Join(togo, "run", "togo.sock")}
}

func (m *markerFile) run() string        { return filepath.Join(m.TogoHome, "run") }
func (m *markerFile) markerPath() string { return filepath.Join(m.Root, "marker.json") }
func (m *markerFile) tmpDir() string     { return filepath.Join(m.Root, "tmp") }
func (m *markerFile) tmuxDir() string {
	return filepath.Join(m.Root, "tmux-"+strconv.Itoa(os.Getuid()))
}
func (m *markerFile) tmuxSocket() string { return filepath.Join(m.tmuxDir(), m.Label) }
func (m *markerFile) pidPath() string    { return daemon.PIDPath(m.TogoHome) }
func (m *markerFile) lockPath() string   { return daemon.LockPath(m.TogoHome) }

// sandboxName is what a sandbox folder may be called: the prefix and a
// plain name, which doubles as the tmux label.
var sandboxName = regexp.MustCompile(`^tgp-[A-Za-z0-9._-]{1,40}$`)

// canonRoot names a sandbox folder by its real path without resolving
// the folder itself: only the parent may be a link (/tmp on the Mac),
// and it must be the system's real /tmp.
func canonRoot(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	base := filepath.Base(abs)
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if parent != tmpRoot() || !sandboxName.MatchString(base) {
		return "", fmt.Errorf("%s: not a preview sandbox (a folder named %s<name> directly in %s)", path, sandboxPrefix, tmpRoot())
	}
	return filepath.Join(parent, base), nil
}

// kind is what a layout part must be.
type kind int

const (
	isDir kind = iota
	isFile
	isSocket
)

// ownPart checks one part of the layout without following a link: it
// must be of the given kind and belong to this user. A part that may be
// missing is fine when it is.
func ownPart(path string, want kind, mayMiss bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && mayMiss {
		return nil
	}
	if err != nil {
		return err
	}
	mode := info.Mode()
	ok := false
	switch want {
	case isDir:
		ok = mode.IsDir()
	case isFile:
		ok = mode.IsRegular()
	case isSocket:
		ok = mode&os.ModeSocket != 0
	}
	if mode&os.ModeSymlink != 0 || !ok {
		return fmt.Errorf("%s: not the plain %s the layout has", path, [...]string{"folder", "file", "socket"}[want])
	}
	if st, _ := info.Sys().(*syscall.Stat_t); st == nil || st.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("%s: not owned by this user", path)
	}
	return nil
}

// checkLayout proves a folder is a preview sandbox of this user, part
// by part, and returns its marker. Nothing is read through a link and
// no pid or lock is touched before this passes.
func checkLayout(path string) (*markerFile, error) {
	root, err := canonRoot(path)
	if err != nil {
		return nil, err
	}
	want := layoutOf(root)
	parts := []struct {
		path    string
		kind    kind
		mayMiss bool
	}{
		{root, isDir, false},
		{want.Home, isDir, false},
		{want.TogoHome, isDir, false},
		{want.run(), isDir, false},
		{want.Bin, isDir, false},
		{want.markerPath(), isFile, false},
		{want.tmpDir(), isDir, true},
		{want.Socket, isSocket, true},
		{want.pidPath(), isFile, true},
		{want.lockPath(), isFile, true},
		{want.tmuxDir(), isDir, true},
		{want.tmuxSocket(), isSocket, true},
		{want.launchPath(), isFile, true},
		{want.offPath(), isFile, true},
	}
	for _, p := range parts {
		if err := ownPart(p.path, p.kind, p.mayMiss); err != nil {
			return nil, fmt.Errorf("%s is not a preview sandbox: %w", root, err)
		}
	}
	raw, err := readOwnFile(want.markerPath())
	if err != nil {
		return nil, fmt.Errorf("%s is not a preview sandbox: %w", root, err)
	}
	var m markerFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: unreadable marker: %w", root, err)
	}
	got := m
	got.Launcher, got.Started = 0, time.Time{}
	if got != want {
		return nil, fmt.Errorf("%s: its marker names other paths than its own layout", root)
	}
	return &m, nil
}

// readOwnFile reads a small regular file of this user without following
// a link at it.
func readOwnFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st, _ := info.Sys().(*syscall.Stat_t); !info.Mode().IsRegular() || st == nil || st.Uid != uint32(os.Getuid()) {
		return nil, fmt.Errorf("%s: not a plain file of this user", path)
	}
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

// writeMarker records the contract, complete and synced, before anything
// is started: from then on down can take the sandbox apart from the
// folder alone, whenever the launcher dies.
func writeMarker(m markerFile) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := m.markerPath() + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.markerPath()); err != nil {
		return err
	}
	dir, err := os.Open(m.Root)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// currentDaemonPid reads the pid the sandbox's daemon wrote last; the
// caller has checked the layout. It is evidence only while some process
// holds the lock: a killed helper leaves its pidfile behind.
func currentDaemonPid(m *markerFile) int {
	raw, err := readOwnFile(m.pidPath())
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return 0
	}
	return pid
}

// holdsLock reports whether some process still holds the daemon's
// store lock. A missing lock file means no daemon ever took it; a lock
// that cannot be opened counts as held, so nothing is removed on a
// guess.
func holdsLock(m *markerFile) bool {
	f, err := os.OpenFile(m.lockPath(), os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	defer f.Close()
	if err := unixFlockNB(f.Fd()); err != nil {
		return true
	}
	_ = unixFlockUnlock(f.Fd())
	return false
}
