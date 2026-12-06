package appleshare

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"io"
)

const (
	tileSize     = 16
	zrleTileSize = 64
)

func setPixel(img *image.RGBA, x, y int, r, g, b byte) {
	if x < 0 || y < 0 || x >= img.Rect.Dx() || y >= img.Rect.Dy() {
		return
	}
	off := y*img.Stride + x*4
	img.Pix[off] = r
	img.Pix[off+1] = g
	img.Pix[off+2] = b
	img.Pix[off+3] = 0xFF
}

// blitRaw copies a w x h block of 4-byte pixels to (x, y). The part of the
// block that falls outside the framebuffer is dropped, so a rectangle the
// server sized for a different display can never index past the pixel buffer.
func blitRaw(img *image.RGBA, x, y, w, h int, src []byte) error {
	if w <= 0 || h <= 0 {
		return nil
	}
	if len(src) < w*h*4 {
		return errors.New("appleshare: short raw rectangle")
	}
	for row := 0; row < h; row++ {
		blitRawRow(img, x, y+row, w, src[row*w*4:(row+1)*w*4])
	}
	return nil
}

// blitRawRow writes one row of w 4-byte pixels at (x, y), clipped to the
// framebuffer.
func blitRawRow(img *image.RGBA, x, y, w int, src []byte) {
	if y < 0 || y >= img.Rect.Dy() {
		return
	}
	first := max(0, -x)
	last := min(w, img.Rect.Dx()-x)
	di := y*img.Stride + (x+first)*4
	for col := first; col < last; col++ {
		si := col * 4
		img.Pix[di] = src[si]
		img.Pix[di+1] = src[si+1]
		img.Pix[di+2] = src[si+2]
		img.Pix[di+3] = 0xFF
		di += 4
	}
}

// readRawRows reads h rows of w 4-byte pixels one row at a time and blits
// them clipped. Reading by row keeps the stream in sync for any rectangle
// while bounding the allocation a rectangle header can request to one row.
func readRawRows(readFull func([]byte) error, img *image.RGBA, x, y, w, h int) error {
	if w <= 0 || h <= 0 {
		return nil
	}
	row := make([]byte, w*4)
	for i := 0; i < h; i++ {
		if err := readFull(row); err != nil {
			return err
		}
		blitRawRow(img, x, y+i, w, row)
	}
	return nil
}

func copyRect(img *image.RGBA, x, y, w, h, srcX, srcY int) error {
	if w <= 0 || h <= 0 {
		return nil
	}
	if srcX < 0 || srcY < 0 || srcX+w > img.Rect.Dx() || srcY+h > img.Rect.Dy() {
		return errors.New("appleshare: CopyRect source outside framebuffer")
	}
	tmp := make([]byte, w*h*4)
	for row := 0; row < h; row++ {
		si := (srcY+row)*img.Stride + srcX*4
		copy(tmp[row*w*4:(row+1)*w*4], img.Pix[si:si+w*4])
	}
	for row := 0; row < h; row++ {
		blitRawRow(img, x, y+row, w, tmp[row*w*4:(row+1)*w*4])
	}
	return nil
}

// readHextile decodes one Hextile rectangle from the wire.
func readHextile(w *wire, img *image.RGBA, x, y, rw, rh int) error {
	bg := [3]byte{}
	fg := [3]byte{}
	for ty := 0; ty < rh; ty += tileSize {
		for tx := 0; tx < rw; tx += tileSize {
			tw := min(tileSize, rw-tx)
			th := min(tileSize, rh-ty)
			sub, err := w.readU8()
			if err != nil {
				return fmtShortRead("Hextile subencoding", err)
			}
			if sub&1 != 0 {
				buf, err := w.readBytes(tw * th * 4)
				if err != nil {
					return fmtShortRead("Hextile raw tile", err)
				}
				for row := 0; row < th; row++ {
					for col := 0; col < tw; col++ {
						off := (row*tw + col) * 4
						setPixel(img, x+tx+col, y+ty+row, buf[off], buf[off+1], buf[off+2])
					}
				}
				continue
			}
			if sub&2 != 0 {
				p, err := readPixel(w)
				if err != nil {
					return err
				}
				bg = p
			}
			if sub&4 != 0 {
				p, err := readPixel(w)
				if err != nil {
					return err
				}
				fg = p
			}
			for row := 0; row < th; row++ {
				for col := 0; col < tw; col++ {
					setPixel(img, x+tx+col, y+ty+row, bg[0], bg[1], bg[2])
				}
			}
			if sub&8 == 0 {
				continue
			}
			count, err := w.readU8()
			if err != nil {
				return fmtShortRead("Hextile subrect count", err)
			}
			for i := 0; i < int(count); i++ {
				colour := fg
				if sub&16 != 0 {
					p, err := readPixel(w)
					if err != nil {
						return err
					}
					colour = p
				}
				xy, err := w.readU8()
				if err != nil {
					return fmtShortRead("Hextile subrect xy", err)
				}
				wh, err := w.readU8()
				if err != nil {
					return fmtShortRead("Hextile subrect wh", err)
				}
				sx := x + tx + int(xy>>4)
				sy := y + ty + int(xy&0x0F)
				sw := int(wh>>4) + 1
				sh := int(wh&0x0F) + 1
				for row := 0; row < sh; row++ {
					for col := 0; col < sw; col++ {
						setPixel(img, sx+col, sy+row, colour[0], colour[1], colour[2])
					}
				}
			}
		}
	}
	return nil
}

