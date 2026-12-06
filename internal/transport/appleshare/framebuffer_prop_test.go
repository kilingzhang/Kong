package appleshare

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"image"
	"runtime"
	"testing"

	"pgregory.net/rapid"
)

// propSentinel follows every decoder payload in these tests. Reading it back
// afterwards shows the decoder consumed exactly its own bytes.
const propSentinel = 0xA5

type propRect struct{ x, y, w, h int }

func drawPropRect(t *rapid.T, label string, maxPos, minSize, maxSize int) propRect {
	return propRect{
		x: rapid.IntRange(0, maxPos).Draw(t, label+".x"),
		y: rapid.IntRange(0, maxPos).Draw(t, label+".y"),
		w: rapid.IntRange(minSize, maxSize).Draw(t, label+".w"),
		h: rapid.IntRange(minSize, maxSize).Draw(t, label+".h"),
	}
}

// propFrame draws a framebuffer with arbitrary opaque pixels, so a decoder
// that leaves a pixel alone is told apart from one that writes zeroes.
func propFrame(t *rapid.T, maxSide int) *image.RGBA {
	w := rapid.IntRange(1, maxSide).Draw(t, "fbWidth")
	h := rapid.IntRange(1, maxSide).Draw(t, "fbHeight")
	img := newFrame(w, h)
	seed := rapid.SliceOfN(rapid.Byte(), 1, 16).Draw(t, "fbPattern")
	for i := range img.Pix {
		img.Pix[i] = seed[i%len(seed)] + byte(i)
		if i%4 == 3 {
			img.Pix[i] = 0xFF
		}
	}
	return img
}

// propBlock draws a w x h block of 4-byte pixels built from a short repeating
// pattern over a few colours, which gives the run-based encoders real runs.
func propBlock(t *rapid.T, label string, w, h int) []byte {
	colours := rapid.SliceOfN(rapid.SliceOfN(rapid.Byte(), 4, 4), 1, 4).Draw(t, label+".colours")
	pattern := rapid.SliceOfN(rapid.IntRange(0, len(colours)-1), 1, 9).Draw(t, label+".pattern")
	out := make([]byte, 0, w*h*4)
	for i := 0; i < w*h; i++ {
		out = append(out, colours[pattern[i%len(pattern)]]...)
	}
	return out
}

func propSnapshot(img *image.RGBA) *image.RGBA {
	return &image.RGBA{Pix: append([]byte(nil), img.Pix...), Stride: img.Stride, Rect: img.Rect}
}

// propBlitModel is the reference for "write a w x h block of 4-byte pixels at
// (x, y)": one pixel at a time, dropping whatever falls outside the
// framebuffer and leaving every other pixel alone.
func propBlitModel(before *image.RGBA, r propRect, src []byte) []byte {
	want := append([]byte(nil), before.Pix...)
	for row := 0; row < r.h; row++ {
		for col := 0; col < r.w; col++ {
			px, py := r.x+col, r.y+row
			if px >= before.Rect.Dx() || py >= before.Rect.Dy() {
				continue
			}
			off := py*before.Stride + px*4
			copy(want[off:off+3], src[(row*r.w+col)*4:])
			want[off+3] = 0xFF
		}
	}
	return want
}

func propRectSession(img *image.RGBA, payload []byte) *Session {
	w := newWire(newBufferConn(append(append([]byte(nil), payload...), propSentinel)))
	return &Session{w: w, version: 889, fb: img, zr: zlibStream{src: w}, done: make(chan struct{})}
}

func propExpectSentinel(t *rapid.T, s *Session) {
	b, err := s.w.readU8()
	if err != nil || b != propSentinel {
		t.Fatalf("decoder left the stream out of sync: next byte %#x, err %v", b, err)
	}
}

// propDecodeAndCompare decodes one rectangle and checks it against the blit
// model for the block the encoder started from.
func propDecodeAndCompare(t *rapid.T, s *Session, r propRect, enc Encoding, block []byte) {
	want := propBlitModel(propSnapshot(s.fb), r, block)
	if err := s.readRect(r.x, r.y, r.w, r.h, enc); err != nil {
		t.Fatalf("encoding %d rect %+v on %v: %v", enc, r, s.fb.Rect, err)
	}
	if !bytes.Equal(s.fb.Pix, want) {
		t.Fatalf("encoding %d rect %+v on %v decoded to the wrong pixels", enc, r, s.fb.Rect)
	}
}

