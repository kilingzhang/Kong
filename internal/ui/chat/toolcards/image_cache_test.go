package toolcards

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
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

type imageCacheTestHost struct {
	Host
	cacheDir     string
	runtimeReady bool
	read         func(context.Context) ([]byte, error)
}

func (h *imageCacheTestHost) UsesGatewayFS(string) bool            { return true }
func (h *imageCacheTestHost) HasControlBackendFor(string) bool     { return h.read != nil }
func (h *imageCacheTestHost) ActiveGatewayClient() *kongrpc.Client { return nil }
func (h *imageCacheTestHost) TargetNodeID(string) string           { return "node" }
func (h *imageCacheTestHost) RemoteMediaCacheRoot() string         { return h.cacheDir }
func (h *imageCacheTestHost) RuntimeReady() bool                   { return h.runtimeReady }
func (h *imageCacheTestHost) ReadNodeFileBytes(ctx context.Context, _, _ string, _ int64) ([]byte, int64, bool, error) {
	data, err := h.read(ctx)
	return data, int64(len(data)), false, err
}

func TestRemoteImageThumbBoundsOriginalAndReopensOffline(t *testing.T) {
	const sid = "device"
	path := filepath.Join(t.TempDir(), "image.png")
	width, height := 2*remoteImagePreviewMaxDim, remoteImagePreviewMaxDim
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	host := &imageCacheTestHost{
		cacheDir: t.TempDir(),
		read:     func(context.Context) ([]byte, error) { return encoded.Bytes(), nil },
	}
	ctrl := NewController(host)
	checkDimensions := func(entry *ThumbEntry) {
		t.Helper()
		if entry == nil || !entry.OK || !entry.IsPreview || entry.W != width/2 || entry.H != height/2 || entry.OrigW != width || entry.OrigH != height {
			t.Fatalf("expected a display-sized source with original dimensions, got %+v", entry)
		}
		if w, h := ui.ImageSize(entry.Src); int(w) != entry.W || int(h) != entry.H {
			t.Fatalf("thumbnail still owns a %.0fx%.0f source", w, h)
		}
	}
	checkDimensions(ctrl.LoadImageThumbForServer(sid, path))
	ctrl.writeRemoteImageDiskCache(sid, path, encoded.Bytes())

	// Simulate reopening after cache eviction with no gateway connection.
	host.read = nil
	host.runtimeReady = true
	ctrl = NewController(host)
	rd := ctrl.readThumbCandidates(sid, true, true, false, true, []string{path})
	if !rd.found || rd.remotePath != path {
		t.Fatal("offline attachment could not recover its cached bytes")
	}
	offline := decodeThumbBytes(rd.ext, rd.data, rd.totalSize, rd.hash, remoteImagePreviewMaxDim)
	checkDimensions(&offline)

	// An unsent composer attachment can have its own local file at the same path.
	local := []byte("local attachment")
	if err := os.WriteFile(path, local, 0o600); err != nil {
		t.Fatal(err)
	}
	rd = ctrl.readThumbCandidates(sid, true, true, false, true, []string{path})
	if !rd.found || rd.remotePath != "" || !bytes.Equal(rd.data, local) {
		t.Fatal("offline cache masked an unsent local attachment")
	}
}

func TestImagePreviewRemoteReadCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := 0
	host := &imageCacheTestHost{read: func(readCtx context.Context) ([]byte, error) {
		reads++
		cancel()
		return nil, readCtx.Err()
	}}
	ctrl := NewController(host)
	for range 2 {
		if _, err := ctrl.ReadNodeImagePreviewBytes(ctx, "device", "/image.png", kit.FilePreviewMaxImageSize, false); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation to reach the image read, got %v", err)
		}
	}
	if reads != 1 {
		t.Fatalf("cancelled request started another read, got %d calls", reads)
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
