// Package inspection keeps what an agent is asking permission to do.
// Subject and title formatting are lossy and must never run first.
package inspection

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// New masks the entire input before taking a prefix, even when only part
// of a credential would fit. Never include the missing tail in an error.
func New(kind, text, source string) *wire.Inspection {
	if text == "" {
		return nil
	}
	safe := redact.String(strings.ToValidUTF8(text, "�"))
	if strings.Contains(text, redact.Marker) || !utf8.ValidString(text) ||
		safe != text && operators(text) != operators(strings.ReplaceAll(safe, redact.Marker, "")) {
		// A value pattern can swallow a separator and another command.
		// Keep no misleading fragment in that case.
		safe = redact.Marker
	}
	n := min(len(safe), wire.MaxInspectionBytes)
	for n < len(safe) && !utf8.RuneStart(safe[n]) {
		n--
	}
	return &wire.Inspection{Kind: kind, Text: strings.Clone(safe[:n]), Source: source,
		OmittedBytes: len(safe) - n, Redacted: safe != text || strings.Contains(safe, redact.Marker)}
}

// Arguments preserves argument boundaries, including empty arguments.
// A space-joined command is ambiguous and is only a matching hint.
func Arguments(kind string, argv []string) *wire.Inspection {
	// A flag and its value can be separate arguments. Mask the
	// whole target if either representation requires redaction.
	joined := " " + strings.Join(argv, " ")
	if redact.String(joined) != joined {
		return New(kind, redact.Marker, wire.SourceHook)
	}
	for _, arg := range argv {
		if redact.String(arg) != arg {
			return New(kind, redact.Marker, wire.SourceHook)
		}
	}
	b, _ := json.Marshal(argv)
	return New(kind, string(b), wire.SourceHook)
}

// Compare everything except the plain characters of a token. In
// particular a separator, substitution, quote, space or line break
// disappearing into a mask must leave the decision at the terminal.
func operators(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-:/+=%", r) {
			return -1
		}
		return r
	}, text)
}

// OnlyFields reports whether raw is a JSON object with no field outside
// known. A field the shown text leaves out can change what is approved.
func OnlyFields(raw json.RawMessage, known ...string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return false
	}
	for k := range fields {
		if !slices.Contains(known, k) {
			return false
		}
	}
	return true
}

func TerminalOnly(i *wire.Inspection) bool {
	return i.Redacted && i.Text == redact.Marker
}

func Missing() *wire.Inspection {
	return &wire.Inspection{Kind: wire.SubjectText, Text: "No request text supplied", Source: wire.SourceMissing}
}
