package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const (
	remoteCodeLinkStatOKTTL          = 2 * time.Minute
	remoteCodeLinkStatMissingTTL     = 30 * time.Second
	remoteCodeLinkStatMinBackoff     = 15 * time.Second
	remoteCodeLinkStatMaxBackoff     = 2 * time.Minute
	remoteCodeLinkStatMaxConcurrency = 4
)

var remoteCodeLinkStatSem = make(chan struct{}, remoteCodeLinkStatMaxConcurrency)

func (g *Manager) localPathKind(absPath string) pathfmt.PathKind {
	if absPath == "" || !filepath.IsAbs(absPath) || strings.HasPrefix(absPath, "/Volumes/") {
		return pathfmt.PathMissing
	}
	if kind, cached := g.fsCache.CodeLinkStatCache[absPath]; cached {
		return kind
	}
	kind := pathfmt.PathMissing
	if info, err := os.Stat(absPath); err == nil {
		kind = pathfmt.PathFile
		if info.IsDir() {
			kind = pathfmt.PathDir
		}
	}
	if g.fsCache.CodeLinkStatCache != nil {
		if len(g.fsCache.CodeLinkStatCache) >= pathfmt.FilePreviewMaxCacheSize {
			clear(g.fsCache.CodeLinkStatCache)
		}
		g.fsCache.CodeLinkStatCache[absPath] = kind
	}
	return kind
}

// ForgetMissingPaths drops the "not there" answers about serverID's paths, so
// that each is asked again: what was missing may have been made since.
func (g *Manager) ForgetMissingPaths(serverID string) {
	for path, kind := range g.fsCache.CodeLinkStatCache {
		if kind == pathfmt.PathMissing {
			delete(g.fsCache.CodeLinkStatCache, path)
		}
	}
	sid := pathfmt.NormalizeServerID(serverID)
	for key, entry := range g.fsCache.RemoteCodeLinkStatCache {
		owner, _ := pathfmt.SplitServerEntityID(key)
		if pathfmt.NormalizeServerID(owner) == sid && entry.Loaded && !entry.Loading && entry.Stat.Kind == pathfmt.PathMissing {
			delete(g.fsCache.RemoteCodeLinkStatCache, key)
		}
	}
}

func (g *Manager) EvictCodeLinkStatCache(serverID, absPath string) bool {
	if g == nil || absPath == "" {
		return false
	}
	sid := pathfmt.NormalizeServerID(serverID)
	evicted := false
	if g.fsCache.CodeLinkStatCache != nil {
		if _, ok := g.fsCache.CodeLinkStatCache[absPath]; ok {
			delete(g.fsCache.CodeLinkStatCache, absPath)
			evicted = true
		}
	}
	if g.fsCache.RemoteCodeLinkStatCache != nil {
		key := pathfmt.QualifyServerEntityID(sid, absPath)
		if _, ok := g.fsCache.RemoteCodeLinkStatCache[key]; ok {
			delete(g.fsCache.RemoteCodeLinkStatCache, key)
			evicted = true
		}
	}
	return evicted
}

func isValidRemoteStatPath(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) || len(p) > 4096 {
		return false
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) ||
		strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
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

// AgentCachedFileExistsForServer resolves whether absPath exists as a regular
// file on serverID.
func (g *Manager) AgentCachedFileExistsForServer(serverID, absPath string) (exists bool, pending bool) {
	stat, pending := g.AgentCachedPathForServer(serverID, absPath)
	return stat.Kind == pathfmt.PathFile, pending
}