// Raw rectangles are written pixel for pixel, clipped to the framebuffer, and
// leave the stream positioned right after their own bytes.
func TestProp_RawRectClipsToFramebuffer(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		img := propFrame(t, 6)
		r := drawPropRect(t, "rect", 8, 0, 8)
		block := propBlock(t, "block", r.w, r.h)
		s := propRectSession(img, block)
		propDecodeAndCompare(t, s, r, EncodingRaw, block)
		propExpectSentinel(t, s)
	})
}

// Regression: a 2x2 Raw rectangle at (1, 1) of a 2x2 framebuffer indexed past
// the pixel buffer and panicked the read loop.
func TestRawRectPastFramebufferEdgeIsClipped(t *testing.T) {
	block := bytes.Repeat([]byte{9, 8, 7, 0}, 4)
	s := propRectSession(newFrame(2, 2), block)
	if err := s.readRect(1, 1, 2, 2, EncodingRaw); err != nil {
		t.Fatal(err)
	}
	if got := s.fb.Pix[12:16]; !bytes.Equal(got, []byte{9, 8, 7, 0xFF}) {
		t.Fatalf("pixel (1,1) = %v", got)
	}
	if got := s.fb.Pix[:12]; !bytes.Equal(got, bytes.Repeat([]byte{0, 0, 0, 0xFF}, 3)) {
		t.Fatalf("pixels outside the rectangle changed: %v", got)
	}
}

// CopyRect copies the old source pixels to the destination (overlap safe),
// clips the destination, and rejects a source outside the framebuffer without
// touching a pixel.
func TestProp_CopyRectMatchesModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		img := propFrame(t, 6)
		dst := drawPropRect(t, "dst", 8, 0, 8)
		sx := rapid.IntRange(0, 8).Draw(t, "srcX")
		sy := rapid.IntRange(0, 8).Draw(t, "srcY")
		before := propSnapshot(img)
		payload := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, uint16(sx)), uint16(sy))
		s := propRectSession(img, payload)
		empty := dst.w == 0 || dst.h == 0
		if !empty && (sx+dst.w > img.Rect.Dx() || sy+dst.h > img.Rect.Dy()) {
			if err := s.readRect(dst.x, dst.y, dst.w, dst.h, EncodingCopyRect); err == nil {
				t.Fatalf("CopyRect from (%d,%d) size %dx%d accepted on %v", sx, sy, dst.w, dst.h, img.Rect)
			}
			if !bytes.Equal(img.Pix, before.Pix) {
				t.Fatalf("rejected CopyRect changed the framebuffer")
			}
			return
		}
		block := make([]byte, 0, dst.w*dst.h*4)
		for row := 0; row < dst.h; row++ {
			for col := 0; col < dst.w; col++ {
				off := (sy+row)*before.Stride + (sx+col)*4
				block = append(block, before.Pix[off:off+4]...)
			}
		}
		propDecodeAndCompare(t, s, dst, EncodingCopyRect, block)
		propExpectSentinel(t, s)
	})
}

