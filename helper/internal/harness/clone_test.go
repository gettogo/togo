package harness

import (
	"reflect"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// fill gives every field v reaches a value of its own, so one added later
// is covered without a change here.
func fill(t *testing.T, v reflect.Value, depth int) {
	if depth > 12 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), depth+1)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Unix(1, 0)))
			return
		}
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				fill(t, v.Field(i), depth+1)
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(t, v.Index(0), depth+1)
	case reflect.Map:
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(t, k, depth+1)
		fill(t, e, depth+1)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(k, e)
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Interface:
		if v.NumMethod() == 0 {
			v.Set(reflect.ValueOf("x"))
		}
	default:
		t.Fatalf("no value for a %s", v.Type())
	}
}

// shares reports whether a and b, equal in value, point to the same thing
// anywhere.
func shares(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Pointer:
		return !a.IsNil() && (a.Pointer() == b.Pointer() || shares(a.Elem(), b.Elem()))
	case reflect.Slice:
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			return true
		}
		for i := range a.Len() {
			if shares(a.Index(i), b.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			return true
		}
		for _, k := range a.MapKeys() {
			if shares(a.MapIndex(k), b.MapIndex(k)) {
				return true
			}
		}
	case reflect.Struct:
		if a.Type() == reflect.TypeFor[time.Time]() {
			return false
		}
		for i := range a.NumField() {
			if shares(a.Field(i), b.Field(i)) {
				return true
			}
		}
	}
	return false
}

func testClone[T any](t *testing.T) {
	var v T
	fill(t, reflect.ValueOf(&v).Elem(), 0)
	c := Clone(v)
	if !reflect.DeepEqual(v, c) {
		t.Errorf("%T: the copy differs: %+v, want %+v", v, c, v)
	}
	if shares(reflect.ValueOf(v), reflect.ValueOf(c)) {
		t.Errorf("%T: the copy shares what it points to", v)
	}
	var zero T
	if !reflect.DeepEqual(zero, Clone(zero)) {
		t.Errorf("%T: an empty value changed", v)
	}
}

func TestCloneKeepsEveryFieldAndSharesNothing(t *testing.T) {
	testClone[Item](t)
	testClone[[]Item](t)
	testClone[*StatusBlock](t)
	testClone[wire.Approval](t)
	testClone[map[string][]string](t)
}
