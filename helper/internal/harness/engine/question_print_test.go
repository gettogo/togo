package engine

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// printedQuestion is a question item with every field of its question set,
// so that changing any one of them is a change the print must show.
func printedQuestion() harness.Item {
	yes, no := true, false
	return harness.Item{ID: "q", Kind: harness.KindQuestion, At: time.Unix(100, 0), Question: &harness.QuestionBody{
		Questions: []harness.Question{{ID: "a", Header: "H", Prompt: "P?", Multi: false, AllowText: true, Required: &yes,
			Options: []harness.Choice{{ID: "y", Label: "Yes", Detail: "d"}}, Default: []string{"y"},
			When: &harness.QuestionWhen{Question: "b", Equals: []string{"x"}}}},
		Inspection: &wire.Inspection{Kind: "command", Text: "make", Source: "hook", OmittedBytes: 1, Redacted: true},
		Answerable: &no, RequestID: "r", Approve: "y", Deny: "n"}}
}

// leftOut are the fields a person's answer does not depend on, by name:
// whether and how it was answered is looked at on its own.
var leftOut = map[string]bool{"QuestionBody.Answered": true, "QuestionBody.Decided": true}

// Every field of the question, including one added later, is in its print:
// changing any one changes the print, except those left out by name.
func TestThePrintCoversTheWholeQuestion(t *testing.T) {
	base := printOf(printedQuestion())
	var walk func(path []int, typ reflect.Type, name string)
	walk = func(path []int, typ reflect.Type, name string) {
		for i := range typ.NumField() {
			f := typ.Field(i)
			field := typ.Name() + "." + f.Name
			if !f.IsExported() || leftOut[field] {
				continue
			}
			at := append(append([]int(nil), path...), i)
			it := printedQuestion()
			v := reflect.ValueOf(it.Question).Elem().FieldByIndex(at[:1])
			for _, j := range at[1:] {
				v = deref(v).Field(j)
			}
			ft := f.Type
			if ft.Kind() == reflect.Pointer && ft.Elem().Kind() == reflect.Struct {
				walk(at, ft.Elem(), field)
				continue
			}
			if ft.Kind() == reflect.Slice && ft.Elem().Kind() == reflect.Struct {
				walk(at, ft.Elem(), field)
				continue
			}
			change(v)
			if printOf(it) == base {
				t.Errorf("changing %s leaves the print the same", field)
			}
		}
	}
	walk(nil, reflect.TypeOf(harness.QuestionBody{}), "QuestionBody")
	for name, f := range map[string]func(*harness.Item){
		"Item.ID": func(it *harness.Item) { it.ID += "x" },
		"Item.At": func(it *harness.Item) { it.At = it.At.Add(time.Second) },
	} {
		it := printedQuestion()
		f(&it)
		if printOf(it) == base {
			t.Errorf("changing %s leaves the print the same", name)
		}
	}
	answered := printedQuestion()
	answered.Question.Answered = map[string][]string{"a": {"y"}}
	answered.Question.Decided = harness.DecidedAllowed
	if printOf(answered) != base {
		t.Error("an answer recorded made the question another one")
	}
}

// deref follows a pointer, or a slice to its first element.
func deref(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		return v.Elem()
	case reflect.Slice:
		return v.Index(0)
	}
	return v
}

// change sets v to another value of its type.
func change(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "x")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64, reflect.Int32:
		v.SetInt(v.Int() + 1)
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		} else {
			v.Set(reflect.Zero(v.Type()))
		}
	case reflect.Struct:
		change(v.Field(0))
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.Zero(v.Type().Elem())))
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		m.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), reflect.Zero(v.Type().Elem()))
		v.Set(m)
	default:
		panic("no way to change a " + v.Kind().String() + " in " + strings.TrimSpace(v.Type().String()))
	}
}
