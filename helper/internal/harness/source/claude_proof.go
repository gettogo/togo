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
	Content, Message                                        json.RawMessage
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
	queued, otherPrompt := false, false
	for scan.Scan() {
		raw := scan.Bytes()
		at += int64(len(raw) + 1)
		var r claudeEntry
		if !utf8.Valid(raw) || json.Unmarshal(raw, &r) != nil || r.Type == "" {
			return PromptIntake{}, ErrNoEnd
		}
		if r.IsSidechain || r.IsMeta || r.IsCompactSummary {
			continue
		}
		if r.SessionID != "" && r.SessionID != a.Conversation {
			return PromptIntake{}, ErrNoEnd
		}
		switch r.Type {
		case "system":
			if r.Subtype == "compact_boundary" && found.ID == "" {
				return PromptIntake{}, ErrNoEnd
			}
		case "queue-operation":
			// Background notifications use the same queue. An unlabelled
			// dequeue or remove cannot identify which entry was consumed.
			var content string
			if r.Operation == "enqueue" && r.SessionID == a.Conversation &&
				json.Unmarshal(r.Content, &content) == nil && claudeText(content, text) {
				queued = true
			}
		case "user":
			if r.PromptSource != "typed" && r.PromptSource != "queued" {
				continue
			}
			var message struct {
				Role    string
				Content json.RawMessage
			}
			if json.Unmarshal(r.Message, &message) != nil {
				return PromptIntake{}, ErrNoEnd
			}
			var content string
			if message.Role != "user" || json.Unmarshal(message.Content, &content) != nil {
				continue
			}
			if !claudeText(content, text) {
				otherPrompt = true
				continue
			}
			if r.SessionID != a.Conversation || r.UUID == "" || found.ID != "" || (r.PromptSource == "queued" && !queued) {
				return PromptIntake{}, ErrNoEnd
			}
			found.ID, found.Position = r.UUID, at
		}
	}
	// Preserve the uncertain receipt when only a different prompt arrived.
	// The next read scans the whole interval again and may still prove ours.
	if scan.Err() != nil || at != end.Size || (found.ID == "" && otherPrompt) {
		return PromptIntake{}, ErrNoEnd
	}
	return a.verifyTranscript(f, st, end, found, "uuid")
}
