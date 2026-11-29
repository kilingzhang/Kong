package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func decodeAgentThumbBytes(ext string, data []byte, totalSize int64, hash [32]byte) agentThumbEntry {
	var (
		src ui.ImageSource
		err error
	)
	if strings.EqualFold(ext, ".svg") {
		src, err = ui.ParseSVG(data)
	} else {
		src, err = ui.DecodeBitmap(data)
	}
	now := time.Now()
	if err != nil || src == nil {
		return agentThumbEntry{
			loaded:      true,
			size:        totalSize,
			contentHash: hash,
			hasHash:     true,
			checkedAt:   now,
		}
	}
	w, h := ui.ImageSize(src)
	return agentThumbEntry{
		loaded:      true,
		ok:          true,
		src:         src,
		gifData:     kit.ImagePreviewGIFData(data),
		w:           int(w + 0.5),
		h:           int(h + 0.5),
		size:        totalSize,
		contentHash: hash,
		hasHash:     true,
		checkedAt:   now,
	}
}

const (
	remoteImagePreviewMaxDim      = 1440
	remoteImagePreviewQuality     = 82
	remoteImageDiskCacheMaxBytes  = 128 * 1024 * 1024
	remoteImageDiskCacheMaxFiles  = 256
	remoteImageFetchMaxConcurrent = 3
)

// remoteImageFetchSem bounds concurrent remote image fetches so multi-image
// messages pipeline smoothly over weak/high-RTT links instead of stampeding.
var remoteImageFetchSem = make(chan struct{}, remoteImageFetchMaxConcurrent)

func (a *app) remoteImageDiskCacheDir() string {
	if a == nil {
		return ""
	}
	return filepath.Join(a.remoteMediaCacheRoot(), "images")
}

func (a *app) remoteImageDiskCachePath(sid, remotePath string) string {
	dir := a.remoteImageDiskCacheDir()
	if dir == "" || sid == "" || remotePath == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalizeServerID(sid) + "\x00" + remotePath))
	return filepath.Join(dir, fmt.Sprintf("%x.img", sum[:16]))
}

