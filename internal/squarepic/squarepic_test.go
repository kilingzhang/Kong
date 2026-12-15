package squarepic

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestMakeCutsTheMiddle(t *testing.T) {
	// Red on both sides of a blue middle.
	src := image.NewRGBA(image.Rect(0, 0, 300, 100))
	for y := range 100 {
		for x := range 300 {
			tone := color.RGBA{R: 255, A: 255}
			if x >= 100 && x < 200 {
				tone = color.RGBA{B: 255, A: 255}
			}
			src.Set(x, y, tone)
		}
	}
	var in bytes.Buffer
	if err := jpeg.Encode(&in, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	out, err := Make(in.Bytes(), 48)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil || img.Bounds() != image.Rect(0, 0, 48, 48) {
		t.Fatalf("picture = %v, %v", img, err)
	}
	for _, x := range []int{3, 24, 44} {
		if r, _, b, _ := img.At(x, 24).RGBA(); b < r*4 {
			t.Errorf("at %d: red %d, blue %d, want the blue middle", x, r>>8, b>>8)
		}
	}
	if _, err := Make([]byte("not a picture"), 48); err == nil {
		t.Error("made a picture from no picture")
	}
}
