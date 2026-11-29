package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

const (
	remoteCodeLinkStatOKTTL          = 2 * time.Minute
	remoteCodeLinkStatMissingTTL     = 30 * time.Second
	remoteCodeLinkStatMinBackoff     = 15 * time.Second
	remoteCodeLinkStatMaxBackoff     = 2 * time.Minute
	remoteCodeLinkStatTimeout        = 5 * time.Second
	remoteCodeLinkStatMaxConcurrency = 4
)

var remoteCodeLinkStatSem = make(chan struct{}, remoteCodeLinkStatMaxConcurrency)

func (a *app) agentCachedFileExists(absPath string) bool {
	if absPath == "" || !filepath.IsAbs(absPath) || strings.HasPrefix(absPath, "/Volumes/") {
		return false
	}
	if a.agent.statCaches.codeLinkStatCache != nil {
		if ok, cached := a.agent.statCaches.codeLinkStatCache[absPath]; cached {
			return ok
		}
	}
	ok := kit.FileExistsOnDisk(absPath)
	if a.agent.statCaches.codeLinkStatCache != nil {
		if len(a.agent.statCaches.codeLinkStatCache) >= kit.FilePreviewMaxCacheSize {
			clear(a.agent.statCaches.codeLinkStatCache)
		}
		a.agent.statCaches.codeLinkStatCache[absPath] = ok
	}
	return ok
}

func (a *app) cacheAgentCodeLink(pv *agentPaneView, code, url string, ok bool) {
	if pv == nil {
		return
	}
	if pv.mdLayout.codeLinkCache == nil {
		pv.mdLayout.codeLinkCache = make(map[string]agentCodeLinkCacheEntry, 64)
	}
	if len(pv.mdLayout.codeLinkCache) >= 2048 {
		clear(pv.mdLayout.codeLinkCache)
	}
	pv.mdLayout.codeLinkCache[code] = agentCodeLinkCacheEntry{url: url, ok: ok}
}

func (a *app) invalidateAgentCodeLinkCachesForServer(serverID string) {
	if a == nil || len(a.agent.panes) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	var blocks map[string]*UIBlock
	if a.layout != nil {
		blocks = a.layout.Blocks
	}
	for blockID, pv := range a.agent.panes {
		if pv == nil || len(pv.mdLayout.codeLinkCache) == 0 {
			continue
		}
		if pv.mdLayout.codeLinkCacheServerID != "" {
			if normalizeServerID(pv.mdLayout.codeLinkCacheServerID) == sid {
				clear(pv.mdLayout.codeLinkCache)
			}
			continue
		}
		if blocks != nil {
			if blk := blocks[blockID]; blk != nil && a.blockWorkspaceServerID(blk) == sid {
				clear(pv.mdLayout.codeLinkCache)
			}
		}
	}
}

func (a *app) evictCodeLinkStatCache(serverID, absPath string) bool {
	if a == nil || absPath == "" {
		return false
	}
	sid := normalizeServerID(serverID)
	evicted := false
	if a.agent.statCaches.codeLinkStatCache != nil {
		if _, ok := a.agent.statCaches.codeLinkStatCache[absPath]; ok {
			delete(a.agent.statCaches.codeLinkStatCache, absPath)
			evicted = true
		}
	}
	if a.agent.statCaches.remoteCodeLinkStatCache != nil {
		key := qualifyServerEntityID(sid, absPath)
		if _, ok := a.agent.statCaches.remoteCodeLinkStatCache[key]; ok {
			delete(a.agent.statCaches.remoteCodeLinkStatCache, key)
			evicted = true
		}
	}
	return evicted
}

func isValidRemoteStatPath(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) || len(p) > 4096 {
		return false
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func isTerminalBadStatError(err error) bool {
	var apiErr *kongproto.APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		return false
	}
	return apiErr.Status == 400 || apiErr.Code == "bad_request"
}