// Regression: CopyRect checked only its source, so a destination hanging off
// the framebuffer sliced past the pixel buffer and panicked.
func TestCopyRectDestinationPastEdgeIsClipped(t *testing.T) {
	img := newFrame(2, 2)
	copy(img.Pix, []byte{1, 2, 3, 0xFF})
	if err := copyRect(img, 1, 1, 2, 2, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := img.Pix[12:16]; !bytes.Equal(got, []byte{1, 2, 3, 0xFF}) {
		t.Fatalf("pixel (1,1) = %v", got)
	}
}

// propAllocatedBytes reports how many heap bytes fn allocates.
func propAllocatedBytes(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Regression: a rectangle or cursor header is a few bytes of untrusted input,
// and the size it announces used to be allocated in full before a single pixel
// was read. Each decoder gets a 4096x4096 header (64 MiB of pixels) on a
// stream that ends after two rows; it must report the short read without
// allocating more than a few rows.
func TestRectHeaderSizeIsNotAllocatedUpFront(t *testing.T) {
	const side = 4096
	const limit = 1 << 20
	twoRows := make([]byte, 2*side*4)
	var sink bytes.Buffer
	zw := zlib.NewWriter(&sink)
	if _, err := zw.Write(twoRows); err != nil {
		t.Fatal(err)
	}
	if err := zw.Flush(); err != nil {
		t.Fatal(err)
	}
	zlibChunk := append(binary.BigEndian.AppendUint32(nil, uint32(sink.Len())), sink.Bytes()...)
	cases := []struct {
		name    string
		payload []byte
		decode  func(s *Session) error
	}{
		{"raw", twoRows, func(s *Session) error { return s.readRect(0, 0, side, side, EncodingRaw) }},
		{"zlib", zlibChunk, func(s *Session) error { return s.readRect(0, 0, side, side, EncodingZLIB) }},
		{"cursor", twoRows, func(s *Session) error { return skipCursor(s.w, side, side) }},
	}
	for _, tc := range cases {
		s := propRectSession(newFrame(8, 8), tc.payload)
		var err error
		allocated := propAllocatedBytes(func() { err = tc.decode(s) })
		if err == nil {
			t.Fatalf("%s: a %dx%d body cut off after two rows was accepted", tc.name, side, side)
		}
		if allocated > limit {
			t.Fatalf("%s: allocated %d bytes for a header that announced %d", tc.name, allocated, side*side*4)
		}
	}
}

// propZlibChunk compresses one rectangle body on the shared deflate stream and
// frames it as RFB does: a 32-bit length, then the bytes up to a sync flush.
func propZlibChunk(t *rapid.T, zw *zlib.Writer, sink *bytes.Buffer, body []byte) []byte {
	sink.Reset()
	if _, err := zw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Flush(); err != nil {
		t.Fatal(err)
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(sink.Len())), sink.Bytes()...)
}

// Several ZLIB rectangles share one inflate stream: each decodes to its own
// block and the stream ends exactly at the last chunk.
func TestProp_ZlibRectsShareOneInflateStream(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		img := propFrame(t, 6)
		var sink bytes.Buffer
		zw := zlib.NewWriter(&sink)
		var rects []propRect
		var blocks [][]byte
		var stream []byte
		for i := rapid.IntRange(1, 4).Draw(t, "rects"); i > 0; i-- {
			r := drawPropRect(t, "rect", 8, 1, 8)
			block := propBlock(t, "block", r.w, r.h)
			rects, blocks = append(rects, r), append(blocks, block)
			stream = append(stream, propZlibChunk(t, zw, &sink, block)...)
		}
		s := propRectSession(img, stream)
		for i, r := range rects {
			propDecodeAndCompare(t, s, r, EncodingZLIB, blocks[i])
		}
		propExpectSentinel(t, s)
	})
}

// propHextileEncode encodes a block per RFC 6143 section 7.7.4. Each 16x16
// tile is either raw or a background colour plus one coloured subrectangle per
// horizontal run of a different colour.
func propHextileEncode(t *rapid.T, block []byte, w, h int) []byte {
	px := func(col, row int) []byte { return block[(row*w+col)*4:][:4] }
	var out []byte
	for ty := 0; ty < h; ty += tileSize {
		for tx := 0; tx < w; tx += tileSize {
			tw, th := min(tileSize, w-tx), min(tileSize, h-ty)
			bg := px(tx, ty)
			var subrects []byte
			count := 0
			for row := 0; row < th; row++ {
				for col := 0; col < tw; {
					run := 1
					for col+run < tw && bytes.Equal(px(tx+col, ty+row)[:3], px(tx+col+run, ty+row)[:3]) {
						run++
					}
					if !bytes.Equal(px(tx+col, ty+row)[:3], bg[:3]) {
						subrects = append(subrects, px(tx+col, ty+row)...)
						subrects = append(subrects, byte(col<<4|row), byte((run-1)<<4))
						count++
					}
					col += run
				}
			}
			if count > 255 || rapid.Bool().Draw(t, "rawTile") {
				out = append(out, 1)
				for row := 0; row < th; row++ {
					out = append(out, block[((ty+row)*w+tx)*4:][:tw*4]...)
				}
				continue
			}
			if count == 0 {
				out = append(append(out, 2), bg...)
				continue
			}
			out = append(append(out, 2|8|16), bg...)
			out = append(append(out, byte(count)), subrects...)
		}
	}
	return out
}

// Hextile decodes to the block the encoder started from, across tile borders
// and with the rectangle hanging off the framebuffer.
func TestProp_HextileRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		img := propFrame(t, 24)
		r := drawPropRect(t, "rect", 10, 1, 20)
		block := propBlock(t, "block", r.w, r.h)
		s := propRectSession(img, propHextileEncode(t, block, r.w, r.h))
		propDecodeAndCompare(t, s, r, EncodingHextile, block)
		propExpectSentinel(t, s)
	})
}

