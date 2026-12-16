package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

func (s *sess) claudeCode() bool {
	return s.ad != nil && s.ad.origin == "built-in" && s.ad.Adapter.Adapter == "claude"
}

// A SessionStart names the conversation before its first transcript
// entry. A display mapper may also guess a nearby file. Only the hooks
// mapper can pair an explicit session id with the main transcript.
func (s *sess) claudePathLocked(id string) string {
	if !s.claudeCode() || !conversationID.MatchString(id) || id == "." || id == ".." {
		return ""
	}
	m := s.mappers["claude.hooks"]
	if m == nil {
		return ""
	}
	h := m.State()
	path := h["transcript_path"]
	if h["harness_session"] != id || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Base(path) != id+".jsonl" || filepath.Base(filepath.Dir(path)) == "subagents" {
		return ""
	}
	return path
}

func (s *sess) claudeSource(ctx context.Context, p PromptProcess) (harness.Env, string, bool) {
	s.mu.Lock()
	path := s.claudePathLocked(p.Native)
	run := s.feeds["transcript"]
	env := s.env
	var file spec.File
	ok := path != "" && s.gateOK && !s.relaunching.Load() && s.ctx.Err() == nil && (s.conv == "" || s.conv == p.Native) &&
		run != nil && json.Unmarshal([]byte(run.rendered), &file) == nil && file.Path == path &&
		(run.mapped.path == "" || run.mapped.path == path)
	s.mu.Unlock()
	return env, path, ok && p.live(ctx, env)
}

func (s *sess) claudeAnchor(ctx context.Context, p PromptProcess) (source.PromptAnchor, error) {
	return boundedProbe(ctx, func(ctx context.Context) (source.PromptAnchor, error) {
		env, path, ok := s.claudeSource(ctx, p)
		if !ok {
			return source.PromptAnchor{}, source.ErrNoEnd
		}
		m, err := s.e.SourceEnd(ctx, s.id)
		if err != nil || m.Conversation != p.Native {
			return source.PromptAnchor{}, source.ErrNoEnd
		}
		return source.AnchorClaude(env, path, m)
	})
}

func (t *PromptTarget) claudeIntake(ctx context.Context, p PromptProcess, a source.PromptAnchor, text string) (source.PromptIntake, error) {
	s := t.s
	if !t.Current() || p.Native != a.Conversation {
		return source.PromptIntake{}, source.ErrNoEnd
	}
	env, path, ok := s.claudeSource(ctx, p)
	if !ok {
		return source.PromptIntake{}, source.ErrPromptPending
	}
	end, err := s.e.SourceEnd(ctx, s.id)
	if err != nil {
		return source.PromptIntake{}, source.ErrPromptPending
	}
	got, err := a.ClaudeIntake(env, path, end, text)
	if _, now, ok := s.claudeSource(ctx, p); !t.Current() || !ok || now != path {
		return source.PromptIntake{}, source.ErrNoEnd
	}
	return got, err
}

var claudeRule = regexp.MustCompile(`^─{10,}$`)
var claudePaste = regexp.MustCompile(`^\[Pasted text #[0-9]+(?: \+[0-9]+ lines)?\]$`)

// Look between the last two rules, never at a prompt echoed in output.
// A dim suggestion is empty. Identical words drawn normally are a draft,
// even when the words happen to begin with Try.
func claudeEditor(screen string) (string, bool) {
	plain := ansiCSI.ReplaceAllString(screen, "")
	if _, dialog := detect.Dialog(plain); dialog {
		return "", false
	}
	lines := strings.Split(strings.TrimRight(screen, " \r\t\n"), "\n")
	bottom := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if !claudeRule.MatchString(strings.TrimSpace(ansiCSI.ReplaceAllString(lines[i], ""))) {
			continue
		}
		if bottom < 0 {
			if len(lines)-i > 6 {
				return "", false
			}
			bottom = i
			continue
		}
		if i+1 >= bottom {
			return "", false
		}
		// Claude draws its insertion point as one inverse-video space
		// after the last character, including after a paste badge.
		// Strip just the cursor so a real trailing space still counts.
		lines[bottom-1] = strings.TrimSuffix(lines[bottom-1], "\x1b[7m \x1b[0m")
		line, dim := dimMap(lines[i+1])
		line = plainSpaces(line)
		if line != "❯" && !strings.HasPrefix(line, "❯ ") {
			return "", false
		}
		body := strings.TrimPrefix(strings.TrimPrefix(line, "❯"), " ")
		if i+2 == bottom && (strings.TrimSpace(body) == "" || allDim(line, dim, len("❯"), len(line))) {
			return "", true
		}
		for _, rest := range lines[i+2 : bottom] {
			body += "\n" + strings.TrimPrefix(plainSpaces(ansiCSI.ReplaceAllString(rest, "")), "  ")
		}
		return body, true
	}
	return "", false
}

// A soft wrap may add line breaks on the screen. Every newline
// we actually pasted must still be present at the right position.
func claudeDraftMatches(body, want string) bool {
	if body == "" {
		return false
	}
	if body == want || claudePaste.MatchString(body) {
		return true
	}
	for {
		row, rest, more := strings.Cut(body, "\n")
		tail, ok := strings.CutPrefix(want, row)
		if !ok {
			return false
		}
		if !more {
			return tail == ""
		}
		want = strings.TrimPrefix(tail, "\n")
		body = rest
	}
}

func (s *sess) claudeLine(ctx context.Context) (string, bool) {
	read := s.e.cfg.StyledScreen
	if read == nil {
		read = s.e.cfg.Screen
	}
	screen, err := read(ctx, s.id)
	if err != nil {
		return "", false
	}
	return claudeEditor(screen)
}
