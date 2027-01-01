package testpreview

import (
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Save writes what a tester shows to KONG_RENDER_DIR, for a look at it. It does
// nothing where that is not set.
func Save(t testing.TB, name string, shown interface{ Image() *image.RGBA }) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(f, shown.Image()), f.Close()); err != nil {
		t.Fatal(err)
	}
}
