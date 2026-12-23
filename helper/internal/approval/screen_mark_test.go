package approval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

func maskedOMP(t *testing.T, gap string) (string, detect.Prompt) {
	t.Helper()
	screen, _, _ := ompApproval(t)
	screen = strings.Replace(screen, "echo  a   b", "example"+gap+"--token "+strings.Repeat("x", 26), 1)
	p, ok := detect.Detect(screen)
	if !ok {
		t.Fatal("no permission dialog")
	}
	return screen, p
}

func openScreenEntry(t *testing.T, st *Store, session string, p detect.Prompt) *entry {
	t.Helper()
	st.PromptSeen(t.Context(), session, p)
	st.mu.Lock()
	defer st.mu.Unlock()
	e := st.pendingForSession(session)
	if e == nil || e.fingerprint != p.Fingerprint {
		t.Fatal("the prompt was not opened")
	}
	return e
}

func markScreenInDoubt(t *testing.T, st *Store, e *entry) {
	t.Helper()
	if err := st.keyingOn(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	st.keyingDone(e, true)
	st.Flush()
}

func wantOnlyScreenMark(t *testing.T, st *Store, p detect.Prompt) {
	t.Helper()
	st.Flush()
	b, err := os.ReadFile(st.cfg.Path)
	var saved persisted
	if err != nil || json.Unmarshal(b, &saved) != nil || len(saved.Approvals) != 0 ||
		len(saved.Questions) != 1 || !saved.Questions[0].Screen {
		t.Fatal("expected one screen mark and no saved approval")
	}
	for _, value := range []string{"example", strings.Repeat("x", 26), p.Fingerprint, detect.Drawn(p.Snippet, p)} {
		if value != "" && strings.Contains(string(b), value) {
			t.Fatal("the mark disclosed the prompt")
		}
	}
}

// The prompt looked ordinary when keys went out. A late permission hook
// replaces its id and supplies the masked command. After a restart only
// the screen is available to recognise that same prompt.
func TestScreenDoubtSurvivesLateRedaction(t *testing.T) {
	screen, _, prompt := ompApproval(t)
	tm := &typedTmux{screen: screen}
	cfg := Config{Tmux: tm, Pub: &fakePub{}, Path: keptPath(t)}
	st := kept(t, cfg)
	e := openScreenEntry(t, st, typedSession, prompt)
	if !keepable(e) {
		t.Fatal("expected an ordinary screen request before the hook")
	}
	markScreenInDoubt(t, st, e)
	i := inspection.New(wire.SubjectCommand, "example --token "+strings.Repeat("x", 26), wire.SourceHook)
	next := st.OpenFromHook(t.Context(), typedSession, wire.HookEvent{Agent: "claude", Data: wire.HookData{Inspection: i}})
	if next.RequestID == "" || next.RequestID == e.a.RequestID || next.Inspection == nil || !next.Inspection.Redacted {
		t.Fatal("hook did not replace the prompt with a masked request")
	}
	wantOnlyScreenMark(t, st, prompt)
	after := kept(t, cfg)
	again := openScreenEntry(t, after, typedSession, prompt)
	if end, why := after.AnswerTyped(t.Context(), typed(again.a.RequestID, 1)); end != TypedNone || why != TypedInDoubt {
		t.Fatalf("desktop retry after redaction: %v %q", end, why)
	}
	wantKeys(t, tm.keys())
	wantOnlyScreenMark(t, after, prompt)

	after.PromptGone(t.Context(), typedSession)
	after.Flush()
	if _, err := os.Stat(cfg.Path); !os.IsNotExist(err) {
		t.Fatal("the lost prompt left a screen mark")
	}
	fresh := openScreenEntry(t, after, typedSession, prompt)
	if err := after.Answer(t.Context(), fresh.a.RequestID, "option:1", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, tm.keys(), []string{"Enter"})
}

// The fingerprint folds spaces. The drawing distinguishes the new
// command even if the previous one disappeared while the helper was down.
func TestScreenDoubtUsesTheDrawingAfterRestart(t *testing.T) {
	first, p := maskedOMP(t, " ")
	second, q := maskedOMP(t, "  ")
	if p.Fingerprint != q.Fingerprint || detect.Drawn(p.Snippet, p) == detect.Drawn(q.Snippet, q) {
		t.Fatal("need two drawings with the same fingerprint")
	}
	tm := &typedTmux{screen: first}
	cfg := Config{Tmux: tm, Pub: &fakePub{}, Path: keptPath(t)}
	st := kept(t, cfg)
	markScreenInDoubt(t, st, openScreenEntry(t, st, typedSession, p))
	wantOnlyScreenMark(t, st, p)
	tm.show(second)
	after := kept(t, cfg)
	e := openScreenEntry(t, after, typedSession, q)
	if end, why := after.AnswerTyped(t.Context(), typed(e.a.RequestID, 1)); end != TypedTaken {
		t.Fatalf("new command: %v %q", end, why)
	}
	wantKeys(t, tm.keys(), []string{"Enter"})
}

// The old session has not yet been read. A first answer in another
// session must not generate a new key that would invalidate the old mark.
func TestMissingScreenKeyCannotBeReplacedFromAnotherSession(t *testing.T) {
	screen, p := maskedOMP(t, " ")
	tm := &typedTmux{screen: screen}
	cfg := Config{Tmux: tm, Pub: &fakePub{}, Path: keptPath(t)}
	st := kept(t, cfg)
	markScreenInDoubt(t, st, openScreenEntry(t, st, typedSession, p))
	wantOnlyScreenMark(t, st, p)
	key := cfg.Path + ".screen-key"
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	after := kept(t, cfg)
	other := openScreenEntry(t, after, "s_other", p)
	if err := after.keyingOn(t.Context(), other); err == nil {
		t.Error("a new answer replaced the missing key")
	}
	after.keyingDone(other, false)
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Fatal("a replacement key was installed")
	}
	same := openScreenEntry(t, after, typedSession, p)
	wantUnconfirmed(t, after.Answer(t.Context(), same.a.RequestID, "option:1", wire.ByPhone))
	wantKeys(t, tm.keys())
	wantOnlyScreenMark(t, after, p)
}

func TestMaskedScreenExplainsAPublicRunFolder(t *testing.T) {
	screen, p := maskedOMP(t, " ")
	tm := &typedTmux{screen: screen}
	path := keptPath(t)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	s := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path, Logf: func(format string, args ...any) { fmt.Fprintf(&log, format, args...) }})
	e := openScreenEntry(t, s, typedSession, p)
	id := e.a.RequestID
	if end, why := s.AnswerTyped(t.Context(), typed(id, 1)); end != TypedNone || why != TypedUnavailable {
		t.Fatalf("desktop: %v, %q", end, why)
	}
	if !strings.Contains(log.String(), "0700") || strings.Contains(log.String(), dir) {
		t.Fatal("expected a path-free diagnostic in the helper log")
	}
	if err := s.Answer(t.Context(), id, "option:1", wire.ByPhone); err == nil || !strings.Contains(err.Error(), "0700") || strings.Contains(err.Error(), dir) {
		t.Fatal("expected a private-folder hint on the phone")
	}
	wantKeys(t, tm.keys())
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Answer(t.Context(), id, "option:1", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, tm.keys(), []string{"Enter"})
}
