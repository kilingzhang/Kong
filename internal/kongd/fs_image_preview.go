//go:build !ios && !android

package kongd

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	fsImagePreviewDefaultMaxDim = 1440
	fsImagePreviewMinMaxDim     = 64
	fsImagePreviewMaxMaxDim     = 2400
	fsImagePreviewDefaultQual   = 82
	fsImagePreviewMinQual       = 35
	fsImagePreviewMaxQual       = 95
	// Files at or below this threshold are already tiny on weak links; skip
	// decode/re-encode overhead and serve the original bytes directly.
	fsImagePreviewPassThroughBytes = 160 << 10
	fsImagePreviewMaxSourceBytes   = 32 << 20
	fsImagePreviewCacheMaxBytes    = 16 << 20
	fsImagePreviewCacheMaxEntries  = 32
)

type fsImagePreviewCacheKey struct {
	path    string
	size    int64
	modNano int64
	maxDim  int
	quality int
}

type fsImagePreviewCached struct {
	data        []byte
	contentType string
	origWidth   int
	origHeight  int
	isPreview   bool
}

type fsImagePreviewCache struct {
	mu      sync.Mutex
	entries map[fsImagePreviewCacheKey]*fsImagePreviewCached
	order   []fsImagePreviewCacheKey
	bytes   int64
}

func (c *fsImagePreviewCache) get(k fsImagePreviewCacheKey) (*fsImagePreviewCached, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return nil, false
	}
	v, ok := c.entries[k]
	return v, ok
}

func (c *fsImagePreviewCache) put(k fsImagePreviewCacheKey, v *fsImagePreviewCached) {
	if v == nil || int64(len(v.data)) > fsImagePreviewCacheMaxBytes/2 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[fsImagePreviewCacheKey]*fsImagePreviewCached, 16)
	}
	if prev, ok := c.entries[k]; ok {
		c.bytes -= int64(len(prev.data))
		c.entries[k] = v
		c.bytes += int64(len(v.data))
		return
	}
	for (len(c.order) >= fsImagePreviewCacheMaxEntries || c.bytes+int64(len(v.data)) > fsImagePreviewCacheMaxBytes) && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		if old, ok := c.entries[oldest]; ok {
			c.bytes -= int64(len(old.data))
			delete(c.entries, oldest)
		}
	}
	c.entries[k] = v
	c.order = append(c.order, k)
	c.bytes += int64(len(v.data))
}

var globalFSImagePreviewCache fsImagePreviewCache

func fsMediaContentType(path string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func isImageOpaqueFast(img image.Image) bool {
	if op, ok := img.(interface{ Opaque() bool }); ok && op.Opaque() {
		return true
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	stepX := max(1, w/32)
	stepY := max(1, h/32)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xff00 {
				return false
			}
		}
	}
	return true
}

func isAnimatedGIFBytes(data []byte) bool {
	if len(data) < 6 || (string(data[:6]) != "GIF89a" && string(data[:6]) != "GIF87a") {
		return false
	}
	g, err := gif.DecodeAll(bytes.NewReader(data))
	return err == nil && len(g.Image) > 1
}

func encodeResizedImagePreview(raw []byte, ext string, maxDim, quality int) (*fsImagePreviewCached, bool) {
	if strings.EqualFold(ext, ".gif") && isAnimatedGIFBytes(raw) {
		return nil, false
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || src == nil {
		return nil, false
	}
	b := src.Bounds()
	origW, origH := b.Dx(), b.Dy()
	if origW <= 0 || origH <= 0 {
		return nil, false
	}
	dstImg := src
	dstW, dstH := origW, origH
	if origW > maxDim || origH > maxDim {
		if origW >= origH {
			dstW = maxDim
			dstH = max(1, int(int64(origH)*int64(maxDim)/int64(origW)))
		} else {
			dstH = maxDim
			dstW = max(1, int(int64(origW)*int64(maxDim)/int64(origH)))
		}
		rgba := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		xdraw.BiLinear.Scale(rgba, rgba.Bounds(), src, b, xdraw.Over, nil)
		dstImg = rgba
	}

	var buf bytes.Buffer
	contentType := "image/jpeg"
	if isImageOpaqueFast(dstImg) {
		if err := jpeg.Encode(&buf, dstImg, &jpeg.Options{Quality: quality}); err != nil {
			return nil, false
		}
	} else {
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, dstImg); err != nil {
			return nil, false
		}
		contentType = "image/png"
		// If a translucent PNG is still huge (> 768 KiB), try JPEG as a weak-link fallback
		// only if it saves at least 50% bandwidth.
		if buf.Len() > 768<<10 {
			var jpgBuf bytes.Buffer
			if jpeg.Encode(&jpgBuf, dstImg, &jpeg.Options{Quality: quality}) == nil && jpgBuf.Len()*2 < buf.Len() {
				buf = jpgBuf
				contentType = "image/jpeg"
			}
		}
	}

	if buf.Len() == 0 || buf.Len() >= len(raw) {
		return &fsImagePreviewCached{
			data:        raw,
			contentType: fsMediaContentType("x" + ext),
			origWidth:   origW,
			origHeight:  origH,
			isPreview:   false,
		}, true
	}
	return &fsImagePreviewCached{
		data:        append([]byte(nil), buf.Bytes()...),
		contentType: contentType,
		origWidth:   origW,
		origHeight:  origH,
		isPreview:   true,
	}, true
}

