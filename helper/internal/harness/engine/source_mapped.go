package engine

import (
	"encoding/json"
	"path/filepath"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Only file runners need to pass their progress through the engine. The
// native mappers already decoded their own IDs while mapping each record.
type mappedSource struct {
	path   string
	file   harness.FileRead
	conv   string
	cursor source.Cursor
}

func (s *sess) mappedLocked(rec harness.Record) {
	if rec.File == "" {
		return
	}
	if run := s.feeds[rec.Source]; run != nil {
		run.mapped = mappedSource{path: rec.File, file: rec.FileRead}
	}
}

func (s *sess) progressLocked(feed string, run *feedRun) mappedSource {
	if m, ok := s.mappers[s.ad.Feeds[feed].Mapper].(harness.ProgressReader); ok {
		p := m.SourceProgress()
		return mappedSource{conv: p.Conversation, cursor: source.Cursor{Native: p.Native, Item: p.Item}}
	}
	return run.mapped
}

// A new Claude transcript need not exist until after the first send.
// Only use a path explicitly paired with this ID by a hook, never the
// newest transcript guessed by the display mapper.
func (t sourceTarget) announcedTranscript() (string, string) {
	var hook struct {
		ID   string `json:"session_id"`
		Path string `json:"transcript_path"`
	}
	var file spec.File
	if json.Unmarshal(t.hook, &hook) != nil || json.Unmarshal([]byte(t.run.rendered), &file) != nil ||
		hook.ID == "" || file.Path != hook.Path || !filepath.IsAbs(file.Path) ||
		filepath.Base(file.Path) != hook.ID+".jsonl" || filepath.Base(filepath.Dir(file.Path)) == "subagents" {
		return "", ""
	}
	return file.Path, hook.ID
}
