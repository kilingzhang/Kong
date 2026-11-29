package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	filePreviewMaxBytes            = 2 * 1024 * 1024
	filePreviewMaxLineBytes        = 8 * 1024 * 1024
	filePreviewMaxImageSize        = 16 * 1024 * 1024
	filePreviewMaxRemoteAudioSize  = 64 * 1024 * 1024
	filePreviewMaxRemotePDFSize    = 64 * 1024 * 1024
	filePreviewMaxRemoteSQLiteSize = 32 * 1024 * 1024
	filePreviewMaxRemoteVideoSize  = 128 * 1024 * 1024
	filePreviewMaxCacheSize        = 2048
	remoteMediaCacheMaxBytes       = 256 * 1024 * 1024
	remoteMediaCacheMaxFiles       = 24
)

type filePreviewTarget struct {
	ServerID      string // Explicit host for navigation replay.
	Path          string
	Line          int
	EndLine       int
	Col           int
	Diff          string
	DiffKind      string
	DiffMovePath  string
	DiffAdditions int
	DiffDeletions int
	PreferDiff    bool
	PreferSource  bool
	// TurnDiffSessionID marks a virtual preview of a session's current turn
	// diff. The path is only a placeholder; the title is localized at render
	// time and the diff payload follows turn_diff_updated events.
	TurnDiffSessionID string
}

func (t filePreviewTarget) FormatPathWithLine() string {
	if t.Line <= 0 {
		return t.Path
	}
	if t.EndLine > t.Line {
		return fmt.Sprintf("%s:%d-%d", t.Path, t.Line, t.EndLine)
	}
	if t.Col > 0 {
		return fmt.Sprintf("%s:%d:%d", t.Path, t.Line, t.Col)
	}
	return fmt.Sprintf("%s:%d", t.Path, t.Line)
}

func encodeFilePreviewURL(t filePreviewTarget) string {
	u := &url.URL{
		Scheme: "file",
		Path:   t.Path,
	}
	if t.Line > 0 {
		switch {
		case t.EndLine > t.Line:
			u.Fragment = fmt.Sprintf("L%d-L%d", t.Line, t.EndLine)
		case t.Col > 0:
			u.Fragment = fmt.Sprintf("L%dC%d", t.Line, t.Col)
		default:
			u.Fragment = fmt.Sprintf("L%d", t.Line)
		}
	}
	return u.String()
}

// parseFilePreviewTarget parses raw link destinations or file references such as
// "/abs/file.go:1090", "/abs/file.go:12:4", "file:///abs/file.go#L10-L20",
// or project-relative "internal/foo.go:42". External web/mail URLs return false.
func parseFilePreviewTarget(raw, projectRoot string) (filePreviewTarget, bool) {
	return parseFilePreviewTargetWithExists(raw, projectRoot, fileExistsOnDisk)
}

func parseFilePreviewTargetWithExists(raw, projectRoot string, existsFn func(string) bool) (filePreviewTarget, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") {
		return filePreviewTarget{}, false
	}

	var candidate string
	var line, endLine, col int

	if len(s) >= 5 && strings.EqualFold(s[:5], "file:") {
		u, err := url.Parse(s)
		if err != nil {
			return filePreviewTarget{}, false
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return filePreviewTarget{}, false
		}
		candidate = u.Path
		if candidate == "" {
			candidate = u.Opaque
			if strings.Contains(candidate, "%") {
				if unescaped, uerr := url.PathUnescape(candidate); uerr == nil && unescaped != "" {
					candidate = unescaped
				}
			}
		}
		if candidate == "" {
			return filePreviewTarget{}, false
		}
		if u.Fragment != "" {
			line, endLine, col = parseLineFragment(u.Fragment)
		}
		if line == 0 && u.RawQuery != "" {
			q := u.Query()
			if l, ok := parsePositiveInt(q.Get("line")); ok {
				line = l
				if el, ok := parsePositiveInt(q.Get("end_line")); ok && el >= line {
					endLine = el
				}
				if c, ok := parsePositiveInt(q.Get("col")); ok {
					col = c
				}
			}
		}
		if line == 0 {
			if stripped, sl, sel, sc, ok := splitPathLineSuffix(candidate); ok {
				if existsFn == nil || !existsFn(candidate) {
					candidate, line, endLine, col = stripped, sl, sel, sc
				}
			}
		}
	} else {
		if hasNonFileURLScheme(s) {
			return filePreviewTarget{}, false
		}
		candidate = s
		if hashIdx := strings.IndexByte(candidate, '#'); hashIdx >= 0 {
			frag := candidate[hashIdx+1:]
			candidate = candidate[:hashIdx]
			if l, el, c := parseLineFragment(frag); l > 0 {
				line, endLine, col = l, el, c
			}
		}
		candidate = unescapePreviewPathCandidate(candidate, projectRoot)
		if line == 0 {
			if stripped, sl, sel, sc, ok := splitPathLineSuffix(candidate); ok {
				if existsFn == nil || !existsFn(expandHomePath(candidate)) {
					candidate, line, endLine, col = stripped, sl, sel, sc
				}
			}
		}
	}

	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return filePreviewTarget{}, false
	}

	resolved, ok := resolvePreviewFSPath(candidate, projectRoot)
	if !ok {
		return filePreviewTarget{}, false
	}

	return filePreviewTarget{
		Path:    resolved,
		Line:    line,
		EndLine: endLine,
		Col:     col,
	}, true
}

