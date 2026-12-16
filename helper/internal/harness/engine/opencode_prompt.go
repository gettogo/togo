package engine

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

func validOpenCodeID(id string) bool {
	return id != "" && id != "." && id != ".." && conversationID.MatchString(id)
}

func (s *sess) openCode2() bool {
	return s.ad != nil && s.ad.origin == "built-in" && s.ad.Adapter.Adapter == "opencode2"
}

func (s *sess) openCodeSource(ctx context.Context, p PromptProcess) (harness.Env, bool) {
	s.mu.Lock()
	env := s.env
	ok := s.openCode2() && s.ctx.Err() == nil && !s.relaunching.Load() && s.gateOK && s.feeds["events"] != nil && s.conv == p.Native && env.Endpoint != ""
	s.mu.Unlock()
	return env, ok && p.live(ctx, env)
}

// The composer lies between two blank bars just above the model row.
// Home shows a placeholder, a named chat an empty line. A paste badge
// only means the editor changed. It is never proof of the text or a
// reason to clear someone else's draft.
var openCodeFooter = regexp.MustCompile(`^┃\s+\S.* · \S`)

func openCodeEditor(screen string) (home, empty, ok bool) {
	home, empty, ok, _, _ = openCodeInput(screen)
	return
}

func openCodeInput(screen string) (home, empty, ok bool, input string, last int) {
	if _, dialog := detect.Dialog(screen); dialog {
		return
	}
	rows := strings.Split(screen, "\n")
	for i := len(rows) - 2; i >= 3; i-- {
		if !openCodeFooter.MatchString(strings.TrimSpace(rows[i])) || !strings.HasPrefix(strings.TrimSpace(rows[i+1]), "╹▀") {
			continue
		}
		if strings.TrimSpace(rows[i-1]) != "┃" {
			return
		}
		top := i - 2
		for top > 0 && strings.HasPrefix(strings.TrimSpace(rows[top-1]), "┃") {
			top--
		}
		if top > i-3 || strings.TrimSpace(rows[top]) != "┃" {
			return
		}
		var body []string
		for _, line := range rows[top+1 : i-1] {
			line = strings.TrimLeft(line, " ")
			row, ok := strings.CutPrefix(line, "┃  ")
			if line == "┃" {
				row = ""
			} else if !ok {
				return false, false, false, "", 0
			}
			body = append(body, row)
		}
		input = strings.Join(body, "\n")
		placeholder := len(body) == 1 && strings.HasPrefix(input, "Ask anything… ")
		return placeholder, input == "" || placeholder, true, input, i - 2
	}
	return
}

// promptEmpty is also used after Enter: the editor must have let go.
func (s *sess) promptEmpty(ctx context.Context) bool {
	if s.claudeCode() {
		body, ok := s.claudeLine(ctx)
		return ok && body == ""
	}
	if !s.openCode2() {
		ed, ok := s.piEditor(ctx)
		return ok && ed.empty()
	}
	screen, err := s.e.cfg.Screen(ctx, s.id)
	home, empty, ok := openCodeEditor(screen)
	s.mu.Lock()
	named := s.conv != ""
	s.mu.Unlock()
	return err == nil && ok && empty && (!home || !named)
}

// OpenCodeLaunchEnd checks the private endpoint during first dispatch.
// Attaching and taking the mark additionally require the home screen.
// Rechecking a binding after staging must allow the editor to hold text.
func (e *Engine) OpenCodeLaunchEnd(ctx context.Context, id string, p PromptProcess) error {
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil || p.Native != "" {
		return source.ErrNoEnd
	}
	env, ok := s.openCodeSource(ctx, p)
	if !ok {
		return source.ErrNoEnd
	}
	_, err := httpsrc.Do(ctx, env, spec.HTTP{Path: "/api/info"})
	return err
}

func (s *sess) openCodeAnchor(ctx context.Context, p PromptProcess) (source.PromptAnchor, error) {
	return boundedProbe(ctx, func(ctx context.Context) (source.PromptAnchor, error) {
		var a source.PromptAnchor
		env, ok := s.openCodeSource(ctx, p)
		if !ok {
			return a, source.ErrNoEnd
		}
		a.Feed, a.Conversation = "events", p.Native
		if p.Native == "" {
			if s.e.cfg.Screen == nil {
				return a, source.ErrNoEnd
			}
			screen, err := s.e.cfg.Screen(ctx, s.id)
			home, empty, ok := openCodeEditor(screen)
			if err != nil || !ok || !home || !empty {
				return a, source.ErrNoEnd
			}
			if _, err = httpsrc.Do(ctx, env, spec.HTTP{Path: "/api/info"}); err != nil {
				return a, source.ErrNoEnd
			}
			a.MissingAt = time.Now().UTC()
		} else {
			if !validOpenCodeID(p.Native) {
				return a, source.ErrNoEnd
			}
			last, err := httpsrc.MessagesEnd(ctx, env, p.Native, true)
			if err != nil {
				return a, err
			}
			a.Native = last
		}
		a.Empty = a.Native == ""
		// Keep opaque ids opaque. A retry from the same end has the same
		// identity, so one record cannot settle two attempts.
		a.Identity = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "opencode2/%q/%d/%d/%q/%q", s.id, p.PID, p.Started.UnixNano(), p.Native, a.Native)))
		if _, ok = s.openCodeSource(ctx, p); !ok {
			return a, source.ErrNoEnd
		}
		return a, nil
	})
}

func (t *PromptTarget) openCodeIntake(ctx context.Context, p PromptProcess, a source.PromptAnchor, text string) (source.PromptIntake, error) {
	var none source.PromptIntake
	s := t.s
	s.mu.Lock()
	native := s.conv
	s.mu.Unlock()
	if !t.Current() || a.Conversation != p.Native || p.Native != "" && native != "" && p.Native != native {
		return none, source.ErrNoEnd
	}
	if native == "" {
		return none, source.ErrPromptPending
	}
	if !validOpenCodeID(native) {
		return none, source.ErrNoEnd
	}
	p.Native = native
	env, ok := s.openCodeSource(ctx, p)
	if !ok {
		return none, source.ErrPromptPending
	}
	got, err := httpsrc.OpenCodeIntake(ctx, env, native, a.End, text)
	if _, ok = s.openCodeSource(ctx, p); !ok || !t.Current() {
		return none, source.ErrNoEnd
	}
	return got, err
}
