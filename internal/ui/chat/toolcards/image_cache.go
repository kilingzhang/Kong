package toolcards

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// remoteImageFetchSem bounds concurrent remote image fetches so multi-image
// messages pipeline smoothly over weak/high-RTT links instead of stampeding.
var remoteImageFetchSem = make(chan struct{}, remoteImageFetchMaxConcurrent)

// DecodeThumbBytes decodes image bytes into a cached ThumbEntry.
func DecodeThumbBytes(ext string, data []byte, totalSize int64, hash [32]byte) ThumbEntry {
	return decodeThumbBytes(ext, data, totalSize, hash, 0)
}

func decodeThumbBytes(ext string, data []byte, totalSize int64, hash [32]byte, maxSide int) ThumbEntry {
	var (
		src          ui.ImageSource
		err          error
		origW, origH int
	)
	if strings.EqualFold(ext, ".svg") {
		src, err = ui.ParseSVG(data)
	} else if maxSide > 0 {
		cfg, _, _ := image.DecodeConfig(bytes.NewReader(data))
		if max(cfg.Width, cfg.Height) > maxSide {
			// Older gateways and some formats return original bytes. Keep only
			// display-sized pixels in the thumbnail even on that fallback path.
			var bitmap *ui.Bitmap
			bitmap, err = ui.DecodeBitmapScaled(data, maxSide)
			if err == nil {
				src = bitmap
				origW, origH = cfg.Width, cfg.Height
				w, h := bitmap.Size()
				if (w > h && origW < origH) || (w < h && origW > origH) {
					origW, origH = origH, origW // the decoder applied EXIF orientation
				}
			}
		} else {
			src, err = ui.DecodeBitmap(data)
		}
	} else {
		src, err = ui.DecodeBitmap(data)
	}
	now := time.Now()
	if err != nil || src == nil {
		return ThumbEntry{
			Loaded:      true,
			Failure:     kit.ImageFailureUnreadable,
			Size:        totalSize,
			ContentHash: hash,
			HasHash:     true,
			CheckedAt:   now,
		}
	}
	w, h := ui.ImageSize(src)
	return ThumbEntry{
		Loaded:      true,
		OK:          true,
		IsPreview:   origW > 0,
		Src:         src,
		GIFData:     kit.ImagePreviewGIFData(data),
		W:           int(w + 0.5),
		H:           int(h + 0.5),
		OrigW:       origW,
		OrigH:       origH,
		Size:        totalSize,
		ContentHash: hash,
		HasHash:     true,
		CheckedAt:   now,
	}
}

func (ctrl *Controller) remoteImageDiskCacheDir() string {
	if ctrl == nil || ctrl.host == nil {
		return ""
	}
	root := ctrl.host.RemoteMediaCacheRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "images")
}

func (ctrl *Controller) remoteImageDiskCachePath(sid, remotePath string) string {
	dir := ctrl.remoteImageDiskCacheDir()
	if dir == "" || sid == "" || remotePath == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(kit.NormalizeServerID(sid) + "\x00" + remotePath))
	return filepath.Join(dir, fmt.Sprintf("%x.img", sum[:16]))
}

func (ctrl *Controller) readRemoteImageDiskCache(sid, remotePath string) ([]byte, bool) {
	p := ctrl.remoteImageDiskCachePath(sid, remotePath)
	if p == "" {
		return nil, false
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > kit.FilePreviewMaxImageSize {
		return nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return data, true
}

func (ctrl *Controller) writeRemoteImageDiskCache(sid, remotePath string, data []byte) {
	if len(data) == 0 || int64(len(data)) > kit.FilePreviewMaxImageSize {
		return
	}
	dir := ctrl.remoteImageDiskCacheDir()
	p := ctrl.remoteImageDiskCachePath(sid, remotePath)
	if dir == "" || p == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "img-*.part")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	kit.PruneRemoteMediaCache(dir, p, remoteImageDiskCacheMaxBytes, remoteImageDiskCacheMaxFiles)
}

func isKongdNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == 404 || apiErr.Code == kongproto.ErrCodeNotFound
	}
	return false
}

