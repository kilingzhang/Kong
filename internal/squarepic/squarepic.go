// Package squarepic makes small square pictures of people and bots.
package squarepic

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg" // pictures may be JPEG
	"image/png"

	"golang.org/x/image/draw"
)

// Make cuts the middle out of a PNG or JPEG picture and scales it to a PNG of
// side x side pixels.
func Make(data []byte, side int) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	cut := min(b.Dx(), b.Dy())
	if cut == 0 {
		return nil, errors.New("empty picture")
	}
	x, y := b.Min.X+(b.Dx()-cut)/2, b.Min.Y+(b.Dy()-cut)/2
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, image.Rect(x, y, x+cut, y+cut), draw.Src, nil)
	var out bytes.Buffer
	err = png.Encode(&out, dst)
	return out.Bytes(), err
}
