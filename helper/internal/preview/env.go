package preview

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// systemPath is where sh and the system tools live on the Mac and on
// Linux.
var systemPath = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// passed are the only variables taken from the caller, when set: the
// language and the terminal type, and who the user is.
var passed = []string{"LANG", "LC_ALL", "TERM", "USER", "LOGNAME"}

// helperEnv is the whole environment of the preview's helper, and so of
// its tmux server and agents: built from nothing, not the caller's with
// exceptions, so a caller's agent settings (PI_CODING_AGENT_DIR and the
// like), API keys or tmux session never reach the stand-ins. PATH is
// the staged binaries first, then the folder tmux was found in at start,
// then the system folders.
func helperEnv(m *markerFile, tmuxBin string) map[string]string {
	env := map[string]string{
		"HOME":                m.Home,
		"TOGO_HOME":           m.TogoHome,
		"TOGO_TMUX_LABEL":     m.Label,
		"TOGO_WORKSPACE":      "1",
		"TOGO_TEST_AWAKE_OFF": "1",
		"TMUX_TMPDIR":         m.Root,
		"SHELL":               "/bin/sh",
		"PATH":                strings.Join(pathOf(m.Bin, filepath.Dir(tmuxBin)), string(os.PathListSeparator)),
	}
	// TMPDIR inside the sandbox, when a tmux socket under it would
	// still fit the socket path budget.
	tmp := m.tmpDir()
	if len(filepath.Join(tmp, "tmux-0000000000", m.Label)) <= maxSocketPath {
		env["TMPDIR"] = tmp + string(os.PathSeparator)
	}
	for _, k := range passed {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		}
	}
	return env
}

// pathOf lists the folders once each, in order.
func pathOf(dirs ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range append(dirs, systemPath...) {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// envList is env as KEY=value lines, sorted.
func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// findTmux is the tmux the caller's PATH names; the preview cannot run
// without one.
func findTmux() (string, error) {
	bin, err := exec.LookPath("tmux")
	if err != nil {
		return "", fmt.Errorf("tmux is not in PATH: the preview's agents run in a private tmux server")
	}
	return filepath.Abs(bin)
}

// toolEnv is the environment for the tmux and ps calls up and down make
// themselves: the caller's PATH, pinned to the sandbox's tmux folder,
// with no TMUX of the caller's own session.
func toolEnv(m *markerFile) []string {
	env := []string{"TMUX_TMPDIR=" + m.Root, "HOME=" + m.Home, "LC_ALL=C"}
	if p, ok := os.LookupEnv("PATH"); ok {
		env = append(env, "PATH="+p)
	}
	return env
}
