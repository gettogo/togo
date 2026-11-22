package standin

import (
	"fmt"
	"io"
	"strings"
	"sync"
)

// term draws the stand-in's screen on an ordinary scrolling terminal: lines
// are printed and scroll into the history as they would for omp, and the two
// footer rows (status bar, input line) are redrawn under them. The cursor
// rests at the end of the input line between calls.
type term struct {
	mu    sync.Mutex
	out   io.Writer
	size  func() (rows, cols int)
	model string
	cwd   string
	// footer makes the rows under the output; nil is omp's (Footer).
	footer func(cols int, model, cwd, typed string, busy bool) []string
	typed  string
	busy   bool
	drawn  bool // a footer is on screen, with the cursor on its last row
}

// eraseFooter moves to the start of the status bar and clears from there to
// the end of the screen.
const eraseFooter = "\r\x1b[1A\x1b[J"

func (t *term) cols() int {
	_, c := t.size()
	if c < 20 {
		return 80
	}
	return c
}

// draw writes the footer; the caller holds mu.
func (t *term) draw() {
	foot := t.footer
	if foot == nil {
		foot = Footer
	}
	rows := foot(t.cols(), t.model, t.cwd, t.typed, t.busy)
	if t.drawn {
		fmt.Fprint(t.out, eraseFooter)
	}
	fmt.Fprint(t.out, rows[0]+"\r\n"+rows[1])
	t.drawn = true
}

// show redraws the footer with the line's text and the working state.
func (t *term) show(typed string, busy bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.typed, t.busy = typed, busy
	t.draw()
}

// print writes lines above the footer and redraws it.
func (t *term) print(lines ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.drawn {
		fmt.Fprint(t.out, eraseFooter)
		t.drawn = false
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(strings.ReplaceAll(l, "\n", "\r\n"))
		b.WriteString("\r\n")
	}
	fmt.Fprint(t.out, b.String())
	t.draw()
}
