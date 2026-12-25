//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	xdraw "golang.org/x/image/draw"
)

// TestSmallerImageKeepsItsColors compares each kind of picture that is made
// smaller with what the drawing library makes of it.
func TestSmallerImageKeepsItsColors(t *testing.T) {
	soft := image.NewRGBA(image.Rect(0, 0, 301, 203))
	for y := range 203 {
		for x := range 301 {
			soft.SetRGBA(x, y, color.RGBA{uint8(x * 255 / 300), uint8(y * 255 / 202), uint8((x + y) * 255 / 502), 255})
		}
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, soft, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	fromJPEG, err := jpeg.Decode(&photo)
	if err != nil {
		t.Fatal(err)
	}
	gray := image.NewGray(soft.Rect)
	xdraw.Draw(gray, gray.Rect, soft, image.Point{}, xdraw.Src)
	straight := image.NewNRGBA(soft.Rect)
	for y := range 203 {
		for x := range 301 {
			straight.SetNRGBA(x, y, color.NRGBA{200, 100, 50, uint8(x * 255 / 300)})
		}
	}
	for name, src := range map[string]image.Image{
		"photo": fromJPEG, "gray": gray, "opaque": soft, "see-through": straight,
		"part of a photo":    fromJPEG.(*image.YCbCr).SubImage(image.Rect(21, 13, 290, 190)),
		"part of a drawing":  soft.SubImage(image.Rect(7, 5, 280, 201)),
		"one pixel high":     soft.SubImage(image.Rect(0, 4, 301, 5)),
		"part of the shades": straight.SubImage(image.Rect(9, 9, 300, 180)),
	} {
		b := src.Bounds()
		w, h := max(1, b.Dx()/3), max(1, b.Dy()/3)
		got := smallerImage(src, w, h)
		want := image.NewRGBA(image.Rect(0, 0, w, h))
		xdraw.BiLinear.Scale(want, want.Rect, src, b, xdraw.Over, nil)
		if got.Bounds() != want.Rect {
			t.Fatalf("%s: got %v, want %v", name, got.Bounds(), want.Rect)
		}
		for y := range h {
			for x := range w {
				r, g, bl, a := got.At(x, y).RGBA()
				wr, wg, wb, wa := want.At(x, y).RGBA()
				for i, d := range [4]int{int(r) - int(wr), int(g) - int(wg), int(bl) - int(wb), int(a) - int(wa)} {
					if max(d, -d) > 6*257 {
						t.Fatalf("%s: pixel %d,%d is %v, want %v (channel %d)", name, x, y, got.At(x, y), want.At(x, y), i)
					}
				}
			}
		}
	}
}

// TestPhotoIsSentUpright takes a photo as a camera saves it in each of the
// eight ways to hold it. What is sent of it does not say how it was held, so
// it has to be turned: the upright photo is red at the top and wider than high.
func TestPhotoIsSentUpright(t *testing.T) {
	// Where the upright photo's top left and top right end up in the file.
	for turn, corners := range map[int][2]image.Point{
		1: {{0, 0}, {1, 0}}, 2: {{1, 0}, {0, 0}}, 3: {{1, 1}, {0, 1}}, 4: {{0, 1}, {1, 1}},
		5: {{0, 0}, {0, 1}}, 6: {{0, 1}, {0, 0}}, 7: {{1, 1}, {1, 0}}, 8: {{1, 0}, {1, 1}},
	} {
		w, h := 1200, 800
		if turn >= 5 {
			w, h = h, w
		}
		saved := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				at := image.Pt(min(x*2/w, 1), min(y*2/h, 1))
				// Left of the top is red, its right green, the rest blue.
				part := color.RGBA{0, 0, 200, 255}
				switch at {
				case corners[0]:
					part = color.RGBA{200, 0, 0, 255}
				case corners[1]:
					part = color.RGBA{0, 200, 0, 255}
				}
				saved.SetRGBA(x, y, part)
			}
		}
		var file bytes.Buffer
		if err := jpeg.Encode(&file, saved, &jpeg.Options{Quality: 100}); err != nil {
			t.Fatal(err)
		}
		sent, ok := encodeResizedImagePreview(withPhotoTurn(file.Bytes(), turn), ".jpg", 300, 80)
		if !ok || !sent.isPreview || sent.origWidth != 1200 || sent.origHeight != 800 {
			t.Fatalf("held %d: ok=%v, %dx%d", turn, ok, sent.origWidth, sent.origHeight)
		}
		got, err := jpeg.Decode(bytes.NewReader(sent.data))
		if err != nil || got.Bounds().Dx() != 300 || got.Bounds().Dy() != 200 {
			t.Fatalf("held %d: %v, %v", turn, err, got.Bounds())
		}
		wants := map[image.Point]color.RGBA{
			{75, 50}: {200, 0, 0, 255}, {225, 50}: {0, 200, 0, 255},
			{75, 150}: {0, 0, 200, 255}, {225, 150}: {0, 0, 200, 255},
		}
		for at, want := range wants {
			r, g, b, _ := got.At(at.X, at.Y).RGBA()
			if (r>>8 > 100) != (want.R > 0) || (g>>8 > 100) != (want.G > 0) || (b>>8 > 100) != (want.B > 0) {
				t.Fatalf("held %d: %v is %v, want %v", turn, at, got.At(at.X, at.Y), want)
			}
		}
	}
	for _, cut := range [][]byte{nil, {0xff, 0xd8}, {0xff, 0xd8, 0xff, 0xe1, 0xff, 0xff}, withPhotoTurn([]byte{0xff, 0xd8}, 6)[:20]} {
		if turn := photoTurn(cut); turn != 1 {
			t.Fatalf("a photo cut short is held %d", turn)
		}
	}
}

// withPhotoTurn adds the EXIF data of a camera to a JPEG.
func withPhotoTurn(photo []byte, turn int) []byte {
	exif := []byte("Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x02")
	exif = append(exif, 0x01, 0x0f, 0, 2, 0, 0, 0, 1, 0, 0, 0, 0) // the maker
	exif = append(exif, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, byte(turn), 0, 0)
	exif = append(exif, 0, 0, 0, 0)
	out := append([]byte{0xff, 0xd8, 0xff, 0xe1}, binary.BigEndian.AppendUint16(nil, uint16(2+len(exif)))...)
	return append(append(out, exif...), photo[2:]...)
}
