package standin

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"slices"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/standin/reported"
)

// OMPVersion is what the stand-in reports as omp: inside the adapter's range
// (>=18.10 <20) and one the real fixtures were recorded on.
const OMPVersion = "18.21.0"

// OMP is the stand-in running as omp.
type OMP struct {
	// Home is HOME: omp's files go under Home/.omp. Cwd is the folder the
	// pane runs in.
	Home, Cwd string
	// TTY is the terminal's device without /dev/, as omp names its record.
	TTY string
	// TogoSession is the Togo session the agent runs in ($TOGO_SESSION).
	TogoSession string
	In          io.Reader
	Out         io.Writer
	Size        func() (rows, cols int)
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex // guards prof and layout
	prof   *sessiongen.OMP
	layout *sessiongen.Layout
}

func (a *OMP) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// record appends a turn to the session file, creating the file (and omp's
// terminal record for the pane) with the first one: omp writes nothing
// before the first prompt either. Records are dated now.
func (a *OMP) record(t sessiongen.Turn) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.recordLocked(t)
}

// recordLocked is record with mu held.
func (a *OMP) recordLocked(t sessiongen.Turn) error {
	if a.layout == nil {
		return a.openAt(a.now(), t)
	}
	if d := a.now().Sub(a.layout.Now()); d > 0 {
		a.layout.Skip(d)
	}
	return a.layout.Append(t)
}

// openAt makes the session file, dated start, with the turns given; the
// caller holds mu.
func (a *OMP) openAt(start time.Time, turns ...sessiongen.Turn) error {
	a.prof = &sessiongen.OMP{TTY: a.TTY, Default: ModelProvider + "/" + ModelID}
	l, err := sessiongen.Write(a.Home, a.prof, sessiongen.Script{
		Seed: rand.Int63(), Start: start, Gap: time.Millisecond, Cwd: a.Cwd, OutsideHome: true,
		Turns: turns})
	a.layout = l
	return err
}

// Run draws the screen and takes input until the input ends or ctx is done.
// Turns run beside the input loop, so the line can be typed into while the
// stand-in works; Enter while it works is ignored, as the helper never
// sends then.
func (a *OMP) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchSeed(ctx, a.Home, a.TogoSession, a.seed)
	t := &term{out: a.Out, size: a.Size, model: "stand-in", cwd: a.Cwd}
	banner := []string{"", "  π  omp v" + reported.Read(a.Home, "omp", OMPVersion) + " (stand-in)", "", "  Tip: type a prompt; ECHO, SLOW <n>, PRINT <n>, STORY [n] and EXIT script the reply", ""}
	return runTUI(ctx, a.In, a.Out, t, banner, a.turn)
}

// turn answers one prompt as its script says.
func (a *OMP) turn(ctx context.Context, t *term, text string) (exit bool) {
	d := ParsePrompt(text)
	if err := a.record(sessiongen.Turn{Prompt: text, Hold: true}); err != nil {
		t.print("session file: " + err.Error())
		return false
	}
	switch d.Kind {
	case KindExit:
		return true
	case KindStory:
		if err := a.story(ctx, t, d); err != nil {
			t.print("session file: " + err.Error())
		}
		return false
	case KindSlow:
		select {
		case <-time.After(time.Duration(d.N) * time.Second):
		case <-ctx.Done():
			return false
		}
	case KindPrint:
		if !printNumbered(ctx, t, d.N) {
			return false
		}
	}
	if err := a.record(sessiongen.Turn{Resume: true, Reply: d.Reply}); err != nil {
		t.print("session file: " + err.Error())
		return false
	}
	t.print(d.Reply, "")
	return false
}

func printNumbered(ctx context.Context, t *term, count int) bool {
	lines := make([]string, count)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	if count < 400 {
		t.print(lines...)
		return true
	}
	// Long output arrives in batches so the roster can observe work before it ends.
	const batches = 6
	first := true
	for batch := range slices.Chunk(lines, (count+batches-1)/batches) {
		if !first {
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return false
			}
		}
		t.print(batch...)
		first = false
	}
	return true
}