func readPixel(w *wire) ([3]byte, error) {
	b, err := w.readBytes(4)
	if err != nil {
		return [3]byte{}, fmtShortRead("pixel", err)
	}
	return [3]byte{b[0], b[1], b[2]}, nil
}

// zlibStream keeps one zlib reader across rectangles, as RFB ZRLE and the
// zlib encoding require.
type zlibStream struct {
	src *wire
	r   io.ReadCloser
	cur *bytes.Reader
}

type zlibChunkReader struct {
	src  *wire
	cur  *bytes.Reader
	left int
}

func (c *zlibChunkReader) Read(p []byte) (int, error) {
	for c.left == 0 {
		n, err := c.src.readU32()
		if err != nil {
			return 0, err
		}
		if n > 1<<28 {
			return 0, fmt.Errorf("appleshare: compressed rectangle too large (%d)", n)
		}
		data, err := c.src.readBytes(int(n))
		if err != nil {
			return 0, err
		}
		c.cur = bytes.NewReader(data)
		c.left = len(data)
	}
	n, err := c.cur.Read(p)
	c.left -= n
	if err == io.EOF && c.left > 0 {
		err = nil
	}
	return n, err
}

func (z *zlibStream) reader() (io.Reader, error) {
	if z.r != nil {
		return z.r, nil
	}
	zr, err := zlib.NewReader(&zlibChunkReader{src: z.src})
	if err != nil {
		return nil, fmt.Errorf("appleshare: zlib stream: %w", err)
	}
	z.r = zr
	return zr, nil
}

func (z *zlibStream) close() {
	if z.r != nil {
		_ = z.r.Close()
		z.r = nil
	}
}

func readZlibRaw(z *zlibStream, img *image.RGBA, x, y, w, h int) error {
	r, err := z.reader()
	if err != nil {
		return err
	}
	return readRawRows(func(row []byte) error {
		if _, err := io.ReadFull(r, row); err != nil {
			return fmtShortRead("zlib rectangle", err)
		}
		return nil
	}, img, x, y, w, h)
}

func readZRLE(z *zlibStream, img *image.RGBA, x, y, w, h int) error {
	r, err := z.reader()
	if err != nil {
		return err
	}
	for ty := 0; ty < h; ty += zrleTileSize {
		for tx := 0; tx < w; tx += zrleTileSize {
			tw := min(zrleTileSize, w-tx)
			th := min(zrleTileSize, h-ty)
			if err := readZRLETile(r, img, x+tx, y+ty, tw, th); err != nil {
				return err
			}
		}
	}
	return nil
}

func readZRLETile(r io.Reader, img *image.RGBA, x, y, w, h int) error {
	var sub [1]byte
	if _, err := io.ReadFull(r, sub[:]); err != nil {
		return fmtShortRead("ZRLE subencoding", err)
	}
	switch {
	case sub[0] == 0:
		buf := make([]byte, w*h*4)
		if _, err := io.ReadFull(r, buf); err != nil {
			return fmtShortRead("ZRLE raw tile", err)
		}
		return blitRaw(img, x, y, w, h, buf)
	case sub[0] == 1:
		p, err := readZRLEPixel(r)
		if err != nil {
			return err
		}
		return fillRect(img, x, y, w, h, p)
	case sub[0] >= 2 && sub[0] <= 16:
		return readZRLEPalette(r, img, tileRect{x: x, y: y, w: w, h: h}, int(sub[0]), false)
	case sub[0] == 128:
		return readZRLERLE(r, img, tileRect{x: x, y: y, w: w, h: h})
	case sub[0] >= 129:
		return readZRLEPalette(r, img, tileRect{x: x, y: y, w: w, h: h}, int(sub[0])-128, true)
	default:
		return fmt.Errorf("appleshare: unsupported ZRLE subencoding %d", sub[0])
	}
}

