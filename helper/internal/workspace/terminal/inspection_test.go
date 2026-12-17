package terminal

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

func TestInspectionReachesWorkspaceWithoutSubjectFormatting(t *testing.T) {
	start := "  > cat <<'END'\n\t\x1b\u202e\n\n   sample  \nEND\n"
	text := start + strings.Repeat("x", wire.MaxInspectionBytes-len(start)-2) + "  "
	for _, kind := range []string{wire.SubjectCommand, wire.SubjectFile, wire.SubjectURL, wire.SubjectText} {
		t.Run(kind, func(t *testing.T) {
			a := wire.Approval{Title: "Allow?", Subject: &wire.Subject{Kind: kind, Text: "short"},
				Inspection: &wire.Inspection{Kind: kind, Text: text, Source: wire.SourceHook, OmittedBytes: 9, Redacted: true}}
			action := openOf(t, a).Action
			if action.Kind != kind || action.Source != wire.SourceHook || !action.Redacted || action.OmittedBytes != 9 {
				t.Fatal("lost inspection evidence")
			}
			if kind == wire.SubjectCommand {
				if action.Target != "shop" || action.Command != text {
					t.Fatal("changed the directory or command")
				}
			} else if action.Target != text || action.Command != "" {
				t.Fatal("changed the target")
			}
			a.Inspection = nil
			if old := openOf(t, a).Action; old.Source != "" || old.Redacted || old.OmittedBytes != 0 {
				t.Fatal("invented evidence for a legacy summary")
			}
		})
	}
}

func TestInspectionCannotReplaceOrChangeTheProofForTyping(t *testing.T) {
	a, _ := claudeApproval(t, recordedClaude(t))
	i := wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: a.Command}
	a.Inspection = &i
	o := openOf(t, a)
	if why, _ := TypedOffer(a); why != "" || !SameApproval(o, a) {
		t.Fatal("the original verified command must still be offered")
	}
	other := a
	other.Command = ""
	if why, _ := TypedOffer(other); why == "" || SameApproval(o, other) {
		t.Fatal("display text replaced missing proof")
	}
	for name, mutate := range map[string]func(*wire.Inspection){
		"text":      func(i *wire.Inspection) { i.Text += " " },
		"kind":      func(i *wire.Inspection) { i.Kind = wire.SubjectFile },
		"omission":  func(i *wire.Inspection) { i.OmittedBytes = 1 },
		"redaction": func(i *wire.Inspection) { i.Redacted = true },
	} {
		t.Run(name, func(t *testing.T) {
			b, changed := a, i
			mutate(&changed)
			b.Inspection = &changed
			if why, _ := TypedOffer(b); why == "" || SameApproval(o, b) {
				t.Fatal("a different or partial display still permits typing")
			}
		})
	}
	for _, source := range []*wire.Inspection{nil, {Kind: i.Kind, Text: i.Text, Source: wire.SourceScreen}} {
		b := a
		b.Inspection = source
		if SameApproval(o, b) {
			t.Fatal("stale answer after a change of provenance")
		}
	}
}

func TestInspectionCannotRenameTheFileForTyping(t *testing.T) {
	a := wire.Approval{Title: "Edit?", Path: "/project/A", Change: "diff",
		Options:    []wire.Option{{N: 1, Label: "Yes"}},
		Inspection: &wire.Inspection{Kind: wire.SubjectFile, Source: wire.SourceHook, Text: "/project/A"}}
	o := openOf(t, a)
	if o.Action.Target != a.Path || o.Action.Source != wire.SourceHook || !SameApproval(o, a) {
		t.Fatal("lost the verified path")
	}
	a.Path = "/project/B"
	if SameApproval(o, a) {
		t.Fatal("display path replaced changed proof")
	}
}