func (a *app) readRemoteImageDiskCache(sid, remotePath string) ([]byte, bool) {
	p := a.remoteImageDiskCachePath(sid, remotePath)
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

func (a *app) writeRemoteImageDiskCache(sid, remotePath string, data []byte) {
	if len(data) == 0 || int64(len(data)) > kit.FilePreviewMaxImageSize {
		return
	}
	dir := a.remoteImageDiskCacheDir()
	p := a.remoteImageDiskCachePath(sid, remotePath)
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

type remoteImageFetchResult struct {
	data         []byte
	totalSize    int64
	origW        int
	origH        int
	isPreview    bool
	truncated    bool
	transientErr bool
}

// readNodeImageBytes fetches an image from serverID over the single ingress gateway:
// 1) Server-side adaptive preview via GET /api/mesh/node/<nodeID>/api/fs/image (or /api/fs/image)
// 2) Direct raw binary original via GET /api/mesh/node/<nodeID>/api/fs/download (or /api/fs/download)
// 3) RPC fallback via fs.read.
func (a *app) readNodeImageBytes(serverID, path string, maxBytes int64) (data []byte, totalSize int64, truncated bool, transientErr bool, err error) {
	res, err := a.readNodeImagePreviewBytes(serverID, path, maxBytes, true)
	return res.data, res.totalSize, res.truncated, res.transientErr, err
}

func (a *app) readNodeImagePreviewBytes(serverID, path string, maxBytes int64, preferPreview bool) (remoteImageFetchResult, error) {
	if !a.hasControlBackendFor(serverID) {
		return remoteImageFetchResult{transientErr: true}, kongrpc.ErrNotConnected
	}
	remoteImageFetchSem <- struct{}{}
	defer func() { <-remoteImageFetchSem }()

	gwCli := a.activeKongdClient()
	nodeID := a.targetNodeID(serverID)

	if preferPreview && gwCli != nil {
		prevCtx, prevCancel := context.WithTimeout(context.Background(), 25*time.Second)
		var prevBuf bytes.Buffer
		cw := &kit.CappedMediaWriter{Dst: &prevBuf, Limit: maxBytes}
		meta, unsupported, prevErr := gwCli.DownloadNodeImagePreview(prevCtx, nodeID, path, remoteImagePreviewMaxDim, remoteImagePreviewQuality, cw)
		prevCancel()
		if prevErr == nil && prevBuf.Len() > 0 {
			totalSize := meta.OriginalSize
			if totalSize <= 0 {
				totalSize = int64(prevBuf.Len())
			}
			return remoteImageFetchResult{
				data:      prevBuf.Bytes(),
				totalSize: totalSize,
				origW:     meta.OrigWidth,
				origH:     meta.OrigHeight,
				isPreview: meta.IsPreview,
			}, nil
		}
		if prevErr != nil && !unsupported && isKongdNotFoundErr(prevErr) {
			return remoteImageFetchResult{transientErr: false}, prevErr
		}
	}

	if gwCli != nil {
		dlCtx, dlCancel := context.WithTimeout(context.Background(), 25*time.Second)
		var dlBuf bytes.Buffer
		dlCW := &kit.CappedMediaWriter{Dst: &dlBuf, Limit: maxBytes}
		n, dlErr := gwCli.DownloadNodeFileStream(dlCtx, nodeID, path, dlCW)
		dlCancel()
		if dlErr == nil && n > 0 {
			return remoteImageFetchResult{
				data:      dlBuf.Bytes(),
				totalSize: n,
			}, nil
		}
		if dlErr != nil && isKongdNotFoundErr(dlErr) {
			return remoteImageFetchResult{transientErr: false}, dlErr
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	raw, totalSize, truncated, rpcErr := a.readNodeFileBytes(ctx, serverID, path, maxBytes)
	cancel()
	if rpcErr == nil {
		return remoteImageFetchResult{
			data:      raw,
			totalSize: totalSize,
			truncated: truncated,
		}, nil
	}
	if isKongdNotFoundErr(rpcErr) {
		return remoteImageFetchResult{transientErr: false}, rpcErr
	}
	return remoteImageFetchResult{transientErr: true}, rpcErr
}

func (a *app) readAgentThumbCandidates(sid string, remoteFS, allowLocalFallback, hasBackend, preferDiskCache bool, candidates []string) agentThumbReadResult {
	var sawTransient bool
	if remoteFS && hasBackend {
		if preferDiskCache && a != nil && a.winLifecycle.runtimeReady {
			for _, pth := range candidates {
				if cached, ok := a.readRemoteImageDiskCache(sid, pth); ok {
					return agentThumbReadResult{
						found:      true,
						isPreview:  true,
						remotePath: pth,
						ext:        filepath.Ext(pth),
						data:       cached,
						totalSize:  int64(len(cached)),
						hash:       sha256.Sum256(cached),
					}
				}
			}
		}
		for _, pth := range candidates {
			res, err := a.readNodeImagePreviewBytes(sid, pth, kit.FilePreviewMaxImageSize, true)
			if err == nil {
				if res.truncated || len(res.data) == 0 || (!res.isPreview && res.totalSize > kit.FilePreviewMaxImageSize) {
					return agentThumbReadResult{found: true, tooLarge: true, totalSize: res.totalSize}
				}
				if a != nil && a.winLifecycle.runtimeReady {
					a.writeRemoteImageDiskCache(sid, pth, res.data)
				}
				return agentThumbReadResult{
					found:      true,
					isPreview:  res.isPreview,
					remotePath: pth,
					ext:        filepath.Ext(pth),
					data:       res.data,
					totalSize:  res.totalSize,
					origW:      res.origW,
					origH:      res.origH,
					hash:       sha256.Sum256(res.data),
				}
			}
			if res.transientErr {
				sawTransient = true
			}
		}
		if !allowLocalFallback {
			// On transient failure or offline host, fall back to our persistent local
			// disk cache of previously fetched remote previews so chat images still show.
			if a != nil && a.winLifecycle.runtimeReady && sawTransient {
				for _, pth := range candidates {
					if cached, ok := a.readRemoteImageDiskCache(sid, pth); ok {
						return agentThumbReadResult{
							found:      true,
							isPreview:  true,
							remotePath: pth,
							ext:        filepath.Ext(pth),
							data:       cached,
							totalSize:  int64(len(cached)),
							hash:       sha256.Sum256(cached),
						}
					}
				}
			}
			return agentThumbReadResult{transientErr: sawTransient}
		}
	} else if remoteFS && !allowLocalFallback {
		if a != nil && a.winLifecycle.runtimeReady {
			for _, pth := range candidates {
				if cached, ok := a.readRemoteImageDiskCache(sid, pth); ok {
					return agentThumbReadResult{
						found:      true,
						isPreview:  true,
						remotePath: pth,
						ext:        filepath.Ext(pth),
						data:       cached,
						totalSize:  int64(len(cached)),
						hash:       sha256.Sum256(cached),
					}
				}
			}
		}
		return agentThumbReadResult{transientErr: true}
	}
	for _, pth := range candidates {
		info, err := os.Stat(pth)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Size() > kit.FilePreviewMaxImageSize {
			return agentThumbReadResult{found: true, tooLarge: true, totalSize: info.Size()}
		}
		data, err := os.ReadFile(pth)
		if err != nil {
			continue
		}
		return agentThumbReadResult{
			found:     true,
			ext:       filepath.Ext(pth),
			data:      data,
			totalSize: info.Size(),
			hash:      sha256.Sum256(data),
		}
	}
	return agentThumbReadResult{transientErr: sawTransient}
}

func (a *app) agentRevalidateImageCandidates(sid string, allowLocalFallback bool, candidates []string, entry *agentThumbEntry) {
	if a == nil || entry == nil || len(candidates) == 0 {
		return
	}
	if entry.loading || entry.revalidating {
		return
	}
	remoteFS := a.usesGatewayFS(sid)
	now := time.Now()
	ttl := agentImageThumbRevalidateLocalTTL
	if remoteFS {
		if entry.loaded && entry.ok && entry.src != nil {
			ttl = agentImageThumbRevalidateRemoteOKTTL
		} else {
			ttl = agentImageThumbRevalidateRemoteFailTTL
		}
	}
	if a.winLifecycle.runtimeReady && entry.loaded && !entry.checkedAt.IsZero() && now.Sub(entry.checkedAt) < ttl {
		return
	}
	hasBackend := a.hasControlBackendFor(sid)
	if remoteFS && !hasBackend && entry.loaded && entry.ok {
		// Keep the previously decoded remote image while the remote host is temporarily offline.
		entry.checkedAt = now
		return
	}

	prevLoaded := entry.loaded
	prevOK := entry.ok
	prevHasHash := entry.hasHash
	prevHash := entry.contentHash
	candsCopy := append([]string(nil), candidates...)

	eval := func() (next agentThumbEntry, unchanged bool, changed bool, transient bool) {
		rd := a.readAgentThumbCandidates(sid, remoteFS, allowLocalFallback, hasBackend, !prevLoaded, candsCopy)
		if !rd.found || rd.tooLarge || len(rd.data) == 0 {
			if rd.transientErr && prevLoaded && prevOK {
				// Preserve a previously decoded remote image across transient network blips.
				return agentThumbEntry{}, true, false, true
			}
			if prevLoaded && !prevOK && !prevHasHash {
				return agentThumbEntry{}, true, false, rd.transientErr
			}
			return agentThumbEntry{
				loaded:    true,
				size:      rd.totalSize,
				checkedAt: time.Now(),
			}, false, prevOK || prevHasHash || !prevLoaded, rd.transientErr
		}
		if prevLoaded && prevHasHash && rd.hash == prevHash {
			return agentThumbEntry{}, true, false, false
		}
		decoded := decodeAgentThumbBytes(rd.ext, rd.data, rd.totalSize, rd.hash)
		decoded.isPreview = rd.isPreview
		decoded.origW = rd.origW
		decoded.origH = rd.origH
		if remoteFS && rd.remotePath != "" {
			decoded.remoteSID = sid
			decoded.remotePath = rd.remotePath
		}
		return decoded, false, true, false
	}

	if !a.winLifecycle.runtimeReady {
		next, unchanged, _, _ := eval()
		if unchanged {
			entry.checkedAt = time.Now()
			return
		}
		lastUsed := entry.lastUsedAt
		*entry = next
		entry.lastUsedAt = lastUsed
		return
	}

	if !entry.loaded {
		entry.loading = true
	} else {
		entry.revalidating = true
	}
	go func(dst *agentThumbEntry) {
		next, unchanged, changed, transient := eval()
		mygo.RunOnMain(func() {
			if unchanged {
				dst.loading = false
				dst.revalidating = false
				dst.loaded = true
				if transient && remoteFS && !a.hasControlBackendFor(sid) {
					dst.checkedAt = time.Time{}
				} else {
					dst.checkedAt = time.Now()
				}
				return
			}
			lastUsed := dst.lastUsedAt
			*dst = next
			dst.lastUsedAt = lastUsed
			if transient && !dst.ok && remoteFS && !a.hasControlBackendFor(sid) {
				dst.checkedAt = time.Time{}
			}
			if changed {
				a.invalidateAllWindows()
			}
		})
	}(entry)
}

type agentImageView struct {
	target kit.FilePreviewTarget
	thumb  *agentThumbEntry
	// A viewed image is a timeline record. Keep the last successful decode
	// when revalidation finds that the tool's temporary file was removed.
	lastGood agentThumbEntry
}

func (v *agentImageView) hasThumbnail() bool {
	return v.lastGood.src != nil
}

func (a *app) loadAgentImageView(step ui.Element, blockID, projectRoot string, item *agentRenderItem, load bool) *agentImageView {
	path := item.Query
	for _, media := range item.Media {
		if media.Kind == agentproto.MediaKindLocalImage && media.Path != "" {
			path = media.Path
			break
		}
	}
	serverID := a.blockWorkspaceServerIDByID(blockID)
	// Keep the requested thumbnail with the mounted row. A long trace can
	// outlive the shared cache's entries without repeatedly decoding them.
	key := struct{ serverID, root, path string }{serverID, projectRoot, path}
	view := ui.Local(step, key, func() agentImageView {
		target, _ := kit.ParseFilePreviewTarget(path, projectRoot)
		return agentImageView{target: target}
	})
	if load && view.target.Path != "" {
		if view.thumb == nil {
			view.thumb = a.agentLoadImageThumbForServer(serverID, view.target.Path)
		} else {
			a.agentRevalidateImageThumbForServer(serverID, view.target.Path, view.thumb)
		}
	}
	if thumb := view.thumb; thumb != nil && thumb.ok && thumb.src != view.lastGood.src {
		view.lastGood = *thumb
	}
	return view
}
