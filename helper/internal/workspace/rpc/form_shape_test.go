package rpc

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	formTarget  = `"commandId":"k","conversationId":"c","generation":"g","runId":"r","requestId":"q","requestRev":"1"`
	formSubmit  = `{` + formTarget + `,"op":"answer","answers":`
	formResolve = `{` + formTarget + `,"op":"delivery.resolve","decision":"arrived","originalCommandId":"k0","receiptRev":"2","form":true}`
)

func TestFormCommandsRequireNegotiation(t *testing.T) {
	for _, raw := range []string{
		formSubmit + `[]}`,
		formSubmit + `[{"questionId":"a","optionIds":["x"],"text":"x"}]}`,
		formResolve, strings.Replace(formResolve, "arrived", "send_again", 1),
	} {
		if checkCommand(json.RawMessage(raw)) == "" || validateFormCommand(json.RawMessage(raw)) != "" {
			t.Fatal("form command should be valid only after negotiation")
		}
	}
	for _, raw := range []string{
		`{` + formTarget + `,"op":"answer","choiceId":"x","text":"reply"}`,
		strings.Replace(formResolve, `"form":true`, `"choiceId":"x"`, 1),
		`{"commandId":"k","op":"send","conversationId":"c","generation":"g","mode":"now","content":{"text":"go"}}`,
	} {
		if checkCommand(json.RawMessage(raw)) != "" || validateFormCommand(json.RawMessage(raw)) != "" {
			t.Fatal("ordinary commands should work on both streams")
		}
	}
}

func TestFormShapeLeavesTheDisplayedOrderAndRequiredFieldsToAdmission(t *testing.T) {
	for _, answers := range []string{
		`[{"questionId":"unknown","optionIds":["b","a"]}]`,
		`[{"questionId":"q","text":"a"},{"questionId":"q","text":"b"}]`,
		`[{"questionId":"b","text":" \t\n "},{"questionId":"a","text":"x"}]`,
	} {
		if reason := validateFormCommand(json.RawMessage(formSubmit + answers + "}")); reason != "" {
			t.Errorf("expected an admission decision, got %s", reason)
		}
	}
}

func TestBothStreamsRejectAmbiguousLegacyCommands(t *testing.T) {
	for _, raw := range []string{
		`{` + formTarget + `,"op":"answer","choiceId":"x","text":"\ud800"}`,
		`{` + formTarget + `,"op":"answer","choiceId":"x","choiceId":"y"}`,
		`{"commandId":"k","op":"send","conversationId":"c","generation":"g","mode":"now","content":{"text":"x","text":"y"}}`,
	} {
		if checkCommand(json.RawMessage(raw)) == "" || validateFormCommand(json.RawMessage(raw)) == "" {
			t.Fatal("ambiguous command accepted")
		}
	}
}

func TestInvalidFormFieldsNeverReachAdmission(t *testing.T) {
	const entry = `{"questionId":"q","text":"private-marker"}`
	const submit = formSubmit + `[` + entry + `]}`
	bad := []string{
		formSubmit + `null}`, formSubmit + `{}}`, formSubmit + `[null]}`,
		formSubmit + `[],"choiceId":"x"}`, formSubmit + `[],"text":null}`,
		formSubmit + `[],"answers":[]}`, formSubmit + `[],"form":true}`,
		formSubmit + `[],"private-marker":true}`, formSubmit + `[]} {}`,
		formSubmit + `[` + strings.Repeat(entry+",", 64) + entry + `]}`,
		strings.Replace(submit, `"op":`, `"op":"stop","op":`, 1),
		strings.Replace(submit, `"generation":"g",`, "", 1),
		strings.Replace(submit, `"runId":"r"`, `"runId":null`, 1),
		strings.Replace(formResolve, `"form":true`, `"form":false`, 1),
		strings.Replace(formResolve, `"form":true`, `"form":null`, 1),
		strings.Replace(formResolve, `"form":true`, `"form":true,"choiceId":"x"`, 1),
		strings.Replace(formResolve, `"form":true`, `"form":true,"answers":[]`, 1),
		strings.Replace(formResolve, `"requestRev":"1",`, "", 1),
		strings.Replace(formResolve, `"arrived"`, `"retry"`, 1),
	}
	for _, field := range []string{
		`"questionId":"q"`, `"text":"private-marker"`, `"questionId":"","text":"x"`,
		`"questionId":"q","text":"x","optionIds":[]`, `"questionId":"q","text":"x","optionIds":null`,
		`"questionId":"q","text":null,"optionIds":["x"]`, `"questionId":"q","text":"","optionIds":["x"]`,
		`"questionId":"q","optionIds":["x","\u0078"]`, `"questionId":"q","optionIds":[null]`,
		`"questionId":"q","text":"x","te\u0078t":"y"`, `"questionId":"q","questionId":"b","text":"y"`,
		`"questionId":"q","text":"x","private-marker":true`, `"questionId":"q","Text":"x"`,
		`"questionId":"q","text":"\r"`, `"questionId":"q","optionIds":["\u0000"]`,
	} {
		bad = append(bad, formSubmit+"[{"+field+"}]}")
	}
	for i, raw := range bad {
		if reason := validateFormCommand(json.RawMessage(raw)); reason == "" || strings.Contains(reason, "private-marker") {
			t.Errorf("case %d was accepted or echoed private input", i)
		}
	}
}

func TestFormCommandPreservesUnicodeExactly(t *testing.T) {
	check := func(value string, want bool) {
		t.Helper()
		raw := formSubmit + `[{"questionId":"q","text":"` + value + `"}]}`
		if ok := validateFormCommand(json.RawMessage(raw)) == ""; ok != want {
			t.Fatalf("accepted=%t, want %t", ok, want)
		}
	}
	for _, good := range []string{`\uD83D\ude80`, `\\ud800`, `\uFFFD`, "�", strings.Repeat("é", 2048)} {
		check(good, true)
	}
	for _, bad := range []string{`\ud800`, `\udfff`, `\ud800\u0061`, `\ud800x\udc00`, `\ud800\\udc00`, string([]byte{0xff}), strings.Repeat("é", 2049)} {
		check(bad, false)
	}
}
