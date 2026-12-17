// Command togo-preview brings up and down a private Togo helper with
// twenty stand-in sessions for a demo on the Mac. See internal/preview
// for the design and the visibility discovery it rests on.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/preview"
)

// Bounds on the slow steps, so no path waits forever.
const (
	upBudget   = 8 * time.Minute
	downBudget = 2 * time.Minute
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "up":
		err = up(os.Args[2:])
	case "down":
		err = down(os.Args[2:])
	case "launch":
		err = launch(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "togo-preview:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  togo-preview up [--togo BIN] [--pi BIN] [--standin BIN] [--jobs N] [--ready-file FILE]
  togo-preview down --sandbox DIR`)
}

func say(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "togo-preview: "+format+"\n", args...)
}

func up(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	togoBin := fs.String("togo", "", "built togo binary (default: next to this one)")
	piBin := fs.String("pi", "", "built pi stand-in binary (default: next to this one)")
	standinBin := fs.String("standin", "", "built togo-standin for omp and opencode jobs (default: next to this one)")
	readyFile := fs.String("ready-file", "", "write the ready JSON line to this file when serving")
	jobs := fs.Int("jobs", 0, "seat only the first N plan entries (default: all twenty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	togo, err := resolveBin(*togoBin, "togo")
	if err != nil {
		return err
	}
	pi, err := resolveBin(*piBin, "pi")
	if err != nil {
		return err
	}
	standin, err := resolveBin(*standinBin, "togo-standin")
	if err != nil && *standinBin != "" {
		return err
	}
	all := preview.DefaultJobs()
	if *jobs > 0 && *jobs <= len(all) {
		all = all[:*jobs]
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	opt := preview.Options{PreviewBin: self, TogoBin: togo, PiBin: pi, StandinBin: standin,
		Jobs: all, Log: say}

	// The first signal starts the teardown; later ones are only named,
	// so an impatient second Ctrl-C cannot cut a teardown short.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	var stopping atomic.Bool
	go func() {
		for s := range sigs {
			if stopping.Swap(true) {
				say("%v again: still taking the preview down, please wait", s)
				continue
			}
			say("%v: taking the preview down", s)
			cancel()
		}
	}()

	upCtx, upCancel := context.WithTimeout(ctx, upBudget)
	p, err := preview.Up(upCtx, opt)
	if err != nil {
		upCancel()
		return err // Up has taken apart what it started
	}
	err = p.WaitReady(upCtx)
	upCancel()
	if err != nil {
		return takeDown(p.Root(), p.Run(), err)
	}
	out, err := json.Marshal(p.Contract())
	if err != nil {
		return takeDown(p.Root(), p.Run(), err)
	}
	fmt.Println(string(out))
	if *readyFile != "" {
		if err := os.WriteFile(*readyFile, append(out, '\n'), 0o600); err != nil {
			return takeDown(p.Root(), p.Run(), err)
		}
	}
	say("serving; stop with Ctrl-C or togo-preview down --sandbox %s", p.Root())
	// Someone else running down from another shell stops the helper under
	// us; watch for it so this launcher exits instead of waiting for a
	// signal nobody will send.
	gone := make(chan error, 1)
	go func() { gone <- p.WatchDaemon(ctx) }()
	select {
	case <-ctx.Done():
		return takeDown(p.Root(), p.Run(), nil)
	case err := <-gone:
		if ctx.Err() != nil {
			return takeDown(p.Root(), p.Run(), nil)
		}
		say("%v; if %s is still there, run togo-preview down --sandbox %s", err, p.Root(), p.Root())
		return nil
	}
}

// takeDown runs a bounded Down of one run (any run when run is "") and
// reports the cause it was for.
func takeDown(root, run string, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), downBudget)
	defer cancel()
	if err := preview.DownRun(ctx, root, run, say); err != nil {
		if cause != nil {
			return fmt.Errorf("%w; taking it down: %v", cause, err)
		}
		return err
	}
	say("down; nothing of %s is left", root)
	return cause
}

func down(args []string) error {
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	sandbox := fs.String("sandbox", "", "sandbox directory to tear down (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sandbox == "" {
		return fmt.Errorf("down: --sandbox is required")
	}
	// A signal during a teardown must not cut it short.
	signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	return takeDown(*sandbox, "", nil)
}

// resolveBin finds a binary: the given path if set, else one next to
// this executable.
func resolveBin(path, name string) (string, error) {
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			return filepath.Abs(path)
		}
		return "", fmt.Errorf("%s: no such file", path)
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	cand := filepath.Join(filepath.Dir(self), name)
	if _, err := os.Stat(cand); err != nil {
		return "", fmt.Errorf("no %s next to %s (pass --%s)", name, self, name)
	}
	return cand, nil
}

// launch is the hidden step up starts the helper through: it records
// itself in the sandbox and becomes togo daemon (preview.Launch).
func launch(args []string) error {
	fs := flag.NewFlagSet("launch", flag.ContinueOnError)
	sandbox := fs.String("sandbox", "", "sandbox directory")
	run := fs.String("run", "", "the run this launch belongs to")
	togo := fs.String("togo", "", "togo binary to become")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sandbox == "" || *run == "" || *togo == "" {
		return fmt.Errorf("launch: --sandbox, --run and --togo are required")
	}
	return preview.Launch(*sandbox, *run, *togo)
}
