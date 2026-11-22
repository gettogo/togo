// Command togo-e2e-host stages a private Togo helper and serves SSH for it,
// so the iOS app on a simulator can connect to a real helper in tests.
//
// It is developer and test tooling, never part of a release.
//
//	togo-e2e-host start --togo <togo binary> [--standin <binary>] [--ready-file <path>]
//	                    [--approval-ttl <duration>]
//	                    [--real-agent opencode [--real-model <openrouter/...>]]
//	togo-e2e-host sweep
//
// start prints one JSON line on stdout once everything is ready (the
// contract: SSH address, port, user, private key, host key, the control
// endpoint and its token), logs to stderr, and serves until SIGTERM, SIGINT
// or POST /stop on the control endpoint. It then stops the staged helper and
// tmux server and removes its sandbox under /tmp. sweep removes what runs
// that were killed left behind.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/gettogo/togo/helper/internal/e2ehost"
)

const usage = `usage:
  togo-e2e-host start --togo <togo binary> [--standin <binary>] [--ready-file <path>] [--approval-ttl <duration>]
                      [--real-agent opencode [--real-model <openrouter/provider/model>]]
  togo-e2e-host sweep
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "start":
		return start(ctx, args[1:], stdout, stderr)
	case "sweep":
		n, err := e2ehost.SweepDefault(stderr)
		if err != nil {
			fmt.Fprintln(stderr, "togo-e2e-host:", err)
			return 1
		}
		fmt.Fprintf(stderr, "togo-e2e-host: swept %d leftover sandboxes\n", n)
		return 0
	default:
		fmt.Fprintf(stderr, "togo-e2e-host: unknown command %q\n%s", args[0], usage)
		return 2
	}
}

func start(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ready := fs.String("ready-file", "", "also write the contract line to this file, atomically, mode 0600")
	togo := fs.String("togo", "", "path to a built togo binary")
	standin := fs.String("standin", "", "path to a built stand-in agent binary")
	ttl := fs.Duration("approval-ttl", 0, "how long the staged helper keeps an approval open, such as 10s (default: its normal 600s)")
	realAgent := fs.String("real-agent", "", "run the real agent (opencode, 2.x) instead of its stand-in; needs "+e2ehost.KeyVar+" in the environment; costs money")
	realModel := fs.String("real-model", "", "model for --real-agent (default "+e2ehost.DefaultRealModel+")")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if ttlSet(fs) && *ttl <= 0 {
		fmt.Fprintln(stderr, "togo-e2e-host: --approval-ttl must be a positive duration such as 10s")
		fmt.Fprint(stderr, usage)
		return 2
	}
	if *realModel != "" && *realAgent == "" {
		fmt.Fprintln(stderr, "togo-e2e-host: --real-model needs --real-agent")
		return 2
	}
	if *togo == "" || fs.NArg() != 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	h, err := e2ehost.Start(ctx, e2ehost.Options{
		TogoBin:     *togo,
		StandinBin:  *standin,
		ApprovalTTL: *ttl,
		RealAgent:   *realAgent,
		RealModel:   *realModel,
		NoSweep:     os.Getenv("TOGO_TEST_NO_SWEEP") != "",
		Log:         stderr,
	})
	if err != nil {
		fmt.Fprintln(stderr, "togo-e2e-host:", err)
		return 1
	}
	line, err := json.Marshal(h.Contract())
	if err != nil {
		h.Stop()
		fmt.Fprintln(stderr, "togo-e2e-host:", err)
		return 1
	}
	if *ready != "" {
		if err := writeAtomic(*ready, append(line, '\n')); err != nil {
			h.Stop()
			fmt.Fprintln(stderr, "togo-e2e-host:", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "%s\n", line)
	select {
	case <-ctx.Done():
	case <-h.StopRequested():
	}
	h.Stop()
	return 0
}

func ttlSet(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "approval-ttl" })
	return set
}

// writeAtomic writes data to path through a temporary file in the same
// folder, so a reader waiting for the file never sees half of it.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o600)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
