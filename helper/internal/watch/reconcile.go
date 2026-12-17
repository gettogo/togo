package watch

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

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
		e := w.entry(s.ID)
		e.mu.Lock()
		e.agent, e.run = s.Agent, max(e.run, s.Run)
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

	type vanished struct {
		id       string
		attached bool
		run      int
	}
	var gone []vanished
	w.mu.Lock()
	for id, e := range w.sessions {
		if live[id] {
			continue
		}
		delete(w.sessions, id)
		e.mu.Lock()
		gone = append(gone, vanished{id, e.attached || e.expected, e.run})
		e.mu.Unlock()
	}
	prune := w.pruneRecord != nil && (!w.pruned || len(gone) > 0)
	w.pruned = true
	w.mu.Unlock()
	if prune {
		// Sessions that vanished under a live server were ended at the
		// desk, not by a restart; the record must not offer them later.
		_ = w.pruneRecord(ctx)
	}
	for _, g := range gone {
		if w.cfg.Later != nil && w.cfg.Later(g.id, g.run) {
			// Listed before a restore started it again: the session that
			// went is an earlier one, and the one known now stays.
			continue
		}
		if w.cfg.Prompts != nil {
			w.cfg.Prompts.SessionGone(ctx, g.id)
		}
		if g.attached && w.cfg.Pub != nil {
			id := g.id
			w.cfg.Pub.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: g.run})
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
