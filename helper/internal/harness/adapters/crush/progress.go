package crush

import "github.com/gettogo/togo/helper/internal/harness"

func (m *db) SourceProgress() harness.SourceProgress {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.progress
}
