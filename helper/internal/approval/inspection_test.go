package approval

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestLegacyDetailWarnsBeforeAndAfterAChangedPreview(t *testing.T) {
	for _, text := range []string{"echo one\n\necho two", "one\ntwo\nthree\nfour", strings.Repeat("界", 256) + "\nsecond", strings.Repeat("界", 6000), ">out", "a  b", "x\ty", "x\u202ey", "x\u200by", "x\u0000y", "x\u2060y", "x\ry", "x\u034fy", "x\ufe0fy", "x\u3164y", "x\u00a0y", "🐢\u200dy"} {
		i := inspection.New(wire.SubjectCommand, text, wire.SourceHook)
		detail := legacyDetail(*i)
		if !strings.HasSuffix(detail, wire.InspectionWarning) || !strings.Contains(strings.Split(detail, "\n")[0], " · ") || detect.CleanLine(detail) != detail || utf8.RuneCountInString(detail) > wire.MaxDetail {
			t.Errorf("missing preview warning or legacy cleaning changed it (%d bytes)", len(text))
		}
		if !strings.HasPrefix(text, i.Text) || len(i.Text)+i.OmittedBytes != len(text) || len(i.Text) > wire.MaxInspectionBytes || !utf8.ValidString(i.Text) {
			t.Error("incorrect prefix")
		}
	}
	const text = "echo one\necho two"
	if legacyDetail(*inspection.New(wire.SubjectCommand, text, wire.SourceHook)) != text {
		t.Error("lost a complete command")
	}
}

func TestChangedInspectionRefusesThePreviousAnswer(t *testing.T) {
	const sid = "s_aaaaaaaaaa"
	f := &fakeTmux{screen: bashPrompt}
	pub := &fakePub{}
	st := New(Config{Tmux: f, Pub: pub})
	p, _ := detect.Detect(bashPrompt)
	st.PromptSeen(context.Background(), sid, p)
	old := st.Pending(sid)[0]
	if old.Inspection == nil || old.Inspection.Source != wire.SourceScreen || old.Detail == nil || !strings.HasSuffix(*old.Detail, wire.InspectionWarning) {
		t.Fatal("screen summary presented as a complete command")
	}
	for _, text := range []string{p.Subject.Text, strings.Replace(p.Subject.Text, " &&", "  &&", 1)} {
		ev := claudeHook(text)
		ev.Data.Inspection = inspection.New(wire.SubjectCommand, text, wire.SourceHook)
		a := st.OpenFromHook(context.Background(), sid, ev)
		pub.mu.Lock()
		closed := pub.events[len(pub.events)-2].payload.(wire.ApprovalClosedEvent)
		opened := pub.events[len(pub.events)-1].payload.(wire.ApprovalOpenEvent)
		pub.mu.Unlock()
		if !closed.Replaced || closed.RequestID != old.RequestID || closed.ReplacedBy != a.RequestID || opened.Replaces != old.RequestID {
			t.Fatal("sender cannot tell the replacement belongs to the same prompt")
		}
		if a.RequestID == old.RequestID || a.Inspection == nil || a.Inspection.Text != text || len(st.Pending(sid)) != 1 {
			t.Fatal("new evidence did not replace the offer")
		}
		if err := st.Answer(context.Background(), old.RequestID, wire.DecisionApprove, wire.ByPhone); err == nil || sentKeys(f) != 0 {
			t.Fatal("a stale approval sent keys")
		}
		if again := st.OpenFromHook(context.Background(), sid, ev); again.RequestID != a.RequestID {
			t.Fatal("identical evidence opened a new request")
		}
		old = a
	}
}

func TestOnlyAnOfferedAskCanNameItsSessionsDialogOnClose(t *testing.T) {
	sid, other := "s_aaaaaaaaaa", "s_bbbbbbbbbb"
	st, pub := newStore(t, &fakeTmux{screen: bashPrompt})
	p, _ := detect.Detect(bashPrompt)
	st.PromptSeen(t.Context(), sid, p)
	dialog := st.Pending(sid)[0]
	for _, tc := range []struct {
		session, offer, next, want string
	}{
		{sid, "first", dialog.RequestID, dialog.RequestID},
		{sid, "second", "", ""},
		{other, "different-session", dialog.RequestID, ""},
		{sid, "", dialog.RequestID, ""},
	} {
		ask, _ := st.OpenAsk(t.Context(), wire.AskParams{SessionID: &tc.session, OfferID: tc.offer, Title: dialog.Title})
		st.CloseGone(ask.RequestID, tc.next)
		pub.mu.Lock()
		closed := pub.events[len(pub.events)-1].payload.(wire.ApprovalClosedEvent)
		pub.mu.Unlock()
		if closed.RequestID != ask.RequestID || closed.Resolution != wire.ResolutionGone || closed.ReplacedBy != tc.want || closed.Replaced {
			t.Fatalf("ask close %+v, want replacement %q and an ordinary push clear", closed, tc.want)
		}
		data, err := json.Marshal(closed)
		if err != nil || strings.Contains(string(data), `"replacedBy"`) != (tc.want != "") {
			t.Fatalf("wire close %s, %v", data, err)
		}
	}
}

