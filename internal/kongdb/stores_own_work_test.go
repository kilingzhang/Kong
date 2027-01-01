//go:build !ios && !android

package kongdb

import (
	"slices"
	"testing"
)

func TestOwnWorkRows(t *testing.T) {
	db, err := OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	put := func(r OwnWorkRow, drop ...string) {
		t.Helper()
		if err := db.PutOwnWork(r, drop); err != nil {
			t.Fatal(err)
		}
	}
	want := func(rows ...OwnWorkRow) {
		t.Helper()
		if got, err := db.ListOwnWork(); err != nil || !slices.Equal(got, rows) {
			t.Fatalf("rows = %+v, %v, want %+v", got, err, rows)
		}
	}
	a, b, c := OwnWorkRow{"a", "b1", 2, `{}`}, OwnWorkRow{"b", "b2", 1, `{}`}, OwnWorkRow{"c", "b1", 3, `{}`}
	put(a)
	put(b)
	want(b, a)
	a.DataJSON = `{"x":1}`
	put(a)
	put(c, "b", "gone")
	want(a, c)
	// A deleted bot takes its work with it.
	if err := db.DeleteBotRuntime("b1"); err != nil {
		t.Fatal(err)
	}
	want()
}
