package enginetest

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness"
)

// SetBeforeRecord sets what runs before the engine maps a live record,
// with the record as the agent wrote it and no lock held. A test that
// blocks there holds the chat behind the agent's own record.
func (r *Rig) SetBeforeRecord(f func(raw []byte)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beforeRecord = f
}

// watched is the engine's redactor, the first to see a record.
type watched struct {
	harness.Redactor
	r *Rig
}

func (w watched) JSON(raw json.RawMessage) json.RawMessage {
	w.r.mu.Lock()
	f := w.r.beforeRecord
	w.r.mu.Unlock()
	if f != nil {
		f(raw)
	}
	return w.Redactor.JSON(raw)
}