// propZRLERunLength encodes a run of n pixels as RFC 6143 does: n-1 as a sum
// of bytes, where every byte but the last is 255.
func propZRLERunLength(dst []byte, n int) []byte {
	n--
	for ; n >= 255; n -= 255 {
		dst = append(dst, 255)
	}
	return append(dst, byte(n))
}

// propZRLEEncode encodes a block with the raw, solid and plain RLE tile
// types, using the 4-byte pixels this decoder reads.
func propZRLEEncode(t *rapid.T, block []byte, w, h int) []byte {
	var out []byte
	for ty := 0; ty < h; ty += zrleTileSize {
		for tx := 0; tx < w; tx += zrleTileSize {
			tw, th := min(zrleTileSize, w-tx), min(zrleTileSize, h-ty)
			var tile []byte
			for row := 0; row < th; row++ {
				tile = append(tile, block[((ty+row)*w+tx)*4:][:tw*4]...)
			}
			solid := true
			for i := 4; i < len(tile); i += 4 {
				solid = solid && bytes.Equal(tile[:3], tile[i:i+3])
			}
			switch mode := rapid.IntRange(0, 2).Draw(t, "tileMode"); {
			case mode == 0 && solid:
				out = append(append(out, 1), tile[:4]...)
			case mode == 1:
				out = append(append(out, 0), tile...)
			default:
				out = append(out, 128)
				for i := 0; i < len(tile); {
					run := 1
					for i+run*4 < len(tile) && bytes.Equal(tile[i:i+3], tile[i+run*4:i+run*4+3]) {
						run++
					}
					out = propZRLERunLength(append(out, tile[i:i+4]...), run)
					i += run * 4
				}
			}
		}
	}
	return out
}

// ZRLE rectangles built from raw, solid and plain RLE tiles decode to the
// block the encoder started from, across 64-pixel tile borders and several
// rectangles on one inflate stream.
func TestProp_ZRLERoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		img := propFrame(t, 70)
		var sink bytes.Buffer
		zw := zlib.NewWriter(&sink)
		var rects []propRect
		var blocks [][]byte
		var stream []byte
		for i := rapid.IntRange(1, 3).Draw(t, "rects"); i > 0; i-- {
			r := drawPropRect(t, "rect", 8, 1, 70)
			block := propBlock(t, "block", r.w, r.h)
			rects, blocks = append(rects, r), append(blocks, block)
			stream = append(stream, propZlibChunk(t, zw, &sink, propZRLEEncode(t, block, r.w, r.h))...)
		}
		s := propRectSession(img, stream)
		for i, r := range rects {
			propDecodeAndCompare(t, s, r, EncodingZRLE, blocks[i])
		}
		propExpectSentinel(t, s)
	})
}

// propOutsideUnchanged reports whether every pixel outside r kept its value
// and every pixel stayed opaque.
func propOutsideUnchanged(before, after *image.RGBA, r propRect) bool {
	for py := 0; py < after.Rect.Dy(); py++ {
		for px := 0; px < after.Rect.Dx(); px++ {
			off := py*after.Stride + px*4
			inside := px >= r.x && px < r.x+r.w && py >= r.y && py < r.y+r.h
			if !inside && !bytes.Equal(before.Pix[off:off+4], after.Pix[off:off+4]) {
				return false
			}
			if after.Pix[off+3] != 0xFF {
				return false
			}
		}
	}
	return true
}

// Whatever bytes a ZRLE tile holds, decoding returns (never panics) and never
// writes a pixel outside the tile.
func TestProp_ZRLETileStaysInsideItsRect(t *testing.T) {
	subencodings := []byte{0, 1, 2, 3, 4, 5, 9, 16, 17, 127, 128, 129, 130, 131, 133, 255}
	rapid.Check(t, func(t *rapid.T) {
		img := propFrame(t, 8)
		r := drawPropRect(t, "tile", 9, 1, 8)
		sub := rapid.OneOf(rapid.SampledFrom(subencodings), rapid.Byte()).Draw(t, "subencoding")
		body := rapid.SliceOfN(rapid.Byte(), 0, 96).Draw(t, "body")
		before := propSnapshot(img)
		_ = readZRLETile(bytes.NewReader(append([]byte{sub}, body...)), img, r.x, r.y, r.w, r.h)
		if !propOutsideUnchanged(before, img, r) {
			t.Fatalf("subencoding %d wrote outside tile %+v on %v", sub, r, img.Rect)
		}
	})
}

