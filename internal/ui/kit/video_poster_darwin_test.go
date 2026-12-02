//go:build darwin

package kit

import (
	"image/color"
	"runtime"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo/ui"
)

func TestPosterRGBAFromCGImage(t *testing.T) {
	if !loadPosterFrameworks() {
		t.Fatal("loadPosterFrameworks() returned false")
	}
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY)
	if err != nil {
		t.Fatalf("dlopen CoreGraphics: %v", err)
	}
	var createImage func(ctx uintptr) uintptr
	purego.RegisterLibFunc(&createImage, cg, "CGBitmapContextCreateImage")

	// Rows in CoreGraphics bitmap memory start at the top scanline.
	src := []byte{
		255, 0, 0, 255, 0, 255, 0, 255, // top-left red, top-right green
		0, 0, 255, 255, 255, 255, 255, 255, // bottom-left blue, bottom-right white
	}
	space := cgColorSpaceCreateDeviceRGB()
	if space == 0 {
		t.Fatal("CGColorSpaceCreateDeviceRGB returned 0")
	}
	defer cgColorSpaceRelease(space)

	ctx := cgBitmapContextCreate(unsafe.Pointer(&src[0]), 2, 2, 8, 8, space, cgPremultipliedLast|cgByteOrder32Big)
	if ctx == 0 {
		t.Fatal("CGBitmapContextCreate returned 0")
	}
	frame := createImage(ctx)
	cgContextRelease(ctx)
	runtime.KeepAlive(src)
	if frame == 0 {
		t.Fatal("CGBitmapContextCreateImage returned 0")
	}
	defer cgImageRelease(frame)

	img := posterRGBAFromCGImage(frame)
	if img == nil {
		t.Fatal("posterRGBAFromCGImage returned nil")
	}
	if got := img.Bounds().Size(); got.X != 2 || got.Y != 2 {
		t.Fatalf("posterRGBAFromCGImage size = %v, want (2,2)", got)
	}

	checks := []struct {
		x, y int
		want color.RGBA
	}{
		{0, 0, color.RGBA{255, 0, 0, 255}},
		{1, 0, color.RGBA{0, 255, 0, 255}},
		{0, 1, color.RGBA{0, 0, 255, 255}},
		{1, 1, color.RGBA{255, 255, 255, 255}},
	}
	for _, tc := range checks {
		if got := img.RGBAAt(tc.x, tc.y); got != tc.want {
			t.Fatalf("pixel (%d,%d) = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}

	bm := ui.NewBitmap(img)
	if bm == nil {
		t.Fatal("ui.NewBitmap returned nil")
	}
	if w, h := bm.Size(); w != 2 || h != 2 {
		t.Fatalf("bitmap size = (%d,%d), want (2,2)", w, h)
	}
}

func TestLoadVideoPosterInvalidSource(t *testing.T) {
	if got := LoadVideoPoster(""); got != nil {
		t.Fatalf("LoadVideoPoster(\"\") = %v, want nil", got)
	}
	if got := LoadVideoPoster("/nonexistent/kong-missing-video.mp4"); got != nil {
		t.Fatalf("LoadVideoPoster(missing) = %v, want nil", got)
	}
}
