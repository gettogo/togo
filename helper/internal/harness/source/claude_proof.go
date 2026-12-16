package source

import (
	"bufio"
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
)

// AnchorClaude uses the main transcript named by the session's hook.
// Claude can announce that file before creating it.
func AnchorClaude(env harness.Env, path string, end End) (PromptAnchor, error) {
	if end.Feed != "transcript" || end.Conversation == "" || end.Identity == "" || end.FileKey == "" ||
		filepath.Base(path) != end.Conversation+".jsonl" || filepath.Base(filepath.Dir(path)) == "subagents" ||
		end.Size != end.Position {
		return PromptAnchor{}, ErrNoEnd
	}
	return anchorTranscript(env, path, end)
}

// Claude Code 2.1.347 turns a long bracketed paste into a single block
// with the same short identifier at both ends. Keep every byte inside.
var pastedClaude = regexp.MustCompile(`^\n\n<pasted_content id="([0-9a-f]{4})">\n`)

func claudeText(got, want string) bool {
	if got == want {
		return true
	}
	m := pastedClaude.FindStringSubmatch(got)
	return m != nil && strings.TrimPrefix(got, m[0]) == want+"\n</pasted_content id=\""+m[1]+"\">\n"
}

type claudeEntry struct {
	Type, Subtype, UUID, SessionID, PromptSource, Operation string
	IsSidechain, IsMeta, IsCompactSummary                   bool
	Content                                                 json.RawMessage
	Message                                                 struct {
		Role    string
		Content json.RawMessage
	}
}

// ClaudeIntake requires one new main-thread user entry. UserPromptSubmit
// can precede consumption, even the end of the previous turn. Its prompt
// id need not survive a queue, so neither it nor enqueue proves intake.
func (a PromptAnchor) ClaudeIntake(env harness.Env, path string, end End, text string) (PromptIntake, error) {
	if text == "" || a.Feed != "transcript" || a.Feed != end.Feed || a.Conversation == "" || a.Conversation != end.Conversation ||
		a.Size < 0 || a.Size != a.Position || end.Size < a.Size || a.FileKey != end.FileKey || filepath.Base(path) != a.Conversation+".jsonl" {
		return PromptIntake{}, ErrNoEnd
	}
	if !a.MissingAt.IsZero() {
		if !end.MissingAt.IsZero() {
			return PromptIntake{}, ErrPromptPending
		}
		if !end.CreatedAfter(a.End) {
			return PromptIntake{}, ErrNoEnd
		}
	} else if end.Identity != a.Identity || !end.Born.Equal(a.Born) {
		return PromptIntake{}, ErrNoEnd
	}
	if end.Size == a.Size || end.Size != end.Position {
		return PromptIntake{}, ErrPromptPending
	}
	f, st, err := openTranscript(env, path, end)
	if err != nil {
		return PromptIntake{}, err
	}
	defer f.Close()
	scan := bufio.NewScanner(io.NewSectionReader(f, a.Size, end.Size-a.Size))
	scan.Buffer(nil, MaxFileRead)
	found := PromptIntake{Native: a.Conversation}
	at := a.Size
	queued, removed := false, false
	for scan.Scan() {
		raw := scan.Bytes()
		at += int64(len(raw) + 1)
		var r claudeEntry
		if !utf8.Valid(raw) || json.Unmarshal(raw, &r) != nil || r.Type == "" || r.SessionID != "" && r.SessionID != a.Conversation {
			return PromptIntake{}, ErrNoEnd
		}
		switch r.Type {
		case "system":
			if r.Subtype == "compact_boundary" {
				return PromptIntake{}, ErrNoEnd
			}
		case "queue-operation":
			var content string
			switch r.Operation {
			case "enqueue":
				if queued || found.ID != "" || json.Unmarshal(r.Content, &content) != nil || !claudeText(content, text) {
					return PromptIntake{}, ErrNoEnd
				}
				queued = true
			case "dequeue":
				if !queued || removed {
					return PromptIntake{}, ErrNoEnd
				}
				removed = true
			default:
				return PromptIntake{}, ErrNoEnd
			}
		case "user":
			if r.IsSidechain || r.IsMeta || r.IsCompactSummary || r.SessionID != a.Conversation || r.Message.Role != "user" {
				return PromptIntake{}, ErrNoEnd
			}
			var content string
			if json.Unmarshal(r.Message.Content, &content) != nil {
				// Tool responses are user-role blocks, not prompts.
				var blocks []struct{ Type string }
				if json.Unmarshal(r.Message.Content, &blocks) != nil || len(blocks) == 0 {
					return PromptIntake{}, ErrNoEnd
				}
				for _, b := range blocks {
					if b.Type != "tool_result" {
						return PromptIntake{}, ErrNoEnd
					}
				}
				continue
			}
			if !(r.PromptSource == "typed" && !queued || r.PromptSource == "queued" && removed) ||
				r.UUID == "" || found.ID != "" || !claudeText(content, text) {
				return PromptIntake{}, ErrNoEnd
			}
			found.ID, found.Position = r.UUID, at
		}
	}
	if scan.Err() != nil || at != end.Size {
		return PromptIntake{}, ErrNoEnd
	}
	return a.verifyTranscript(f, st, end, found, "uuid")
}
