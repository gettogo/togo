package push

import (
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// The old subject is intentionally untrustworthy. A client preferring
// it over the body would show the wrong command on its lock screen.
func inspectedOpen(i wire.Inspection, detail string) wire.Event {
	ev := withSubject(approvalOpen("r_abcdefghij"), wire.SubjectCommand, "old preview")
	pl := ev.Payload.(wire.ApprovalOpenEvent)
	pl.Approval.Inspection = &i
	pl.Approval.Detail = &detail
	pl.Approval.AllowText = true
	ev.Payload = pl
	return ev
}

func TestInspectionPushAndReminderOnPhoneAndWatch(t *testing.T) {
	e := newRemindEnv(t)
	e.pairWith(t, "w_watch", func(p *wire.PairParams) { p.Platform = wire.PlatformWatch })
	i := wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceScreen, Text: "echo one"}
	const preview = "Screen preview · echo one"
	e.handle(inspectedOpen(i, preview+"\n"+wire.InspectionWarning))
	e.fire()
	got := e.relay.received()
	if len(got) != 4 {
		t.Fatalf("got %d deliveries, want one push and one reminder per device", len(got))
	}
	seen := map[string]bool{}
	for _, p := range got {
		id := e.opener(t, p.Ciphertext)
		msg := e.open(t, p.Ciphertext, id)
		if (id == "w_watch") != (p.Target == targetWatch) {
			t.Fatal("wrong Watch target")
		}
		if msg.Kind != wire.PushNeedsYou || msg.RequestID != "r_abcdefghij" || msg.Title != wire.InspectionWarning ||
			msg.Body != preview || msg.Subject != nil || len(msg.Options) != 0 || msg.AllowText {
			t.Fatal("a preview replaced the warning or offered an answer")
		}
		if renderNotification(msg).Category != "togo.info" {
			t.Fatal("notification has an action")
		}
		if msg.Reminder {
			id += "/reminder"
		}
		if seen[id] {
			t.Fatalf("duplicate delivery for %s", id)
		}
		seen[id] = true
	}
}

func TestOnlyWatchCanAnswerWhenLiveActivityMayHideCommand(t *testing.T) {
	e := newEnv(t, 0)
	e.pairWith(t, "dev_a", func(p *wire.PairParams) { p.LiveActivityStartToken = startToken })
	e.pairWith(t, "w_watch", func(p *wire.PairParams) { p.Platform = wire.PlatformWatch })
	i := wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: "npm test"}
	e.handle(inspectedOpen(i, i.Text))
	la, _ := e.livePushes()
	if len(la) != 1 {
		t.Fatalf("got %d activities, want a start", len(la))
	}
	c := e.liveCtx(t, la[0], "dev_a")
	if c.Answer != "" || c.Ask != wire.InspectionWarning || c.Subject == nil || c.Subject.Text != i.Text {
		t.Fatal("Live Activity offered an answer or lost the short command")
	}
	// A phone's Live Activity stands in for the alert. Its silent
	// fallback cannot re-enable Live buttons. The Watch gets the complete command.
	var phone, watch bool
	for _, p := range e.relay.received() {
		if p.Kind == relayLiveActivity {
			continue
		}
		id := e.opener(t, p.Ciphertext)
		msg := e.open(t, p.Ciphertext, id)
		if msg.Subject == nil || msg.Subject.Text != i.Text || msg.Body != i.Text {
			t.Fatal("lost the short command")
		}
		if id == "dev_a" && (len(msg.Options) != 0 || msg.AllowText) {
			t.Fatal("the fallback can arm the Live Activity")
		}
		if id == "w_watch" && len(msg.Options) == 0 {
			t.Fatal("the Watch lost the visible command's answers")
		}
		phone = phone || id == "dev_a" && p.Kind == relayBackground
		watch = watch || id == "w_watch" && p.Kind == relayAlert
	}
	if !phone || !watch {
		t.Fatal("missing phone fallback or Watch alert")
	}
}

func TestInspectionNeverUsesTheLegacySubject(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target wire.Inspection
		body   string
	}{
		{"two lines", wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: "echo one\necho two"}, "echo one\necho two"},
		{"folded", wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: "echo\tone"}, ""},
		{"invisible", wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: "echo\u200bone"}, ""},
		{"long", wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: strings.Repeat("a", wire.MaxBody+1)}, ""},
		{"redacted", wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: "echo one", Redacted: true}, ""},
		{"missing bytes", wire.Inspection{Kind: wire.SubjectFile, Source: wire.SourceHook, Text: "app.go", OmittedBytes: 12}, ""},
		{"URL", wire.Inspection{Kind: wire.SubjectURL, Source: wire.SourceHook, Text: "https://example.org/?q=test"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := inspectedOpen(tc.target, "old preview").Payload.(wire.ApprovalOpenEvent).Approval
			exp := a.CreatedAt.Add(15 * time.Minute)
			a.ExpiresAt = &exp
			var p wire.PushPlaintext
			approvalPlaintext(&p, a)
			c := requestContext(a)
			if p.Title != wire.InspectionWarning || p.Subject != nil || p.Body != tc.body || len(p.Options) != 0 ||
				p.AllowText || c.Ask != wire.InspectionWarning || c.Subject != nil || c.Answer != "" {
				t.Fatal("untrusted subject or answer on a preview")
			}
			if p.Expires != exp.Unix() || c.Expires != exp.Unix() {
				t.Fatal("lost request deadline")
			}
		})
	}
}

func TestOrdinaryAskStillAnswersFromPush(t *testing.T) {
	a := approvalOpen("r_abcdefghij").Payload.(wire.ApprovalOpenEvent).Approval
	a.Source, a.AllowText = wire.SourceAsk, true
	var p wire.PushPlaintext
	approvalPlaintext(&p, a)
	if p.Title != a.Title || len(p.Options) != len(a.Options) || !p.AllowText || requestContext(a).Answer != liveAnswerApproveDeny {
		t.Fatal("ordinary ask lost its buttons or reply")
	}
}

func TestOnlyAnIntactSingleLineCommandKeepsNotificationButtons(t *testing.T) {
	for _, tc := range []struct {
		text   string
		answer bool
	}{
		{"npm test", true}, {strings.Repeat("a", 80), true}, {strings.Repeat("a", 81), false},
		{"one\ntwo", false}, {"  one", false}, {"one  two", false}, {">write", false}, {"one\ttwo", false}, {"one\u2066two", false}, {"one\u034ftwo", false},
	} {
		i := wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: tc.text}
		a := inspectedOpen(i, i.Text).Payload.(wire.ApprovalOpenEvent).Approval
		var p wire.PushPlaintext
		approvalPlaintext(&p, a)
		if (len(p.Options) > 0) != tc.answer || p.AllowText != tc.answer {
			t.Errorf("unexpected actions for %q", tc.text)
		}
		if tc.answer && (p.Subject == nil || p.Subject.Text != tc.text || p.Body != tc.text || p.Title != a.Title) {
			t.Fatal("an answerable command must be visible in full")
		}
	}
}
