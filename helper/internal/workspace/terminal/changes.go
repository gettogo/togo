package terminal

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/gitx"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type changeStore interface {
	ChangeFiles(context.Context, store.ChangeRun) (store.ChangeFiles, error)
	RecordChanges(context.Context, store.ChangeFiles, string, map[string]string) error
}

type capture struct {
	db  changeStore
	dir string
	run store.ChangeRun
}

// A history can arrive faster than git can read it. Keep one pending
// capture per run and prefer recent mentions to an unbounded backlog.
// Missing captures leave the counts in the conversation intact.
const maxCaptures = 128

type changeQueue struct {
	mu      sync.Mutex
	pending []capture
	wake    chan struct{}
	done    chan struct{}
}

func (q *changeQueue) start(ctx context.Context) {
	q.wake = make(chan struct{}, 1)
	q.done = make(chan struct{})
	go func() {
		defer close(q.done)
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-q.wake:
			}
			for ctx.Err() == nil {
				q.mu.Lock()
				if len(q.pending) == 0 {
					q.mu.Unlock()
					break
				}
				work := q.pending[0]
				q.pending = q.pending[1:]
				q.mu.Unlock()
				work.read(ctx)
			}
		}
	}()
}

func (q *changeQueue) add(c capture) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.pending {
		if q.pending[i].run == c.run {
			q.pending[i] = c
			return
		}
	}
	if len(q.pending) == maxCaptures {
		q.pending = q.pending[1:]
	}
	q.pending = append(q.pending, c)
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Runs may finish in a different reading from the tools, in either
// order. Ask about both. The store checks the committed end and reads
// the mentions from its own messages, including earlier pages.
func (t *Terminal) changedFiles(st Store, used, dir string, u store.ConversationUpdate, r store.Reading) {
	db, ok := st.(changeStore)
	if !ok || t.changes.wake == nil || !filepath.IsAbs(dir) || used == "" || u.Generation == "" {
		return
	}
	queue := func(native string) {
		if native != "" {
			t.changes.add(capture{db: db, dir: dir, run: store.ChangeRun{Conversation: used, Generation: u.Generation, Project: u.ProjectID, Native: native}})
		}
	}
	for _, run := range r.Runs {
		if !run.EndedAt.IsZero() {
			queue(run.Native)
		}
	}
	for _, m := range r.Messages {
		if m.Item != nil && m.Item.Tool != nil {
			queue(m.RunNative)
		}
	}
}

func (c capture) read(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	files, err := c.db.ChangeFiles(ctx, c.run)
	if err != nil {
		return
	}
	var git gitx.Git
	base, patches, err := git.Patches(ctx, c.dir, files.Paths(), store.MaxPatchBytes, store.MaxConversationPatchBytes)
	if err != nil || ctx.Err() != nil {
		return
	}
	// The schema has no marker for a masked patch. Omit it entirely
	// rather than present altered source lines as the actual diff.
	for path, text := range patches {
		if redact.String(text) != text {
			delete(patches, path)
		}
	}
	// The conversation may have moved on while git ran. RecordChanges
	// checks the run and project again in the write transaction.
	_ = c.db.RecordChanges(ctx, files, base, patches)
}
