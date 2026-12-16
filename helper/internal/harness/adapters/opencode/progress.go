package opencode

import "github.com/gettogo/togo/helper/internal/harness"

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