// agentCachedFileExistsForServer resolves whether absPath exists as a regular
// file on serverID via GatewayClient fs.stat (falling back to local stat only in
// pure-UI tests constructed with no gateway).
func (a *app) agentCachedFileExistsForServer(serverID, absPath string) (exists bool, pending bool) {
	if a == nil || !isValidRemoteStatPath(absPath) {
		return false, false
	}
	sid := normalizeServerID(serverID)
	if !a.usesGatewayFS(sid) {
		return a.agentCachedFileExists(absPath), false
	}
	if a.agent.statCaches.remoteCodeLinkStatCache == nil {
		a.agent.statCaches.remoteCodeLinkStatCache = make(map[string]*agentRemoteStatEntry)
	}
	cacheKey := qualifyServerEntityID(sid, absPath)
	entry := a.agent.statCaches.remoteCodeLinkStatCache[cacheKey]
	now := time.Now()
	if entry != nil {
		if entry.loading {
			return entry.exists, true
		}
		if !entry.nextCheckAt.IsZero() && now.Before(entry.nextCheckAt) {
			return entry.exists, false
		}
		if entry.loaded && entry.nextCheckAt.IsZero() {
			return entry.exists, false
		}
	}
	if !a.hasControlBackendFor(sid) {
		if entry != nil && entry.loaded {
			return entry.exists, false
		}
		return false, true
	}
	if entry == nil {
		if len(a.agent.statCaches.remoteCodeLinkStatCache) >= kit.FilePreviewMaxCacheSize {
			clear(a.agent.statCaches.remoteCodeLinkStatCache)
		}
		entry = &agentRemoteStatEntry{}
		a.agent.statCaches.remoteCodeLinkStatCache[cacheKey] = entry
	}
	entry.loading = true
	gen := a.serverGenFor(sid)

	run := func() {
		if a.winLifecycle.runtimeReady {
			remoteCodeLinkStatSem <- struct{}{}
			defer func() { <-remoteCodeLinkStatSem }()
		}
		ctx, cancel := context.WithTimeout(context.Background(), remoteCodeLinkStatTimeout)
		var st kongrpc.FSStatOutput
		_, err := a.callServerNode(ctx, sid, "fs.stat", kongrpc.FSStatInput{Path: absPath}, &st)
		cancel()

		finish := func() {
			if a.agent.statCaches.remoteCodeLinkStatCache == nil {
				a.agent.statCaches.remoteCodeLinkStatCache = make(map[string]*agentRemoteStatEntry)
			}
			cur := a.agent.statCaches.remoteCodeLinkStatCache[cacheKey]
			if a.serverGenFor(sid) != gen {
				if cur != nil {
					cur.loading = false
				}
				return
			}
			doneAt := time.Now()
			prevLoaded := cur != nil && cur.loaded
			prevExists := cur != nil && cur.exists
			if err != nil {
				if isTerminalBadStatError(err) {
					a.agent.statCaches.remoteCodeLinkStatCache[cacheKey] = &agentRemoteStatEntry{
						exists:      false,
						loaded:      true,
						checkedAt:   doneAt,
						nextCheckAt: doneAt.Add(remoteCodeLinkStatOKTTL),
					}
					return
				}
				fails := 1
				if cur != nil {
					fails = cur.failCount + 1
				}
				backoff := remoteCodeLinkStatMinBackoff
				for i := 1; i < fails && backoff < remoteCodeLinkStatMaxBackoff; i++ {
					backoff *= 2
				}
				if backoff > remoteCodeLinkStatMaxBackoff {
					backoff = remoteCodeLinkStatMaxBackoff
				}
				a.agent.statCaches.remoteCodeLinkStatCache[cacheKey] = &agentRemoteStatEntry{
					exists:      prevExists,
					loaded:      prevLoaded,
					checkedAt:   doneAt,
					nextCheckAt: doneAt.Add(backoff),
					failCount:   fails,
				}
				return
			}
			nextExists := st.Exists && !st.IsDir && st.Kind != "directory"
			ttl := remoteCodeLinkStatMissingTTL
			if nextExists {
				ttl = remoteCodeLinkStatOKTTL
			}
			a.agent.statCaches.remoteCodeLinkStatCache[cacheKey] = &agentRemoteStatEntry{
				exists:      nextExists,
				loaded:      true,
				checkedAt:   doneAt,
				nextCheckAt: doneAt.Add(ttl),
			}
			changed := (!prevLoaded && nextExists) || (prevLoaded && prevExists != nextExists)
			if changed {
				a.invalidateAgentCodeLinkCachesForServer(sid)
				a.invalidateAllWindows()
			}
		}

		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}

	if a.winLifecycle.runtimeReady {
		go run()
		return entry.exists, true
	}
	run()
	if updated := a.agent.statCaches.remoteCodeLinkStatCache[cacheKey]; updated != nil {
		return updated.exists, false
	}
	return false, false
}

