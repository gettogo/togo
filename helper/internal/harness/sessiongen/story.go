package sessiongen

import (
	"errors"
	"path/filepath"
	"time"
)

// StoryTool is one tool step of a story or of a seeded turn, in the words
// both agents share; each profile writes it in its agent's own tool names
// and argument keys.
type StoryTool struct {
	// Kind is "read", "shell" or "edit".
	Kind string
	// Path is the file, relative to the folder the agent runs in (read,
	// edit); Command is what a shell runs.
	Path    string
	Command string
	// Old and New are the text an edit replaces and what replaces it.
	Old, New string
	// Output is what the step shows when it is done: a file, a command's
	// output, a diff.
	Output string
}

// Story is one long turn: streamed reasoning, tool steps that are seen
// running and then done, and a reply.
type Story struct {
	// Total is the time the turn takes at real speed; the parts share it.
	Total     time.Duration
	Reasoning string
	Tools     []StoryTool
	Reply     string
}

// SeedTurn is one earlier turn: a prompt, at most one tool step and a
// short reply, and how the turn ended.
type SeedTurn struct {
	Prompt, Reply string
	Tool          *StoryTool
	// End is how the turn ended: "" or EndFinished, EndFailed or
	// EndStopped. The reply is on record in each case.
	End string
}

// How a seeded turn ends.
const (
	EndFinished = "finished"
	EndFailed   = "failed"
	EndStopped  = "stopped"
)

// checkEnd refuses an end no profile knows how to write.
func checkEnd(end string) error {
	switch end {
	case "", EndFinished, EndFailed, EndStopped:
		return nil
	}
	return errors.New("sessiongen: no seeded turn ends " + end)
}

// Pace sets the tempo of a played story. The records of each part are on
// disk before Wait is called.
type Pace struct {
	// Now is the clock that dates the records.
	Now func() time.Time
	// Wait pauses for d, at the tempo of the run, and reports false when the
	// turn must stop (the agent was told to quit or the turn was
	// interrupted).
	Wait func(d time.Duration) bool
}

// The shares of a story's total time: the pause before the first output,
// the reasoning, each tool step (running, then settled), the pause before
// the reply and the reply. They add up to 1.
const (
	shareLead      = 0.04
	shareReasoning = 0.12
	shareRunning   = 0.07
	shareSettled   = 0.03
	shareBeforeAns = 0.04
	shareReply     = 0.50
)

// share is the part f of the story's time.
func (s Story) share(f float64) time.Duration { return time.Duration(float64(s.Total) * f) }

// pieces cuts s into runs of n bytes, the size the streams of both
// profiles deliver text in.
func pieces(s string, n int) []string {
	var out []string
	for i := 0; i < len(s); i += n {
		out = append(out, s[i:min(i+n, len(s))])
	}
	return out
}

// absolute is a path in the agent's folder.
func absolute(g *Gen, path string) string { return filepath.Join(g.Cwd, path) }
