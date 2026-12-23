package push

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

const maxActionCommand = 80

// approvalPlaintext runs before foreground holds, retries and reminders
// copy the message. A Watch stores the title and subject, not the body.
// The same options would enable notification, Watch and fallback Live
// Activity buttons, even where the platform hides or clips the target.
func approvalPlaintext(p *wire.PushPlaintext, a wire.Approval) {
	p.RequestID = a.RequestID
	if a.ExpiresAt != nil {
		p.Expires = a.ExpiresAt.Unix()
	}
	if i := a.Inspection; i != nil {
		p.Title = wire.InspectionWarning
		p.Subject = inspectionSubject(i)
		if p.Subject != nil {
			p.Body = p.Subject.Text
			// Only a complete one-line command can keep its actions.
			// The byte bound is conservative for wide Unicode characters.
			if i.Kind == wire.SubjectCommand && len(i.Text) <= maxActionCommand && (a.Answerable == nil || *a.Answerable) {
				p.Title = a.Title
				p.Options, p.AllowText = a.Options, a.AllowText
			}
		} else if i.Kind == wire.SubjectCommand && cleanInspection(i) {
			// A short multi-line command fits the body. A Live
			// Activity would flatten it into a single line.
			p.Body = i.Text
		} else if a.Detail != nil && *a.Detail != i.Text {
			// Keep the store's marked preview. The instruction at its
			// end is already the title, ahead of any clipped text.
			if preview, ok := strings.CutSuffix(*a.Detail, "\n"+wire.InspectionWarning); ok {
				p.Body = detect.CleanLine(preview)
			}
		}
		return
	}

	p.Title = a.Title
	// With no subject the app shows the body, which may be screen
	// text: clean it here too, before the length cap below.
	if a.Detail != nil {
		p.Body = detect.CleanLine(detect.DropKeyHints(*a.Detail))
	}
	p.Subject = a.Subject
	if s := a.Subject; s != nil && s.Kind == wire.SubjectFile && s.Validate() == nil {
		// A path reads from its end: home as ~, temporary folders by their last names.
		v := shortSubject(*s, maxPushPath)
		p.Subject = &v
	}
	// Sign-in steps and prompts without an answer route open in the app.
	if a.SignIn == nil && (a.Answerable == nil || *a.Answerable) {
		p.Options, p.AllowText = a.Options, a.AllowText
	}
}

// An older app shows Subject instead of the body. Never reuse the
// detector's shortened subject for an inspection. Only supply a fresh
// single line when the old renderer can keep it unchanged.
func inspectionSubject(i *wire.Inspection) *wire.Subject {
	// URL renderers drop query parameters and the Live Activity
	// shortens paths. Neither should stand in for the original target.
	if i.Kind != wire.SubjectCommand && i.Kind != wire.SubjectFile ||
		strings.Contains(i.Text, "\n") || !cleanInspection(i) {
		return nil
	}
	s := wire.Subject{Kind: i.Kind, Text: i.Text}
	if s.Validate() != nil || shortSubject(s, maxLiveSubject) != s {
		return nil
	}
	return &s
}

func cleanInspection(i *wire.Inspection) bool {
	return i.CompleteSource() && !i.Elsewhere && !i.PlaceCut && !i.PlaceRedacted && !i.Redacted && i.OmittedBytes == 0 &&
		i.Text != "" && utf8.RuneCountInString(i.Text) <= wire.MaxBody &&
		!strings.ContainsFunc(i.Text, func(r rune) bool { return r != '\n' && (wire.HiddenInCommand(r) || unicode.IsMark(r)) }) &&
		detect.CleanLine(i.Text) == i.Text
}
