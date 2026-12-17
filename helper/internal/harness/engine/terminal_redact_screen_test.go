package engine

import (
	"reflect"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// fillScreen sets every string a screen can hold to text that carries
// the entry: every pointer set, every list and map given one element.
func fillScreen(v reflect.Value, text string, depth int) {
	if depth > 8 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillScreen(v.Elem(), text, depth+1)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				fillScreen(v.Field(i), text, depth+1)
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillScreen(v.Index(0), text, depth+1)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		el := reflect.New(v.Type().Elem()).Elem()
		fillScreen(el, text, depth+1)
		v.SetMapIndex(reflect.ValueOf("key"), el)
	case reflect.String:
		v.SetString(text)
	}
}

// leftIn lists where the entry is still in a screen, by type and field.
func leftIn(v reflect.Value, entry, at string, out map[string]bool) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			leftIn(v.Elem(), entry, at, out)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Type().Field(i); f.IsExported() {
				leftIn(v.Field(i), entry, v.Type().Name()+"."+f.Name, out)
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() != reflect.Uint8 {
			for i := 0; i < v.Len(); i++ {
				leftIn(v.Index(i), entry, at, out)
			}
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			leftIn(v.MapIndex(k), entry, at, out)
		}
	case reflect.String:
		if strings.Contains(v.String(), entry) {
			out[at] = true
		}
	}
}

// Every string of a screen that is text is cleared of an entry, the
// search text a list repeats included; only the names the helper sets
// itself are left. A text field added to the screen later is covered
// without a change here.
func TestEveryTextOfAScreenIsClearedOfEntries(t *testing.T) {
	const id, entry = "s1", "neutral-entry 73"
	e, _ := newFake(t, id, "1.2.3")
	if !e.noteEntry(id, entry) {
		t.Fatal("the entry was not noted")
	}
	var sc harness.Screen
	fillScreen(reflect.ValueOf(&sc).Elem(), "before "+entry+" after", 0)
	e.redactScreen(id, &sc)
	left := map[string]bool{}
	leftIn(reflect.ValueOf(sc), entry, "Screen", left)
	for at := range left {
		if !screenCodes[at] {
			t.Errorf("%s still carries the entry", at)
		}
	}
	if sc.Picker == nil || sc.Picker.Query == nil || strings.Contains(*sc.Picker.Query, entry) {
		t.Error("the list's search text still carries the entry")
	}
	// Every name kept is one the screen has.
	all := map[string]bool{}
	var names func(reflect.Type)
	names = func(tp reflect.Type) {
		switch tp.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			names(tp.Elem())
		case reflect.Struct:
			for i := 0; i < tp.NumField(); i++ {
				key := tp.Name() + "." + tp.Field(i).Name
				if !all[key] {
					all[key] = true
					names(tp.Field(i).Type)
				}
			}
		}
	}
	names(reflect.TypeOf(sc))
	for name := range screenCodes {
		if !all[name] {
			t.Errorf("%s is kept but the screen has no such field", name)
		}
	}
}