func TestInspectionSurvivesRestoreWithoutLosingTheCommand(t *testing.T) {
	screen, cmd := wrappedRecording(t, "e1")
	cfg := Config{Path: keptPath(t), Tmux: &typedTmux{screen: screen}, Pub: &fakePub{}}
	st := kept(t, cfg)
	p, _ := detect.Detect(screen)
	st.PromptSeen(context.Background(), typedSession, p)
	before := st.Pending(typedSession)[0]
	st.CommandAsked(typedSession, cmd)
	a := st.Pending(typedSession)[0]
	if a.RequestID == before.RequestID || a.Inspection == nil || a.Inspection.Text != cmd || a.Inspection.Source != wire.SourceHook {
		t.Fatal("the verified command did not supersede its preview")
	}
	st.Flush()
	againStore := kept(t, cfg)
	again := againStore.Pending(typedSession)
	againStore.mu.Lock()
	entry := againStore.entries[a.RequestID]
	held := entry != nil && len(entry.retired) == 1 && entry.retired[0] == before.RequestID
	againStore.mu.Unlock()
	if !held {
		t.Fatal("lost the notification to clear at the real close")
	}
	if len(again) != 1 || again[0].RequestID != a.RequestID || !sameInspection(a.Inspection, again[0].Inspection) {
		t.Fatal("lost evidence on restart")
	}
}

