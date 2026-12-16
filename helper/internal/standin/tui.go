package standin

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// runTUI is the screen and the input loop the stand-ins share: it prints the
// banner, draws the footer, and runs turn for each line submitted, beside the
// loop so the line can be typed into while a turn works. A turn that reports
// exit ends the loop once it is done, which ends the agent. Enter while one
// works is ignored, as the helper never sends then. It returns when the
// input ends or ctx is done.
func runTUI(ctx context.Context, in io.Reader, out io.Writer, t *term, banner []string, turn func(context.Context, *term, string) (exit bool)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fmt.Fprint(out, "\x1b[?2004h")
	defer fmt.Fprint(out, "\x1b[?2004l")
	t.print(banner...)

	reads := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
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
		parser       Parser
		line         Editor
		badge, paste string
		busy         bool
		turns        sync.WaitGroup
		idle         = make(chan struct{}, 1)
		quit         = make(chan struct{}, 1)
	)
	defer turns.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-readErr:
			return nil
		case <-quit:
			return nil
		case <-idle:
			busy = false
			t.show(line.Text(), false)
		case b := <-reads:
			for _, ev := range parser.Feed(b) {
				if ev.Kind != EvSubmit {
					if t.badge != nil && ev.Kind == EvText && line.Text() == "" {
						badge = t.badge(ev.Text)
						if badge != "" {
							paste = ev.Text
							ev.Text = badge + " "
						}
					}
					line.Apply(ev)
					continue
				}
				if busy || line.Text() == "" {
					continue
				}
				text := line.Take()
				if badge != "" {
					text = strings.Replace(text, badge, paste, 1)
					badge, paste = "", ""
				}
				busy = true
				t.show("", true)
				t.print("› " + text)
				turns.Add(1)
				go func() {
					defer turns.Done()
					if turn(ctx, t, text) {
						select {
						case quit <- struct{}{}:
						default:
						}
						return
					}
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
