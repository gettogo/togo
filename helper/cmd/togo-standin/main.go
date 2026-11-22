// Command togo-standin is a stand-in for a coding agent, used by the app
// end-to-end tests. It runs as the agent whose name it is invoked under
// (a link called omp, for example), in a tmux pane, and answers prompts from a
// script. It is test tooling and is never part of a release.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/gettogo/togo/helper/internal/standin"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := standin.Run(ctx, os.Args[0], os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
