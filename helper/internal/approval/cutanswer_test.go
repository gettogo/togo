package approval

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A request that does not show all it asks for takes a deny and nothing
// that lets it run, whatever the client offered: an old app draws every
// button.
func TestARequestNotShownWholeTakesOnlyADeny(t *testing.T) {
	targets := map[string]*wire.Inspection{
		"missing": inspection.Missing(),
		"cut":     {Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceHook, OmittedBytes: 1},
	}
	open := func(t *testing.T, i *wire.Inspection) (*Store, wire.Approval, <-chan string) {
		st, _ := newStore(t, &fakeTmux{})
		a, ch := st.OpenAsk(context.Background(), wire.AskParams{Title: "Run it?", Options: []string{"Run", "Always run", "Refuse"},
			Approve: "Run", Deny: "Refuse", AllowText: true, Inspection: i})
		return st, a, ch
	}
	for name, i := range targets {
		for _, raw := range []string{"approve", "option:1", "option:2", "text:go ahead"} {
			t.Run(name+"/"+raw, func(t *testing.T) {
				st, a, ch := open(t, i)
				err := st.Answer(context.Background(), a.RequestID, raw, wire.ByPhone)
				var bad *session.InvalidParamsError
				if !errors.As(err, &bad) || bad.Msg != inspection.NotWhole || !errors.Is(err, ErrNotWhole) {
					t.Fatalf("answered with %v", err)
				}
				if len(ch) != 0 || len(st.Pending("")) != 1 {
					t.Fatal("the refused answer went out or closed the request")
				}
				// It can still be denied.
				if err := st.Answer(context.Background(), a.RequestID, "deny", wire.ByPhone); err != nil || <-ch != "Refuse" {
					t.Fatalf("not denied after the refusal: %v", err)
				}
			})
		}
		t.Run(name+"/deny by its option", func(t *testing.T) {
			st, a, ch := open(t, i)
			if err := st.Answer(context.Background(), a.RequestID, "option:3", wire.ByPhone); err != nil || <-ch != "Refuse" {
				t.Fatalf("not denied: %v", err)
			}
		})
	}
	whole := &wire.Inspection{Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceHook}
	for name, i := range map[string]*wire.Inspection{"no inspection": nil, "whole": whole} {
		for raw, want := range map[string]string{"approve": "Run", "option:1": "Run", "option:2": "Always run", "text:go ahead": "go ahead", "deny": "Refuse"} {
			t.Run(name+"/"+raw, func(t *testing.T) {
				st, a, ch := open(t, i)
				if err := st.Answer(context.Background(), a.RequestID, raw, wire.ByPhone); err != nil || <-ch != want {
					t.Fatalf("not answered as before: %v", err)
				}
			})
		}
	}
}

// A target hidden whole is held at the terminal already; the rule itself
// lets nothing but a deny through.
func TestAHiddenTargetIsNeverAllowed(t *testing.T) {
	hidden := &wire.Inspection{Kind: wire.SubjectCommand, Text: redact.Marker, Source: wire.SourceHook, Redacted: true}
	st, _ := newStore(t, &fakeTmux{})
	a, ch := st.OpenAsk(context.Background(), wire.AskParams{Title: "Run it?", Options: []string{"Run", "Refuse"}, Approve: "Run", Deny: "Refuse", Inspection: hidden})
	if err := st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone); err == nil || len(ch) != 0 {
		t.Fatalf("a hidden target was allowed: %v", err)
	}
	for role, want := range map[string]bool{wire.RoleApprove: false, wire.RoleApproveAlways: false, wire.RoleOther: false, wire.RoleDeny: true} {
		if got := mayDecide(hidden, wire.Decision{Kind: wire.DecisionOption, N: 1}, &wire.Option{N: 1, Role: role}); got != want {
			t.Errorf("%s: %v", role, got)
		}
	}
	if !mayDecide(hidden, wire.Decision{Kind: wire.DecisionDeny}, nil) || mayDecide(hidden, wire.Decision{Kind: wire.DecisionText, Text: "ok"}, nil) {
		t.Error("a deny is refused, or words are taken")
	}
	// Some text hidden inside a command that is otherwise whole.
	part := &wire.Inspection{Kind: wire.SubjectCommand, Text: "KEY=" + redact.Marker + " make", Source: wire.SourceHook, Redacted: true}
	if !mayDecide(part, wire.Decision{Kind: wire.DecisionApprove}, nil) {
		t.Error("a command with a hidden value cannot be allowed any more")
	}
}

// A dialog read off the screen in part gets no key but its deny.
func TestACutDialogGetsNoApprovingKey(t *testing.T) {
	const row = "   $ touch x.txt\n"
	recorded, _ := capture(t, "cline/real-permission-command.txt")
	screen := strings.Replace(recorded, row, "   $ touch x.t…\n", 1)
	p, ok := detect.Detect(screen)
	if !ok || p.Subject == nil || p.Subject.Omitted == 0 {
		t.Fatalf("not a cut dialog: %+v", p.Subject)
	}
	f := &fakeTmux{screen: screen}
	st, _ := newStore(t, f)
	st.PromptSeen(context.Background(), sess, p)
	id := st.Pending(sess)[0].RequestID
	for _, raw := range []string{"approve", "option:1"} {
		if err := st.Answer(context.Background(), id, raw, wire.ByPhone); err == nil || sentKeys(f) != 0 {
			t.Errorf("%s: %v, %d keys", raw, err, sentKeys(f))
		}
	}
	_ = st.Answer(context.Background(), id, "deny", wire.ByPhone)
	if sentKeys(f) != 1 || !slices.Equal(p.Keys[2], []string{"n"}) {
		t.Errorf("deny sent %d keys", sentKeys(f))
	}
}

// The workspace's typed answer follows the same rule in the store.
func TestATypedAnswerToACutDialogIsOnlyADeny(t *testing.T) {
	recorded, _ := capture(t, "crush/real-long-tall-47x40.txt")
	for n, want := range map[int]int{1: 0, 2: 0, 3: 1} {
		tm := &typedTmux{screen: recorded}
		st, a := typedOn(t, tm, nil)
		end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, n))
		if len(tm.keys()) != want || want == 0 && (end != TypedNone || why != TypedTerminal) {
			t.Errorf("option %d: %v %q, keys %q", n, end, why, tm.keys())
		}
	}
}