func readZRLEPixel(r io.Reader) ([3]byte, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return [3]byte{}, fmtShortRead("ZRLE pixel", err)
	}
	return [3]byte{b[0], b[1], b[2]}, nil
}

// tileRect is the destination of one decoder tile in framebuffer pixels.
type tileRect struct {
	x, y, w, h int
}

func readZRLEPalette(r io.Reader, img *image.RGBA, tr tileRect, size int, rle bool) error {
	palette := make([][3]byte, size)
	for i := range palette {
		p, err := readZRLEPixel(r)
		if err != nil {
			return err
		}
		palette[i] = p
	}
	bits := 1
	for 1<<bits < size {
		bits++
	}
	br := &zrleBitReader{r: r}
	pos := 0
	for pos < tr.w*tr.h {
		value, err := br.readBits(bits)
		if err != nil {
			return err
		}
		if !rle {
			if value >= len(palette) {
				return fmt.Errorf("appleshare: ZRLE palette index %d out of range", value)
			}
			setPixel(img, tr.x+pos%tr.w, tr.y+pos/tr.w, palette[value][0], palette[value][1], palette[value][2])
			pos++
			continue
		}
		run := 1
		index := value
		if value&(1<<(bits-1)) != 0 {
			index = value &^ (1 << (bits - 1))
			if run, err = br.readRunLength(); err != nil {
				return err
			}
		}
		if index >= len(palette) {
			return fmt.Errorf("appleshare: ZRLE palette index %d out of range", index)
		}
		pos = fillRun(img, tr, pos, run, palette[index])
	}
	return nil
}

func readZRLERLE(r io.Reader, img *image.RGBA, tr tileRect) error {
	br := &zrleBitReader{r: r}
	pos := 0
	for pos < tr.w*tr.h {
		p, err := readZRLEPixel(br)
		if err != nil {
			return err
		}
		run, err := br.readRunLength()
		if err != nil {
			return err
		}
		pos = fillRun(img, tr, pos, run, p)
	}
	return nil
}

func fillRun(img *image.RGBA, tr tileRect, pos, run int, p [3]byte) int {
	for i := 0; i < run && pos < tr.w*tr.h; i++ {
		setPixel(img, tr.x+pos%tr.w, tr.y+pos/tr.w, p[0], p[1], p[2])
		pos++
	}
	return pos
}

// zrleBitReader reads MSB-first bit fields and RLE lengths from the ZRLE
// stream.
type zrleBitReader struct {
	r    io.Reader
	buf  [1]byte
	left uint8
}

func (b *zrleBitReader) readBits(n int) (int, error) {
	var v int
	for i := 0; i < n; i++ {
		if b.left == 0 {
			if _, err := io.ReadFull(b.r, b.buf[:]); err != nil {
				return 0, fmtShortRead("ZRLE bits", err)
			}
			b.left = 8
		}
		bit := (b.buf[0] >> (b.left - 1)) & 1
		b.left--
		v = (v << 1) | int(bit)
	}
	return v, nil
}

func (b *zrleBitReader) readRunLength() (int, error) {
	total := 1
	b.left = 0
	for {
		if _, err := io.ReadFull(b.r, b.buf[:]); err != nil {
			return 0, fmtShortRead("ZRLE run length", err)
		}
		total += int(b.buf[0])
		if b.buf[0] != 255 {
			return total, nil
		}
	}
}

func (b *zrleBitReader) Read(p []byte) (int, error) {
	if b.left != 0 {
		return 0, errors.New("appleshare: ZRLE bit reader out of alignment")
	}
	return b.r.Read(p)
}

func fillRect(img *image.RGBA, x, y, w, h int, p [3]byte) error {
	for row := 0; row < h; row++ {
		for col := 0; col < w; col++ {
			setPixel(img, x+col, y+row, p[0], p[1], p[2])
		}
	}
	return nil
}

func skipCursor(w *wire, width, height int) error {
	pixels := width * height * 4
	mask := ((width + 7) / 8) * height
	if err := skip(w, pixels+mask); err != nil {
		return fmtShortRead("cursor", err)
	}
	return nil
}
