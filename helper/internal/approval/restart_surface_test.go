package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The first capture after the helper starts can fail even while the
// agent is still waiting on exactly the same dialog.
type restartPane struct {
	*typedTmux
	captured chan struct{}
	miss     bool
}

func (p *restartPane) CapturePane(ctx context.Context, target string) (string, error) {
	select {
	case <-p.captured:
	default:
		close(p.captured)
		if p.miss {
			return "", errors.New("pane temporarily unavailable")
		}
	}
	return p.typedTmux.CapturePane(ctx, target)
}

func TestAnUnconfirmedKeySurvivesRestartOnTheOtherSurface(t *testing.T) {
	for _, first := range []string{"phone", "desktop"} {
		for _, when := range []string{"before expiry", "past expiry", "capture unavailable", "redacted"} {
			t.Run(first+"/"+when, func(t *testing.T) {
				testRestartSurface(t, first, when)
			})
		}
	}
}

func testRestartSurface(t *testing.T, first, when string) {
	ctx := t.Context()
	screen, moved, prompt := ompApproval(t)
	if when == "redacted" {
		hide := func(s string) string {
			return strings.Replace(s, "echo  a   b", "example --token "+strings.Repeat("x", 26), 1)
		}
		screen, moved = hide(screen), hide(moved)
		var ok bool
		prompt, ok = detect.Detect(screen)
		if !ok {
			t.Fatal("no redacted dialog")
		}
	}
	before := &typedTmux{screen: screen, react: func(keys []string) (string, error) {
		if slices.Equal(keys, []string{"Enter"}) {
			runtime.Goexit() // the confirm went out, no reply came back
		}
		return moved, nil
	}}
	clock := &stepClock{t: fixedClock()}
	cfg := Config{Tmux: before, Pub: &fakePub{}, Clock: clock.now, TTL: time.Hour, Path: keptPath(t)}
	st := kept(t, cfg)
	st.PromptSeen(ctx, typedSession, prompt)
	st.Flush()
	a := st.Pending(typedSession)[0]
	if when == "redacted" && (a.Inspection == nil || !a.Inspection.Redacted) {
		t.Fatal("expected a masked argument")
	}
	id := a.RequestID
	done := make(chan struct{})
	go func() {
		defer close(done)
		if first == "phone" {
			st.Answer(ctx, id, "option:2", wire.ByPhone)
		} else {
			st.AnswerTyped(ctx, typed(id, 2))
		}
		t.Error("the helper never reached the confirm key")
	}()
	<-done
	wantKeys(t, before.keys(), []string{"Down"}, []string{"Enter"})

	if when == "redacted" {
		data, err := os.ReadFile(cfg.Path)
		var saved persisted
		if err != nil || json.Unmarshal(data, &saved) != nil || len(saved.Approvals) != 0 || len(saved.Questions) != 1 || !saved.Questions[0].Screen ||
			strings.Contains(string(data), "example") || strings.Contains(string(data), strings.Repeat("x", 26)) || strings.Contains(string(data), prompt.Fingerprint) {
			t.Fatal("expected a digest only for the redacted prompt")
		}
	}
	// No flush after the interrupted answer. Show the whole original
	// prompt again so the cursor alone cannot prevent another answer.
	if when == "past expiry" {
		clock.add(2 * time.Hour)
	}
	after := &restartPane{typedTmux: &typedTmux{screen: screen}, captured: make(chan struct{}), miss: when == "capture unavailable"}
	cfg.Tmux = after
	st = kept(t, cfg)
	if after.miss {
		select {
		case <-after.captured:
		case <-time.After(5 * time.Second):
			t.Fatal("the helper did not recheck the restored prompt")
		}
	}
	// PromptSeen takes the pane lock after the failed recheck.
	st.PromptSeen(ctx, typedSession, prompt)
	pending := st.Pending(typedSession)
	if len(pending) != 1 {
		t.Fatalf("the same dialog has %d requests", len(pending))
	}
	// Retry against the current request, even if restore issued a new id.
	current := pending[0].RequestID
	if first == "phone" {
		if end, why := st.AnswerTyped(ctx, typed(current, 1)); end != TypedNone || why != TypedInDoubt {
			t.Fatalf("desktop retry: %v %q, keys %q", end, why, flat(after.keys()))
		}
	} else {
		wantUnconfirmed(t, st.Answer(ctx, current, "option:1", wire.ByPhone))
	}
	wantKeys(t, after.keys())

	// A different command with the same options is a fresh decision.
	b, err := os.ReadFile("../detect/testdata/omp/v19/o1.txt")
	if err != nil {
		t.Fatal(err)
	}
	next, ok := detect.Detect(string(b))
	if !ok || next.Fingerprint == prompt.Fingerprint {
		t.Fatal("expected a different recorded OMP prompt")
	}
	after.show(string(b))
	st.PromptSeen(ctx, typedSession, next)
	pending = st.Pending(typedSession)
	if len(pending) != 1 || pending[0].RequestID == current {
		t.Fatal("no fresh request for the new command")
	}
	if first == "phone" {
		if end, why := st.AnswerTyped(ctx, typed(pending[0].RequestID, 1)); end != TypedTaken {
			t.Fatalf("new desktop answer: %v %q", end, why)
		}
	} else if err := st.Answer(ctx, pending[0].RequestID, "option:1", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, after.keys(), []string{"Enter"})
}

func TestAFullFileNeverEvictsAnEarlierDoubtForANewKey(t *testing.T) {
	screen, _, prompt := ompApproval(t)
	tm := &typedTmux{screen: screen}
	path := keptPath(t)
	s := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path})
	s.PromptSeen(t.Context(), typedSession, prompt)
	id := s.Pending(typedSession)[0].RequestID
	s.mu.Lock()
	for i := range persistMax {
		session := fmt.Sprintf("session%d", i)
		a := s.entries[id].a
		a.SessionID = &session
		a.RequestID = session
		s.entries[session] = &entry{a: a, fingerprint: prompt.Fingerprint, doubt: true}
	}
	s.saveLocked()
	s.mu.Unlock()
	s.Flush()
	if err := s.Answer(t.Context(), id, "option:1", wire.ByPhone); err == nil || !strings.Contains(err.Error(), "Nothing was typed") {
		t.Fatalf("full file: %v", err)
	}
	if end, why := s.AnswerTyped(t.Context(), typed(id, 1)); end != TypedNone || why != TypedUnavailable {
		t.Fatalf("full file: %v %s", end, why)
	}
	wantKeys(t, tm.keys())
	s.Flush()
	data, err := os.ReadFile(path)
	var saved persisted
	if err != nil || json.Unmarshal(data, &saved) != nil || len(saved.Approvals) != persistMax {
		t.Fatal("lost earlier doubts")
	}
	for _, p := range saved.Approvals {
		if !p.Doubt || p.Approval.RequestID == id {
			t.Fatal("evicted a doubt")
		}
	}
}