// isKongdBadRequestErr reports that the computer answered and cannot read the
// path as written, such as a POSIX path on Windows.
func isKongdBadRequestErr(err error) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Status == 400
}

// isKongdRefusedErr reports an answer that asking again will not change.
func isKongdRefusedErr(err error) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Status == 403
}

// ReadNodeImageBytes fetches an image from serverID via gateway preview, direct download, or fs.read RPC.
func (ctrl *Controller) ReadNodeImageBytes(serverID, path string, maxBytes int64) (data []byte, totalSize int64, truncated bool, transientErr bool, err error) {
	res, err := ctrl.ReadNodeImagePreviewBytes(context.Background(), serverID, path, maxBytes, true)
	return res.Data, res.TotalSize, res.Truncated, res.TransientErr, err
}

// ReadNodeImagePreviewBytes fetches either an adaptive preview or full-resolution image from serverID.
func (ctrl *Controller) ReadNodeImagePreviewBytes(ctx context.Context, serverID, path string, maxBytes int64, preferPreview bool) (RemoteImageFetchResult, error) {
	if ctrl == nil || ctrl.host == nil || !ctrl.host.HasControlBackendFor(serverID) {
		return RemoteImageFetchResult{TransientErr: true}, kongrpc.ErrNotConnected
	}
	select {
	case remoteImageFetchSem <- struct{}{}:
	case <-ctx.Done():
		return RemoteImageFetchResult{TransientErr: true}, ctx.Err()
	}
	defer func() { <-remoteImageFetchSem }()
	if err := ctx.Err(); err != nil {
		return RemoteImageFetchResult{TransientErr: true}, err
	}

	gwCli := ctrl.host.ActiveGatewayClient()
	nodeID := ctrl.host.TargetNodeID(serverID)

	if preferPreview && gwCli != nil {
		prevCtx, prevCancel := context.WithTimeout(ctx, 25*time.Second)
		var prevBuf bytes.Buffer
		cw := &kit.CappedMediaWriter{Dst: &prevBuf, Limit: maxBytes}
		meta, unsupported, prevErr := gwCli.DownloadNodeImagePreview(prevCtx, nodeID, path, remoteImagePreviewMaxDim, remoteImagePreviewQuality, cw)
		prevCancel()
		if prevErr == nil && prevBuf.Len() > 0 {
			totalSize := meta.OriginalSize
			if totalSize <= 0 {
				totalSize = int64(prevBuf.Len())
			}
			return RemoteImageFetchResult{
				Data:      prevBuf.Bytes(),
				TotalSize: totalSize,
				OrigW:     meta.OrigWidth,
				OrigH:     meta.OrigHeight,
				IsPreview: meta.IsPreview,
			}, nil
		}
		// The computer's own answer about this file stands: the download and
		// fs.read below would only be told the same.
		if prevErr != nil && !unsupported && (isKongdNotFoundErr(prevErr) || isKongdRefusedErr(prevErr)) {
			return RemoteImageFetchResult{TransientErr: false}, prevErr
		}
	}

	if err := ctx.Err(); err != nil {
		return RemoteImageFetchResult{TransientErr: true}, err
	}
	if gwCli != nil {
		dlCtx, dlCancel := context.WithTimeout(ctx, 25*time.Second)
		var dlBuf bytes.Buffer
		dlCW := &kit.CappedMediaWriter{Dst: &dlBuf, Limit: maxBytes}
		n, dlErr := gwCli.DownloadNodeFileStream(dlCtx, nodeID, path, dlCW)
		dlCancel()
		if dlErr == nil && n > 0 {
			return RemoteImageFetchResult{
				Data:      dlBuf.Bytes(),
				TotalSize: n,
			}, nil
		}
		if dlErr != nil && isKongdNotFoundErr(dlErr) {
			return RemoteImageFetchResult{TransientErr: false}, dlErr
		}
	}

	if err := ctx.Err(); err != nil {
		return RemoteImageFetchResult{TransientErr: true}, err
	}
	raw, totalSize, truncated, rpcErr := ctrl.host.ReadNodeFileBytes(ctx, serverID, path, maxBytes)
	if rpcErr == nil {
		return RemoteImageFetchResult{
			Data:      raw,
			TotalSize: totalSize,
			Truncated: truncated,
		}, nil
	}
	if isKongdNotFoundErr(rpcErr) || isKongdRefusedErr(rpcErr) || isKongdBadRequestErr(rpcErr) {
		return RemoteImageFetchResult{TransientErr: false}, rpcErr
	}
	return RemoteImageFetchResult{TransientErr: true}, rpcErr
}

