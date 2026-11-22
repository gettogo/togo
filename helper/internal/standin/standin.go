package standin

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Run is the program: name is the agent it runs as (argv[0]'s base name),
// args its arguments. The helper calls an agent for its version and for
// lists of models, settings and jobs, then runs it in a pane, so those are
// answered, with empty lists, before the terminal is taken.
func Run(ctx context.Context, name string, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	switch strings.TrimSuffix(filepath.Base(name), ".exe") {
	case "omp":
		return runOMP(ctx, args, stdin, stdout, stderr)
	}
	fmt.Fprintf(stderr, "togo-standin: no stand-in for an agent called %q; link it as omp\n", filepath.Base(name))
	return 2
}

// Agents are the names the stand-in can run as.
var Agents = []string{"omp"}

func runOMP(ctx context.Context, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	if slices.Contains(args, "--version") || slices.Contains(args, "-v") {
		fmt.Fprintln(stdout, "omp/"+OMPVersion)
		return 0
	}
	if len(args) > 0 {
		switch args[0] {
		case "models":
			fmt.Fprintln(stdout, `{"models":[]}`)
			return 0
		case "config":
			fmt.Fprintln(stdout, `{}`)
			return 0
		case "ps":
			fmt.Fprintln(stdout, `{"reports":[]}`)
			return 0
		}
	}
	if slices.Contains(args, "--mode") {
		fmt.Fprintln(stderr, "togo-standin: omp --mode is not implemented")
		return 1
	}
	home, cwd := os.Getenv("HOME"), ""
	cwd, err := os.Getwd()
	if err != nil || home == "" {
		fmt.Fprintln(stderr, "togo-standin: HOME and a working directory are required")
		return 1
	}
	tty, restore, err := takeTerminal(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "togo-standin: omp needs a terminal:", err)
		return 1
	}
	defer restore()
	a := &OMP{Home: home, Cwd: cwd, TTY: tty, In: stdin, Out: stdout, Size: func() (int, int) { return windowSize(stdin) }}
	a.Run(ctx)
	return 0
}
