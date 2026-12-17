// Package inspection keeps what an agent is asking permission to do.
// Subject and title formatting are lossy and must never run first.
package inspection

import (
	"encoding/json"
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
