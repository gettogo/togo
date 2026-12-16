package watch

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
)

type questionPruner struct {
	*harness
	lists []map[string]bool
}

func (p *questionPruner) PruneQuestionMarks(live map[string]bool) {
	p.lists = append(p.lists, live)
}

func TestPruneQuestionMarksOnlyAfterFirstSuccessfulList(t *testing.T) {
	p := &questionPruner{harness: newHarness(t)}
	p.w.cfg.Prompts = p
	list := p.w.list
	p.w.list = func(context.Context) ([]session.Session, error) { return nil, errors.New("server unavailable") }
	p.w.Reconcile(t.Context())
	if len(p.lists) != 0 {
		t.Fatal("failed list pruned questions")
	}
	p.w.list = list
	p.w.Reconcile(t.Context())
	p.w.Reconcile(t.Context())
	if len(p.lists) != 1 || !maps.Equal(p.lists[0], map[string]bool{sid: true}) {
		t.Fatalf("pruned against %v", p.lists)
	}
}