func makeFileChangePreviewTarget(ch agentproto.FileChangeMeta, projectRoot string) (filePreviewTarget, bool) {
	rawPath := firstNonEmpty(ch.Path, ch.MovePath)
	tgt, ok := parseFilePreviewTarget(rawPath, projectRoot)
	if !ok {
		return filePreviewTarget{}, false
	}
	if tgt.Line == 0 {
		tgt.Line = firstDiffNewLine(ch.Diff)
	}
	adds, dels := effectiveFileChangeCounts(ch)
	tgt.Diff = ch.Diff
	tgt.DiffKind = strings.TrimSpace(ch.Kind)
	tgt.DiffMovePath = strings.TrimSpace(ch.MovePath)
	tgt.DiffAdditions = adds
	tgt.DiffDeletions = dels
	tgt.PreferDiff = ch.Diff != "" || tgt.DiffKind == "add" || tgt.DiffKind == "delete" || tgt.DiffMovePath != ""
	return tgt, true
}

func resolveInlineCodeFileTarget(code, projectRoot string, existsFn func(string) bool) (filePreviewTarget, bool) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || len(trimmed) > 512 || strings.ContainsAny(trimmed, " \t\r\n\"'`<>|*?()") {
		return filePreviewTarget{}, false
	}
	// Avoid misclassifying URLs, ports, or timestamps like "12:30".
	if hasNonFileURLScheme(trimmed) || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return filePreviewTarget{}, false
	}
	target, ok := parseFilePreviewTargetWithExists(trimmed, projectRoot, existsFn)
	if !ok {
		return filePreviewTarget{}, false
	}
	base := filepath.Base(target.Path)
	if !strings.Contains(trimmed, "/") && !strings.Contains(base, ".") && !isKnownExtensionlessFilename(base) {
		return filePreviewTarget{}, false
	}
	if existsFn != nil && !existsFn(target.Path) {
		return filePreviewTarget{}, false
	}
	return target, true
}

func isKnownExtensionlessFilename(base string) bool {
	switch base {
	case "Makefile", "Dockerfile", "Containerfile", "Jenkinsfile", "Procfile", "LICENSE", "README", "CHANGELOG", "Vagrantfile":
		return true
	}
	return false
}

