package dispatch

import (
	"reflect"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// fullApproval sets every field of an approval, so that a change to any
// one of them can be seen.
func fullApproval() wire.Approval {
	session, bib, detail := "s_answerdisp", "03", "touch a.txt"
	yes := true
	at := time.Unix(1700000000, 0).UTC()
	exp := at.Add(10 * time.Minute)
	return wire.Approval{RequestID: "r1", SessionID: &session, Bib: &bib, Agent: "claude", Source: wire.SourceScreen,
		Title: "Do you want to proceed?", Detail: &detail, Subject: &wire.Subject{Kind: wire.SubjectCommand, Text: "touch a.txt"},
		Snippet: "the screen", Options: []wire.Option{{N: 1, Label: "Yes", Role: wire.RoleApprove}, {N: 2, Label: "No", Role: wire.RoleDeny}},
		SignIn: &wire.SignIn{URL: "https://example.com", Code: "ABCD"}, Answerable: &yes, CreatedAt: at, ExpiresAt: &exp,
		State: wire.StatePending, Command: "touch a.txt", Path: "/p/a", Change: "drawn"}
}

// changed returns v with one value inside it changed, whatever its type.
func changed(t *testing.T, v reflect.Value) reflect.Value {
	t.Helper()
	out := reflect.New(v.Type()).Elem()
	out.Set(v)
	switch v.Kind() {
	case reflect.String:
		out.SetString(v.String() + "x")
	case reflect.Bool:
		out.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64:
		out.SetInt(v.Int() + 1)
	case reflect.Pointer:
		if v.IsNil() {
			out.Set(reflect.New(v.Type().Elem()))
			break
		}
		p := reflect.New(v.Type().Elem())
		p.Elem().Set(changed(t, v.Elem()))
		out.Set(p)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(s, v)
		if s.Len() == 0 {
			s = reflect.Append(s, reflect.New(v.Type().Elem()).Elem())
		} else {
			s.Index(0).Set(changed(t, s.Index(0)))
		}
		out.Set(s)
	case reflect.Struct:
		if tm, ok := v.Interface().(time.Time); ok {
			out.Set(reflect.ValueOf(tm.Add(time.Second)))
			break
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				out.Field(i).Set(changed(t, v.Field(i)))
				return out
			}
		}
		t.Fatalf("no field to change in %s", v.Type())
	default:
		t.Fatalf("no way to change a %s", v.Kind())
	}
	return out
}

// Each field of the approval, changed alone between the look and a key,
// stops the typed answer: none is compared by a list that could miss one.
func TestEveryFieldOfTheApprovalCountsBeforeEachKey(t *testing.T) {
	seen := fullApproval()
	tg := target{seen: seen, asked: openOfApproval(seen)}
	asks := asksAsSeen(tg)
	if !asks(seen) {
		t.Fatal("the approval as seen does not pass")
	}
	v := reflect.ValueOf(seen)
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		if !f.IsExported() {
			continue
		}
		c := seen
		reflect.ValueOf(&c).Elem().Field(i).Set(changed(t, v.Field(i)))
		if asks(c) {
			t.Errorf("a changed %s passes unnoticed", f.Name)
		}
	}
}

// openOfApproval records a the way the terminal reader does.
func openOfApproval(a wire.Approval) store.OpenRequest {
	u := askedOf(a, "u1")
	return store.OpenRequest{Native: u.Native, Question: u.Question, ResponseMode: u.ResponseMode, ExpiresAt: u.ExpiresAt,
		Action: u.Action, Choices: u.Choices}
}