// AgentCachedPathForServer resolves what absPath, or a path from the home
// folder, names on serverID via GatewayClient fs.stat (falling back to local
// stat only in pure-UI tests constructed with no gateway).
func (g *Manager) AgentCachedPathForServer(serverID, absPath string) (stat pathfmt.PathStat, pending bool) {
	if g == nil || !isValidRemoteStatPath(absPath) {
		return pathfmt.PathStat{}, false
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if !g.UsesGatewayFS(sid) {
		return pathfmt.PathStat{Kind: g.localPathKind(absPath)}, false
	}
	if g.fsCache.RemoteCodeLinkStatCache == nil {
		g.fsCache.RemoteCodeLinkStatCache = make(map[string]*agentchat.RemoteStatEntry)
	}
	cacheKey := pathfmt.QualifyServerEntityID(sid, absPath)
	entry := g.fsCache.RemoteCodeLinkStatCache[cacheKey]
	now := time.Now()
	if entry != nil {
		if entry.Loading {
			return entry.Stat, true
		}
		if !entry.NextCheckAt.IsZero() && now.Before(entry.NextCheckAt) {
			return entry.Stat, !entry.Loaded
		}
		if entry.Loaded && entry.NextCheckAt.IsZero() {
			return entry.Stat, false
		}
	}
	if !g.HasControlBackendFor(sid) {
		if entry != nil && entry.Loaded {
			return entry.Stat, false
		}
		return pathfmt.PathStat{}, true
	}
	if entry == nil {
		if len(g.fsCache.RemoteCodeLinkStatCache) >= pathfmt.FilePreviewMaxCacheSize {
			clear(g.fsCache.RemoteCodeLinkStatCache)
		}
		entry = &agentchat.RemoteStatEntry{}
		g.fsCache.RemoteCodeLinkStatCache[cacheKey] = entry
	}
	entry.Loading = true
	gen := g.ServerGenFor(sid)

	run := func() {
		if g.host.IsRuntimeReady() {
			remoteCodeLinkStatSem <- struct{}{}
			defer func() { <-remoteCodeLinkStatSem }()
		}
		ctx := context.Background()
		var st kongrpc.FSStatOutput
		err := g.CallServerNode(ctx, sid, "fs.stat", kongrpc.FSStatInput{Path: absPath}, &st)

		finish := func() {
			if g.fsCache.RemoteCodeLinkStatCache == nil {
				g.fsCache.RemoteCodeLinkStatCache = make(map[string]*agentchat.RemoteStatEntry)
			}
			cur := g.fsCache.RemoteCodeLinkStatCache[cacheKey]
			if g.ServerGenFor(sid) != gen {
				if cur != nil {
					cur.Loading = false
				}
				return
			}
			doneAt := time.Now()
			prevLoaded := cur != nil && cur.Loaded
			var prevStat pathfmt.PathStat
			if cur != nil {
				prevStat = cur.Stat
			}
			if err != nil {
				if isTerminalBadStatError(err) {
					g.fsCache.RemoteCodeLinkStatCache[cacheKey] = &agentchat.RemoteStatEntry{
						Loaded:      true,
						CheckedAt:   doneAt,
						NextCheckAt: doneAt.Add(remoteCodeLinkStatOKTTL),
					}
					return
				}
				fails := 1
				if cur != nil {
					fails = cur.FailCount + 1
				}
				backoff := remoteCodeLinkStatMinBackoff
				for i := 1; i < fails && backoff < remoteCodeLinkStatMaxBackoff; i++ {
					backoff *= 2
				}
				if backoff > remoteCodeLinkStatMaxBackoff {
					backoff = remoteCodeLinkStatMaxBackoff
				}
				g.fsCache.RemoteCodeLinkStatCache[cacheKey] = &agentchat.RemoteStatEntry{
					Stat:        prevStat,
					Loaded:      prevLoaded,
					CheckedAt:   doneAt,
					NextCheckAt: doneAt.Add(backoff),
					FailCount:   fails,
				}
				return
			}
			var next pathfmt.PathStat
			if st.Exists {
				next = pathfmt.PathStat{Kind: pathfmt.PathFile, Path: st.Path}
				if st.IsDir || st.Kind == "directory" {
					next.Kind = pathfmt.PathDir
				}
			}
			ttl := remoteCodeLinkStatMissingTTL
			if next.Kind != pathfmt.PathMissing {
				ttl = remoteCodeLinkStatOKTTL
			}
			g.fsCache.RemoteCodeLinkStatCache[cacheKey] = &agentchat.RemoteStatEntry{
				Stat:        next,
				Loaded:      true,
				CheckedAt:   doneAt,
				NextCheckAt: doneAt.Add(ttl),
			}
			changed := (!prevLoaded && next.Kind != pathfmt.PathMissing) || (prevLoaded && prevStat.Kind != next.Kind)
			if changed {
				g.host.InvalidateAgentCodeLinkCachesForServer(sid)
				g.host.InvalidateAllWindows()
			}
		}

		if g.host.IsRuntimeReady() {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}

	if g.host.IsRuntimeReady() {
		go run()
		return entry.Stat, true
	}
	run()
	if updated := g.fsCache.RemoteCodeLinkStatCache[cacheKey]; updated != nil {
		return updated.Stat, !updated.Loaded
	}
	return pathfmt.PathStat{}, false
}

const (
	nodeReadChunkLimit = 512 << 10
	// nodeReadParallel bounds the fs.read chunks in flight for one file.
	nodeReadParallel = 4
)

type nodeReadChunk struct {
	data      []byte
	size      int64
	eof       bool
	truncated bool
	err       error
}

func (g *Manager) readNodeChunk(ctx context.Context, serverID, path string, offset int64, limit int) nodeReadChunk {
	var out kongrpc.FSReadOutput
	if err := g.CallServerNode(ctx, serverID, "fs.read", kongrpc.FSReadInput{
		Path:   path,
		Offset: offset,
		Limit:  limit,
	}, &out); err != nil {
		return nodeReadChunk{err: err}
	}
	c := nodeReadChunk{size: out.Size, eof: out.EOF, truncated: out.Truncated}
	if out.Encoding == "base64" {
		data, err := base64.StdEncoding.DecodeString(out.Content)
		if err != nil {
			return nodeReadChunk{size: out.Size, err: err}
		}
		c.data = data
	} else {
		c.data = []byte(out.Content)
	}
	return c
}

// ReadNodeFileBytes reads up to maxBytes of path on serverID. Every fs.read
// is a round trip to the host, so once the first chunk reports the file size
// the rest of the window is requested in parallel instead of one by one.
func (g *Manager) ReadNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) (raw []byte, totalSize int64, truncated bool, err error) {
	if maxBytes <= 0 {
		return nil, 0, false, nil
	}
	first := g.readNodeChunk(ctx, serverID, path, 0, int(min(maxBytes, nodeReadChunkLimit)))
	if first.err != nil {
		return nil, 0, false, first.err
	}
	totalSize = first.size
	buf := first.data
	offset := int64(len(buf))
	if first.eof || len(first.data) == 0 {
		return buf, totalSize, false, nil
	}
	lastTruncated := first.truncated

	if end := min(maxBytes, totalSize); offset < end {
		var offsets []int64
		for o := offset; o < end; o += nodeReadChunkLimit {
			offsets = append(offsets, o)
		}
		chunks := make([]nodeReadChunk, len(offsets))
		sem := make(chan struct{}, nodeReadParallel)
		var wg sync.WaitGroup
		for i, o := range offsets {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				chunks[i] = g.readNodeChunk(ctx, serverID, path, o, int(min(nodeReadChunkLimit, maxBytes-o)))
			}()
		}
		wg.Wait()
		for i, c := range chunks {
			// A short chunk means the file changed size mid-read; the loop
			// below continues from wherever the contiguous bytes end.
			if offsets[i] != offset {
				break
			}
			if c.err != nil {
				return nil, 0, false, c.err
			}
			totalSize = c.size
			buf = append(buf, c.data...)
			offset += int64(len(c.data))
			lastTruncated = c.truncated
			if c.eof || len(c.data) == 0 {
				return buf, totalSize, false, nil
			}
		}
	}

	for offset < maxBytes {
		c := g.readNodeChunk(ctx, serverID, path, offset, int(min(nodeReadChunkLimit, maxBytes-offset)))
		if c.err != nil {
			return nil, 0, false, c.err
		}
		totalSize = c.size
		buf = append(buf, c.data...)
		offset += int64(len(c.data))
		lastTruncated = c.truncated
		if c.eof || len(c.data) == 0 {
			return buf, totalSize, false, nil
		}
	}
	return buf, totalSize, offset < totalSize || lastTruncated, nil
}

