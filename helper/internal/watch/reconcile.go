package watch

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/tap"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Reconcile attaches the tap to managed sessions that lack one and reports
// sessions that have vanished. A failed listing changes nothing, so a tmux
// hiccup is never mistaken for every session ending.
func (w *Watcher) Reconcile(ctx context.Context) {
	w.reconciling.Lock()
	defer w.reconciling.Unlock()
	mark := w.starts.Mark()
	all, err := w.list(ctx)
	if err != nil {
		return
	}
	// A tap that died (killed, or crashed on bad input) leaves the pane
	// unpiped; attaching again restores signals for the session.
	var piped map[string]bool
	if w.piped != nil {
		if p, err := w.piped(ctx); err == nil {
			piped = p
		}
	}
	// A tap armed by an earlier daemon with this binary's command keeps
	// running; one that names another binary path, such as a Homebrew
	// version directory removed by an upgrade, is armed again.
	var armed map[string]string
	if w.armed != nil && piped != nil {
		if a, err := w.armed(ctx); err == nil {
			armed = a
		}
	}
	w.mu.Lock()
	w.scans++
	scan := w.scans
	w.mu.Unlock()
	live := map[string]bool{}
	for _, s := range all {
		if !s.Managed {
			continue
		}
		live[s.ID] = true
		if w.starts.Listed(s.ID, s.Run, mark) != starts.Current {
			continue // an earlier or ended start, listed before it went
		}
		e := w.entry(s.ID)
		e.mu.Lock()
		e.agent = s.Agent
		if e.attached && piped != nil && !piped[s.ID] {
			e.attached = false
		}
		if !e.attached && piped[s.ID] && armed[s.ID] != "" && armed[s.ID] == w.tapCommand(s.ID) {
			e.attached, e.attachedAt = true, w.now()
			e.screenCheck = true
		}
		if !e.attached && w.attach(ctx, s.ID) == nil {
			e.attached, e.attachedAt = true, w.now()
			e.screenCheck = true
		}
		if e.attached {
			w.starts.Shown(s.ID, s.Run) // tapped: its going concerns the app
		}
		if scan <= startScans {
			w.restoreExit(ctx, s, e, scan)
		}
		e.mu.Unlock()
		w.revive(ctx, s)
	}

	if scan == 1 {
		if keeper, ok := w.cfg.Prompts.(interface{ PruneQuestionMarks(map[string]bool) }); ok {
			keeper.PruneQuestionMarks(live)
		}
	}

	// A start the listing missed ends, unless it was still being started
	// or was seen after the listing began (starts.Registry.Gone). The
	// removal of an id is announced when one of its starts was shown,
	// tapped, confirmed or published, and none lives: once it is sent, not
	// before, a failed listing, restore or kill in between notwithstanding.
	// A start that failed and never appeared, or one never shown, ends
	// without a word on the wire.
	var gone []starts.Start
	vanished := false
	for _, id := range w.starts.Open() {
		if live[id] {
			continue
		}
		n, ended, owed := w.starts.Gone(id, mark)
		vanished = vanished || ended
		if owed {
			gone = append(gone, starts.Start{ID: id, Run: n})
		}
	}
	w.mu.Lock()
	prune := w.pruneRecord != nil && (!w.pruned || vanished)
	w.pruned = true
	w.mu.Unlock()
	if prune {
		// Sessions that vanished under a live server were ended at the
		// desk, not by a restart; the record must not offer them later.
		_ = w.pruneRecord(ctx)
	}
	for _, g := range gone {
		if w.cfg.Pub != nil {
			id := g.ID
			w.cfg.Pub.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: g.Run})
		}
	}
}

func (w *Watcher) attachTap(ctx context.Context, id string) error {
	cmd, err := tap.PipeCommand(w.cfg.TogoPath, id)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(w.home) || strings.ContainsRune(w.home, 0) {
		return fmt.Errorf("watch: home %q is not a usable absolute path", w.home)
	}
	full := pipeCommand(w.home, cmd)
	if err := w.cfg.Tmux.PipePane(ctx, "="+id+":", full); err != nil {
		return err
	}
	// Best effort: without the record the next daemon arms the tap again.
	_ = w.cfg.Tmux.SetOption(ctx, id, tmux.TapOption, full)
	return nil
}

// tapCommand is the pipe-pane command attachTap gives tmux for id, or ""
// when it cannot be built.
func (w *Watcher) tapCommand(id string) string {
	cmd, err := tap.PipeCommand(w.cfg.TogoPath, id)
	if err != nil || !filepath.IsAbs(w.home) {
		return ""
	}
	return pipeCommand(w.home, cmd)
}

func pipeCommand(home, tapCmd string) string {
	return "TOGO_HOME=" + shellQuote(home) + " " + tapCmd
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
