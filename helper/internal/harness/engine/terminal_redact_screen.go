package engine

import (
	"reflect"

	"github.com/gettogo/togo/helper/internal/harness"
)

// screenCodes are the strings of a screen that name things rather than
// say them: ids, tokens, kinds, states and the actions the app calls back.
// The helper sets them itself; they are not text read from the terminal,
// and changing one would break what the app does with the screen. Every
// other string of a screen is text and is cleared of entries.
var screenCodes = map[string]bool{
	"Screen.ID": true, "Screen.Primitive": true, "Screen.Interaction": true,
	"ActionRef.ID": true, "ActionRef.Role": true,
	"Picker.Selected": true, "Picker.SearchMode": true, "Picker.OnSelect": true, "Picker.SetupInput": true,
	"PickerPresentation.State": true, "PickerItem.ID": true,
	"Filter.ID": true, "Filter.Kind": true, "Filter.Default": true, "Choice.ID": true,
	"Field.ID": true, "Field.Kind": true, "Field.Action": true, "Field.Presentation": true,
	"SelectConfirm.Effect": true,
	"CheckItem.ID":         true, "CheckItem.State": true,
	"Row.ID": true, "Row.State": true, "Open.Kind": true, "Open.Ref": true, "Meter.ID": true,
	"Body.Kind":   true,
	"Question.ID": true, "Question.Default": true, "QuestionWhen.Question": true, "QuestionWhen.Equals": true,
}

// redactScreen clears entries from everything a terminal screen says:
// every string in it that is text, wherever in the screen it sits, so a
// field added to the screen later is cleared too.
func (e *Engine) redactScreen(session string, sc *harness.Screen) *harness.Screen {
	if sc != nil {
		e.redactValue(session, reflect.ValueOf(sc).Elem())
	}
	return sc
}

func (e *Engine) redactValue(session string, v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			e.redactValue(session, v.Elem())
		}
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.IsExported() && !screenCodes[t.Name()+"."+f.Name] {
				e.redactValue(session, v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		// Raw JSON (arguments, a field's value) is the helper's own.
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := 0; i < v.Len(); i++ {
			e.redactValue(session, v.Index(i))
		}
	case reflect.Map:
		if v.Type().Elem().Kind() == reflect.Slice && v.Type().Elem().Elem().Kind() == reflect.Uint8 {
			return
		}
		for _, k := range v.MapKeys() {
			el := reflect.New(v.Type().Elem()).Elem()
			el.Set(v.MapIndex(k))
			e.redactValue(session, el)
			v.SetMapIndex(k, el)
		}
	case reflect.String:
		if v.CanSet() {
			v.SetString(e.redact(session, v.String()))
		}
	}
}