type thumbReadResult struct {
	found        bool
	tooLarge     bool
	transientErr bool
	refused      bool
	isPreview    bool
	remotePath   string
	ext          string
	data         []byte
	totalSize    int64
	origW        int
	origH        int
	hash         [32]byte
}

func (ctrl *Controller) readCachedThumbCandidates(sid string, candidates []string) thumbReadResult {
	for _, pth := range candidates {
		if cached, ok := ctrl.readRemoteImageDiskCache(sid, pth); ok {
			return thumbReadResult{
				found:      true,
				isPreview:  true,
				remotePath: pth,
				ext:        kit.RemotePathExt(pth),
				data:       cached,
				totalSize:  int64(len(cached)),
				hash:       sha256.Sum256(cached),
			}
		}
	}
	return thumbReadResult{}
}

func (ctrl *Controller) readThumbCandidates(sid string, remoteFS, allowLocalFallback, hasBackend, preferDiskCache bool, candidates []string) thumbReadResult {
	runtimeReady := ctrl.host.RuntimeReady()
	var sawTransient, sawRefused bool
	if remoteFS && hasBackend {
		if preferDiskCache && runtimeReady {
			if cached := ctrl.readCachedThumbCandidates(sid, candidates); cached.found {
				return cached
			}
		}
		for _, pth := range candidates {
			res, err := ctrl.ReadNodeImagePreviewBytes(context.Background(), sid, pth, kit.FilePreviewMaxImageSize, true)
			if err == nil {
				if res.Truncated || len(res.Data) == 0 || (!res.IsPreview && res.TotalSize > kit.FilePreviewMaxImageSize) {
					return thumbReadResult{found: true, tooLarge: true, totalSize: res.TotalSize}
				}
				if runtimeReady {
					ctrl.writeRemoteImageDiskCache(sid, pth, res.Data)
				}
				return thumbReadResult{
					found:      true,
					isPreview:  res.IsPreview,
					remotePath: pth,
					ext:        kit.RemotePathExt(pth),
					data:       res.Data,
					totalSize:  res.TotalSize,
					origW:      res.OrigW,
					origH:      res.OrigH,
					hash:       sha256.Sum256(res.Data),
				}
			}
			sawTransient = sawTransient || res.TransientErr
			sawRefused = sawRefused || isKongdRefusedErr(err)
		}
	}
	if !remoteFS || allowLocalFallback {
		for _, pth := range candidates {
			info, err := os.Stat(pth)
			if err != nil || info.IsDir() {
				continue
			}
			if info.Size() > kit.FilePreviewMaxImageSize {
				return thumbReadResult{found: true, tooLarge: true, totalSize: info.Size()}
			}
			data, err := os.ReadFile(pth)
			if err != nil {
				continue
			}
			return thumbReadResult{
				found:     true,
				ext:       kit.RemotePathExt(pth),
				data:      data,
				totalSize: info.Size(),
				hash:      sha256.Sum256(data),
			}
		}
	}
	sawTransient = sawTransient || (remoteFS && !hasBackend)
	if runtimeReady && sawTransient {
		if cached := ctrl.readCachedThumbCandidates(sid, candidates); cached.found {
			return cached
		}
	}
	return thumbReadResult{transientErr: sawTransient, refused: sawRefused}
}

func (rd thumbReadResult) failure() kit.ImageFailure {
	switch {
	case rd.tooLarge:
		return kit.ImageFailureTooLarge
	case rd.refused:
		return kit.ImageFailureRefused
	case rd.transientErr:
		return kit.ImageFailureUnreachable
	default:
		return kit.ImageFailureMissing
	}
}

