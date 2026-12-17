package rpc

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Only a stream that negotiated forms.v1 accepts these two extra shapes.
var (
	formTargetFields = map[string]field{"runId": nonEmpty, "requestId": nonEmpty, "requestRev": nonEmpty}
	formAnswerShape  = shape{
		required: append(slices.Clone(base), "runId", "requestId", "requestRev", "answers"),
		fields:   merge(formTargetFields, map[string]field{"answers": {kind: fieldAnswers}}),
	}
	formResolveShape = shape{
		required: append(slices.Clone(base), "runId", "requestId", "requestRev", "originalCommandId", "receiptRev", "decision", "form"),
		fields: merge(formTargetFields, map[string]field{
			"originalCommandId": nonEmpty, "receiptRev": nonEmpty, "form": {kind: formFlag},
			"decision": {kind: choice, choices: []string{"arrived", "send_again"}},
		}),
	}
)

func validateFormCommand(raw json.RawMessage) string {
	return validateCommand(raw, true)
}

// Check presence before decoding. Explicitly empty values cannot silently
// become omissions. Which fields apply and their order depend on the ask.
func validFieldAnswers(raw json.RawMessage) bool {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil || len(entries) > harness.MaxQuestions {
		return false
	}
	answers := make([]workspace.FieldAnswer, len(entries))
	for i, entry := range entries {
		fields := commandObject(entry)
		if fields == nil {
			return false
		}
		a := &answers[i]
		for name, value := range fields {
			switch name {
			case "questionId":
				if json.Unmarshal(value, &a.QuestionID) != nil {
					return false
				}
			case "text":
				if json.Unmarshal(value, &a.Text) != nil || a.Text == "" {
					return false
				}
			case "optionIds":
				if json.Unmarshal(value, &a.OptionIDs) != nil || len(a.OptionIDs) == 0 {
					return false
				}
			default:
				return false
			}
		}
	}
	return workspace.ValidAnswers(answers)
}

// Unmarshalling straight into a map would pick the last of two identical
// names. Read each name as a token so escaped spellings count too.
func commandObject(raw json.RawMessage) map[string]json.RawMessage {
	if !validCommandText(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return nil
	}
	obj := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || obj[name] != nil {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil
		}
		obj[name] = value
	}
	return obj
}

// json.Valid checks escape syntax but encoding/json would replace bad
// UTF-8 or an unpaired surrogate with U+FFFD before intent hashing.
func validCommandText(raw []byte) bool {
	if !json.Valid(raw) || !utf8.Valid(raw) {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		unit, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if !utf16.IsSurrogate(rune(unit)) {
			continue
		}
		if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		next, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if utf16.DecodeRune(rune(unit), rune(next)) == utf8.RuneError {
			return false
		}
		i += 6
	}
	return true
}
