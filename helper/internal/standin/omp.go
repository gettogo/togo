package standin

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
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
	TTY  string
	In   io.Reader
	Out  io.Writer
	Size func() (rows, cols int)
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex // guards layout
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
	if a.layout == nil {
		l, err := sessiongen.Write(a.Home, &sessiongen.OMP{TTY: a.TTY}, sessiongen.Script{
			Seed: rand.Int63(), Start: a.now(), Gap: time.Millisecond, Cwd: a.Cwd, OutsideHome: true,
			Turns: []sessiongen.Turn{t}})
		a.layout = l
		return err
	}
	if d := a.now().Sub(a.layout.Now()); d > 0 {
		a.layout.Skip(d)
	}
	return a.layout.Append(t)
}

// Run draws the screen and takes input until the input ends or ctx is done.
// Turns run beside the input loop, so the line can be typed into while the
// stand-in works; Enter while it works is ignored, as the helper never
// sends then.
func (a *OMP) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := &term{out: a.Out, size: a.Size, model: "stand-in", cwd: a.Cwd}
	fmt.Fprint(a.Out, "\x1b[?2004h")
	defer fmt.Fprint(a.Out, "\x1b[?2004l")
	t.print("", "  π  omp v"+OMPVersion+" (stand-in)", "", "  Tip: type a prompt; ECHO, SLOW <n> and PRINT <n> script the reply", "")

	reads := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := a.In.Read(buf)
			if n > 0 {
				select {
				case reads <- append([]byte(nil), buf[:n]...):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()

	var (
		parser Parser
		line   Editor
		busy   bool
		turns  sync.WaitGroup
		idle   = make(chan struct{}, 1)
	)
	defer turns.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-readErr:
			return nil
		case <-idle:
			busy = false
			t.show(line.Text(), false)
		case b := <-reads:
			for _, ev := range parser.Feed(b) {
				if ev.Kind != EvSubmit {
					line.Apply(ev)
					continue
				}
				if busy || line.Text() == "" {
					continue
				}
				text := line.Take()
				busy = true
				t.show("", true)
				t.print("› " + text)
				turns.Add(1)
				go func() {
					defer turns.Done()
					a.turn(ctx, t, text)
					select {
					case idle <- struct{}{}:
					default:
					}
				}()
			}
			if !busy || line.Text() != "" {
				t.show(line.Text(), busy)
			}
		}
	}
}

// turn answers one prompt as its script says.
func (a *OMP) turn(ctx context.Context, t *term, text string) {
	d := ParsePrompt(text)
	if err := a.record(sessiongen.Turn{Prompt: text, Hold: true}); err != nil {
		t.print("session file: " + err.Error())
		return
	}
	switch d.Kind {
	case KindSlow:
		select {
		case <-time.After(time.Duration(d.N) * time.Second):
		case <-ctx.Done():
			return
		}
	case KindPrint:
		lines := make([]string, d.N)
		for i := range lines {
			lines[i] = fmt.Sprintf("line %d", i+1)
		}
		t.print(lines...)
	}
	if err := a.record(sessiongen.Turn{Resume: true, Reply: d.Reply}); err != nil {
		t.print("session file: " + err.Error())
		return
	}
	t.print(d.Reply, "")
}
