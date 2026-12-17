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
	"syscall"

	"github.com/gettogo/togo/helper/internal/preview"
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
  togo-preview up --togo BIN --pi BIN [--standin BIN] [--root DIR] [--ready-file FILE]
  togo-preview down --sandbox DIR`)
}

func up(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	togoBin := fs.String("togo", "", "built togo binary (default: next to this one)")
	piBin := fs.String("pi", "", "built pi stand-in binary (default: next to this one)")
	standinBin := fs.String("standin", "", "built togo-standin for omp and opencode jobs")
	root := fs.String("root", "", "sandbox folder (default: a fresh one under /tmp)")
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
	all := preview.DefaultJobs()
	if *jobs > 0 && *jobs <= len(all) {
		all = all[:*jobs]
	}
	opt := preview.Options{TogoBin: togo, PiBin: pi, StandinBin: *standinBin,
		Jobs: all, Root: *root, Log: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "togo-preview: "+format+"\n", args...)
		}}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	p, err := preview.Up(ctx, opt)
	if err != nil {
		return err
	}
	if err := p.WaitReady(ctx); err != nil {
		_ = preview.Down(context.WithoutCancel(ctx), p.Root())
		return err
	}
	rootName := p.Root()
	go func() {
		<-ctx.Done()
		if err := preview.Down(context.WithoutCancel(ctx), rootName); err != nil {
			fmt.Fprintln(os.Stderr, "togo-preview: teardown:", err)
		}
		os.Exit(0)
	}()
	// Someone else running `down` from another shell stops the daemon
	// under us; watch for it so this launcher exits instead of blocking
	// on a signal nobody will send.
	go func() {
		if err := p.WatchDaemon(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "togo-preview:", err)
			os.Exit(0)
		}
	}()
	out, err := json.Marshal(p.Contract())
	if err != nil {
		_ = preview.Down(context.WithoutCancel(ctx), rootName)
		return err
	}
	fmt.Println(string(out))
	if *readyFile != "" {
		if err := os.WriteFile(*readyFile, out, 0o600); err != nil {
			_ = preview.Down(context.WithoutCancel(ctx), rootName)
			return err
		}
	}
	select {}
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
	return preview.Down(context.Background(), *sandbox)
}

// resolveBin finds a binary: the given path if set, else one next to
// this executable.
func resolveBin(path, name string) (string, error) {
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			return path, nil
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