// InvalidateThumbFreshnessForServer marks all cached thumbnails on serverID for revalidation.
func (ctrl *Controller) InvalidateThumbFreshnessForServer(serverID string) {
	if ctrl == nil || len(ctrl.thumbs) == 0 {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	prefix := ""
	if sid != kit.LocalServerID {
		prefix = "@" + sid + "/"
	}
	for key, entry := range ctrl.thumbs {
		if entry == nil {
			continue
		}
		if sid == kit.LocalServerID {
			if strings.HasPrefix(key, "@") {
				continue
			}
		} else if !strings.HasPrefix(key, prefix) {
			continue
		}
		entry.CheckedAt = time.Time{}
	}
}

// InvalidateThumbFreshnessForPaths clears thumbnail freshness for paths modified on serverID.
func (ctrl *Controller) InvalidateThumbFreshnessForPaths(serverID string, changes []agentproto.FileChangeMeta) {
	if ctrl == nil || len(ctrl.thumbs) == 0 || len(changes) == 0 {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	prefix := ""
	if sid != kit.LocalServerID {
		prefix = "@" + sid + "/"
	}
	changedPaths := make([]string, 0, len(changes))
	for _, ch := range changes {
		if p := strings.TrimSpace(ch.Path); p != "" {
			changedPaths = append(changedPaths, p)
		}
	}
	if len(changedPaths) == 0 {
		return
	}
	for key, entry := range ctrl.thumbs {
		if entry == nil {
			continue
		}
		if sid == kit.LocalServerID {
			if strings.HasPrefix(key, "@") {
				continue
			}
		} else if !strings.HasPrefix(key, prefix) {
			continue
		}
		for _, cp := range changedPaths {
			if strings.Contains(key, cp) || (entry.RemotePath != "" && strings.HasSuffix(entry.RemotePath, cp)) {
				entry.CheckedAt = time.Time{}
				break
			}
		}
	}
}

// ReleaseColdImagePixels drops large decoded buffers when changing sessions.
// Decode-backed bitmaps keep their encoded input and any uploaded textures,
// so the cached image can still be displayed offline.
func (ctrl *Controller) ReleaseColdImagePixels() {
	if ctrl == nil {
		return
	}
	before := time.Now().Add(-2 * time.Second)
	for _, entry := range ctrl.thumbs {
		if entry == nil || !entry.LastUsedAt.Before(before) || int64(entry.W)*int64(entry.H) < 512*512 {
			continue
		}
		if bitmap, ok := entry.Src.(*ui.Bitmap); ok && bitmap != nil {
			bitmap.ReleasePixels()
		}
	}
}

func (ctrl *Controller) evictImageThumbCacheIfNeeded() {
	if ctrl == nil || len(ctrl.thumbs) < maxThumbCacheEntries {
		return
	}
	type keyedEntry struct {
		key  string
		used time.Time
	}
	items := make([]keyedEntry, 0, len(ctrl.thumbs))
	for k, e := range ctrl.thumbs {
		var used time.Time
		if e != nil {
			used = e.LastUsedAt
		}
		items = append(items, keyedEntry{key: k, used: used})
	}
	slices.SortFunc(items, func(x, y keyedEntry) int {
		if x.used.Before(y.used) {
			return -1
		}
		if x.used.After(y.used) {
			return 1
		}
		return strings.Compare(x.key, y.key)
	})
	drop := max(1, len(items)/2)
	for i := 0; i < drop; i++ {
		delete(ctrl.thumbs, items[i].key)
	}
}

// LoadImageThumb loads or retrieves a cached thumbnail on the local server.
func (ctrl *Controller) LoadImageThumb(absPath string) *ThumbEntry {
	return ctrl.LoadImageThumbForServer(kit.LocalServerID, absPath)
}

// LoadImageThumbForBlock loads or retrieves a cached thumbnail of a file which a
// block's chat names.
func (ctrl *Controller) LoadImageThumbForBlock(blockID, absPath string) *ThumbEntry {
	if ctrl == nil || ctrl.host == nil {
		return nil
	}
	return ctrl.LoadImageThumbForServer(ctrl.host.FileServerID(blockID, absPath), absPath)
}

func (ctrl *Controller) markdownImageCacheSpec(serverID, baseDir, rawDest string) (sid, cacheKey string, isDataURI bool, candidates []string, ok bool) {
	trimmed := strings.TrimSpace(rawDest)
	if trimmed == "" || ctrl == nil || ctrl.host == nil {
		return "", "", false, nil, false
	}
	sid = kit.NormalizeServerID(serverID)
	if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/") {
		h := fnv.New64a()
		_, _ = h.Write([]byte(trimmed))
		return sid, fmt.Sprintf("data:%016x:%d", h.Sum64(), len(trimmed)), true, []string{trimmed}, true
	}
	remoteFS := ctrl.host.UsesGatewayFS(sid)
	candidates = ctrl.host.ResolveMediaCandidates(trimmed, baseDir, remoteFS, kit.IsImageFileExt)
	if len(candidates) == 0 {
		return "", "", false, nil, false
	}
	cacheKey = candidates[0]
	if len(candidates) > 1 {
		cacheKey = strings.Join(candidates, "\x00")
	}
	if remoteFS {
		cacheKey = kit.QualifyServerEntityID(sid, cacheKey)
	}
	return sid, cacheKey, false, candidates, true
}

// LoadMarkdownImage loads a Markdown image destination on serverID relative to baseDir.
func (ctrl *Controller) LoadMarkdownImage(serverID, baseDir, rawDest string) *ThumbEntry {
	sid, cacheKey, isDataURI, candidates, ok := ctrl.markdownImageCacheSpec(serverID, baseDir, rawDest)
	if !ok {
		return nil
	}
	allowLocalFallback := ctrl.host.CanOpenInLocalHostShell(sid)
	return ctrl.loadImageCandidatesForServer(sid, cacheKey, isDataURI, allowLocalFallback, candidates)
}

// RetryMarkdownImage reloads rawDest now, however recently it failed.
func (ctrl *Controller) RetryMarkdownImage(serverID, baseDir, rawDest string) {
	sid, cacheKey, isDataURI, candidates, ok := ctrl.markdownImageCacheSpec(serverID, baseDir, rawDest)
	if !ok || isDataURI || ctrl == nil {
		return
	}
	entry := ctrl.thumbs[cacheKey]
	if entry != nil {
		entry.CheckedAt, entry.Failures = time.Time{}, 0
	}
	allowLocalFallback := ctrl.host.CanOpenInLocalHostShell(sid)
	ctrl.loadImageCandidatesForServer(sid, cacheKey, false, allowLocalFallback, candidates)
	// A failed picture has nothing to keep on screen, so show the load.
	if entry != nil && !entry.OK && entry.Revalidating {
		entry.Loading = true
	}
}

// LoadImageThumbForServer loads a local path or data URI image for serverID.
func (ctrl *Controller) LoadImageThumbForServer(serverID, absPath string) *ThumbEntry {
	trimmed := strings.TrimSpace(absPath)
	if trimmed == "" || ctrl == nil || ctrl.host == nil {
		return nil
	}
	sid := kit.NormalizeServerID(serverID)
	remoteFS := ctrl.host.UsesGatewayFS(sid)
	isDataURI := len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/")
	if !isDataURI && !kit.IsImageFileExt(trimmed) {
		return nil
	}
	cacheKey := trimmed
	if isDataURI {
		h := fnv.New64a()
		_, _ = h.Write([]byte(trimmed))
		cacheKey = fmt.Sprintf("data:%016x:%d", h.Sum64(), len(trimmed))
	} else if remoteFS {
		cacheKey = kit.QualifyServerEntityID(sid, trimmed)
	}
	return ctrl.loadImageCandidatesForServer(sid, cacheKey, isDataURI, true, []string{trimmed})
}

// RevalidateImageThumbForServer refreshes a previously loaded ThumbEntry when stale.
func (ctrl *Controller) RevalidateImageThumbForServer(serverID, absPath string, entry *ThumbEntry) {
	trimmed := strings.TrimSpace(absPath)
	if trimmed == "" || entry == nil || ctrl == nil {
		return
	}
	isDataURI := len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/")
	if isDataURI || !kit.IsImageFileExt(trimmed) {
		return
	}
	ctrl.revalidateImageCandidates(kit.NormalizeServerID(serverID), true, []string{trimmed}, entry)
}

func (ctrl *Controller) loadImageCandidatesForServer(sid, cacheKey string, isDataURI, allowLocalFallback bool, candidates []string) *ThumbEntry {
	if ctrl == nil || ctrl.host == nil || len(candidates) == 0 {
		return nil
	}
	if ctrl.thumbs == nil {
		ctrl.thumbs = make(map[string]*ThumbEntry)
	}
	now := time.Now()
	if entry, ok := ctrl.thumbs[cacheKey]; ok {
		entry.LastUsedAt = now
		if !isDataURI {
			ctrl.revalidateImageCandidates(sid, allowLocalFallback, candidates, entry)
		}
		return entry
	}

	remoteFS := ctrl.host.UsesGatewayFS(sid)
	hasBackend := ctrl.host.HasControlBackendFor(sid)
	runtimeReady := ctrl.host.RuntimeReady()
	if remoteFS && !isDataURI && !hasBackend {
		localExists := false
		if allowLocalFallback {
			for _, pth := range candidates {
				if info, err := os.Stat(pth); err == nil && !info.IsDir() {
					localExists = true
					break
				}
			}
		}
		if !localExists && runtimeReady {
			for _, pth := range candidates {
				if cp := ctrl.remoteImageDiskCachePath(sid, pth); cp != "" {
					if info, err := os.Stat(cp); err == nil && !info.IsDir() && info.Size() > 0 {
						localExists = true
						break
					}
				}
			}
		}
		if !localExists {
			return nil
		}
	}

	ctrl.evictImageThumbCacheIfNeeded()
	entry := &ThumbEntry{LastUsedAt: now}
	ctrl.thumbs[cacheKey] = entry

	if isDataURI {
		decodeDataURI := func(uri string) ThumbEntry {
			_, ext, isImg, _, data, ok := kit.DecodeDataURI(uri)
			if !ok || !isImg || len(data) == 0 || int64(len(data)) > kit.FilePreviewMaxImageSize {
				return ThumbEntry{Loaded: true, CheckedAt: time.Now()}
			}
			hash := sha256.Sum256(data)
			return DecodeThumbBytes(ext, data, int64(len(data)), hash)
		}
		if !runtimeReady {
			res := decodeDataURI(candidates[0])
			res.LastUsedAt = now
			*entry = res
			return entry
		}
		entry.Loading = true
		go func(uri string, dst *ThumbEntry) {
			res := decodeDataURI(uri)
			mygo.RunOnMain(func() {
				lastUsed := dst.LastUsedAt
				*dst = res
				dst.LastUsedAt = lastUsed
				ctrl.host.InvalidateAllWindows()
			})
		}(candidates[0], entry)
		return entry
	}

	ctrl.revalidateImageCandidates(sid, allowLocalFallback, candidates, entry)
	return entry
}

func (ctrl *Controller) revalidateImageCandidates(sid string, allowLocalFallback bool, candidates []string, entry *ThumbEntry) {
	if ctrl == nil || ctrl.host == nil || entry == nil || len(candidates) == 0 {
		return
	}
	if entry.Loading || entry.Revalidating {
		return
	}
	remoteFS := ctrl.host.UsesGatewayFS(sid)
	now := time.Now()
	ttl := imageThumbRevalidateLocalTTL
	if remoteFS {
		switch {
		case entry.Loaded && entry.OK && entry.Src != nil:
			ttl = imageThumbRevalidateRemoteOKTTL
		case entry.Failure == kit.ImageFailureRefused:
			ttl = imageThumbRevalidateRemoteMaxTTL
		default:
			// Double the wait with each failure in a row.
			ttl = min(imageThumbRevalidateRemoteMaxTTL, imageThumbRevalidateRemoteFailTTL<<min(max(entry.Failures-1, 0), 5))
		}
	}
	runtimeReady := ctrl.host.RuntimeReady()
	if runtimeReady && entry.Loaded && !entry.CheckedAt.IsZero() && now.Sub(entry.CheckedAt) < ttl {
		return
	}
	hasBackend := ctrl.host.HasControlBackendFor(sid)
	if remoteFS && !hasBackend && entry.Loaded && entry.OK {
		entry.CheckedAt = now
		return
	}

	prevLoaded := entry.Loaded
	prevOK := entry.OK
	prevHasHash := entry.HasHash
	prevHash := entry.ContentHash
	candsCopy := append([]string(nil), candidates...)

	eval := func() (next ThumbEntry, unchanged bool, transient bool) {
		rd := ctrl.readThumbCandidates(sid, remoteFS, allowLocalFallback, hasBackend, !prevLoaded, candsCopy)
		if !rd.found || rd.tooLarge || len(rd.data) == 0 {
			if rd.transientErr && prevLoaded && prevOK {
				return ThumbEntry{}, true, true
			}
			return ThumbEntry{
				Loaded:    true,
				Failure:   rd.failure(),
				Size:      rd.totalSize,
				CheckedAt: time.Now(),
			}, false, rd.transientErr
		}
		if prevLoaded && prevHasHash && rd.hash == prevHash {
			return ThumbEntry{}, true, false
		}
		maxSide := 0
		if rd.remotePath != "" {
			maxSide = remoteImagePreviewMaxDim
		}
		decoded := decodeThumbBytes(rd.ext, rd.data, rd.totalSize, rd.hash, maxSide)
		decoded.IsPreview = decoded.IsPreview || rd.isPreview
		if decoded.OrigW == 0 && decoded.OrigH == 0 {
			decoded.OrigW, decoded.OrigH = rd.origW, rd.origH
		}
		if rd.remotePath != "" {
			decoded.RemoteSID = sid
			decoded.RemotePath = rd.remotePath
		}
		return decoded, false, false
	}

	// apply stores one load's outcome and reports whether the screen changed.
	apply := func(dst *ThumbEntry, next ThumbEntry, unchanged, transient bool) bool {
		offline := transient && remoteFS && !ctrl.host.HasControlBackendFor(sid)
		showedLoad := dst.Loading
		if unchanged {
			dst.Loading, dst.Revalidating, dst.Loaded = false, false, true
			dst.CheckedAt = time.Now()
			if offline {
				dst.CheckedAt = time.Time{}
			}
			if !dst.OK {
				dst.Failures++
			}
			return showedLoad
		}
		changed := showedLoad || !prevLoaded || prevOK || prevHasHash || next.OK || next.Failure != dst.Failure
		if !next.OK {
			next.Failures = dst.Failures + 1
			if offline {
				next.CheckedAt = time.Time{}
			}
		}
		lastUsed := dst.LastUsedAt
		*dst = next
		dst.LastUsedAt = lastUsed
		return changed
	}

	if !runtimeReady {
		next, unchanged, transient := eval()
		apply(entry, next, unchanged, transient)
		return
	}

	if !entry.Loaded {
		entry.Loading = true
	} else {
		entry.Revalidating = true
	}
	go func(dst *ThumbEntry) {
		next, unchanged, transient := eval()
		mygo.RunOnMain(func() {
			if apply(dst, next, unchanged, transient) {
				ctrl.host.InvalidateAllWindows()
			}
		})
	}(entry)
}

// LoadImageView loads and retains the thumbnail state for an image_view step element.
func (ctrl *Controller) LoadImageView(step ui.Element, blockID, projectRoot string, item *Item, load bool) *ImageView {
	path := item.Query
	for _, media := range item.Media {
		if media.Kind == agentproto.MediaKindLocalImage && media.Path != "" {
			path = media.Path
			break
		}
	}
	key := struct{ files, root, path string }{ctrl.host.FilesServerID(blockID), projectRoot, path}
	view := ui.Local(step, key, func() ImageView {
		target, _ := kit.ParseFilePreviewTarget(path, projectRoot)
		return ImageView{Target: target}
	})
	serverID := ctrl.host.FileServerID(blockID, view.Target.Path)
	if serverID != view.serverID {
		view.serverID, view.Thumb = serverID, nil
	}
	if load && view.Target.Path != "" {
		if view.Thumb == nil {
			view.Thumb = ctrl.LoadImageThumbForServer(serverID, view.Target.Path)
		} else {
			ctrl.RevalidateImageThumbForServer(serverID, view.Target.Path, view.Thumb)
		}
	}
	if thumb := view.Thumb; thumb != nil && thumb.OK && thumb.Src != view.LastGood.Src {
		view.LastGood = *thumb
	}
	return view
}
