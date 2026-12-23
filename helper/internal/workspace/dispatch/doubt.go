package dispatch

import (
	"context"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// doubtQuiet is how long the agent must sit idle over an empty input line,
// writing nothing, before a prompt in doubt stops holding back the next
// ones. An agent that was given a prompt draws and writes well within it:
// it is longer than the pane takes to be called working, and than the
// slowest look for the prompt's record (3 seconds).
const doubtQuiet = 10 * time.Second

// earlierText is the answer to a prompt that waits behind one in doubt.
const earlierText = "Not sent. Togo is still checking whether the agent got an earlier prompt. Send this again once the agent is idle and its input line has been empty for about 10 seconds."

// errEarlier: another prompt is in doubt. This one was not typed.
var errEarlier error = &refusal{earlierText, ErrUncertain}

// heldBack is why a prompt behind one in doubt does not go: text on the
// input line, which someone has to clear or send, or only time.
func (l *Lane) heldBack(ctx context.Context) error {
	if _, occupied := l.target.Editor(ctx); occupied {
		return &refusal{engine.LeftoverText, errEarlier}
	}
	return errEarlier
}

// doubted is a prompt nobody can say arrived. reader looks for its record,
// nil when it has none.
type doubted struct {
	command, effect string
	reader          *reader
}

// awaitQuiet ends the hold of a prompt in doubt without anyone deciding:
// a phone has no way to, and the desk may have changed or deleted the text
// so that no record will ever match it. The prompt stays unconfirmed and
// is never sent again by itself.
func (l *Lane) awaitQuiet(d doubted) {
	quiet := l.quiet
	go func() {
		var since time.Time
		last := ""
		for {
			select {
			case <-l.closed:
				return
			case <-time.After(min(time.Second, quiet/4)):
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			done, now := l.quietNow(ctx, d)
			switch {
			case done:
			case now == "" || now != last || since.IsZero():
				since, last = time.Now(), now
			case time.Since(since) >= quiet:
				done = l.giveUpDoubt(d, last)
			}
			cancel()
			if done {
				return
			}
		}
	}()
}

// quietNow says whether the doubt is over already, and otherwise names the
// quiet state the agent is in, "" for none. Another name is a new start.
func (l *Lane) quietNow(ctx context.Context, d doubted) (over bool, state string) {
	l.mu.Lock()
	mine := l.uncertain == d.command
	l.mu.Unlock()
	if !mine || !l.held(ctx) {
		return true, ""
	}
	b, ok := l.binding(ctx)
	if !ok || !b.idle() || !l.target.Quiet(ctx) {
		return false, ""
	}
	return false, fmt.Sprintf("%d/%s", b.Events, l.target.RecordEnd(ctx))
}

// giveUpDoubt looks for the record once more and then lets go.
func (l *Lane) giveUpDoubt(d doubted, expected string) (over bool) {
	l.writing.Lock()
	defer l.writing.Unlock()
	if d.reader != nil {
		_, _ = l.observe(*d.reader)
	}
	// Waiting for the writer and reading the record can outlast both
	// the earlier check's deadline and the idle spell it measured.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if over, state := l.quietNow(ctx, d); over || state == "" || state != expected {
		return over
	}
	gone, err := l.ledger.LeaveUnconfirmed(ctx, d.effect)
	if err != nil {
		l.storageFailure(err)
		return true
	}
	if !gone {
		return false
	}
	l.mu.Lock()
	if l.uncertain == d.command {
		l.uncertain = ""
	}
	l.mu.Unlock()
	l.target.Notice(store.Unconfirmed)
	l.signal()
	return true
}