func (a *app) blockWorkspaceServerID(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if blk.Kind == blockKindExplorer {
		return a.explorer().ExplorerServerID(blk.ID)
	}
	if blk.SessionID != "" {
		sid, _ := splitServerEntityID(blk.SessionID)
		return sid
	}
	if ownerSess := firstNonEmptyString(blk.OwnerSessionID, blk.AgentSessionID); ownerSess != "" {
		sid, _ := splitServerEntityID(ownerSess)
		return sid
	}
	if blk.ProjectID != "" {
		sid, _ := splitServerEntityID(blk.ProjectID)
		return sid
	}
	if blk.TerminalID != "" {
		sid, _ := splitServerEntityID(blk.TerminalID)
		return sid
	}
	return serverIDForBlock(blk)
}

func (a *app) blockWorkspaceServerIDByID(blockID string) string {
	if blockID == "" || a.layout == nil {
		return localServerID
	}
	return a.blockWorkspaceServerID(a.layout.Blocks[blockID])
}

func (a *app) readNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) (raw []byte, totalSize int64, truncated bool, err error) {
	const chunkLimit = 512 << 10
	var buf bytes.Buffer
	var offset int64
	for offset < maxBytes {
		rem := maxBytes - offset
		reqLimit := chunkLimit
		if rem < int64(reqLimit) {
			reqLimit = int(rem)
		}
		var out kongrpc.FSReadOutput
		_, rErr := a.callServerNode(ctx, serverID, "fs.read", kongrpc.FSReadInput{
			Path:   path,
			Offset: offset,
			Limit:  reqLimit,
		}, &out)
		if rErr != nil {
			return nil, 0, false, rErr
		}
		totalSize = out.Size
		var chunk []byte
		if out.Encoding == "base64" {
			chunk, err = base64.StdEncoding.DecodeString(out.Content)
			if err != nil {
				return nil, totalSize, false, err
			}
		} else {
			chunk = []byte(out.Content)
		}
		if len(chunk) > 0 {
			buf.Write(chunk)
			offset += int64(len(chunk))
		}
		if out.EOF || len(chunk) == 0 {
			return buf.Bytes(), totalSize, false, nil
		}
		if offset >= maxBytes {
			return buf.Bytes(), totalSize, offset < totalSize || out.Truncated, nil
		}
	}
	return buf.Bytes(), totalSize, offset < totalSize, nil
}

func (a *app) remoteMediaCacheRoot() string {
	if a != nil && strings.TrimSpace(a.paneMaps.remoteMediaCacheDir) != "" {
		return filepath.Join(a.paneMaps.remoteMediaCacheDir, "remote-media-cache")
	}
	if a != nil && a.winLifecycle.runtimeReady {
		if dir, err := mygo.App.Path(mygo.PathCache); err == nil && strings.TrimSpace(dir) != "" {
			return filepath.Join(dir, "remote-media-cache")
		}
	}
	return filepath.Join(os.TempDir(), "kong-remote-media-cache")
}