// handleFSImagePreview serves an adaptive, bandwidth-friendly preview of a
// raster image (downscaled to max_dim and JPEG-compressed for opaque images)
// with ETag/304 caching and pass-through for SVGs, animated GIFs, and already-small files.
func (s *Server) handleFSImagePreview(w http.ResponseWriter, r *http.Request) {
	// Always advertise support so clients distinguish a missing file (404 with header)
	// from an older kongd that does not implement /api/fs/image (404 without header).
	w.Header().Set("X-Kong-FS-Image", "1")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return
	}
	p := principalFromContext(r.Context())
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		http.Error(w, apiErr.Message, apiErr.Status)
		return
	}
	targetPath, apiErr := s.resolveFSReadPathForCaller(p, rawPath)
	if apiErr != nil {
		http.Error(w, apiErr.Message, apiErr.Status)
		return
	}
	st, err := os.Stat(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if st.IsDir() {
		http.Error(w, "not a regular file", http.StatusBadRequest)
		return
	}
	if st.Size() > fsImagePreviewMaxSourceBytes {
		http.Error(w, "image exceeds preview source limit", http.StatusRequestEntityTooLarge)
		return
	}

	maxDim := fsImagePreviewDefaultMaxDim
	if rawMax := strings.TrimSpace(r.URL.Query().Get("max_dim")); rawMax != "" {
		if parsed, pErr := strconv.Atoi(rawMax); pErr == nil && parsed > 0 {
			maxDim = clampInt(parsed, fsImagePreviewMinMaxDim, fsImagePreviewMaxMaxDim)
		}
	}
	quality := fsImagePreviewDefaultQual
	if rawQ := strings.TrimSpace(r.URL.Query().Get("q")); rawQ != "" {
		if parsed, pErr := strconv.Atoi(rawQ); pErr == nil && parsed > 0 {
			quality = clampInt(parsed, fsImagePreviewMinQual, fsImagePreviewMaxQual)
		}
	}

	etag := fmt.Sprintf(`W/"%x-%x-%d-%d"`, st.Size(), st.ModTime().UnixNano(), maxDim, quality)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("X-Kong-Image-Original-Size", strconv.FormatInt(st.Size(), 10))
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	ext := strings.ToLower(filepath.Ext(targetPath))
	if ext == ".svg" || ext == ".ico" || st.Size() <= fsImagePreviewPassThroughBytes {
		f, oErr := os.Open(targetPath)
		if oErr != nil {
			http.Error(w, oErr.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		w.Header().Set("X-Kong-Image-Preview", "0")
		w.Header().Set("Content-Type", fsMediaContentType(targetPath))
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
		return
	}

	cacheKey := fsImagePreviewCacheKey{
		path:    targetPath,
		size:    st.Size(),
		modNano: st.ModTime().UnixNano(),
		maxDim:  maxDim,
		quality: quality,
	}
	cached, hit := globalFSImagePreviewCache.get(cacheKey)
	if !hit {
		f, oErr := os.Open(targetPath)
		if oErr != nil {
			http.Error(w, oErr.Error(), http.StatusBadRequest)
			return
		}
		raw, rErr := io.ReadAll(io.LimitReader(f, fsImagePreviewMaxSourceBytes+1))
		_ = f.Close()
		if rErr != nil {
			http.Error(w, rErr.Error(), http.StatusInternalServerError)
			return
		}
		if res, ok := encodeResizedImagePreview(raw, ext, maxDim, quality); ok {
			cached = res
			globalFSImagePreviewCache.put(cacheKey, res)
		} else {
			cached = &fsImagePreviewCached{
				data:        raw,
				contentType: fsMediaContentType(targetPath),
				isPreview:   false,
			}
		}
	}

	if cached.origWidth > 0 && cached.origHeight > 0 {
		w.Header().Set("X-Kong-Image-Original-Width", strconv.Itoa(cached.origWidth))
		w.Header().Set("X-Kong-Image-Original-Height", strconv.Itoa(cached.origHeight))
	}
	if cached.isPreview {
		w.Header().Set("X-Kong-Image-Preview", "1")
	} else {
		w.Header().Set("X-Kong-Image-Preview", "0")
	}
	w.Header().Set("Content-Type", cached.contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(cached.data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(cached.data)
	}
}
