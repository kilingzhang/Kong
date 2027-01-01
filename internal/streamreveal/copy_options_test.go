package streamreveal

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui/markdown"
)

// The engine gains options as it goes on: a copy that misses one loses what the
// app set there, without a word.
func TestCopyMarkdownOptionsCopiesEveryOption(t *testing.T) {
	var src, dst markdown.Options
	from, to := reflect.ValueOf(&src).Elem(), reflect.ValueOf(&dst).Elem()
	for i := range from.NumField() {
		if f := from.Field(i); f.CanSet() {
			fillOption(f)
		}
	}
	CopyMarkdownOptions(&dst, &src)
	for i := range to.NumField() {
		if to.Field(i).CanSet() && to.Field(i).IsZero() {
			t.Errorf("%s is not copied", to.Type().Field(i).Name)
		}
	}
}

func fillOption(f reflect.Value) {
	switch f.Kind() {
	case reflect.Bool:
		f.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		f.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		f.SetUint(1)
	case reflect.Pointer:
		f.Set(reflect.New(f.Type().Elem()))
	case reflect.Map:
		f.Set(reflect.MakeMap(f.Type()))
	case reflect.Func:
		f.Set(reflect.MakeFunc(f.Type(), nil))
	}
}