func (g *Manager) RemoteMediaCacheRoot() string {
	if g != nil && strings.TrimSpace(g.host.RemoteMediaCacheDir()) != "" {
		return filepath.Join(g.host.RemoteMediaCacheDir(), "remote-media-cache")
	}
	if g != nil && g.host.IsRuntimeReady() {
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

func (g *Manager) StreamNodeFileViaFSRead(ctx context.Context, serverID, path string, dst io.Writer, maxBytes int64) (int64, error) {
	const chunkLimit = 512 << 10
	var offset int64
	for offset < maxBytes {
		rem := maxBytes - offset
		reqLimit := chunkLimit
		if rem < int64(reqLimit) {
			reqLimit = int(rem)
		}
		var out kongrpc.FSReadOutput
		err := g.CallServerNode(ctx, serverID, "fs.read", kongrpc.FSReadInput{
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

func (g *Manager) ReadNodeFileBytesFast(parentCtx context.Context, serverID, path string, size, maxBytes int64) ([]byte, error) {
	timeout := 20 * time.Second
	if size > 0 {
		timeout += time.Duration(size/(256<<10)) * time.Second
		if timeout > 2*time.Minute {
			timeout = 2 * time.Minute
		}
	}
	dlCtx, dlCancel := context.WithTimeout(parentCtx, timeout)
	defer dlCancel()

	if gwCli := g.ActiveKongdClient(); gwCli != nil {
		var buf bytes.Buffer
		cw := &pathfmt.CappedMediaWriter{Dst: &buf, Limit: maxBytes}
		if _, err := gwCli.DownloadNodeFileStream(dlCtx, g.TargetNodeID(serverID), path, cw); err == nil {
			return buf.Bytes(), nil
		}
		if dlCtx.Err() != nil {
			return nil, dlCtx.Err()
		}
	}
	data, _, _, err := g.ReadNodeFileBytes(dlCtx, serverID, path, maxBytes)
	return data, err
}

func (g *Manager) FetchNodeMediaToCache(ctx context.Context, serverID, remotePath string, size int64, modTime time.Time, maxBytes int64, fallbackExt string) (string, error) {
	if maxBytes <= 0 {
		maxBytes = pathfmt.FilePreviewMaxRemoteVideoSize
	}
	cacheDir := g.RemoteMediaCacheRoot()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d", pathfmt.NormalizeServerID(serverID), remotePath, size, modTime.UnixNano())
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
	if gwCli := g.ActiveKongdClient(); gwCli != nil {
		cw := &pathfmt.CappedMediaWriter{Dst: tmpFile, Limit: maxBytes}
		_, dlErr = gwCli.DownloadNodeFileStream(dlCtx, g.TargetNodeID(serverID), remotePath, cw)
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
		if _, rpcErr := g.StreamNodeFileViaFSRead(dlCtx, serverID, remotePath, tmpFile, maxBytes); rpcErr != nil {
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
	pathfmt.PruneRemoteMediaCache(cacheDir, cachePath, pathfmt.RemoteMediaCacheMaxBytes, pathfmt.RemoteMediaCacheMaxFiles)
	return cachePath, nil
}
