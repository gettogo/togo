package standin

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/standin/reported"
)

// Run is the program: name is the agent it runs as (argv[0]'s base name),
// args its arguments. The helper calls an agent for its version and for
// lists of models, settings and jobs, then runs it in a pane, so those are
// answered, with empty lists, before the terminal is taken.
func Run(ctx context.Context, name string, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	switch strings.TrimSuffix(filepath.Base(name), ".exe") {
	case "omp":
		return runOMP(ctx, args, stdin, stdout, stderr)
	case "opencode":
		return runOpenCode(ctx, args, stdin, stdout, stderr)
	}
	fmt.Fprintf(stderr, "togo-standin: no stand-in for an agent called %q; link it as omp or opencode\n", filepath.Base(name))
	return 2
}

// Agents are the names the stand-in can run as.
var Agents = []string{"omp", "opencode"}

func runOMP(ctx context.Context, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	if slices.Contains(args, "--version") || slices.Contains(args, "-v") {
		fmt.Fprintln(stdout, "omp/"+reported.Read(os.Getenv("HOME"), "omp", OMPVersion))
		return 0
	}
	if len(args) > 0 {
		switch args[0] {
		case "models":
			fmt.Fprintf(stdout, `{"models":[{"provider":%q,"kind":"chat","id":%q,"selector":%q,"name":%q,"contextWindow":200000,"maxTokens":32000,"reasoning":false,"thinking":null,"input":["text"]}]}`+"\n",
				ModelProvider, ModelID, ModelProvider+"/"+ModelID, ModelName)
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
	a := &OMP{Home: home, Cwd: cwd, TTY: tty, TogoSession: os.Getenv("TOGO_SESSION"), In: stdin, Out: stdout, Size: func() (int, int) { return windowSize(stdin) }}
	a.Run(ctx)
	return 0
}

// runOpenCode is OpenCode 2.x: its version, its server (`serve`) and its
// terminal, which the helper starts with `--server URL` (and `--session ID`
// after a resume).
func runOpenCode(ctx context.Context, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	if slices.Contains(args, "--version") || slices.Contains(args, "-v") {
		fmt.Fprintln(stdout, reported.Read(os.Getenv("HOME"), "opencode", OpenCodeVersion))
		return 0
	}
	if len(args) > 0 && args[0] == "serve" {
		return runOpenCodeServe(ctx, args[1:], stderr)
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		fmt.Fprintf(stderr, "togo-standin: opencode %s is not implemented\n", args[0])
		return 1
	}
	home := os.Getenv("HOME")
	cwd, err := os.Getwd()
	if err != nil || home == "" {
		fmt.Fprintln(stderr, "togo-standin: HOME and a working directory are required")
		return 1
	}
	session, port := "", 0
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--session":
			session = args[i+1]
		case "--server":
			if u, err := url.Parse(args[i+1]); err == nil {
				port, _ = strconv.Atoi(u.Port())
			}
		}
	}
	_, restore, err := takeTerminal(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "togo-standin: opencode needs a terminal:", err)
		return 1
	}
	defer restore()
	a := &OpenCode{Home: home, Cwd: cwd, Session: session, TogoSession: os.Getenv("TOGO_SESSION"),
		In: stdin, Out: stdout, Size: func() (int, int) { return windowSize(stdin) },
		journalHome: openCodeEndpointHome(home, port, os.Getenv("OPENCODE_PASSWORD"))}
	a.Run(ctx)
	stopServer(port)
	return 0
}