func TestOldNotificationWithoutASubjectCannotAnswerAfterUpdate(t *testing.T) {
	b, err := os.ReadFile("../detect/testdata/copilot/real-run-command-80x24.txt")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := detect.Detect(string(b))
	if !ok || p.Subject != nil || p.Kind != detect.KindPermission {
		t.Fatal("expected a permission with no subject")
	}
	f := &fakeTmux{screen: string(b)}
	cfg := Config{Tmux: f, Pub: &fakePub{}, Path: keptPath(t)}
	st := kept(t, cfg)
	st.PromptSeen(context.Background(), typedSession, p)
	st.Flush()
	b, err = os.ReadFile(cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	var old persisted
	if json.Unmarshal(b, &old) != nil || len(old.Approvals) != 1 {
		t.Fatal("approval missing")
	}
	old.Inspected = false
	a := &old.Approvals[0].Approval
	a.Detail, a.Inspection = nil, nil
	b, err = json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(cfg.Path, b, 0600); err != nil {
		t.Fatal(err)
	}
	again := kept(t, cfg)
	got := again.Pending(typedSession)
	if len(got) != 1 || got[0].RequestID == a.RequestID || got[0].Detail == nil || !strings.HasSuffix(*got[0].Detail, wire.InspectionWarning) {
		t.Fatal("unmarked approval survived")
	}
	if again.Answer(context.Background(), a.RequestID, wire.DecisionApprove, wire.ByPhone) == nil || sentKeys(f) != 0 {
		t.Fatal("old notification could answer")
	}
}

func TestLateCommandDoesNotReopenAnUnconfirmedAnswer(t *testing.T) {
	screen, cmd := wrappedRecording(t, "e1")
	st := New(Config{Tmux: &typedTmux{screen: screen}, Pub: &fakePub{}})
	p, _ := detect.Detect(screen)
	st.PromptSeen(context.Background(), typedSession, p)
	id := st.Pending(typedSession)[0].RequestID
	st.mu.Lock()
	e := st.entries[id]
	st.mu.Unlock()
	if err := st.keyingOn(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	st.CommandAsked(typedSession, cmd)
	st.keyingDone(e, true)
	got := st.Pending(typedSession)
	if len(got) != 1 || got[0].RequestID != id {
		t.Fatal("changed a request while sending a key")
	}
	wantUnconfirmed(t, st.Answer(context.Background(), id, wire.DecisionApprove, wire.ByPhone))
}

func TestScreenInspectionDoesNotRepeatHiddenText(t *testing.T) {
	value := strings.Repeat("x", 26)
	screen := strings.Replace(bashPrompt, "rm -rf ./build && make", "example --token "+value, 1)
	p, ok := detect.Detect(screen)
	if !ok {
		t.Fatal("no dialog")
	}
	st := New(Config{Tmux: &fakeTmux{screen: screen}, Pub: &fakePub{}})
	st.PromptSeen(context.Background(), typedSession, p)
	a := st.Pending(typedSession)[0]
	b, err := json.Marshal(a)
	if err != nil || a.Inspection == nil || !a.Inspection.Redacted || strings.Contains(string(b), value) || a.Answerable != nil && !*a.Answerable ||
		a.Detail == nil || !strings.HasPrefix(*a.Detail, "Hidden text") {
		t.Fatal("ordinary masked argument leaked or lost the marked app answer")
	}
}

func TestBlockingHookKeepsTargetBesideTitle(t *testing.T) {
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	cmd := ">out\n\necho three\necho four"
	i := inspection.New(wire.SubjectCommand, cmd, wire.SourceHook)
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{Title: "Allow Bash", Inspection: i, Options: []string{"Allow", "Deny"}})
	if a.Inspection == nil || a.Inspection.Text != cmd || a.Detail == nil || !strings.HasSuffix(*a.Detail, wire.InspectionWarning) {
		t.Fatal("blocking hook lost the command or preview warning")
	}
}

func TestOMPDialogProvesTheShortCommandWhole(t *testing.T) {
	const cmd = "echo hello"
	screen := ompScreen(t, cmd)
	st := New(Config{Tmux: &fakeTmux{}, Pub: &fakePub{}})
	a := wire.Approval{Agent: "omp", Snippet: screen, SessionID: new("s_aaaaaaaaaa")}
	st.shownFor(*a.SessionID, &a)
	inspect(&a)
	if a.Inspection == nil || a.Inspection.Source != wire.SourceDialog || a.Detail == nil || *a.Detail != cmd {
		t.Fatal("whole OMP command treated as a preview")
	}
}

func TestMaskSwallowingAnotherCommandLeavesItAtTheTerminal(t *testing.T) {
	for _, text := range []string{"example --token demo;echo next", "example --token demo$(date)", "example --token demo|cat"} {
		a := wire.Approval{Inspection: inspection.New(wire.SubjectCommand, text, wire.SourceHook)}
		inspect(&a)
		if a.Answerable == nil || *a.Answerable {
			t.Fatal("a shell operation can disappear into a mask")
		}
	}
	a := wire.Approval{Inspection: inspection.Missing()}
	inspect(&a)
	if a.Answerable != nil || a.Detail == nil || !strings.HasPrefix(*a.Detail, "No request text") || !strings.HasSuffix(*a.Detail, wire.InspectionWarning) {
		t.Fatal("title-only tool lost the warning or its answer")
	}
}

// The engine can close its ask after the dialog has already been republished
// with fuller evidence. Only that dialog's current ID can take its place.
func TestALateAskCloseFollowsTheDialogsNewInspection(t *testing.T) {
	sid := "s_aaaaaaaaaa"
	st, pub := newStore(t, &fakeTmux{screen: bashPrompt})
	p, _ := detect.Detect(bashPrompt)
	st.PromptSeen(t.Context(), sid, p)
	dialog := st.Pending(sid)[0]
	ask, _ := st.OpenAsk(t.Context(), wire.AskParams{SessionID: &sid, OfferID: "offer", Title: dialog.Title})
	ev := claudeHook(p.Subject.Text)
	ev.Data.Inspection = inspection.New(wire.SubjectCommand, p.Subject.Text, wire.SourceHook)
	fresh := st.OpenFromHook(t.Context(), sid, ev)
	if fresh.RequestID == dialog.RequestID {
		t.Fatal("the inspection did not replace the dialog")
	}
	st.CloseGone(ask.RequestID, dialog.RequestID)
	pub.mu.Lock()
	defer pub.mu.Unlock()
	close := pub.events[len(pub.events)-1].payload.(wire.ApprovalClosedEvent)
	if close.RequestID != ask.RequestID || close.ReplacedBy != fresh.RequestID || close.Replaced {
		t.Fatalf("late ask close %+v, want replacement %q", close, fresh.RequestID)
	}
}