func hasNonFileURLScheme(s string) bool {
	if idx := strings.Index(s, "://"); idx > 0 {
		scheme := strings.ToLower(s[:idx])
		return scheme != "file"
	}
	lower := strings.ToLower(s)
	for _, prefix := range []string{"mailto:", "tel:", "javascript:", "data:", "about:", "sms:", "ssh:"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func parseLineFragment(frag string) (line, endLine, col int) {
	f := strings.TrimSpace(frag)
	if f == "" {
		return 0, 0, 0
	}
	if dash := strings.IndexByte(f, '-'); dash > 0 {
		left := strings.TrimSpace(f[:dash])
		right := strings.TrimSpace(f[dash+1:])
		if l, c, ok := parseSingleLineToken(left); ok {
			if el, _, ok := parseSingleLineToken(right); ok && el >= l {
				return l, el, c
			}
			return l, 0, c
		}
		return 0, 0, 0
	}
	if l, c, ok := parseSingleLineToken(f); ok {
		return l, 0, c
	}
	return 0, 0, 0
}

func parseSingleLineToken(tok string) (line, col int, ok bool) {
	s := strings.TrimSpace(tok)
	if s == "" {
		return 0, 0, false
	}
	if strings.HasPrefix(s, "L") || strings.HasPrefix(s, "l") {
		s = s[1:]
		if cIdx := strings.IndexAny(s, "Cc:"); cIdx > 0 {
			l, lok := parsePositiveInt(s[:cIdx])
			c, cok := parsePositiveInt(s[cIdx+1:])
			if lok && cok {
				return l, c, true
			}
		}
	}
	if l, lok := parsePositiveInt(s); lok {
		return l, 0, true
	}
	return 0, 0, false
}

// splitPathLineSuffix extracts trailing :line, :line:col, or :start-end.
func splitPathLineSuffix(s string) (path string, line, endLine, col int, ok bool) {
	lastColon := strings.LastIndexByte(s, ':')
	if lastColon <= 0 || lastColon == len(s)-1 {
		return "", 0, 0, 0, false
	}
	tail := s[lastColon+1:]
	head := s[:lastColon]

	// Handle :start-end
	if dash := strings.IndexByte(tail, '-'); dash > 0 {
		a, okA := parsePositiveInt(tail[:dash])
		b, okB := parsePositiveInt(tail[dash+1:])
		if okA && okB && b >= a {
			return head, a, b, 0, true
		}
		return "", 0, 0, 0, false
	}

	lastNum, okLast := parsePositiveInt(tail)
	if !okLast {
		return "", 0, 0, 0, false
	}

	// Handle :line:col
	if prevColon := strings.LastIndexByte(head, ':'); prevColon > 0 {
		if prevNum, okPrev := parsePositiveInt(head[prevColon+1:]); okPrev {
			return head[:prevColon], prevNum, 0, lastNum, true
		}
	}

	return head, lastNum, 0, 0, true
}

func parsePositiveInt(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func unescapePreviewPathCandidate(candidate, projectRoot string) string {
	if !strings.Contains(candidate, "%") {
		return candidate
	}
	rawExists := func(raw string) bool {
		if resolved, ok := resolvePreviewFSPath(raw, projectRoot); ok && fileExistsOnDisk(resolved) {
			return true
		}
		if stripped, _, _, _, ok := splitPathLineSuffix(raw); ok {
			if resolved, ok := resolvePreviewFSPath(stripped, projectRoot); ok && fileExistsOnDisk(resolved) {
				return true
			}
		}
		return false
	}
	if rawExists(candidate) {
		return candidate
	}
	if unescaped, err := url.PathUnescape(candidate); err == nil && unescaped != "" && unescaped != candidate {
		return unescaped
	}
	return candidate
}

func resolvePreviewFSPath(candidate, projectRoot string) (string, bool) {
	p := expandHomePath(filepath.FromSlash(candidate))
	if filepath.IsAbs(p) {
		return filepath.Clean(p), true
	}
	if strings.TrimSpace(projectRoot) == "" {
		return "", false
	}
	root := filepath.Clean(projectRoot)
	joined := filepath.Clean(filepath.Join(root, p))
	rel, err := filepath.Rel(root, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return joined, true
}

func fileExistsOnDisk(path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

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
	ok := fileExistsOnDisk(absPath)
	if a.agent.statCaches.codeLinkStatCache != nil {
		if len(a.agent.statCaches.codeLinkStatCache) >= filePreviewMaxCacheSize {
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
		if len(a.agent.statCaches.remoteCodeLinkStatCache) >= filePreviewMaxCacheSize {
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

// ============================================================================
// Right-Split Preview Routing
// ============================================================================

func (a *app) openFilePreviewFromBlock(sourceBlockID, projectRoot string, target filePreviewTarget) {
	if target.Path == "" {
		return
	}
	a.enterPhoneThreadView()
	if rpID := a.rightPanelOwningSubBlock(sourceBlockID); rpID != "" {
		if a.openFileInRightPanel(rpID, projectRoot, target) {
			return
		}
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return
	}

	var tiled *WindowLayer
	for _, l := range win.Layers {
		if l.Kind == layerKindTiled {
			tiled = l
			break
		}
	}
	if tiled == nil {
		return
	}

	var tiledIDs []string
	collectLeafBlockIDs(tiled.Layout, &tiledIDs)

	var previewBlk *UIBlock
	for _, id := range tiledIDs {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindFilePreview {
			previewBlk = blk
			break
		}
	}

	if previewBlk == nil {
		anchorID := sourceBlockID
		if anchorID == "" || !slices.Contains(tiledIDs, anchorID) {
			if slices.Contains(tiledIDs, win.FocusedBlockID) {
				anchorID = win.FocusedBlockID
			} else if len(tiledIDs) > 0 {
				anchorID = tiledIDs[len(tiledIDs)-1]
			}
		}
		var newID string
		sourceBlk := wl.Blocks[sourceBlockID]
		if sourceBlk != nil && sourceBlk.Kind == blockKindExplorer {
			// An Explorer sits at the right edge and is often narrow. Put
			// the preview between the chat and the Explorer when there is
			// a chat, so neither of them becomes a sliver.
			if ownerChat := a.owningChatBlockInWindow(win, sourceBlk); ownerChat != nil && slices.Contains(tiledIDs, ownerChat.ID) {
				newID = wl.splitBlockWithPercent(ownerChat.ID, "horizontal", blockKindFilePreview, kit.GoldenSplitPct)
			} else if chat := a.primaryChatBlockInWindow(win); chat != nil && slices.Contains(tiledIDs, chat.ID) {
				newID = wl.splitBlockWithPercent(chat.ID, "horizontal", blockKindFilePreview, kit.GoldenSplitPct)
			} else {
				newID = wl.splitBlockSideWithPercent(anchorID, "left", blockKindFilePreview, 28)
			}
		} else {
			newID = wl.splitBlockWithPercent(anchorID, "horizontal", blockKindFilePreview, kit.GoldenSplitPct)
		}
		if newID == "" {
			return
		}
		previewBlk = wl.Blocks[newID]
		a.bindAuxiliaryBlockOwnerFromAnchor(previewBlk, wl.Blocks[anchorID])
	} else {
		win.FocusedBlockID = previewBlk.ID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != previewBlk.ID {
			win.ZoomedBlockID = ""
		}
		if src := wl.Blocks[sourceBlockID]; src != nil {
			a.rebindAuxiliaryBlockOwnerFromAnchor(previewBlk, src)
		}
	}
	if previewBlk == nil {
		return
	}

	if target.ServerID == "" {
		target.ServerID = localServerID
		if src := wl.Blocks[sourceBlockID]; src != nil {
			target.ServerID = a.blockWorkspaceServerID(src)
		} else if chat := a.primaryChatBlockInWindow(win); chat != nil {
			target.ServerID = a.blockWorkspaceServerID(chat)
		}
	}
	fp := a.ensureFilePreviewPane(previewBlk.ID)
	a.openPreviewTargetFromPane(previewBlk.ID, fp, target, projectRoot)
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
}

func (a *app) blockWorkspaceServerID(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if blk.Kind == blockKindExplorer {
		return a.explorerServerID(blk)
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

// ============================================================================
// Preview Pane Model & Loader
// ============================================================================

type fileContentKind uint8

const (
	fileKindEmpty fileContentKind = iota
	fileKindCode
	fileKindMarkdown
	fileKindImage
	fileKindAudio
	fileKindVideo
	fileKindCSV
	fileKindHTML
	fileKindPDF
	fileKindJSONL
	fileKindNotebook
	fileKindPatch
	fileKindSQLite
	fileKindConfig
	fileKindEnv
	fileKindNotFound
	fileKindDirectory
	fileKindBinary
	fileKindError
)

type filePreviewPane struct {
	serverID          string
	path              string
	projectRoot       string
	turnDiffSessionID string
	crumbExpanded     bool
	targetLine        int
	targetEndLine     int
	targetCol         int
	openSourceOnLoad  bool
	pendingJumpSeq    uint64
	appliedJumpSeq    uint64
	loadGen           uint64
	loadCancel        context.CancelFunc
	loading           bool
	kind              fileContentKind
	errText           string
	fileSize          int64
	modTime           time.Time
	truncated         bool
	lineCount         int
	langName          string
	textContent       string
	frontMatter       *markdownFrontMatter
	agentContext      *agentContextPreview
	tokenEstimate     int
	git               previewfs.GitFileInfo
	contextCopiedAt   time.Time
	gitDiffLoading    bool
	gitDiffErr        string
	edState           editor.State
	mdView            fpMarkdownViewState
	mdOptsLight       *markdown.Options
	mdOptsDark        *markdown.Options
	richView          fpStructuredViewState
	mediaView         fpMediaViewState
	softWrap          bool
	copiedAt          time.Time
	diffView          fpDiffViewState
}

func newFilePreviewPane() *filePreviewPane {
	return &filePreviewPane{
		serverID: localServerID,
		softWrap: true,
		edState: editor.State{
			ReadOnly:    true,
			LineNumbers: editor.LineNumbersOn,
			LineHeight:  1.55,
			Font:        ui.Font{Size: 12.5},
		},
	}
}
