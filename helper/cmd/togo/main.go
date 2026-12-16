// Command togo is the host helper: the desk-side commands for the sessions
// the phone sees, and the stdio server the phone connects through.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/gettogo/togo/helper/internal/doctor"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/state"
	"github.com/gettogo/togo/helper/internal/version"
)

// usage grows as command files call addUsage from init, so a new command
// never edits this file.
var usage = `Usage: togo <command> [arguments]

Commands:
  new [agent] [--dir D] [--name N] [--detach]   start a session and attach to it
  ls                                            list sessions
  attach <number|id>                            attach to a session
  serve --stdio [--log]                         serve the phone over stdin and stdout
  doctor [--json]                               check this host is ready for Togo
  version                                       print the version
`

// command runs one subcommand with the arguments after its name and returns
// the exit code.
type command func(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int

var commands = map[string]command{}

// register adds a subcommand. Command files call it from init; a duplicate
// name is a programming error caught by every test run.
func register(name string, fn command) {
	if _, dup := commands[name]; dup {
		panic("togo: command registered twice: " + name)
	}
	commands[name] = fn
}

// addUsage appends one line, formatted like the lines above, to the usage
// text. Internal commands run by tmux or agent hooks leave themselves out.
func addUsage(line string) {
	usage += line + "\n"
}

func init() {
	register("new", func(ctx context.Context, args []string, env map[string]string, _ io.Reader, stdout, stderr io.Writer) int {
		return runNew(ctx, args, env, stdout, stderr)
	})
	register("ls", func(ctx context.Context, args []string, _ map[string]string, _ io.Reader, stdout, stderr io.Writer) int {
		return runLs(ctx, args, stdout, stderr)
	})
	register("attach", func(ctx context.Context, args []string, env map[string]string, _ io.Reader, _, stderr io.Writer) int {
		return runAttach(ctx, args, env, stderr)
	})
	register("serve", func(ctx context.Context, args []string, _ map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
		return runServe(ctx, args, stdin, stdout, stderr)
	})
	register("doctor", func(ctx context.Context, args []string, _ map[string]string, _ io.Reader, stdout, _ io.Writer) int {
		e := doctor.DefaultEnv(state.LoginPath(ctx))
		e.Awake = awakeDoctorCheck
		e.Service = serviceDoctorCheck
		if home, err := state.Home(); err == nil {
			doctorWorkspace = func(ctx context.Context) *doctor.Check {
				c := workspaceDoctorCheck(ctx, home)
				return &c
			}
		}
		return runDoctorContext(ctx, args, e, stdout)
	})
	register("version", func(_ context.Context, _ []string, _ map[string]string, _ io.Reader, stdout, _ io.Writer) int {
		fmt.Fprintf(stdout, "togo %s\n", version.String())
		return exitOK
	})
}

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
	// exitInterrupted is the shell convention for a command ended by Ctrl-C.
	exitInterrupted = 130
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := runContext(ctx, os.Args[1:], environ(os.Environ()), os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(args []string, env map[string]string, stdout, stderr io.Writer) int {
	return runContext(context.Background(), args, env, strings.NewReader(""), stdout, stderr)
}

func runContext(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	fn, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "togo: unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	return fn(ctx, args[1:], env, stdin, stdout, stderr)
}

// newService builds the production session service. The socket label and
// the state directory come from the environment, which tests point at
// private values. It is a variable so tests can model a host without tmux,
// which the service would otherwise find in its fixed install locations.
var newService = func(ctx context.Context) (*session.Service, error) {
	home, err := state.Home()
	if err != nil {
		return nil, err
	}
	svc, err := session.NewService(ctx, home)
	if err != nil {
		return nil, err
	}
	// Agent sessions started here report their exit as the daemon's do.
	// Without a path the session still runs; it just reports nothing.
	svc.TogoPath, _ = togoBinary()
	return svc, nil
}

// togoBinary locates the helper binary sessions run to report an agent's
// exit. Tests replace it, since their binary is the test runner.
var togoBinary = executable

func environ(kvs []string) map[string]string {
	env := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return env
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "togo: %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
	return exitError
}
