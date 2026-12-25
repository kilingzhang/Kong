//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeLargeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var state uint32 = 0x12345678
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Deterministic smooth + textured pattern that produces a realistic >500 KiB PNG
			// while still compressing cleanly as a downscaled JPEG preview.
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			baseR := uint8((x * 255) / max(1, w))
			baseG := uint8((y * 255) / max(1, h))
			noise := uint8(state & 0x3f)
			img.SetRGBA(x, y, color.RGBA{
				R: baseR/2 + noise,
				G: baseG/2 + uint8((state>>8)&0x3f),
				B: 96 + uint8((state>>16)&0x3f),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFSImagePreviewAndRangeDownload(t *testing.T) {
	stateDir, err := os.MkdirTemp("/tmp", "kong-imgprev-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	client, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-img-preview",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	// 1. Large opaque PNG (> 160 KiB, 2000x1200) must be downscaled & JPEG-compressed
	// to a fraction of its original size while reporting original dimensions/size.
	largePNG := makeLargeTestPNG(t, 2000, 1200)
	if len(largePNG) <= fsImagePreviewPassThroughBytes {
		t.Fatalf("expected largePNG > %d bytes, got %d", fsImagePreviewPassThroughBytes, len(largePNG))
	}
	largePath := filepath.Join(stateDir, "retina-shot.png")
	if err := os.WriteFile(largePath, largePNG, 0o600); err != nil {
		t.Fatal(err)
	}

	var prevBuf bytes.Buffer
	meta, unsupported, err := client.DownloadImagePreview(ctx, kongrpc.ImageAsk{Path: largePath, MaxSide: 1000, Quality: 80}, &prevBuf)
	if err != nil || unsupported {
		t.Fatalf("DownloadImagePreview(large): meta=%+v unsupported=%v err=%v", meta, unsupported, err)
	}
	if !meta.IsPreview {
		t.Fatalf("expected large PNG to be served as compressed preview, meta=%+v", meta)
	}
	if meta.OrigWidth != 2000 || meta.OrigHeight != 1200 || meta.OriginalSize != int64(len(largePNG)) {
		t.Fatalf("unexpected original metadata: %+v (want 2000x1200, size=%d)", meta, len(largePNG))
	}
	if prevBuf.Len() >= len(largePNG)/2 {
		t.Fatalf("expected preview significantly smaller than original: preview=%d orig=%d", prevBuf.Len(), len(largePNG))
	}
	decoded, _, err := image.Decode(bytes.NewReader(prevBuf.Bytes()))
	if err != nil {
		t.Fatalf("decode preview image: %v", err)
	}
	if decoded.Bounds().Dx() != 1000 || decoded.Bounds().Dy() != 600 {
		t.Fatalf("expected 1000x600 preview, got %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}

	// 2. Missing file returns definitive 404 (not unsupported).
	var missingBuf bytes.Buffer
	_, unsupported, err = client.DownloadImagePreview(ctx, kongrpc.ImageAsk{Path: filepath.Join(stateDir, "does-not-exist.png"), MaxSide: 1000, Quality: 80}, &missingBuf)
	if unsupported || err == nil {
		t.Fatalf("expected definitive 404 error for missing file, got unsupported=%v err=%v", unsupported, err)
	}

	// 3. ProxyNodeFileDownload forwards HTTP Range requests with proper video/mp4 Content-Type.
	videoPayload := bytes.Repeat([]byte("0123456789abcdef"), 1024)
	videoPath := filepath.Join(stateDir, "demo.mp4")
	if err := os.WriteFile(videoPath, videoPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/media/demo.mp4", nil)
	req.Header.Set("Range", "bytes=16-47")
	rec := httptest.NewRecorder()
	if err := client.ProxyNodeFileDownload(ctx, rec, req, "", videoPath); err != nil {
		t.Fatalf("ProxyNodeFileDownload: %v", err)
	}
	resp := rec.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", resp.StatusCode)
	}
	if gotCT := resp.Header.Get("Content-Type"); gotCT != "video/mp4" {
		t.Fatalf("expected Content-Type video/mp4, got %q", gotCT)
	}
	body, _ := io.ReadAll(resp.Body)
	if len(body) != 32 || !bytes.Equal(body, videoPayload[16:48]) {
		t.Fatalf("unexpected ranged body len=%d", len(body))
	}
}
