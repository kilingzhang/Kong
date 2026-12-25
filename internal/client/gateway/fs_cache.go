package gateway

import (
	"context"
	"errors"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/kongproto"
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
		if pathfmt.NormalizeServerID(owner) == sid && entry.Loaded && !entry.Loading && entry.Stat.Kind == pathfmt.PathMissing &&
			!entry.NextCheckAt.IsZero() { // one without a next check can never be there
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

// PathOnEither looks for absPath on two computers and returns the one that has
// it. The second counts once the first has no such path, or cannot be asked.
func (g *Manager) PathOnEither(first, second, absPath string) (serverID string, stat pathfmt.PathStat, pending bool) {
	stat, pending = g.AgentCachedPathForServer(first, absPath)
	if first == second || stat.Kind != pathfmt.PathMissing || pending && g.HasControlBackendFor(first) {
		return first, stat, pending
	}
	other, wait := g.AgentCachedPathForServer(second, absPath)
	if other.Kind != pathfmt.PathMissing {
		return second, other, wait
	}
	return first, stat, pending || wait
}

// AgentCachedPathForServer resolves what absPath, or a path from the home
// folder, names on serverID via GatewayClient fs.stat (falling back to local
// stat only in pure-UI tests constructed with no gateway). An answer stays in
// use while it is asked again; pending says that there is none yet.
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
			return entry.Stat, !entry.Loaded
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

	if g.host.IsRuntimeReady() {
		g.askAboutPath(sid, absPath, gen)
		return entry.Stat, !entry.Loaded
	}
	g.keepPathAnswers(sid, gen, g.askAboutPaths(context.Background(), sid, []string{absPath}))
	if updated := g.fsCache.RemoteCodeLinkStatCache[cacheKey]; updated != nil {
		return updated.Stat, !updated.Loaded
	}
	return pathfmt.PathStat{}, false
}