func safeMediaCacheExt(path, fallbackExt string) string {
	if fallbackExt == "" {
		fallbackExt = ".bin"
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if len(ext) < 2 || len(ext) > 10 || ext[0] != '.' {
		return fallbackExt
	}
	for i := 1; i < len(ext); i++ {
		ch := ext[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
			return fallbackExt
		}
	}
	return ext
}

func (a *app) streamNodeFileViaFSRead(ctx context.Context, serverID, path string, dst io.Writer, maxBytes int64) (int64, error) {
	const chunkLimit = 512 << 10
	var offset int64
	for offset < maxBytes {
		rem := maxBytes - offset
		reqLimit := chunkLimit
		if rem < int64(reqLimit) {
			reqLimit = int(rem)
		}
		var out kongrpc.FSReadOutput
		_, err := a.callServerNode(ctx, serverID, "fs.read", kongrpc.FSReadInput{
			Path:   path,
			Offset: offset,
			Limit:  reqLimit,
		}, &out)
		if err != nil {
			return offset, err
		}
		var chunk []byte
		if out.Encoding == "base64" {
			chunk, err = base64.StdEncoding.DecodeString(out.Content)
			if err != nil {
				return offset, err
			}
		} else {
			chunk = []byte(out.Content)
		}
		if len(chunk) > 0 {
			if _, wErr := dst.Write(chunk); wErr != nil {
				return offset, wErr
			}
			offset += int64(len(chunk))
		}
		if out.EOF || len(chunk) == 0 {
			return offset, nil
		}
	}
	return offset, fmt.Errorf("remote file exceeds %d MiB limit", maxBytes>>20)
}

func (a *app) readNodeFileBytesFast(parentCtx context.Context, serverID, path string, size, maxBytes int64) ([]byte, error) {
	timeout := 20 * time.Second
	if size > 0 {
		timeout += time.Duration(size/(256<<10)) * time.Second
		if timeout > 2*time.Minute {
			timeout = 2 * time.Minute
		}
	}
	dlCtx, dlCancel := context.WithTimeout(parentCtx, timeout)
	defer dlCancel()

	if gwCli := a.activeKongdClient(); gwCli != nil {
		var buf bytes.Buffer
		cw := &kit.CappedMediaWriter{Dst: &buf, Limit: maxBytes}
		if _, err := gwCli.DownloadNodeFileStream(dlCtx, a.targetNodeID(serverID), path, cw); err == nil {
			return buf.Bytes(), nil
		}
		if dlCtx.Err() != nil {
			return nil, dlCtx.Err()
		}
	}
	data, _, _, err := a.readNodeFileBytes(dlCtx, serverID, path, maxBytes)
	return data, err
}

func (a *app) fetchNodeMediaToCache(ctx context.Context, serverID, remotePath string, size int64, modTime time.Time, maxBytes int64, fallbackExt string) (string, error) {
	if maxBytes <= 0 {
		maxBytes = kit.FilePreviewMaxRemoteVideoSize
	}
	cacheDir := a.remoteMediaCacheRoot()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d", normalizeServerID(serverID), remotePath, size, modTime.UnixNano())
	sum := sha256.Sum256([]byte(key))
	cachePath := filepath.Join(cacheDir, fmt.Sprintf("%x%s", sum[:16], safeMediaCacheExt(remotePath, fallbackExt)))
	if info, err := os.Stat(cachePath); err == nil && !info.IsDir() {
		if size <= 0 || info.Size() == size {
			now := time.Now()
			_ = os.Chtimes(cachePath, now, now)
			return cachePath, nil
		}
	}

	timeout := 30 * time.Second
	if size > 0 {
		timeout += time.Duration(size/(256<<10)) * time.Second
		if timeout > 5*time.Minute {
			timeout = 5 * time.Minute
		}
	}
	dlCtx, dlCancel := context.WithTimeout(ctx, timeout)
	defer dlCancel()

	tmpFile, err := os.CreateTemp(cacheDir, "media-*.part")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	var dlErr error
	if gwCli := a.activeKongdClient(); gwCli != nil {
		cw := &kit.CappedMediaWriter{Dst: tmpFile, Limit: maxBytes}
		_, dlErr = gwCli.DownloadNodeFileStream(dlCtx, a.targetNodeID(serverID), remotePath, cw)
	} else {
		dlErr = kongrpc.ErrNotConnected
	}
	if dlErr != nil {
		if dlCtx.Err() != nil {
			return "", dlCtx.Err()
		}
		if _, sErr := tmpFile.Seek(0, io.SeekStart); sErr != nil {
			return "", dlErr
		}
		if tErr := tmpFile.Truncate(0); tErr != nil {
			return "", dlErr
		}
		if _, rpcErr := a.streamNodeFileViaFSRead(dlCtx, serverID, remotePath, tmpFile, maxBytes); rpcErr != nil {
			return "", rpcErr
		}
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	if dlCtx.Err() != nil {
		return "", dlCtx.Err()
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return "", err
	}
	committed = true
	kit.PruneRemoteMediaCache(cacheDir, cachePath, kit.RemoteMediaCacheMaxBytes, kit.RemoteMediaCacheMaxFiles)
	return cachePath, nil
}
