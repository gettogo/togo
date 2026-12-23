package opencode

import (
	"slices"

	"github.com/gettogo/togo/helper/internal/harness"
)

func (e *Events) SourceProgress() harness.SourceProgress {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.progress
}

func (e *Events2) SourceProgress() harness.SourceProgress {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.progress
}

// TurnRead implements harness.TurnReader.
func (e *Events2) TurnRead(prompt string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Contains(e.begun.read, prompt)
}

// maxPromptTurns is how many of the newest prompts are remembered. Only
// the last few are ever asked about.
const maxPromptTurns = 64

// promptTurns tells the prompts whose turn was read from those only seen.
type promptTurns struct{ waiting, read []string }

func (p *promptTurns) came(id string) {
	if !slices.Contains(p.read, id) && !slices.Contains(p.waiting, id) {
		p.waiting = append(p.waiting, id)
	}
}

func (p *promptTurns) turn() {
	p.read = append(p.read, p.waiting...)
	p.waiting = nil
	if n := len(p.read) - maxPromptTurns; n > 0 {
		p.read = slices.Clone(p.read[n:])
	}
}
