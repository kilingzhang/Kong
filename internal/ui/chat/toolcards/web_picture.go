package toolcards

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

const (
	// webPictureQuiet is how long an address may send nothing before its
	// picture is given up. A slow one that keeps coming is waited for.
	webPictureQuiet = 20 * time.Second
	// webPictureMaxSide bounds the pixels a chat keeps of a web picture; the
	// full size loads when the picture is opened.
	webPictureMaxSide = 2048
	// webPictureMaxPixels bounds what a small file may ask for as it is
	// decoded.
	webPictureMaxPixels = 64 << 20
	// webPictureFetches is how many download at a time.
	webPictureFetches = 6
)

var (
	errWebPictureTooLarge = errors.New("the picture is too large")
	webPictureSem         = make(chan struct{}, webPictureFetches)
)

// LoadWebPicture loads the picture at an https address on this device, or
// returns it as it was loaded. It does not look for a newer one, and asks
// again for one that failed after a wait that grows.
func (ctrl *Controller) LoadWebPicture(address string) *ThumbEntry {
	address = strings.TrimSpace(address)
	if ctrl == nil || ctrl.host == nil || !kit.IsWebAddress(address) {
		return nil
	}
	now := time.Now()
	entry := ctrl.thumbs[address]
	if entry == nil {
		ctrl.evictImageThumbCacheIfNeeded()
		if ctrl.thumbs == nil {
			ctrl.thumbs = make(map[string]*ThumbEntry)
		}
		entry = &ThumbEntry{}
		ctrl.thumbs[address] = entry
	}
	entry.LastUsedAt = now
	if entry.OK || entry.Loading || entry.Revalidating {
		return entry
	}
	wait := min(imageThumbRevalidateRemoteMaxTTL, imageThumbRevalidateRemoteFailTTL<<min(max(entry.Failures-1, 0), 5))
	if entry.Loaded && now.Sub(entry.CheckedAt) < wait {
		return entry
	}
	ctrl.bringWebPicture(address, entry)
	return entry
}

// RetryWebPicture loads the picture at address now, however recently it
// failed.
func (ctrl *Controller) RetryWebPicture(address string) {
	address = strings.TrimSpace(address)
	if ctrl == nil || ctrl.host == nil {
		return
	}
	if entry := ctrl.thumbs[address]; entry != nil && !entry.OK && !entry.Loading && !entry.Revalidating {
		// A failed picture has nothing to keep on screen, so show the load.
		*entry = ThumbEntry{LastUsedAt: time.Now()}
	}
	ctrl.LoadWebPicture(address)
}

func (ctrl *Controller) bringWebPicture(address string, entry *ThumbEntry) {
	apply := func(next ThumbEntry) {
		if !next.OK {
			next.Failures = entry.Failures + 1
		}
		next.LastUsedAt = entry.LastUsedAt
		*entry = next
	}
	if !ctrl.host.RuntimeReady() {
		apply(ctrl.webPicture(context.Background(), address))
		return
	}
	entry.Loading, entry.Revalidating = !entry.Loaded, entry.Loaded
	go func() {
		next := ctrl.webPicture(context.Background(), address)
		mygo.RunOnMain(func() {
			apply(next)
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// webPicture downloads and decodes the picture at address.
func (ctrl *Controller) webPicture(ctx context.Context, address string) ThumbEntry {
	data, err := ctrl.FetchWebPicture(ctx, address)
	if err != nil {
		failure := kit.ImageFailureUnreadable
		if errors.Is(err, errWebPictureTooLarge) {
			failure = kit.ImageFailureTooLarge
		}
		return ThumbEntry{Loaded: true, Failure: failure, CheckedAt: time.Now()}
	}
	ext := webPictureExt(data)
	entry := decodeThumbBytes(ext, data, int64(len(data)), sha256.Sum256(data), webPictureMaxSide)
	entry.WebAddress = address
	entry.WebName = kit.WebAddressFile(address)
	if !kit.IsImageFileExt(entry.WebName) {
		entry.WebName += ext
	}
	return entry
}

// DecodeWebPicture is the picture at address for a view that keeps pictures
// itself.
func (ctrl *Controller) DecodeWebPicture(ctx context.Context, address string) (ui.ImageSource, error) {
	entry := ctrl.webPicture(ctx, address)
	if !entry.OK {
		return nil, fmt.Errorf("no picture at %s", address)
	}
	return entry.Src, nil
}

// FetchWebPicture downloads what address holds, as it is.
func (ctrl *Controller) FetchWebPicture(ctx context.Context, address string) ([]byte, error) {
	select {
	case webPictureSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-webPictureSem }()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(webPictureQuiet, cancel)
	defer quiet.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	client := http.DefaultClient
	if ctrl != nil && ctrl.webClient != nil {
		client = ctrl.webClient
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", address, res.Status)
	}
	if res.ContentLength > kit.FilePreviewMaxImageSize {
		return nil, errWebPictureTooLarge
	}
	var data bytes.Buffer
	chunk := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(chunk)
		quiet.Reset(webPictureQuiet)
		data.Write(chunk[:n])
		if data.Len() > kit.FilePreviewMaxImageSize {
			return nil, errWebPictureTooLarge
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data.Bytes())); err == nil && int64(cfg.Width)*int64(cfg.Height) > webPictureMaxPixels {
		return nil, errWebPictureTooLarge
	}
	return data.Bytes(), nil
}

// webPictureExt is the file extension of a picture by what it holds: many
// addresses end in none, and what a server says of the type is often wrong.
func webPictureExt(data []byte) string {
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if format == "jpeg" {
			return ".jpg"
		}
		return "." + format
	}
	if bytes.Contains(data[:min(len(data), 4096)], []byte("<svg")) {
		return ".svg"
	}
	switch http.DetectContentType(data) {
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	}
	return ".png"
}