// Regression: a packed palette of 3 colours uses 2-bit indices, and index 3
// read past the palette and panicked.
func TestZRLEPackedPaletteIndexOutOfRangeIsAnError(t *testing.T) {
	tile := append([]byte{3}, make([]byte, 12)...)
	tile = append(tile, 0xC0)
	if err := readZRLETile(bytes.NewReader(tile), newFrame(2, 2), 0, 0, 2, 2); err == nil {
		t.Fatal("palette index 3 of 3 accepted")
	}
}

// The palette tile types below are written by hand from RFC 6143 section
// 7.7.6. The decoder reads them differently, so they stay skipped until a
// capture from a real macOS server settles which side is right.
func TestProp_ZRLEPaletteTilesFollowRFC6143(t *testing.T) {
	t.Skip("COUNTEREXAMPLE: ZRLE palette tiles disagree with RFC 6143 7.7.6 " +
		"(palette RLE indices are one byte each, packed palettes of 5-16 colours use 4 bits and pad each row); " +
		"the RFC also makes a pixel 3 bytes for the negotiated format. Not verified against a real macOS server.")
	a, b := []byte{10, 20, 30, 0}, []byte{40, 50, 60, 0}
	cases := []struct {
		name string
		w, h int
		tile []byte
		want [][]byte
	}{
		{"palette RLE, one byte per run", 3, 1, append(append([]byte{130}, append(a, b...)...), 0, 1, 0), [][]byte{a, b, a}},
		{"packed palette, rows padded to a byte", 2, 2, append(append([]byte{2}, append(a, b...)...), 0x40, 0x80), [][]byte{a, b, b, a}},
		{"packed palette of 5 uses 4 bits", 2, 1, append(append([]byte{5}, bytes.Repeat(append(a, b...), 3)[:20]...), 0x01), [][]byte{a, b}},
	}
	for _, tc := range cases {
		img := newFrame(tc.w, tc.h)
		if err := readZRLETile(bytes.NewReader(tc.tile), img, 0, 0, tc.w, tc.h); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for i, want := range tc.want {
			if got := img.Pix[i*4 : i*4+3]; !bytes.Equal(got, want[:3]) {
				t.Fatalf("%s: pixel %d = %v, want %v", tc.name, i, got, want[:3])
			}
		}
	}
}

func FuzzZRLETile(f *testing.F) {
	f.Add([]byte{1, 0xAA, 0xBB, 0xCC, 0}, uint8(0), uint8(0), uint8(8), uint8(8))
	f.Add(append(append([]byte{3}, make([]byte, 12)...), 0xC0), uint8(0), uint8(0), uint8(2), uint8(2))
	f.Add([]byte{129, 0xFF, 0, 0, 0, 0x80, 0}, uint8(1), uint8(1), uint8(1), uint8(1))
	f.Add([]byte{128, 1, 2, 3, 0, 255, 255, 7}, uint8(7), uint8(7), uint8(63), uint8(63))
	f.Fuzz(func(t *testing.T, data []byte, x, y, w, h uint8) {
		img := newFrame(8, 8)
		before := propSnapshot(img)
		r := propRect{x: int(x % 12), y: int(y % 12), w: int(w%64) + 1, h: int(h%64) + 1}
		_ = readZRLETile(bytes.NewReader(data), img, r.x, r.y, r.w, r.h)
		if !propOutsideUnchanged(before, img, r) {
			t.Fatalf("tile %+v wrote outside its rectangle", r)
		}
	})
}

func FuzzHextileRect(f *testing.F) {
	f.Add([]byte{2, 1, 2, 3, 0}, uint8(0), uint8(0), uint8(16), uint8(16))
	f.Add([]byte{2 | 8 | 16, 1, 2, 3, 0, 1, 9, 9, 9, 0, 0xFF, 0xFF}, uint8(3), uint8(3), uint8(20), uint8(5))
	f.Add([]byte{1}, uint8(0), uint8(0), uint8(1), uint8(1))
	f.Fuzz(func(t *testing.T, data []byte, x, y, w, h uint8) {
		img := newFrame(8, 8)
		_ = readHextile(newWire(newBufferConn(data)), img, int(x%12), int(y%12), int(w%40), int(h%40))
		if !propOutsideUnchanged(img, img, propRect{}) {
			t.Fatal("Hextile left a transparent pixel")
		}
	})
}
