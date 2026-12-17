package rpc

import (
	"encoding/json"
	"slices"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A field's kind, as command.schema.json gives it.
type fieldKind int

const (
	word         fieldKind = iota // a non-empty string
	anyText                       // a string, possibly empty
	idList                        // unique non-empty strings
	content                       // a send's inline content
	choice                        // one of the listed strings
	fieldAnswers                  // the whole submission, including an empty one
	formFlag                      // a resolution naming a form
)

type field struct {
	kind    fieldKind
	choices []string
}

// shape is one operation's fields: which are required, which may appear,
// which exclude each other and which come together.
type shape struct {
	required []string
	fields   map[string]field
	// exactlyOne lists fields of which exactly one must appear.
	exactlyOne []string
	// together lists fields that appear all together or not at all.
	together []string
}

var (
	nonEmpty = field{kind: word}
	base     = []string{"commandId", "op", "conversationId", "generation"}
	markName = field{kind: choice, choices: store.MarkNames()}
	answerTo = map[string]field{"runId": nonEmpty, "requestId": nonEmpty, "requestRev": nonEmpty, "choiceId": nonEmpty}
)

// commandShapes mirror command.schema.json; a test holds them to it.
var commandShapes = map[string]shape{
	"start": {required: []string{"commandId", "op", "projectId", "agent", "route"},
		fields: map[string]field{"projectId": nonEmpty, "agent": nonEmpty, "route": {kind: choice, choices: []string{"terminal", "direct"}}}},
	"draft.put": {required: append(slices.Clone(base), "draftRev", "text"),
		fields: map[string]field{"draftRev": nonEmpty, "text": {kind: anyText}, "replyTo": nonEmpty, "attachmentIds": {kind: idList}}},
	"send": {required: append(slices.Clone(base), "mode"), exactlyOne: []string{"draftRev", "content"},
		fields: map[string]field{"mode": {kind: choice, choices: []string{"now", "queue"}}, "draftRev": nonEmpty, "content": {kind: content}}},
	"answer": {required: append(slices.Clone(base), "runId", "requestId", "requestRev", "choiceId"),
		fields: merge(answerTo, map[string]field{"text": nonEmpty})},
	"delivery.resolve": {required: append(slices.Clone(base), "originalCommandId", "receiptRev", "decision"),
		together: []string{"runId", "requestId", "requestRev", "choiceId"},
		fields: merge(answerTo, map[string]field{"originalCommandId": nonEmpty, "receiptRev": nonEmpty,
			"decision": {kind: choice, choices: []string{"arrived", "send_again"}}})},
	"stop":         {required: append(slices.Clone(base), "runId", "runRev"), fields: map[string]field{"runId": nonEmpty, "runRev": nonEmpty}},
	"read.advance": {required: append(slices.Clone(base), "messageId"), fields: map[string]field{"messageId": nonEmpty}},
	"project.mark": {required: []string{"commandId", "op", "projectId", "mark", "tint"},
		fields: map[string]field{"projectId": nonEmpty, "mark": markName, "tint": markName}},
}

func merge(a, b map[string]field) map[string]field {
	out := map[string]field{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// checkCommand holds a command, as sent, to its operation's shape before
// anything is taken from it: a field that is missing, null, unknown or
// belongs to another operation refuses it, since dropping it could change
// what the person meant. The reason names fields, never values.
func checkCommand(raw json.RawMessage) string {
	return validateCommand(raw, false)
}

func validateCommand(raw json.RawMessage, forms bool) string {
	obj := commandObject(raw)
	if obj == nil {
		return "a command is an object"
	}
	var op string
	if json.Unmarshal(obj["op"], &op) != nil {
		return "op is required"
	}
	sh, ok := commandShapes[op]
	if !ok {
		return "unknown operation"
	}
	if forms {
		switch {
		case op == "answer" && obj["answers"] != nil:
			sh = formAnswerShape
		case op == "delivery.resolve" && obj["form"] != nil:
			sh = formResolveShape
		}
	}
	for _, name := range sh.required {
		if _, ok := obj[name]; !ok {
			return op + " needs " + name
		}
	}
	for name, value := range obj {
		f, ok := sh.fields[name]
		switch {
		case name == "op":
			continue
		case name == "commandId" || name == "conversationId" || name == "generation":
			if !slices.Contains(sh.required, name) {
				return op + " does not take " + name
			}
			f = nonEmpty
		case !ok:
			return op + " has an unknown field"
		}
		if !valid(f, value) {
			return name + " is not valid"
		}
	}
	if len(sh.exactlyOne) > 0 {
		n := 0
		for _, name := range sh.exactlyOne {
			if _, ok := obj[name]; ok {
				n++
			}
		}
		if n != 1 {
			return op + " needs exactly one of draftRev and content"
		}
	}
	if len(sh.together) > 0 {
		n := 0
		for _, name := range sh.together {
			if _, ok := obj[name]; ok {
				n++
			}
		}
		if n != 0 && n != len(sh.together) {
			return op + " needs runId, requestId, requestRev and choiceId together"
		}
	}
	return ""
}

func valid(f field, raw json.RawMessage) bool {
	if string(raw) == "null" {
		return false
	}
	switch f.kind {
	case word, anyText, choice:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return false
		}
		switch f.kind {
		case word:
			return s != ""
		case choice:
			return slices.Contains(f.choices, s)
		}
		return true
	case idList:
		return validIDs(raw)
	case fieldAnswers:
		return validFieldAnswers(raw)
	case formFlag:
		return string(raw) == "true"
	case content:
		obj := commandObject(raw)
		if obj == nil {
			return false
		}
		if _, ok := obj["text"]; !ok {
			return false
		}
		for name, value := range obj {
			var ok bool
			switch name {
			case "text":
				ok = valid(field{kind: anyText}, value)
			case "replyTo":
				ok = valid(nonEmpty, value)
			case "attachmentIds":
				ok = validIDs(value)
			}
			if !ok {
				return false
			}
		}
		return true
	}
	return false
}

func validIDs(raw json.RawMessage) bool {
	var ids []string
	if json.Unmarshal(raw, &ids) != nil || ids == nil {
		return false
	}
	for i, id := range ids {
		if id == "" || slices.Contains(ids[:i], id) {
			return false
		}
	}
	return true
}

// presentAndSet checks that params is an object holding every required
// field, and no field set to null.
func presentAndSet(params json.RawMessage, required ...string) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(params, &obj) != nil || obj == nil {
		return false
	}
	for _, name := range required {
		if _, ok := obj[name]; !ok {
			return false
		}
	}
	for _, v := range obj {
		if string(v) == "null" {
			return false
		}
	}
	return true
}
