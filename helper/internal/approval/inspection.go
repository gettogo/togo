package approval

import (
	"cmp"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Keep the short subject for dialog matching. Never reconstruct a hook
// input from it, including for a hook sent by an older executable.
func withSubject(a *wire.Approval, s *wire.Subject) {
	if s == nil || s.Validate() != nil {
		return
	}
	v := *s
	d := truncate(v.Text, wire.MaxDetail)
	a.Subject, a.Detail = &v, &d
}

// inspect is run after collecting both sources. Only a uniquely matched
// command or edit has authority to replace what the permission hook sent.
// The screen alone can never tell us what was beyond its edge.
func inspect(a *wire.Approval) {
	if a.SignIn != nil || a.Source == wire.SourceAsk && a.Inspection == nil {
		return
	}
	switch {
	case a.Command != "":
		source := wire.SourceHook
		if a.Agent == "omp" {
			source = wire.SourceDialog
		}
		a.Inspection = inspection.New(wire.SubjectCommand, a.Command, source)
	case a.Path != "":
		a.Inspection = inspection.New(wire.SubjectFile, a.Path, wire.SourceHook)
	case a.Inspection == nil && a.Subject != nil && a.Subject.Kind != wire.SubjectText:
		a.Inspection = screenTarget(*a.Subject)
	}
	if a.Inspection == nil || a.Inspection.Source == wire.SourceScreen {
		if command := detect.VerifiedDialogCommand(a.Agent, a.Snippet); command != "" {
			a.Inspection = inspection.New(wire.SubjectCommand, command, wire.SourceDialog)
		}
	}
	if i := a.Inspection; i != nil && a.Elsewhere != i.Elsewhere || i != nil && a.Place != i.Place {
		placed := *i // the one before may be compared with it
		placed.Place, placed.Elsewhere = a.Place, a.Elsewhere
		a.Inspection = &placed
	}
	if i := a.Inspection; i != nil {
		// The pane and earlier summaries may repeat a hidden value.
		// Do not let an older client prefer them to the marked preview.
		if i.Redacted {
			a.Subject = nil
			a.Title = redact.String(a.Title)
			a.Snippet = ""
			if inspection.TerminalOnly(i) {
				a.Answerable = notAnswerable()
			}
		}
		d := legacyDetail(*i)
		a.Detail = &d
	}
}

// Older clients clean whitespace, strip leading menu cursors and show
// only the first few lines. Put the warning before the preview as well
// as the instruction at the end, within the old 256-scalar limit.
func legacyDetail(i wire.Inspection) string {
	text := i.Text
	var visible strings.Builder
	for _, r := range text {
		switch {
		case r == '\n':
			visible.WriteRune(r)
		case wire.HiddenInCommand(r):
			fmt.Fprintf(&visible, "[U+%04X]", r)
		default:
			visible.WriteRune(r)
		}
	}
	preview := visible.String()
	var reason string
	switch {
	case i.PlaceCut:
		reason = "Where it runs is not known"
	case i.Elsewhere:
		reason = "Runs in another folder or with its own variables"
	case i.Redacted:
		reason = "Hidden text"
	case i.OmittedUnknown && i.Kind == wire.SubjectCommand:
		reason = "Part of this command is not shown"
	case i.OmittedUnknown:
		reason = "Part of this request is not shown"
	case i.OmittedBytes == 1:
		reason = "1 byte missing"
	case i.OmittedBytes > 0:
		reason = fmt.Sprintf("%d bytes missing", i.OmittedBytes)
	case i.Source == wire.SourceMissing:
		return i.Text + "\n" + wire.InspectionWarning
	case !i.CompleteSource():
		reason = "Screen preview"
	case utf8.RuneCountInString(preview) > wire.MaxDetail:
		reason = "Partial text"
	case preview != text || detect.CleanLine(preview) != text:
		reason = "Formatting changed"
	default:
		return text
	}
	prefix, suffix := reason+" · ", "\n"+wire.InspectionWarning
	line := strings.Join(strings.Fields(preview), " ")
	return prefix + truncate(line, wire.MaxDetail-utf8.RuneCountInString(prefix+suffix)) + suffix
}

// A version-one answer names only an id. Never reuse it for different
// evidence. Keep the closed entry intact for an answer already waiting
// on the pane lock. Carry over uncertainty and the original expiry.
func (s *Store) republishLocked(e *entry, before *wire.Inspection) *entry {
	inspect(&e.a)
	var replaced string
	if !sameInspection(before, e.a.Inspection) {
		replaced = e.a.RequestID
		next := *e
		next.retired = append(e.retired, replaced)
		next.a.RequestID = s.cfg.NewID()
		s.closeEventLocked(e, wire.ApprovalClosedEvent{
			Resolution: wire.ResolutionGone, Replaced: true, ReplacedBy: next.a.RequestID,
		})
		next.restored = false
		e = &next
		s.entries[e.a.RequestID] = e
		s.expireAfterLocked(e.a.RequestID, e, s.cfg.TTL)
	}
	event := openEvent(e)
	event.Replaces = replaced
	s.cfg.Pub.Publish(wire.EventApprovalOpen, e.a.SessionID, event)
	return e
}

func sameInspection(a, b *wire.Inspection) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// screenTarget is a subject read off the screen, with what is known to be
// missing from it: the apps offer no approval for a target that is cut.
func screenTarget(s wire.Subject) *wire.Inspection {
	i := inspection.New(s.Kind, cmp.Or(s.Whole, s.Text), wire.SourceScreen)
	switch {
	case i == nil:
	case s.Omitted < 0:
		i.OmittedBytes, i.OmittedUnknown = max(1, i.OmittedBytes), true
	default:
		i.OmittedBytes += s.Omitted
	}
	return i
}

// screenInspection labels a permission even if the detector could only
// recover a title. Do not mistake a question or sign-in for a command.
func screenInspection(a *wire.Approval) {
	if a.SignIn != nil || a.Inspection != nil {
		return
	}
	if a.Subject != nil {
		a.Inspection = screenTarget(*a.Subject)
	} else if a.Detail != nil {
		a.Inspection = inspection.New(wire.SubjectText, *a.Detail, wire.SourceScreen)
	} else {
		a.Inspection = inspection.New(wire.SubjectText, a.Title, wire.SourceScreen)
		if i := a.Inspection; i != nil && detect.GooseAsks(a.Title) {
			// The question says nothing of the call it is about: the rows
			// above it do. A command that can be read whole takes the place
			// of this (inspect); one that cannot, or a call that is not all
			// on screen, is only denied.
			if tool, whole := detect.GooseTool(a.Snippet); !whole || detect.RunsCommand(tool) {
				i.OmittedBytes, i.OmittedUnknown = 1, true
			}
		}
	}
}

// upgradeLocked adds what a hook knows about the prompt already open.
// A later notification without tool input cannot downgrade exact evidence.
func (s *Store) upgradeLocked(cur *entry, a wire.Approval) wire.Approval {
	defer s.mu.Unlock()
	before := cur.a.Inspection
	cur.a.Source, cur.a.Agent, cur.a.Title = a.Source, a.Agent, a.Title
	if a.Subject != nil {
		cur.a.Subject = a.Subject
	}
	if a.Inspection != nil && (before == nil || a.Inspection.Source == wire.SourceHook) {
		cur.a.Inspection = a.Inspection
	}
	if a.Detail != nil {
		cur.a.Detail = a.Detail
	}
	s.takeCommandLocked(cur)
	return s.republishLocked(cur, before).a
}
