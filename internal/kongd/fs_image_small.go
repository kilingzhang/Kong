//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/binary"
	"image"
	"runtime"

	xdraw "golang.org/x/image/draw"
)

// smallerImage returns src at w by h pixels, each the average of those it
// covers. The rows are worked on in parallel: on one core, this took longer
// than reading a photo.
func smallerImage(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	switch m := src.(type) {
	case *image.YCbCr:
		// The planes of a photo are smaller than its colors, and what comes out
		// goes into a JPEG without being converted.
		out := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
		chroma := chromaBounds(m, b)
		cw, ch := (w+1)/2, (h+1)/2
		averagePlane(plane{out.Y, out.YStride, w, h}, plane{m.Y[m.YOffset(b.Min.X, b.Min.Y):], m.YStride, b.Dx(), b.Dy()})
		first := m.COffset(b.Min.X, b.Min.Y)
		averagePlane(plane{out.Cb, out.CStride, cw, ch}, plane{m.Cb[first:], m.CStride, chroma.X, chroma.Y})
		averagePlane(plane{out.Cr, out.CStride, cw, ch}, plane{m.Cr[first:], m.CStride, chroma.X, chroma.Y})
		return out
	case *image.Gray:
		out := image.NewGray(image.Rect(0, 0, w, h))
		averagePlane(plane{out.Pix, out.Stride, w, h}, plane{m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride, b.Dx(), b.Dy()})
		return out
	case *image.RGBA:
		out := image.NewRGBA(image.Rect(0, 0, w, h))
		averagePixels(out, plane{m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride, b.Dx(), b.Dy()}, false)
		return out
	case *image.NRGBA:
		out := image.NewRGBA(image.Rect(0, 0, w, h))
		averagePixels(out, plane{m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride, b.Dx(), b.Dy()}, true)
		return out
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(out, out.Bounds(), src, b, xdraw.Over, nil)
	return out
}

type plane struct {
	pix           []byte
	stride        int
	width, height int
}

// chromaBounds is how many color samples a photo has in each direction.
func chromaBounds(m *image.YCbCr, b image.Rectangle) image.Point {
	last := m.COffset(b.Max.X-1, b.Max.Y-1) - m.COffset(b.Min.X, b.Min.Y)
	return image.Pt(last%m.CStride+1, last/m.CStride+1)
}

// covered is what pixel i of to covers of from: at least one.
func covered(i, to, from int) (first, end int) {
	first = i * from / to
	return first, max((i+1)*from/to, first+1)
}

// inRows calls do for every row below height, in bands on all cores.
func inRows(height int, do func(y int)) {
	const band = 16
	inParallel((height+band-1)/band, runtime.GOMAXPROCS(0), func(i int) {
		for y := i * band; y < min((i+1)*band, height); y++ {
			do(y)
		}
	})
}

func averagePlane(to, from plane) {
	inRows(to.height, func(y int) {
		y0, y1 := covered(y, to.height, from.height)
		row := to.pix[y*to.stride:][:to.width]
		for x := range row {
			x0, x1 := covered(x, to.width, from.width)
			sum := 0
			for sy := y0; sy < y1; sy++ {
				for _, v := range from.pix[sy*from.stride+x0 : sy*from.stride+x1] {
					sum += int(v)
				}
			}
			n := (x1 - x0) * (y1 - y0)
			row[x] = byte((sum + n/2) / n)
		}
	})
}

// averagePixels averages pixels of four bytes. In straight ones the color is
// not multiplied with the opacity yet, as it is in what comes out.
func averagePixels(to *image.RGBA, from plane, straight bool) {
	width, height := to.Rect.Dx(), to.Rect.Dy()
	inRows(height, func(y int) {
		y0, y1 := covered(y, height, from.height)
		row := to.Pix[y*to.Stride:][:4*width]
		for x := range width {
			x0, x1 := covered(x, width, from.width)
			var r, g, b, a int
			for sy := y0; sy < y1; sy++ {
				line := from.pix[sy*from.stride+4*x0 : sy*from.stride+4*x1]
				for len(line) >= 4 {
					alpha := int(line[3])
					if straight && alpha != 255 {
						r += int(line[0]) * alpha / 255
						g += int(line[1]) * alpha / 255
						b += int(line[2]) * alpha / 255
					} else {
						r, g, b = r+int(line[0]), g+int(line[1]), b+int(line[2])
					}
					a += alpha
					line = line[4:]
				}
			}
			n := (x1 - x0) * (y1 - y0)
			px := row[4*x : 4*x+4]
			px[0], px[1], px[2], px[3] = byte((r+n/2)/n), byte((g+n/2)/n), byte((b+n/2)/n), byte((a+n/2)/n)
		}
	})
}

// photoTurn is how a camera held a photo, from 1 (upright) to 8, as the
// orientation in its EXIF data says. A picture without one is upright.
func photoTurn(photo []byte) int {
	rest, isJPEG := bytes.CutPrefix(photo, []byte{0xff, 0xd8})
	for isJPEG && len(rest) >= 4 && rest[0] == 0xff && rest[1] != 0xda {
		size := 2 + int(binary.BigEndian.Uint16(rest[2:]))
		if size < 4 || size > len(rest) {
			break
		}
		if exif, ok := bytes.CutPrefix(rest[4:size], []byte("Exif\x00\x00")); ok && rest[1] == 0xe1 {
			return exifTurn(exif)
		}
		rest = rest[size:]
	}
	return 1
}

func exifTurn(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if tiff[0] == 'I' {
		order = binary.LittleEndian
	}
	at := int64(order.Uint32(tiff[4:]))
	if at+2 > int64(len(tiff)) {
		return 1
	}
	entries := tiff[at+2:]
	for range order.Uint16(tiff[at:]) {
		if len(entries) < 12 {
			break
		}
		const orientation = 0x0112
		if order.Uint16(entries) == orientation {
			if turn := int(order.Uint16(entries[8:])); turn >= 1 && turn <= 8 {
				return turn
			}
			break
		}
		entries = entries[12:]
	}
	return 1
}

// upright turns a photo the way its camera was held.
func upright(src image.Image, turn int) image.Image {
	if turn <= 1 || turn > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	from, ok := src.(*image.RGBA)
	if !ok {
		from = image.NewRGBA(image.Rect(0, 0, w, h))
		xdraw.Draw(from, from.Rect, src, b.Min, xdraw.Src)
	}
	outW, outH := w, h
	if turn >= 5 {
		outW, outH = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, outW, outH))
	for y := range outH {
		for x := range outW {
			// Where the pixel comes from: mirrored for 2, 4, 5 and 7, and from
			// a picture on its side for 5 to 8.
			sx, sy := x, y
			switch turn {
			case 2:
				sx = w - 1 - x
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sy = h - 1 - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(out.Pix[out.PixOffset(x, y):][:4], from.Pix[from.PixOffset(from.Rect.Min.X+sx, from.Rect.Min.Y+sy):][:4])
		}
	}
	return out
}
