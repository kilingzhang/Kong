package toolcards

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestColdImageCanReopenFromCache(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 512))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 240, A: 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(10, 15, 450, 200), image.NewUniform(color.RGBA{G: 220, A: 255}), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	entry := DecodeThumbBytes(".png", data, int64(len(data)), sha256.Sum256(data))
	if !entry.OK || entry.W != 640 || entry.H != 512 {
		t.Fatalf("invalid bitmap fixture: %+v", entry)
	}

	ctrl := NewController(nil)
	const key = "/offline/attachment.png"
	ctrl.SeedThumb([]string{key}, &entry)
	entry.LastUsedAt = time.Now().Add(-3 * time.Second)
	cached := &entry
	size := float32(160)
	tt := ui.NewTester(func(c *ui.Context) {
		if cached != nil {
			ui.Image(c, cached.Src).Width(size).Fit(ui.Contain)
		}
	}, 720, 560)
	frame := func(width float32) []byte {
		size = width
		tt.Frame()
		return bytes.Clone(tt.Image().Pix)
	}
	preview := frame(160)
	fullSize := frame(640)
	source := cached.Src
	cached = nil
	tt.Frame()
	if bytes.Equal(fullSize, tt.Image().Pix) {
		t.Fatal("the fixture did not render")
	}
	ctrl.ReleaseColdImagePixels()

	cached = ctrl.ThumbCache()[key]
	if cached != &entry || cached.Src != source || cached.W != 640 || cached.H != 512 {
		t.Fatal("releasing cold pixels removed the original cached image")
	}
	if !bytes.Equal(preview, frame(160)) || !bytes.Equal(fullSize, frame(640)) {
		t.Fatal("reopened image differs from the original preview or full-resolution view")
	}
}

func TestSeedThumbSharesCacheLimit(t *testing.T) {
	ctrl := NewController(nil)
	for i := range maxThumbCacheEntries {
		ctrl.SeedThumb([]string{strconv.Itoa(i)}, &ThumbEntry{LastUsedAt: time.Unix(int64(i+1), 0)})
	}
	entry := &ThumbEntry{}
	ctrl.SeedThumb([]string{"new", "alias"}, entry)
	if len(ctrl.thumbs) > maxThumbCacheEntries || ctrl.thumbs["0"] != nil {
		t.Fatal("seeding new keys did not evict cold entries from the shared cache")
	}
	if ctrl.thumbs["new"] != entry || ctrl.thumbs["alias"] != entry || entry.LastUsedAt.IsZero() {
		t.Fatal("seeding did not preserve the image aliases and recency")
	}
}
