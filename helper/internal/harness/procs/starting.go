package procs

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// starting reports whether a process with this parent and command name is a
// program this process is starting. Until it runs, it is a copy of this
// process under its name, with every file this process has open.
func starting(parent int, command string) bool {
	if parent != os.Getpid() || command == "" {
		return false
	}
	// The system may cut a command's name short.
	return strings.HasPrefix(filepath.Base(os.Args[0]), command)
}

// inherited reports whether a process seen with a file has it only from
// this process, which started it: it does not run its own program yet, or
// has let go of the file since, as it does when it begins to. What any
// other process held it held, whatever it does next.
func inherited(parent int, command string, open func() bool) bool {
	return starting(parent, command) || parent == os.Getpid() && !open()
}

// statOf reads the parent and command name of a process from /proc; zero
// when it is gone.
func statOf(pid int) (parent int, command string) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, ""
	}
	return parseStat(string(b))
}

// parseStat reads "pid (command) state parent ...". The command may hold
// spaces and parentheses.
func parseStat(s string) (parent int, command string) {
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return 0, ""
	}
	if f := strings.Fields(s[end+1:]); len(f) > 1 {
		parent, _ = strconv.Atoi(f[1])
	}
	return parent, s[open+1 : end]
}
