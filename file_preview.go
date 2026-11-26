package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/previewfmt"
	"kong/locales"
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

func makeFileChangePreviewTarget(ch agentsvc.FileChangeMeta, projectRoot string) (filePreviewTarget, bool) {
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
	if a.agent.codeLinkStatCache != nil {
		if ok, cached := a.agent.codeLinkStatCache[absPath]; cached {
			return ok
		}
	}
	ok := fileExistsOnDisk(absPath)
	if a.agent.codeLinkStatCache != nil {
		if len(a.agent.codeLinkStatCache) >= filePreviewMaxCacheSize {
			clear(a.agent.codeLinkStatCache)
		}
		a.agent.codeLinkStatCache[absPath] = ok
	}
	return ok
}

func (a *app) cacheAgentCodeLink(pv *agentPaneView, code, url string, ok bool) {
	if pv == nil {
		return
	}
	if pv.codeLinkCache == nil {
		pv.codeLinkCache = make(map[string]agentCodeLinkCacheEntry, 64)
	}
	if len(pv.codeLinkCache) >= 2048 {
		clear(pv.codeLinkCache)
	}
	pv.codeLinkCache[code] = agentCodeLinkCacheEntry{url: url, ok: ok}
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
		if pv == nil || len(pv.codeLinkCache) == 0 {
			continue
		}
		if pv.codeLinkCacheServerID != "" {
			if normalizeServerID(pv.codeLinkCacheServerID) == sid {
				clear(pv.codeLinkCache)
			}
			continue
		}
		if blocks != nil {
			if blk := blocks[blockID]; blk != nil && a.blockWorkspaceServerID(blk) == sid {
				clear(pv.codeLinkCache)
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
	if a.agent.codeLinkStatCache != nil {
		if _, ok := a.agent.codeLinkStatCache[absPath]; ok {
			delete(a.agent.codeLinkStatCache, absPath)
			evicted = true
		}
	}
	if a.agent.remoteCodeLinkStatCache != nil {
		key := qualifyServerEntityID(sid, absPath)
		if _, ok := a.agent.remoteCodeLinkStatCache[key]; ok {
			delete(a.agent.remoteCodeLinkStatCache, key)
			evicted = true
		}
	}
	return evicted
}

// agentCachedFileExistsForServer resolves whether absPath exists as a regular
// file on serverID via GatewayClient fs.stat (falling back to local stat only in
// pure-UI tests constructed with no gateway).
func (a *app) agentCachedFileExistsForServer(serverID, absPath string) (exists bool, pending bool) {
	if a == nil || absPath == "" {
		return false, false
	}
	sid := normalizeServerID(serverID)
	if !a.usesGatewayFS(sid) {
		return a.agentCachedFileExists(absPath), false
	}
	if a.agent.remoteCodeLinkStatCache == nil {
		a.agent.remoteCodeLinkStatCache = make(map[string]*agentRemoteStatEntry)
	}
	cacheKey := qualifyServerEntityID(sid, absPath)
	entry := a.agent.remoteCodeLinkStatCache[cacheKey]
	now := time.Now()
	if entry != nil {
		if entry.loading {
			return entry.exists, true
		}
		if entry.loaded && (entry.nextCheckAt.IsZero() || now.Before(entry.nextCheckAt)) {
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
		if len(a.agent.remoteCodeLinkStatCache) >= filePreviewMaxCacheSize {
			clear(a.agent.remoteCodeLinkStatCache)
		}
		entry = &agentRemoteStatEntry{}
		a.agent.remoteCodeLinkStatCache[cacheKey] = entry
	}
	entry.loading = true
	gen := a.serverGenFor(sid)

	run := func() {
		if a.runtimeReady {
			remoteCodeLinkStatSem <- struct{}{}
			defer func() { <-remoteCodeLinkStatSem }()
		}
		ctx, cancel := context.WithTimeout(context.Background(), remoteCodeLinkStatTimeout)
		var st kongd.FSStatOutput
		_, err := a.callServerNode(ctx, sid, "fs.stat", kongd.FSStatInput{Path: absPath}, &st)
		cancel()

		finish := func() {
			if a.agent.remoteCodeLinkStatCache == nil {
				a.agent.remoteCodeLinkStatCache = make(map[string]*agentRemoteStatEntry)
			}
			cur := a.agent.remoteCodeLinkStatCache[cacheKey]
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
				a.agent.remoteCodeLinkStatCache[cacheKey] = &agentRemoteStatEntry{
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
			a.agent.remoteCodeLinkStatCache[cacheKey] = &agentRemoteStatEntry{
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

		if a.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}

	if a.runtimeReady {
		go run()
		return entry.exists, true
	}
	run()
	if updated := a.agent.remoteCodeLinkStatCache[cacheKey]; updated != nil {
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
				newID = wl.splitBlockWithPercent(ownerChat.ID, "horizontal", blockKindFilePreview, goldenSplitPct)
			} else if chat := a.primaryChatBlockInWindow(win); chat != nil && slices.Contains(tiledIDs, chat.ID) {
				newID = wl.splitBlockWithPercent(chat.ID, "horizontal", blockKindFilePreview, goldenSplitPct)
			} else {
				newID = wl.splitBlockSideWithPercent(anchorID, "left", blockKindFilePreview, 28)
			}
		} else {
			newID = wl.splitBlockWithPercent(anchorID, "horizontal", blockKindFilePreview, goldenSplitPct)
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

	pendingJumpSeq  uint64
	appliedJumpSeq  uint64
	loadGen         uint64
	loadCancel      context.CancelFunc
	loading         bool
	kind            fileContentKind
	errText         string
	fileSize        int64
	modTime         time.Time
	truncated       bool
	lineCount       int
	langName        string
	textContent     string
	frontMatter     *markdownFrontMatter
	agentContext    *agentContextPreview
	tokenEstimate   int
	git             gitFileInfo
	contextCopiedAt time.Time
	gitDiffLoading  bool
	gitDiffErr      string

	edState editor.State

	mdPreviewMode       bool
	mdOptsLight         *markdown.Options
	mdOptsDark          *markdown.Options
	mdOptsLightPlain    *markdown.Options
	mdOptsDarkPlain     *markdown.Options
	mdOptsLightKey      filePreviewMDOptsKey
	mdOptsDarkKey       filePreviewMDOptsKey
	mdOptsLightPlainKey filePreviewMDOptsKey
	mdOptsDarkPlainKey  filePreviewMDOptsKey
	mdOptsServerID      string
	mdOptsPath          string
	mdCodeLinkCache    map[string]filePreviewCodeLinkEntry
	mdCodeLinkRoot     string
	mdCodeLinkProjRoot string
	mdCodeLinkServerID string
	mdCodeLinkRemoteFS bool
	mdCodeLinkLoadGen  uint64
	mdVirtual          mdVirtualDoc
	mdAnchor           string
	mdAnchorVer        uint64
	mdScroll           ui.ScrollState

	csvData          *csvPreviewData
	csvPath          string
	csvPreviewMode   bool
	csvList          ui.ListState
	csvSort          ui.SortOrder
	csvSortApplied   ui.SortOrder
	csvSortAppliedOK bool
	csvSelected      int
	csvSelection     ui.Selection[int]

	htmlPreviewMode       bool
	structuredPreviewMode bool
	structuredPath        string
	jsonlData             *jsonlPreviewData
	jsonlUI               jsonlUIState
	notebookData          *notebookPreviewData
	notebookUI            notebookUIState
	patchData             *patchPreviewData
	patchUI               patchUIState
	sqliteData            *sqlitePreviewData
	sqliteUI              sqliteUIState
	configData            *configPreviewData
	configUI              configUIState
	envData               *envPreviewData
	envUI                 envUIState
	docView               *mygo.WebView
	docErr                string

	videoPlayer    *ui.VideoPlayer
	mobileVideo    mobileVideoPreviewState
	localMediaPath string
	videoPath      string
	videoModTime   time.Time
	videoErr       string
	videoMuted     bool
	videoLoop      bool

	imgSrc      ui.ImageSource
	imgGIF      []byte
	imgW        int
	imgH        int
	imgHash     [32]byte
	hasImgHash  bool
	imgViewport ui.Handle

	softWrap        bool
	copiedAt        time.Time
	entrancePending bool
	entranceAt      time.Time

	diffRaw         string
	diffKind        string
	diffMovePath    string
	diffAdditions   int
	diffDeletions   int
	diffRows        []agentDiffRow
	diffHasHunks    bool
	diffMaxLine     int
	diffCopyText    string
	diffHasPayload  bool
	diffViewMode    bool
	diffScroll      ui.ScrollState
	diffCopiedAt    time.Time
	diffRowH        float32
	diffSpansDark   bool
	diffSpansRows   int
	diffSpansRaw    string
	diffSpansPath   string
	diffSpansCache  [][]ui.Span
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

func (a *app) ensureFilePreviewPane(blockID string) *filePreviewPane {
	if a.filePreviews == nil {
		a.filePreviews = make(map[string]*filePreviewPane)
	}
	fp := a.filePreviews[blockID]
	if fp == nil {
		fp = newFilePreviewPane()
		a.filePreviews[blockID] = fp
	}
	return fp
}

// openPreviewTargetFromPane switches a preview pane to another target and
// keeps the block's path in sync so the pane header title and icon follow the
// content the user is now looking at.
func (a *app) openPreviewTargetFromPane(blockID string, fp *filePreviewPane, target filePreviewTarget, projectRoot string) {
	if fp == nil || target.Path == "" {
		return
	}
	if a.layout != nil {
		if blk := a.layout.Blocks[blockID]; blk != nil {
			if target.ServerID == "" {
				target.ServerID = serverIDForBlock(blk)
			}
			blk.ServerID = target.ServerID
			blk.FilePath = target.Path
			blk.TurnDiffSessionID = target.TurnDiffSessionID
		}
	}
	fp.openTarget(a, target, projectRoot)
}

// initFilePreviewFloat reopens the source pane's target in a floated preview
// block. The path, target line, and diff payload are copied so the floating
// window shows the same file or turn diff that the source pane is showing.
func (a *app) initFilePreviewFloat(nb, src *UIBlock) {
	if nb == nil || src == nil {
		return
	}
	nb.ServerID = serverIDForBlock(src)
	nb.SessionID = src.SessionID
	nb.ProjectID = src.ProjectID
	nb.FilePath = src.FilePath
	srcFP := a.filePreviews[src.ID]
	if srcFP == nil || srcFP.path == "" {
		return
	}
	fp := a.ensureFilePreviewPane(nb.ID)
	fp.softWrap = srcFP.softWrap
	a.openPreviewTargetFromPane(nb.ID, fp, filePreviewTarget{
		Path:              srcFP.path,
		Line:              srcFP.targetLine,
		EndLine:           srcFP.targetEndLine,
		Col:               srcFP.targetCol,
		Diff:              srcFP.diffRaw,
		DiffKind:          srcFP.diffKind,
		DiffMovePath:      srcFP.diffMovePath,
		DiffAdditions:     srcFP.diffAdditions,
		DiffDeletions:     srcFP.diffDeletions,
		PreferDiff:        srcFP.diffHasPayload,
		TurnDiffSessionID: srcFP.turnDiffSessionID,
	}, srcFP.projectRoot)
	if srcFP.diffHasPayload && !srcFP.isShowingDiff() {
		fp.diffViewMode = false
	}
}

func (fp *filePreviewPane) hasDiff() bool {
	return fp.diffHasPayload
}

// displayPath returns the path shown in pane chrome. A turn-diff preview has
// no real file, so its title is localized on every render.
func (fp *filePreviewPane) displayPath(tx locales.Messages) string {
	if fp.turnDiffSessionID != "" {
		return tx.AgentTurnDiffTitle()
	}
	return fp.path
}

func (fp *filePreviewPane) diskHasReadableText() bool {
	switch fp.kind {
	case fileKindCode, fileKindMarkdown, fileKindCSV, fileKindHTML,
		fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return !fp.loading
	}
	return false
}

// supportsPreviewMode reports whether the file has both a rendered view and
// a source view the user can switch between.
func (fp *filePreviewPane) supportsPreviewMode() bool {
	switch fp.kind {
	case fileKindMarkdown, fileKindCSV, fileKindHTML, fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return true
	}
	return false
}

func (fp *filePreviewPane) previewModeActive() bool {
	switch fp.kind {
	case fileKindMarkdown:
		return fp.mdPreviewMode
	case fileKindCSV:
		return fp.csvPreviewMode
	case fileKindHTML:
		return fp.htmlPreviewMode
	case fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return fp.structuredPreviewMode
	}
	return false
}

func (fp *filePreviewPane) setPreviewMode(on bool) {
	switch fp.kind {
	case fileKindMarkdown:
		fp.mdPreviewMode = on
	case fileKindCSV:
		fp.csvPreviewMode = on
	case fileKindHTML:
		fp.htmlPreviewMode = on
	case fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		fp.structuredPreviewMode = on
	}
}

func (fp *filePreviewPane) showingSourceText() bool {
	switch fp.kind {
	case fileKindCode:
		return true
	case fileKindMarkdown, fileKindCSV, fileKindHTML, fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return !fp.previewModeActive()
	}
	return false
}

func (fp *filePreviewPane) isShowingDiff() bool {
	return fp.hasDiff() && (fp.diffViewMode || !fp.diskHasReadableText())
}

func (fp *filePreviewPane) clearDiff() {
	fp.diffRaw = ""
	fp.diffKind = ""
	fp.diffMovePath = ""
	fp.diffAdditions = 0
	fp.diffDeletions = 0
	fp.diffRows = nil
	fp.diffHasHunks = false
	fp.diffMaxLine = 0
	fp.diffCopyText = ""
	fp.diffHasPayload = false
	fp.diffViewMode = false
	fp.diffScroll = ui.ScrollState{}
	fp.diffCopiedAt = time.Time{}
}

func (fp *filePreviewPane) applyTargetDiff(target filePreviewTarget, resetScroll bool) {
	if !target.PreferDiff && target.Diff == "" && target.DiffKind == "" && target.DiffMovePath == "" {
		fp.clearDiff()
		return
	}
	meta := agentsvc.FileChangeMeta{
		Path:      target.Path,
		Kind:      target.DiffKind,
		MovePath:  target.DiffMovePath,
		Additions: target.DiffAdditions,
		Deletions: target.DiffDeletions,
		Diff:      target.Diff,
	}
	rows, hasHunks, adds, dels := parseFileChangeDiffRows(meta)
	maxLn := 0
	copyLines := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.oldLine > maxLn {
			maxLn = r.oldLine
		}
		if r.newLine > maxLn {
			maxLn = r.newLine
		}
		copyLines = append(copyLines, r.raw)
	}
	copyText := strings.Join(copyLines, "\n")
	if copyText == "" {
		copyText = strings.TrimSpace(target.Diff)
	}
	effAdd, effDel := target.DiffAdditions, target.DiffDeletions
	if effAdd == 0 && effDel == 0 {
		effAdd, effDel = adds, dels
	}

	fp.diffRaw = target.Diff
	fp.diffKind = strings.TrimSpace(target.DiffKind)
	fp.diffMovePath = strings.TrimSpace(target.DiffMovePath)
	fp.diffAdditions = effAdd
	fp.diffDeletions = effDel
	fp.diffRows = rows
	fp.diffHasHunks = hasHunks
	fp.diffMaxLine = maxLn
	fp.diffCopyText = copyText
	fp.diffHasPayload = true
	fp.diffViewMode = true
	if resetScroll {
		fp.diffScroll = ui.ScrollState{}
	}
}

func (fp *filePreviewPane) cancelPendingLoad() {
	if fp == nil || fp.loadCancel == nil {
		return
	}
	fp.loadCancel()
	fp.loadCancel = nil
}

func (fp *filePreviewPane) mediaSourcePath() string {
	if fp == nil {
		return ""
	}
	if fp.localMediaPath != "" {
		return fp.localMediaPath
	}
	return fp.path
}

func (fp *filePreviewPane) videoSourcePath() string {
	return fp.mediaSourcePath()
}

func (fp *filePreviewPane) reloadDiskData(a *app) {
	fp.cancelPendingLoad()
	fp.closeVideoPlayer()
	fp.loadGen++
	gen := fp.loadGen
	wantLine := fp.targetLine
	pth := fp.path
	sid := normalizeServerID(fp.serverID)
	loadCtx, loadCancel := context.WithCancel(context.Background())
	fp.loadCancel = loadCancel

	loadOne := func() fileLoadResult {
		if a.hasControlBackendFor(sid) {
			res := a.loadFilePreviewDataRemote(loadCtx, sid, pth, wantLine)
			// Unsent composer attachments picked on this device exist locally before upload.
			if (res.kind == fileKindNotFound || res.kind == fileKindError) && loadCtx.Err() == nil && fileExistsOnDisk(pth) {
				return loadFilePreviewData(pth, wantLine)
			}
			return res
		}
		return loadFilePreviewData(pth, wantLine)
	}

	if !a.runtimeReady {
		res := loadOne()
		loadCancel()
		if fp.loadGen == gen {
			fp.loadCancel = nil
		}
		fp.applyLoadResult(a, res)
		return
	}

	fp.loading = true
	go func(p string, g uint64) {
		res := loadOne()
		mygo.RunOnMain(func() {
			loadCancel()
			if fp.loadGen != g || fp.path != p {
				return
			}
			fp.loadCancel = nil
			fp.applyLoadResult(a, res)
			a.invalidateAllWindows()
		})
	}(pth, gen)
}

// syncTurnDiffPreviewPanes refreshes every open turn-diff preview for a
// session, including floating copies, without resetting scroll or forcing a
// view mode the user did not choose.
func (a *app) syncTurnDiffPreviewPanes(sessionID, diff string) {
	if sessionID == "" {
		return
	}
	changed := false
	for _, fp := range a.filePreviews {
		if fp == nil || fp.turnDiffSessionID != sessionID {
			continue
		}
		if fp.hasDiff() && fp.diffRaw == diff {
			continue
		}
		wasShowingDiff := fp.isShowingDiff()
		fp.applyTargetDiff(filePreviewTarget{
			Path:              fp.path,
			Diff:              diff,
			DiffKind:          "update",
			PreferDiff:        true,
			TurnDiffSessionID: sessionID,
		}, false)
		if !wasShowingDiff {
			fp.diffViewMode = false
		}
		changed = true
	}
	if changed {
		a.invalidateAllWindows()
	}
}

func (a *app) syncFilePreviewAfterFileChange(sessionID string, changes []agentsvc.FileChangeMeta, completed bool) {
	if len(changes) == 0 {
		return
	}
	sessSID, _ := splitServerEntityID(sessionID)
	var sessionRoot string
	if sess, ok := a.agentFindSession(sessionID); ok {
		if proj, ok := a.agentFindProject(sess.ProjectID); ok {
			sessionRoot = proj.RootPath
		}
	}
	evicted := false
	for _, ch := range changes {
		for _, raw := range []string{ch.Path, ch.MovePath} {
			if raw == "" {
				continue
			}
			if tgt, ok := parseFilePreviewTarget(raw, sessionRoot); ok {
				if a.evictCodeLinkStatCache(sessSID, tgt.Path) {
					evicted = true
				}
			}
			for _, fp := range a.filePreviews {
				if fp != nil && normalizeServerID(fp.serverID) == sessSID && fp.projectRoot != "" && fp.projectRoot != sessionRoot {
					if tgt, ok := parseFilePreviewTarget(raw, fp.projectRoot); ok {
						if a.evictCodeLinkStatCache(sessSID, tgt.Path) {
							evicted = true
						}
					}
				}
			}
		}
	}
	if evicted {
		a.invalidateAgentCodeLinkCachesForServer(sessSID)
	}
	for _, fp := range a.filePreviews {
		if fp == nil || fp.path == "" || normalizeServerID(fp.serverID) != sessSID {
			continue
		}
		root := firstNonEmpty(fp.projectRoot, sessionRoot)
		for _, ch := range changes {
			tgt, ok := makeFileChangePreviewTarget(ch, root)
			if !ok || tgt.Path != fp.path {
				continue
			}
			if fp.hasDiff() && (fp.diffRaw != tgt.Diff || fp.diffKind != tgt.DiffKind || fp.diffMovePath != tgt.DiffMovePath) {
				fp.applyTargetDiff(tgt, false)
			}
			if completed || fp.kind == fileKindNotFound || !fp.loading {
				fp.reloadDiskData(a)
			}
			break
		}
	}
	a.syncExplorersAfterFileChange(sessionID, changes, completed)
}

func (fp *filePreviewPane) openTarget(a *app, target filePreviewTarget, projectRoot string) {
	prevShowingDiff := fp.isShowingDiff()
	sid := normalizeServerID(firstNonEmptyString(target.ServerID, fp.serverID))
	sameFile := fp.path == target.Path && normalizeServerID(fp.serverID) == sid
	fp.serverID = sid
	sameDiff := fp.diffRaw == target.Diff && fp.diffKind == target.DiffKind && fp.diffMovePath == target.DiffMovePath
	fp.turnDiffSessionID = target.TurnDiffSessionID
	fp.applyTargetDiff(target, !sameFile || !sameDiff)

	if !a.usesGatewayFS(fp.serverID) {
		samePath := sameFile && !fp.loading && fp.kind != fileKindEmpty && fp.kind != fileKindNotFound && fp.kind != fileKindError
		if samePath {
			if info, err := os.Stat(target.Path); err == nil && info.Size() == fp.fileSize && info.ModTime().Equal(fp.modTime) {
				imageHashMatches := true
				if fp.kind == fileKindImage && fp.hasImgHash && info.Size() <= filePreviewMaxImageSize {
					if data, rErr := os.ReadFile(target.Path); rErr != nil || sha256.Sum256(data) != fp.imgHash {
						imageHashMatches = false
					}
				}
				if imageHashMatches {
					fp.projectRoot = projectRoot
					fp.setTargetRange(target.Line, target.EndLine, target.Col)
					if target.PreferSource {
						fp.setPreviewMode(false)
					}
					if !fp.isShowingDiff() {
						fp.triggerJump()
					}
					if prevShowingDiff != fp.isShowingDiff() {
						fp.entrancePending = true
						fp.entranceAt = time.Time{}
					}
					return
				}
			}
		}
	}

	if !sameFile {
		fp.crumbExpanded = false
	}
	fp.path = target.Path
	fp.projectRoot = projectRoot
	fp.setTargetRange(target.Line, target.EndLine, target.Col)
	fp.openSourceOnLoad = target.PreferSource
	fp.entrancePending = true
	fp.entranceAt = time.Time{}
	fp.reloadDiskData(a)
}

func (fp *filePreviewPane) setTargetRange(line, endLine, col int) {
	fp.targetLine = line
	fp.targetEndLine = endLine
	fp.targetCol = col
}

func (fp *filePreviewPane) triggerJump() {
	fp.pendingJumpSeq++
	if fp.edState.Buffer == nil {
		return
	}
	if fp.targetLine > 0 {
		pos := fp.clampedTargetPos()
		fp.edState.GoTo(pos)
		if fp.edState.ViewportHeight() > 0 {
			fp.edState.Run(editor.ScrollCursorCenter)
			fp.appliedJumpSeq = fp.pendingJumpSeq
		}
	} else {
		fp.edState.Select(0, 0)
		fp.edState.SetScrollY(0)
		fp.appliedJumpSeq = fp.pendingJumpSeq
	}
}

func (fp *filePreviewPane) clampedTargetPos() editor.Pos {
	if fp.edState.Buffer == nil {
		return editor.Pos{}
	}
	total := max(1, fp.edState.Buffer.LineCount())
	line0 := max(0, min(fp.targetLine-1, total-1))
	col0 := max(0, fp.targetCol-1)
	if lineText := fp.edState.Buffer.Line(line0); col0 > len(lineText) {
		col0 = len(lineText)
	}
	return editor.Pos{Line: line0, Col: col0}
}

type fileLoadResult struct {
	kind           fileContentKind
	errText        string
	size           int64
	modTime        time.Time
	localMediaPath string
	truncated      bool
	text           string
	csv            *csvPreviewData
	frontMatter    *markdownFrontMatter
	agentContext   *agentContextPreview
	imgSrc         ui.ImageSource
	imgGIF         []byte
	imgW           int
	imgH           int
	imgHash        [32]byte
	hasImgHash     bool
	tokens         int
	git            gitFileInfo
	jsonl          *jsonlPreviewData
	notebook       *notebookPreviewData
	patch          *patchPreviewData
	sqlite         *sqlitePreviewData
	config         *configPreviewData
	env            *envPreviewData
}

func loadFilePreviewData(path string, targetLine int) fileLoadResult {
	res := loadFilePreviewDataBase(path, targetLine)
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return res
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
		var out kongd.FSReadOutput
		_, rErr := a.callServerNode(ctx, serverID, "fs.read", kongd.FSReadInput{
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
	if a != nil && strings.TrimSpace(a.remoteMediaCacheDir) != "" {
		return filepath.Join(a.remoteMediaCacheDir, "remote-media-cache")
	}
	if a != nil && a.runtimeReady {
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

type cappedMediaWriter struct {
	dst     io.Writer
	written int64
	limit   int64
}

func (w *cappedMediaWriter) Write(p []byte) (int, error) {
	if w.written+int64(len(p)) > w.limit {
		return 0, fmt.Errorf("remote file exceeds %d MiB limit", w.limit>>20)
	}
	n, err := w.dst.Write(p)
	w.written += int64(n)
	return n, err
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
		var out kongd.FSReadOutput
		_, err := a.callServerNode(ctx, serverID, "fs.read", kongd.FSReadInput{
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
		cw := &cappedMediaWriter{dst: &buf, limit: maxBytes}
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

func pruneRemoteMediaCache(cacheDir, keepPath string, maxBytes int64, maxFiles int) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	type cacheItem struct {
		path    string
		size    int64
		modTime time.Time
	}
	var items []cacheItem
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".part") {
			continue
		}
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		full := filepath.Join(cacheDir, name)
		items = append(items, cacheItem{
			path:    full,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		total += info.Size()
	}
	if len(items) <= maxFiles && total <= maxBytes {
		return
	}
	slices.SortFunc(items, func(a, b cacheItem) int {
		if a.modTime.Before(b.modTime) {
			return -1
		}
		if a.modTime.After(b.modTime) {
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	remaining := len(items)
	for _, item := range items {
		if remaining <= maxFiles && total <= maxBytes {
			break
		}
		if item.path == keepPath {
			continue
		}
		if os.Remove(item.path) == nil {
			total -= item.size
			remaining--
		}
	}
}

func (a *app) fetchNodeMediaToCache(ctx context.Context, serverID, remotePath string, size int64, modTime time.Time, maxBytes int64, fallbackExt string) (string, error) {
	if maxBytes <= 0 {
		maxBytes = filePreviewMaxRemoteVideoSize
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
		cw := &cappedMediaWriter{dst: tmpFile, limit: maxBytes}
		_, dlErr = gwCli.DownloadNodeFileStream(dlCtx, a.targetNodeID(serverID), remotePath, cw)
	} else {
		dlErr = kongd.ErrNotConnected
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
	pruneRemoteMediaCache(cacheDir, cachePath, remoteMediaCacheMaxBytes, remoteMediaCacheMaxFiles)
	return cachePath, nil
}

func (a *app) loadFilePreviewDataRemote(parentCtx context.Context, serverID, path string, targetLine int) fileLoadResult {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if !a.hasControlBackendFor(serverID) {
		return fileLoadResult{kind: fileKindError, errText: "host disconnected"}
	}
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()

	var st kongd.FSStatOutput
	_, err := a.callServerNode(ctx, serverID, "fs.stat", kongd.FSStatInput{Path: path}, &st)
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	if !st.Exists {
		return fileLoadResult{kind: fileKindNotFound}
	}
	var modTime time.Time
	if st.ModTime != "" {
		if parsed, pErr := time.Parse(time.RFC3339, st.ModTime); pErr == nil {
			modTime = parsed
		}
	}
	if st.IsDir || st.Kind == "directory" {
		return fileLoadResult{kind: fileKindDirectory, size: st.Size, modTime: modTime}
	}

	attachGit := func(res fileLoadResult) fileLoadResult {
		if !modTime.IsZero() {
			res.git = a.loadGitFileInfoForServer(serverID, path, modTime)
		}
		return res
	}

	if isVideoPreviewExt(path) {
		// On live runtime, stream remote videos directly over our loopback HTTP Range
		// proxy so AVPlayer starts immediately and seeks smoothly on weak links without
		// blocking to download the entire video file first.
		if a.runtimeReady {
			if streamURL := a.remoteMediaStreamURL(serverID, path); streamURL != "" {
				return attachGit(fileLoadResult{
					kind:           fileKindVideo,
					size:           st.Size,
					modTime:        modTime,
					localMediaPath: streamURL,
				})
			}
		}
		if st.Size > filePreviewMaxRemoteVideoSize {
			return attachGit(fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime})
		}
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemoteVideoSize, ".mp4")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}
		}
		return attachGit(fileLoadResult{
			kind:           fileKindVideo,
			size:           st.Size,
			modTime:        modTime,
			localMediaPath: localPath,
		})
	}

	if isAudioPreviewExt(path) {
		if a.canOpenInLocalHostShell(serverID) && fileExistsOnDisk(path) {
			return attachGit(fileLoadResult{
				kind:    fileKindAudio,
				size:    st.Size,
				modTime: modTime,
			})
		}
		if st.Size > filePreviewMaxRemoteAudioSize {
			return attachGit(fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime})
		}
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemoteAudioSize, ".wav")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}
		}
		key := qualifyServerEntityID(normalizeServerID(serverID), path)
		a.agent.remoteAudioMu.Lock()
		if a.agent.remoteAudioCache == nil {
			a.agent.remoteAudioCache = make(map[string]string)
		}
		a.agent.remoteAudioCache[key] = localPath
		a.agent.remoteAudioMu.Unlock()
		return attachGit(fileLoadResult{
			kind:           fileKindAudio,
			size:           st.Size,
			modTime:        modTime,
			localMediaPath: localPath,
		})
	}

	if isPDFPreviewExt(path) || st.Kind == "pdf" {
		if st.Size > filePreviewMaxRemotePDFSize {
			return attachGit(fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime})
		}
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemotePDFSize, ".pdf")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}
		}
		return attachGit(fileLoadResult{
			kind:           fileKindPDF,
			size:           st.Size,
			modTime:        modTime,
			localMediaPath: localPath,
		})
	}

	if previewfmt.IsSQLitePath(path) || st.Kind == "sqlite" {
		if platformDesktop && st.Size <= filePreviewMaxRemoteSQLiteSize {
			localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemoteSQLiteSize, ".sqlite")
			if dlErr != nil {
				return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}
			}
			return attachGit(fileLoadResult{
				kind:           fileKindSQLite,
				size:           st.Size,
				modTime:        modTime,
				localMediaPath: localPath,
				sqlite:         loadSQLitePreview(parentCtx, localPath),
			})
		}
		return attachGit(fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime})
	}

	if isImageFileExt(path) || st.Kind == "image" {
		if st.Size > filePreviewMaxImageSize {
			return attachGit(fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime})
		}
		data, rErr := a.readNodeFileBytesFast(parentCtx, serverID, path, st.Size, filePreviewMaxImageSize)
		if rErr != nil {
			return fileLoadResult{kind: fileKindError, errText: rErr.Error()}
		}
		var src ui.ImageSource
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			src, err = ui.ParseSVG(data)
		} else {
			src, err = ui.DecodeBitmap(data)
		}
		if err != nil || src == nil {
			return attachGit(fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime})
		}
		w, h := ui.ImageSize(src)
		return attachGit(fileLoadResult{
			kind:       fileKindImage,
			size:       st.Size,
			modTime:    modTime,
			imgSrc:     src,
			imgGIF:     imagePreviewGIFData(data),
			imgW:       int(w + 0.5),
			imgH:       int(h + 0.5),
			imgHash:    sha256.Sum256(data),
			hasImgHash: true,
		})
	}

	if previewfmt.IsPlistPath(path) && st.Size <= filePreviewMaxBytes && platformDesktop {
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxBytes, ".plist")
		if dlErr == nil {
			data := loadPlistPreview(localPath)
			text := ""
			if raw, rErr := os.ReadFile(localPath); rErr == nil {
				sample := raw
				if len(sample) > 8192 {
					sample = sample[:8192]
				}
				if bytes.IndexByte(sample, 0) < 0 && utf8.Valid(raw) {
					text = string(raw)
				} else if data != nil {
					text = data.Raw
				}
			}
			res := fileLoadResult{
				kind:           fileKindConfig,
				size:           st.Size,
				modTime:        modTime,
				localMediaPath: localPath,
				text:           text,
				config:         data,
			}
			if res.text != "" {
				res.tokens = estimateTextTokens(res.text)
			}
			return attachGit(res)
		}
	}

	limit := int64(filePreviewMaxBytes)
	if targetLine > 0 && st.Size > limit {
		limit = int64(filePreviewMaxLineBytes)
	}
	raw, totalSize, truncated, rErr := a.readNodeFileBytes(ctx, serverID, path, limit)
	if rErr != nil {
		return fileLoadResult{kind: fileKindError, errText: rErr.Error()}
	}
	if totalSize == 0 {
		totalSize = st.Size
	}
	res := classifyLoadedTextBytesFS(nodePreviewFS{ctx: ctx, gw: a.gateway(), nodeID: a.targetNodeID(serverID)}, path, totalSize, modTime, raw, truncated)
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return attachGit(res)
}

func loadFilePreviewDataBase(path string, targetLine int) fileLoadResult {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fileLoadResult{kind: fileKindNotFound}
		}
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	if info.IsDir() {
		return fileLoadResult{kind: fileKindDirectory, size: info.Size(), modTime: info.ModTime()}
	}

	if isVideoPreviewExt(path) {
		return fileLoadResult{kind: fileKindVideo, size: info.Size(), modTime: info.ModTime()}
	}

	if isAudioPreviewExt(path) {
		return fileLoadResult{kind: fileKindAudio, size: info.Size(), modTime: info.ModTime()}
	}

	if isPDFPreviewExt(path) {
		return fileLoadResult{kind: fileKindPDF, size: info.Size(), modTime: info.ModTime()}
	}

	if isImageFileExt(path) {
		if info.Size() > filePreviewMaxImageSize {
			return fileLoadResult{kind: fileKindBinary, size: info.Size(), modTime: info.ModTime()}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fileLoadResult{kind: fileKindError, errText: err.Error()}
		}
		var src ui.ImageSource
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			src, err = ui.ParseSVG(data)
		} else {
			src, err = ui.DecodeBitmap(data)
		}
		if err != nil || src == nil {
			return fileLoadResult{kind: fileKindBinary, size: info.Size(), modTime: info.ModTime()}
		}
		w, h := ui.ImageSize(src)
		return fileLoadResult{
			kind:       fileKindImage,
			size:       info.Size(),
			modTime:    info.ModTime(),
			imgSrc:     src,
			imgGIF:     imagePreviewGIFData(data),
			imgW:       int(w + 0.5),
			imgH:       int(h + 0.5),
			imgHash:    sha256.Sum256(data),
			hasImgHash: true,
		}
	}

	if previewfmt.IsSQLitePath(path) {
		return fileLoadResult{
			kind:    fileKindSQLite,
			size:    info.Size(),
			modTime: info.ModTime(),
			sqlite:  loadSQLitePreview(context.Background(), path),
		}
	}

	if previewfmt.IsPlistPath(path) {
		data := loadPlistPreview(path)
		text := ""
		if raw, err := os.ReadFile(path); err == nil {
			sample := raw
			if len(sample) > 8192 {
				sample = sample[:8192]
			}
			if bytes.IndexByte(sample, 0) < 0 && utf8.Valid(raw) {
				text = string(raw)
			} else if data != nil {
				text = data.Raw
			}
		}
		return fileLoadResult{
			kind:    fileKindConfig,
			size:    info.Size(),
			modTime: info.ModTime(),
			text:    text,
			config:  data,
		}
	}

	limit := int64(filePreviewMaxBytes)
	if targetLine > 0 && info.Size() > limit {
		limit = int64(filePreviewMaxLineBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	truncated := int64(len(raw)) > limit
	if truncated {
		raw = raw[:limit]
	}

	return classifyLoadedTextBytes(path, info.Size(), info.ModTime(), raw, truncated)
}

func classifyLoadedTextBytes(path string, size int64, modTime time.Time, raw []byte, truncated bool) fileLoadResult {
	return classifyLoadedTextBytesFS(noopPreviewFS{}, path, size, modTime, raw, truncated)
}

func classifyLoadedTextBytesFS(pfs previewFS, path string, size int64, modTime time.Time, raw []byte, truncated bool) fileLoadResult {
	csvFile := isCSVPreviewExt(path)
	sampleLen := min(len(raw), 8192)
	if !csvFile && sampleLen > 0 && slices.Index(raw[:sampleLen], 0) >= 0 {
		return fileLoadResult{kind: fileKindBinary, size: size, modTime: modTime}
	}

	var text string
	if csvFile {
		text = decodeCSVText(raw)
		if strings.ContainsRune(text, '\x00') {
			return fileLoadResult{kind: fileKindBinary, size: size, modTime: modTime}
		}
		if truncated {
			text = string(trimIncompleteUTF8AndLastLine([]byte(text)))
		}
	} else {
		if truncated {
			raw = trimIncompleteUTF8AndLastLine(raw)
		}
		text = string(raw)
	}

	kind := fileKindCode
	var csvData *csvPreviewData
	var frontMatter *markdownFrontMatter
	var agentContext *agentContextPreview
	var jsonlData *jsonlPreviewData
	var notebookData *notebookPreviewData
	var patchData *patchPreviewData
	var configData *configPreviewData
	var envData *envPreviewData
	switch {
	case isMarkdownFileExt(path):
		kind = fileKindMarkdown
		frontMatter = parseMarkdownFrontMatterFS(pfs, path, text)
		agentContext = parseAgentContextPreviewFS(pfs, path, text)
	case csvFile:
		kind = fileKindCSV
		csvData = parseCSVPreview(text, path)
	case isHTMLPreviewExt(path):
		kind = fileKindHTML
	case previewfmt.IsJSONLExt(path):
		kind = fileKindJSONL
		jsonlData = parseJSONLPreview(text)
	case previewfmt.IsNotebookExt(path):
		kind = fileKindNotebook
		notebookData = parseNotebookPreview(text)
	case previewfmt.IsPatchExt(path):
		kind = fileKindPatch
		patchData = parsePatchPreview(text)
	case previewfmt.IsConfigExt(path), previewfmt.IsPlistPath(path):
		kind = fileKindConfig
		configData = parseConfigPreview(text, path)
	case previewfmt.IsEnvPath(path):
		kind = fileKindEnv
		envData = parseEnvPreview(text)
	}
	return fileLoadResult{
		kind:         kind,
		size:         size,
		modTime:      modTime,
		truncated:    truncated,
		text:         text,
		csv:          csvData,
		frontMatter:  frontMatter,
		agentContext: agentContext,
		jsonl:        jsonlData,
		notebook:     notebookData,
		patch:        patchData,
		config:       configData,
		env:          envData,
	}
}

func trimIncompleteUTF8AndLastLine(b []byte) []byte {
	for len(b) > 0 && !utf8.Valid(b[max(0, len(b)-4):]) {
		b = b[:len(b)-1]
	}
	if nl := strings.LastIndexByte(string(b), '\n'); nl > 0 {
		return b[:nl+1]
	}
	return b
}

func (fp *filePreviewPane) applyLoadResult(a *app, res fileLoadResult) {
	prevKind, prevPath := fp.kind, fp.path
	fp.loading = false
	fp.kind = res.kind
	fp.errText = res.errText
	fp.fileSize = res.size
	fp.modTime = res.modTime
	fp.localMediaPath = res.localMediaPath
	fp.truncated = res.truncated
	fp.frontMatter = res.frontMatter
	fp.agentContext = res.agentContext
	fp.jsonlData = res.jsonl
	fp.notebookData = res.notebook
	fp.patchData = res.patch
	fp.sqliteData = res.sqlite
	fp.configData = res.config
	fp.envData = res.env
	fp.tokenEstimate = res.tokens
	fp.git = res.git
	fp.gitDiffLoading = false
	fp.gitDiffErr = ""
	fp.imgSrc = res.imgSrc
	fp.imgGIF = res.imgGIF
	fp.imgW = res.imgW
	fp.imgH = res.imgH
	fp.imgHash = res.imgHash
	fp.hasImgHash = res.hasImgHash
	fp.mdAnchor = ""
	fp.mdAnchorVer = 0
	fp.mdScroll = ui.ScrollState{}
	fp.mdVirtual.reset()
	clear(fp.mdCodeLinkCache)

	newCSV := res.kind == fileKindCSV && (prevKind != fileKindCSV || fp.csvPath != fp.path || fp.csvData == nil)
	if res.kind == fileKindCSV {
		if newCSV {
			fp.csvPath = fp.path
			fp.resetCSVState(res.csv)
			fp.csvPreviewMode = true
		} else {
			fp.csvData = res.csv
			fp.csvSortAppliedOK = false
		}
	} else if fp.csvData != nil {
		fp.csvData = nil
		fp.csvPath = ""
		fp.csvPreviewMode = false
	}

	structuredKind := res.kind == fileKindJSONL || res.kind == fileKindNotebook ||
		res.kind == fileKindPatch || res.kind == fileKindConfig
	if structuredKind {
		if prevKind != res.kind || prevPath != fp.path {
			fp.structuredPath = fp.path
			fp.jsonlUI = jsonlUIState{Expanded: make(map[int]bool)}
			fp.notebookUI = notebookUIState{}
			fp.patchUI = patchUIState{SoftWrap: true}
			fp.configUI = configUIState{Expanded: make(map[string]bool)}
			fp.structuredPreviewMode = true
		}
	} else {
		fp.structuredPreviewMode = false
	}
	if res.kind == fileKindEnv {
		if prevKind != res.kind || prevPath != fp.path {
			fp.envUI = envUIState{Reveal: make(map[int]bool)}
		}
	}

	if res.kind == fileKindHTML {
		if prevKind != fileKindHTML || prevPath != fp.path {
			fp.htmlPreviewMode = true
		}
	} else {
		fp.htmlPreviewMode = false
	}

	a.syncFilePreviewRichMedia(fp)

	if res.kind != fileKindCode && res.kind != fileKindMarkdown && res.kind != fileKindCSV &&
		res.kind != fileKindHTML && res.kind != fileKindJSONL && res.kind != fileKindNotebook &&
		res.kind != fileKindPatch && res.kind != fileKindConfig && res.kind != fileKindEnv {
		fp.textContent = ""
		fp.lineCount = 0
		fp.langName = ""
		fp.edState.Buffer = nil
		fp.pendingJumpSeq = 0
		fp.appliedJumpSeq = 0
		return
	}

	fp.textContent = res.text
	buf := editor.NewBuffer(res.text)
	lang := editor.LanguageForText(filepath.Base(fp.path), res.text)
	buf.SetLanguage(lang)
	if lang != nil {
		fp.langName = lang.Name
	} else {
		fp.langName = ""
	}
	fp.lineCount = buf.LineCount()
	fp.edState.Buffer = buf
	fp.edState.ReadOnly = true
	fp.edState.SoftWrap = fp.softWrap
	fp.edState.LineNumbers = editor.LineNumbersOn
	fp.edState.NoScrollPastEnd = true
	fp.edState.KeepScrollbars = true

	if res.kind == fileKindMarkdown && (prevKind != fileKindMarkdown || prevPath != fp.path) {
		fp.mdPreviewMode = true
	}
	if fp.openSourceOnLoad {
		fp.setPreviewMode(false)
		fp.openSourceOnLoad = false
	}
	fp.triggerJump()
}

// ============================================================================
// File Type Helpers & Aesthetics
// ============================================================================

func isImageFileExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".svg":
		return true
	}
	return false
}

func isMarkdownFileExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

func filePreviewIconForPath(path string) iconRef {
	if path == "" {
		return fileDocIcon
	}
	if strings.EqualFold(filepath.Base(path), "SKILL.md") {
		return skillIcon
	}
	switch {
	case isVideoPreviewExt(path):
		return fileVideoIcon
	case isAudioPreviewExt(path):
		return agentAudioWaveIcon
	case isImageFileExt(path):
		return fileImageIcon
	case isCSVPreviewExt(path):
		return fileTableIcon
	case isHTMLPreviewExt(path):
		return fileHTMLIcon
	case isPDFPreviewExt(path):
		return filePDFIcon
	case previewfmt.IsJSONLExt(path):
		return jsonlIcon
	case previewfmt.IsNotebookExt(path):
		return notebookIcon
	case previewfmt.IsPatchExt(path):
		return patchIcon
	case previewfmt.IsSQLitePath(path):
		return sqliteIcon
	case previewfmt.IsEnvPath(path):
		return envIcon
	case previewfmt.IsConfigExt(path), previewfmt.IsPlistPath(path):
		return configIcon
	case !isMarkdownFileExt(path) && editor.LanguageFor(filepath.Base(path)) != nil:
		return fileCodeIcon
	}
	return fileDocIcon
}

func formatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func relPathWithinBase(baseDir, targetPath string) (string, bool) {
	if baseDir == "" || targetPath == "" {
		return "", false
	}
	relWithin := func(root, target string) (string, bool) {
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	if rel, ok := relWithin(baseDir, targetPath); ok {
		return rel, true
	}
	resolvedBase, errBase := filepath.EvalSymlinks(baseDir)
	resolvedTarget, errTarget := filepath.EvalSymlinks(targetPath)
	if errBase == nil && errTarget == nil {
		return relWithin(resolvedBase, resolvedTarget)
	}
	return "", false
}

// filePreviewCrumbSegments splits the folder of a previewed file into
// breadcrumb labels and the directory each one opens. A file inside the
// project shows project-relative folders; any other path shows home-shortened
// folders with "~" as its first crumb.
func filePreviewCrumbSegments(path, projectRoot string) (labels, dirs []string) {
	if path == "" {
		return nil, nil
	}
	dirAbs := filepath.Clean(filepath.Dir(path))
	if rel, ok := relPathWithinBase(projectRoot, path); ok {
		relDir := filepath.ToSlash(filepath.Dir(rel))
		if relDir == "." || relDir == "/" || relDir == "" {
			return nil, nil
		}
		var parts []string
		for _, part := range strings.Split(relDir, "/") {
			if part != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) == 0 {
			return nil, nil
		}
		// Walk back from the file's folder so labels and targets stay in step
		// even when the project path resolves through a symlink.
		dirs = make([]string, len(parts))
		cur := dirAbs
		for i := len(parts) - 1; i >= 0; i-- {
			dirs[i] = cur
			cur = filepath.Dir(cur)
		}
		return parts, dirs
	}
	display := filepath.ToSlash(displayHomePath(dirAbs))
	if display == "" || display == "." || display == "/" {
		return nil, nil
	}
	rooted := strings.HasPrefix(display, "/")
	cur := ""
	for _, part := range strings.Split(strings.Trim(display, "/"), "/") {
		if part == "" {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		abs := cur
		if rooted {
			abs = "/" + cur
		}
		labels = append(labels, part)
		dirs = append(dirs, filepath.FromSlash(expandHomePath(abs)))
	}
	return labels, dirs
}

func splitDisplayPath(absPath, projectRoot string) (dirPart, basePart string) {
	if absPath == "" {
		return "", ""
	}
	basePart = filepath.Base(absPath)
	display := absPath
	if rel, ok := relPathWithinBase(projectRoot, absPath); ok {
		display = rel
	}
	if display == absPath {
		display = displayHomePath(absPath)
	}
	dir := filepath.ToSlash(filepath.Dir(display))
	if dir == "." || dir == "/" {
		dir = ""
	}
	return dir, basePart
}

func appEditorTheme(t *ui.Theme, p uiPalette) *editor.Theme {
	def := editor.DefaultTheme(t)
	ct := *def
	// Non-zero RGB with alpha 0 keeps editor.Theme.resolve() from filling
	// an opaque Background while paint() skips background fills when A == 0,
	// letting reference glass & Classic active/inactive pane surfaces show through.
	ct.Background = ui.Color{R: 1, G: 1, B: 1, A: 0}
	ct.Text = p.Text
	ct.LineNumber = p.Tertiary
	ct.ActiveLineNumber = p.Text
	ct.ActiveLine = p.Text.Alpha(0.035)
	ct.Selection = p.Selection.Alpha(0.28)
	ct.InactiveSelection = p.Selection.Alpha(0.14)
	ct.Cursor = p.Accent
	ct.IndentGuide = p.Border.Alpha(0.65)
	ct.ActiveIndentGuide = p.Muted.Alpha(0.55)
	ct.WrapGuide = p.BorderStrong.Alpha(0.5)
	ct.Match = p.Warning.Alpha(0.28)
	ct.CurrentMatch = p.Accent.Alpha(0.36)
	ct.Error = p.Danger
	ct.Warning = p.Warning
	ct.Info = p.Info
	return &ct
}

// ============================================================================
// Renderer
// ============================================================================

func (a *app) renderFilePreviewBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, paneW float32) {
	tx := a.tx(c)
	services := c.Services()
	fp := a.ensureFilePreviewPane(blk.ID)
	if sid := serverIDForBlock(blk); sid != localServerID && fp.serverID == localServerID {
		fp.serverID = sid
	}
	canOpenShell := a.canOpenInLocalHostShell(fp.serverID)

	root := ui.Column(c.Key("file-preview-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)

	var motionOpacity float32 = 1
	if fp.entrancePending {
		fp.entrancePending = false
		if a.agentMotionDisabled(c) {
			fp.entranceAt = time.Time{}
		} else {
			fp.entranceAt = c.Now()
		}
	}
	if a.agentMotionDisabled(c) || !a.isDesktopPlatform() {
		fp.entranceAt = time.Time{}
	} else if !fp.entranceAt.IsZero() {
		elapsed := c.Now().Sub(fp.entranceAt)
		const entranceDur = 140 * time.Millisecond
		if elapsed < entranceDur {
			prog := float32(elapsed) / float32(entranceDur)
			if prog < 0 {
				prog = 0
			}
			inv := 1 - prog
			eased := 1 - inv*inv*inv
			motionOpacity = 0.88 + 0.12*eased
			c.After(16 * time.Millisecond)
		} else {
			fp.entranceAt = time.Time{}
		}
	}

	root.Children(func() {
		if fadeContent {
			defer a.renderInactivePaneFadeScrim(c, t, p)
		}
		if fp.path == "" {
			a.renderFilePreviewEmptyCard(c, p, tx, folderIcon, tx.FilePreviewPaneTitle(), "", nil)
			return
		}

		// Inspector Subheader Chrome
		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
		a.renderFilePreviewInspectorBar(c, p, m, tx, services, blk.ID, fp, paneW)
		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))

		showTruncated := !fp.isShowingDiff() && fp.truncated &&
			(fp.kind == fileKindCode || fp.kind == fileKindMarkdown ||
				fp.kind == fileKindJSONL || fp.kind == fileKindNotebook ||
				fp.kind == fileKindPatch || fp.kind == fileKindConfig || fp.kind == fileKindEnv ||
				(fp.kind == fileKindCSV && fp.csvPreviewMode) ||
				(fp.kind == fileKindHTML && !fp.htmlPreviewMode))
		notice := ""
		if !fp.isShowingDiff() && fp.kind == fileKindCSV && fp.csvPreviewMode && fp.csvData != nil && fp.csvData.TruncatedRows {
			notice = tx.FilePreviewCSVRowsLimit(filePreviewCSVMaxRows)
		} else if !fp.isShowingDiff() && fp.kind == fileKindCSV && fp.csvPreviewMode && fp.csvData != nil && fp.csvData.TruncatedColumns {
			notice = tx.FilePreviewCSVColumnsLimit(filePreviewCSVMaxCols)
		} else if showTruncated {
			notice = tx.FilePreviewLargeFileNotice("2 MB")
		}
		if notice != "" {
			ui.Row(c.Key("fp-trunc-"+blk.ID)).Height(26).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
				Background(p.WarningContainer).Children(func() {
				statusErrorIcon.standardView(c, p.WarningOnContainer)
				ui.Text(c, notice).FontSize(11).TextColor(p.WarningOnContainer).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				if canOpenShell {
					openBtn := ui.ButtonBase(c.Key("fp-trunc-open-"+blk.ID)).Size(20, 20).Radius(5).
						Center().Label(tx.FilePreviewOpenExternal()).Tooltip(tx.FilePreviewOpenExternal())
					if openBtn.Pressed() {
						openBtn.Background(p.WarningOnContainer.Alpha(0.16))
					} else if openBtn.Hovered() {
						openBtn.Background(p.WarningOnContainer.Alpha(0.10))
					}
					openBtn.Children(func() {
						externalOpenIcon.standardView(c, p.WarningOnContainer)
					})
					openBtn.OnClick(func() {
						if a.runtimeReady {
							go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
						}
					})
				}
			})
			ui.Box(c).Height(0.5).Shrink(0).Background(p.Border)
		}

		bodyWrap := ui.Column(c.Key("fp-body-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
		if motionOpacity < 0.999 {
			// Pure opacity reveal avoids fractional Y Translate forcing every glyph
			// and diff line through CPU raster.(*renderer).transformed.
			bodyWrap.Opacity(motionOpacity)
		}

		bodyWrap.Children(func() {
			switch {
			case fp.isShowingDiff():
				a.renderFilePreviewDiffView(c, t, p, tx, services, blk.ID, fp)

			case fp.loading:
				ui.Column(c.Key("fp-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
					statusWorkingIcon.standardView(c, p.Accent)
					ui.Text(c, tx.FilePreviewLoading()).FontSize(m.SmallFont).TextColor(p.Muted)
				})

			case fp.kind == fileKindNotFound:
				a.renderFilePreviewEmptyCard(c, p, tx, fileDocIcon, tx.FilePreviewNotFoundTitle(), displayHomePath(fp.path)+"\n\n"+tx.FilePreviewNotFoundBody(), nil)

			case fp.kind == fileKindDirectory:
				var dirActions func()
				if canOpenShell {
					dirActions = func() {
						a.renderPreviewShellButton(c, p, "fp-reveal-dir-"+blk.ID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
							if a.runtimeReady {
								go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
							}
						})
					}
				}
				a.renderFilePreviewEmptyCard(c, p, tx, folderIcon, tx.FilePreviewDirectoryTitle(), displayHomePath(fp.path)+"\n\n"+tx.FilePreviewDirectoryBody(), dirActions)

			case fp.kind == fileKindBinary:
				desc := fmt.Sprintf("%s (%s)\n\n%s", displayHomePath(fp.path), formatByteSize(fp.fileSize), tx.FilePreviewBinaryBody())
				var binActions func()
				if canOpenShell {
					binActions = func() {
						a.renderPreviewShellButton(c, p, "fp-open-bin-"+blk.ID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
							if a.runtimeReady {
								go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
							}
						})
						a.renderPreviewShellButton(c, p, "fp-reveal-bin-"+blk.ID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
							if a.runtimeReady {
								go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
							}
						})
					}
				}
				a.renderFilePreviewEmptyCard(c, p, tx, fileDocIcon, tx.FilePreviewBinaryTitle(), desc, binActions)

			case fp.kind == fileKindError:
				a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, tx.FilePreviewPaneTitle(), displayHomePath(fp.path)+"\n\n"+displayHomeText(fp.errText), nil)

			case fp.kind == fileKindImage:
				viewW := fp.imgViewport.Bounds(c).W
				viewH := fp.imgViewport.Bounds(c).H
				if viewW <= 0 {
					viewW = max(float32(120), paneW)
				}
				if viewH <= 0 {
					if blk.lastBounds.H > 0 {
						viewH = max(float32(160), blk.lastBounds.H-80)
					} else if _, winH := c.Size(); winH > 0 {
						viewH = max(float32(160), winH-160)
					}
				}
				imgW, imgH := float32(fp.imgW), float32(fp.imgH)
				if imgW <= 0 || imgH <= 0 {
					imgW, imgH = ui.ImageSize(fp.imgSrc)
				}
				if imgW <= 0 || imgH <= 0 {
					imgW, imgH = 320, 240
				}
				maxW := max(float32(80), min(viewW-76, 640))
				maxH := max(float32(60), min(viewH-76, 460))
				scale := min(maxW/imgW, maxH/imgH)
				if scale > 1 {
					scale = 1
				}
				drawW := max(float32(1), float32(math.Round(float64(imgW*scale))))
				drawH := max(float32(1), float32(math.Round(float64(imgH*scale))))
				ui.Column(c.Key("fp-img-wrap-" + blk.ID)).Fill().Padding(24).Center().
					Bind(&fp.imgViewport).Children(func() {
					card := ui.Box(c.Key("fp-img-card-"+blk.ID)).Padding(14).Radius(10).
						Background(p.SurfaceSubtle).Border(0.5, p.Border)
					card.Children(func() {
						src := fp.imgSrc
						if src == nil {
							return
						}
						name := filepath.Base(fp.path)
						width, height, size := fp.imgW, fp.imgH, fp.fileSize
						gifData := fp.imgGIF
						btn := ui.ButtonBase(c.Key("fp-img-open-"+blk.ID)).Size(drawW, drawH).
							Label(name).Cursor(ui.CursorZoomIn)
						btn.Children(func() {
							ui.Image(c, src).Fill().Radius(6)
						})
						btn.OnClick(func() {
							a.openImagePreview(name, src, width, height, size, gifData)
						})
					})
				})

			case fp.kind == fileKindAudio:
				a.renderFilePreviewAudioView(c, p, tx, blk.ID, fp)

			case fp.kind == fileKindVideo:
				a.renderFilePreviewVideoView(c, t, p, tx, blk.ID, fp)

			case fp.kind == fileKindCSV && fp.csvPreviewMode:
				a.renderFilePreviewCSVView(c, t, p, tx, services, blk.ID, fp, paneW)

			case fp.kind == fileKindHTML && fp.htmlPreviewMode:
				a.renderFilePreviewDocView(c, t, p, tx, blk.ID, fp)

			case fp.kind == fileKindPDF:
				a.renderFilePreviewDocView(c, t, p, tx, blk.ID, fp)

			case fp.kind == fileKindJSONL && fp.structuredPreviewMode:
				a.renderJSONLPreviewView(c, p, tx, blk.ID, fp.jsonlData, &fp.jsonlUI)

			case fp.kind == fileKindNotebook && fp.structuredPreviewMode:
				a.renderNotebookPreviewView(c, t, p, tx, blk.ID, fp.serverID, fp.path, fp.notebookData, &fp.notebookUI)

			case fp.kind == fileKindPatch && fp.structuredPreviewMode:
				a.renderPatchPreviewView(c, t, p, tx, blk.ID, fp.patchData, &fp.patchUI)

			case fp.kind == fileKindConfig && fp.structuredPreviewMode:
				a.renderConfigPreviewView(c, p, tx, blk.ID, fp.path, fp.configData, &fp.configUI)

			case fp.kind == fileKindEnv:
				a.renderEnvPreviewView(c, p, tx, blk.ID, fp.envData, &fp.envUI, fp.git.Tracked)

			case fp.kind == fileKindSQLite:
				a.renderSQLitePreviewView(c, t, p, tx, blk.ID, fp.path, fp.sqliteData, &fp.sqliteUI)

			case fp.kind == fileKindMarkdown && fp.mdPreviewMode:
				a.renderFilePreviewMarkdownBody(c, t, p, tx, blk.ID, fp, paneW)

			case fp.edState.Buffer != nil:
				a.renderFilePreviewCodeView(c, t, p, tx, services, blk.ID, fp)
			}
			if a.rightPanelOwningSubBlock(blk.ID) == "" {
				viewKey := fmt.Sprintf("%s|%v|%v", fp.path, fp.isShowingDiff(), fp.mdPreviewMode)
				a.renderPanelSelectionOverlay(c, t, p, a.agentChatTones(t, p), tx, blk, nil, bodyWrap, viewKey)
			}
		})

		if fp.isShowingDiff() || fp.kind == fileKindCode || fp.kind == fileKindMarkdown ||
			fp.kind == fileKindImage || fp.kind == fileKindAudio || fp.kind == fileKindVideo ||
			fp.kind == fileKindCSV || fp.kind == fileKindHTML || fp.kind == fileKindPDF ||
			fp.kind == fileKindJSONL || fp.kind == fileKindNotebook || fp.kind == fileKindPatch ||
			fp.kind == fileKindSQLite || fp.kind == fileKindConfig || fp.kind == fileKindEnv {
			ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
			a.renderFilePreviewStatusFooter(c, p, tx, blk.ID, fp)
		}
	})
}

type filePreviewSegItem struct {
	key     string
	label   string
	active  bool
	onClick func()
}

func renderFilePreviewModeSeg(c *ui.Context, p uiPalette, segKey string, items []filePreviewSegItem) {
	if len(items) == 0 {
		return
	}
	seg := ui.Row(c.Key(segKey)).Height(22).Shrink(0).Padding(2).Radius(6).Gap(2).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)
	seg.Children(func() {
		for _, item := range items {
			it := item
			sb := ui.ButtonBase(c.Key(it.key)).Height(18).Padding(0, 8).Radius(4.5).Center().Label(it.label)
			fg := p.Muted
			if it.active {
				sb.Background(p.SurfaceRaised).Border(0.5, p.Border)
				fg = p.Text
			} else if sb.Hovered() {
				sb.Background(p.Hover)
			}
			sb.Children(func() {
				txt := ui.Text(c, it.label).FontSize(11).TextColor(fg).SingleLine()
				if it.active {
					txt.FontWeight(500)
				}
			})
			sb.OnClick(it.onClick)
		}
	})
}

func renderFilePreviewWrapButton(c *ui.Context, p uiPalette, blockID string, tx locales.Messages, fp *filePreviewPane) {
	sz := workspaceControlSize(c, 24)
	r := float32(6)
	if usesTouchControls(c) {
		sz = max(sz, 38)
		r = 8
	}
	wrapBtn := ui.ButtonBase(c.Key("fp-wrap-"+blockID)).Size(sz, sz).Radius(r).Center().
		Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
	wrapTone := p.Muted
	if fp.softWrap {
		wrapBtn.Background(p.AccentContainer)
		wrapTone = p.AccentOnContainer
	} else if wrapBtn.Pressed() {
		wrapBtn.Background(p.Pressed)
	} else if touchHover(c, wrapBtn) {
		wrapBtn.Background(p.Hover)
	}
	applyTouchPressScale(c, wrapBtn, 0.92, c.Preferences().ReduceMotion)
	wrapBtn.Children(func() { wrapLinesIcon.actionView(c, wrapTone) })
	wrapBtn.OnClick(func() {
		playTouchHapticSelection(c)
		fp.softWrap = !fp.softWrap
		fp.edState.SoftWrap = fp.softWrap
	})
}

func renderFilePreviewTimedCopy(c *ui.Context, p uiPalette, now time.Time, copiedAt *time.Time, key string, icon iconRef, copyLabel, copiedLabel string, onCopy func()) {
	rem := 1500*time.Millisecond - now.Sub(*copiedAt)
	copied := !copiedAt.IsZero() && rem > 0
	if copied {
		c.After(rem)
	}
	label := copyLabel
	tone := p.Muted
	if copied {
		label = copiedLabel
		icon = copiedIcon
		tone = p.Success
	}
	leafAction(c, p, tone, key, icon, label, func() {
		onCopy()
		*copiedAt = now
	})
}

func (a *app) renderFilePreviewInspectorBar(c *ui.Context, p uiPalette, m UIMetrics, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane, paneW float32) {
	displayPath := fp.displayPath(tx)
	_, basePart := splitDisplayPath(displayPath, fp.projectRoot)
	hasDiff := fp.hasDiff()
	showingDiff := fp.isShowingDiff()
	onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty

	bar := ui.Row(c.Key("fp-inspector-"+blockID)).MinHeight(a.touchControlSize(c, 34)).Shrink(0).Padding(5, 10, 5, 14).
		GapX(8).GapY(3).AlignItems(ui.Center)
	// A narrow touch pane leaves no room for folder crumbs; keep the file name
	// and full-path tooltip instead of squeezing the crumbs to slivers.
	barW := bar.Bounds().W
	if barW <= 0 && paneW > 0 {
		barW = paneW
	}
	compactBar := a.useTouchUI(c) && barW > 0 && barW < 520
	if !compactBar {
		bar.Wrap().AlignContent(ui.Center)
	}
	bar.Children(func() {
		// Breadcrumb path + basename (+ diff badge & counts when attached)
		if hasDiff {
			switch fp.diffKind {
			case "add":
				agentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				agentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			default:
				if fp.diffMovePath != "" {
					agentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
				}
			}
		}
		if !compactBar && (barW <= 0 || barW >= 430) {
			crumbRow := ui.Row(c.Key("fp-crumb-" + blockID)).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Tooltip(displayHomePath(displayPath))
			crumbRow.Children(func() {
				if labels, dirs := filePreviewCrumbSegments(displayPath, fp.projectRoot); len(labels) > 0 {
					start := 0
					if len(labels) > 3 && !fp.crumbExpanded {
						start = len(labels) - 2
						expand := ui.ButtonBase(c.Key("fp-crumb-expand-"+blockID)).Height(20).Padding(0, 3).Radius(4).
							Center().Shrink(0).Label(tx.FilePreviewCrumbExpand()).Tooltip(displayHomePath(displayPath))
						if expand.Hovered() {
							expand.Background(p.Hover)
						}
						expand.Children(func() {
							ui.Text(c, "…").FontSize(11.5).TextColor(p.Muted).SingleLine()
						})
						expand.OnClick(func() {
							fp.crumbExpanded = true
							c.Services().Invalidate()
						})
						ui.Text(c, "›").FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
					}
					for i := start; i < len(labels); i++ {
						label, dir := labels[i], dirs[i]
						seg := ui.ButtonBase(c.Key("fp-crumb-seg-"+blockID+"-"+strconv.Itoa(i))).Height(20).Padding(0, 3).
							Radius(4).Shrink(1).MinWidth(0).Label(label).Tooltip(displayHomePath(dir))
						if seg.Hovered() {
							seg.Background(p.Hover)
						}
						seg.Children(func() {
							ui.Text(c, label).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
						})
						seg.OnClick(func() {
							a.openExplorerInWorkspaceForServer(blockID, dir, fp.serverID)
						})
						ui.Text(c, "›").FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
					}
				}
			})
		}
		hideDupName := compactBar && (a.phoneWorkspace || a.rightPanelOwningSubBlock(blockID) != "")
		if !hideDupName {
			ui.Text(c, basePart).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().
				Ellipsis("…").MaxWidthPercent(100).MinWidth(0).Shrink(1).Tooltip(displayHomePath(displayPath))
		}
		if hasDiff {
			monoFont := a.monoFontFamily()
			badgeFont := a.scaledCardMonoFont(10.5)
			if fp.diffAdditions > 0 {
				ui.Text(c, "+"+strconv.Itoa(fp.diffAdditions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if fp.diffDeletions > 0 {
				ui.Text(c, "-"+strconv.Itoa(fp.diffDeletions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		}
		ui.Box(c).Grow(1).MinWidth(0)

		// Target line jump pill
		if fp.targetLine > 0 && !showingDiff {
			chipText := "L" + strconv.Itoa(fp.targetLine)
			jumpTip := tx.FilePreviewJumpTarget(strconv.Itoa(fp.targetLine))
			if fp.targetEndLine > fp.targetLine {
				chipText = fmt.Sprintf("L%d–%d", fp.targetLine, fp.targetEndLine)
				jumpTip = tx.FilePreviewJumpRange(strconv.Itoa(fp.targetLine), strconv.Itoa(fp.targetEndLine))
			}
			pill := ui.ButtonBase(c.Key("fp-jump-"+blockID)).Height(a.touchControlSize(c, 22)).Shrink(0).Padding(0, 8).Radius(11).
				Gap(4).AlignItems(ui.Center).Border(0.5, p.Accent.Alpha(0.28)).
				Label(jumpTip).Tooltip(jumpTip)
			stylePillControl(c, pill, p.Accent, false, a.pillMotionDisabled(c), false)
			pill.Children(func() {
				targetLineIcon.standardView(c, p.AccentOnContainer)
				ui.Text(c, chipText).FontSize(11).FontWeight(600).TextColor(p.AccentOnContainer).FontFeatures("tnum").SingleLine()
			})
			pill.OnClick(func() {
				fp.diffViewMode = false
				if fp.supportsPreviewMode() {
					fp.setPreviewMode(false)
				}
				fp.triggerJump()
			})
		}

		// Diff / Rendered / Source segmented pill
		var segItems []filePreviewSegItem
		segKey := "fp-md-seg-" + blockID
		if hasDiff && fp.diskHasReadableText() {
			segKey = "fp-mode-seg-" + blockID
			segItems = append(segItems, filePreviewSegItem{
				key:     "fp-diff-mode-" + blockID,
				label:   tx.FilePreviewModeDiff(),
				active:  fp.diffViewMode,
				onClick: func() { fp.diffViewMode = true },
			})
			if fp.supportsPreviewMode() {
				segItems = append(segItems,
					filePreviewSegItem{
						key:    "fp-render-mode-" + blockID,
						label:  tx.FilePreviewModeRendered(),
						active: !fp.diffViewMode && fp.previewModeActive(),
						onClick: func() {
							fp.diffViewMode = false
							fp.setPreviewMode(true)
						},
					},
					filePreviewSegItem{
						key:    "fp-source-mode-" + blockID,
						label:  tx.FilePreviewModeSource(),
						active: !fp.diffViewMode && !fp.previewModeActive(),
						onClick: func() {
							fp.diffViewMode = false
							fp.setPreviewMode(false)
							if fp.targetLine > 0 {
								fp.triggerJump()
							}
						},
					},
				)
			} else {
				segItems = append(segItems, filePreviewSegItem{
					key:    "fp-diff-source-" + blockID,
					label:  tx.FilePreviewModeSource(),
					active: !fp.diffViewMode,
					onClick: func() {
						fp.diffViewMode = false
						if fp.targetLine > 0 {
							fp.triggerJump()
						}
					},
				})
			}
		} else if !hasDiff && fp.supportsPreviewMode() {
			segItems = []filePreviewSegItem{
				{
					key:     "fp-render-mode-" + blockID,
					label:   tx.FilePreviewModeRendered(),
					active:  fp.previewModeActive(),
					onClick: func() { fp.setPreviewMode(true) },
				},
				{
					key:    "fp-source-mode-" + blockID,
					label:  tx.FilePreviewModeSource(),
					active: !fp.previewModeActive(),
					onClick: func() {
						fp.setPreviewMode(false)
						if fp.targetLine > 0 {
							fp.triggerJump()
						}
					},
				},
			}
		}
		renderFilePreviewModeSeg(c, p, segKey, segItems)

		// Action icons (collapse secondary actions into a more menu on narrow bars)
		actions := ui.Row(c.Key("fp-actions-" + blockID)).Shrink(0).MinWidth(0).MaxWidthPercent(100).
			Gap(2).Wrap().AlignItems(ui.Center)
		actions.Children(func() {
			now := c.Now()
			if fp.git.dirty() {
				gitLabel := tx.FilePreviewGitModified()
				gitTone := p.Warning
				gitLetter := "M"
				switch fp.git.Status {
				case "A":
					gitLabel, gitTone, gitLetter = tx.FilePreviewGitAdded(), p.Success, "A"
				case "U":
					gitLabel, gitTone, gitLetter = tx.FilePreviewGitUntracked(), p.Info, "U"
				case "D":
					gitTone, gitLetter = p.Danger, "D"
				case "R":
					gitTone, gitLetter = p.Info, "R"
				}
				tip := gitLabel
				if fp.git.CommitHash != "" && !fp.git.CommitTime.IsZero() {
					age := formatSidebarRelativeAge(tx, c.Now(), fp.git.CommitTime.UnixMilli())
					tip += " · " + tx.FilePreviewGitLastCommit(fp.git.CommitHash, age)
				}
				if fp.gitDiffLoading {
					tip += " · …"
				} else if fp.gitDiffErr != "" {
					tip += " · " + displayHomeText(fp.gitDiffErr)
				}
				gitBtn := ui.ButtonBase(c.Key("fp-git-"+blockID)).Height(a.touchControlSize(c, 20)).Shrink(0).Padding(0, 8).Radius(7).
					Gap(4).AlignItems(ui.Center).Label(tip).Tooltip(tip)
				if gitBtn.Pressed() {
					gitBtn.Background(gitTone.Alpha(0.20))
				} else if touchHover(c, gitBtn) {
					gitBtn.Background(gitTone.Alpha(0.12))
				}
				applyTouchPressScale(c, gitBtn, 0.94, a.agentMotionDisabled(c))
				gitBtn.Children(func() {
					gitIcon.standardView(c, gitTone)
					ui.Text(c, gitLetter).FontSize(10.5).FontWeight(600).TextColor(gitTone).SingleLine()
				})
				gitBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.openFilePreviewGitDiff(fp)
				})
			}

			type fpMenuItem struct {
				label string
				run   func()
			}
			var overflowItems []fpMenuItem
			if showingDiff {
				if !compactBar || barW >= 360 {
					renderFilePreviewWrapButton(c, p, blockID, tx, fp)
				} else {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.FilePreviewToggleWrap(),
						run: func() {
							fp.softWrap = !fp.softWrap
							fp.edState.SoftWrap = fp.softWrap
						},
					})
				}
				if fp.diffCopyText != "" {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.AgentCopyDiff(),
						run: func() {
							services.WriteClipboard(fp.diffCopyText)
							fp.diffCopiedAt = now
						},
					})
				}
				if fp.turnDiffSessionID == "" {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.AgentCopyPath(),
						run: func() {
							services.WriteClipboard(fp.path)
							fp.copiedAt = now
						},
					})
				}
				if filePreviewCanCopyContext(fp) {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.FilePreviewCopyAsContext(),
						run:   func() { a.filePreviewCopyContext(c, services, fp) },
					})
				}
				if onDisk && a.canOpenInLocalHostShell(fp.serverID) {
					overflowItems = append(overflowItems,
						fpMenuItem{
							label: tx.FilePreviewRevealInFinder(),
							run: func() {
								if a.runtimeReady {
									go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
								}
							},
						},
						fpMenuItem{
							label: tx.FilePreviewOpenExternal(),
							run: func() {
								if a.runtimeReady {
									go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
								}
							},
						},
					)
				}
				if compactBar {
					moreSz := a.touchControlSize(c, 24)
					moreBtn := ui.ButtonBase(c.Key("fp-actions-more-"+blockID)).
						Size(moreSz, moreSz).
						Radius(8).Center().Shrink(0).Label(tx.FilePreviewMoreActions()).Tooltip(tx.FilePreviewMoreActions())
					if moreBtn.Pressed() {
						moreBtn.Background(p.Pressed)
					} else if touchHover(c, moreBtn) {
						moreBtn.Background(p.Hover)
					}
					applyTouchPressScale(c, moreBtn, 0.92, a.agentMotionDisabled(c))
					moreBtn.Children(func() { (iconRef{symbol: "ellipsis"}).standardView(c, p.Muted) })
					if isPhoneWorkspace(c) {
						sheetOpen := ui.Local(c.Root(), "fp-more-sheet-"+blockID, func() bool { return false })
						moreBtn.OnClick(func() {
							a.touchHapticSelection(c)
							*sheetOpen = !*sheetOpen
						})
						surf := a.agentSurfaces(c.Theme(), p)
						phonePopoverOrSheet(c, "fp-more-actions-"+blockID, moreBtn, sheetOpen, tx.FilePreviewMoreActions(), surf.PopoverBg, surf.PopoverBorder, nil, func(_ ui.Element, _ bool) {
							ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(5).Children(func() {
								for idx, item := range overflowItems {
									item := item
									row := ui.ButtonBase(c.Key("fp-more-row-"+blockID+"-"+strconv.Itoa(idx))).
										FillWidth().MinHeight(46).Padding(8, 14).Radius(11).
										Background(p.SurfaceSubtle).Border(0.5, p.Border).
										AlignItems(ui.Center).Justify(ui.Start).Label(item.label)
									if row.Pressed() {
										row.Background(p.Pressed)
									}
									applyTouchPressScale(c, row, 0.98, a.agentMotionDisabled(c))
									row.Children(func() {
										ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
									})
									row.OnClick(func() {
										a.touchHapticSelection(c)
										*sheetOpen = false
										item.run()
									})
								}
							})
						})
					} else {
						moreBtn.Menu(func(menu *ui.Menu) {
							for _, item := range overflowItems {
								if menu.Item(item.label).Chosen() {
									item.run()
								}
							}
						})
					}
					return
				}
				if fp.diffCopyText != "" {
					renderFilePreviewTimedCopy(c, p, now, &fp.diffCopiedAt, "fp-copy-diff-"+blockID, copyIcon,
						tx.AgentCopyDiff(), tx.AgentCopiedMessage(), func() {
							services.WriteClipboard(fp.diffCopyText)
						})
				}
				if fp.turnDiffSessionID == "" {
					renderFilePreviewTimedCopy(c, p, now, &fp.copiedAt, "fp-copy-"+blockID, copyIcon,
						tx.AgentCopyPath(), tx.FilePreviewCopiedPath(), func() {
							services.WriteClipboard(fp.path)
						})
				}
				if filePreviewCanCopyContext(fp) {
					renderFilePreviewTimedCopy(c, p, now, &fp.contextCopiedAt, "fp-copy-context-"+blockID, copyContextIcon,
						tx.FilePreviewCopyAsContext(), tx.FilePreviewCopiedContext(), func() {
							a.filePreviewCopyContext(c, services, fp)
						})
				}
				if onDisk && a.canOpenInLocalHostShell(fp.serverID) {
					leafAction(c, p, p.Muted, "fp-reveal-"+blockID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
						if a.runtimeReady {
							go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
						}
					})
					leafAction(c, p, p.Muted, "fp-ext-"+blockID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
						if a.runtimeReady {
							go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
						}
					})
				}
				return
			}

			showingCode := fp.showingSourceText()
			if showingCode && fp.edState.Buffer != nil {
				if !compactBar || barW >= 360 {
					renderFilePreviewWrapButton(c, p, blockID, tx, fp)
					leafAction(c, p, p.Muted, "fp-find-"+blockID, searchIcon, tx.FilePreviewFind(), func() {
						fp.edState.Run(editor.Find)
					})
				} else {
					overflowItems = append(overflowItems,
						fpMenuItem{
							label: tx.FilePreviewToggleWrap(),
							run: func() {
								fp.softWrap = !fp.softWrap
								fp.edState.SoftWrap = fp.softWrap
							},
						},
						fpMenuItem{
							label: tx.FilePreviewFind(),
							run:   func() { fp.edState.Run(editor.Find) },
						},
					)
				}
			}

			if compactBar {
				overflowItems = append(overflowItems, fpMenuItem{
					label: tx.AgentCopyPath(),
					run: func() {
						services.WriteClipboard(fp.path)
						fp.copiedAt = now
					},
				})
				if filePreviewCanCopyContext(fp) {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.FilePreviewCopyAsContext(),
						run:   func() { a.filePreviewCopyContext(c, services, fp) },
					})
				}
				if a.canOpenInLocalHostShell(fp.serverID) {
					overflowItems = append(overflowItems,
						fpMenuItem{
							label: tx.FilePreviewRevealInFinder(),
							run: func() {
								if a.runtimeReady {
									go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
								}
							},
						},
						fpMenuItem{
							label: tx.FilePreviewOpenExternal(),
							run: func() {
								if a.runtimeReady {
									go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
								}
							},
						},
					)
				}
				moreSz := a.touchControlSize(c, 24)
				moreBtn := ui.ButtonBase(c.Key("fp-actions-more-"+blockID)).
					Size(moreSz, moreSz).
					Radius(8).Center().Shrink(0).Label(tx.FilePreviewMoreActions()).Tooltip(tx.FilePreviewMoreActions())
				if moreBtn.Pressed() {
					moreBtn.Background(p.Pressed)
				} else if touchHover(c, moreBtn) {
					moreBtn.Background(p.Hover)
				}
				applyTouchPressScale(c, moreBtn, 0.92, a.agentMotionDisabled(c))
				moreBtn.Children(func() { (iconRef{symbol: "ellipsis"}).standardView(c, p.Muted) })
				if isPhoneWorkspace(c) {
					sheetOpen := ui.Local(c.Root(), "fp-more-sheet-"+blockID, func() bool { return false })
					moreBtn.OnClick(func() {
						a.touchHapticSelection(c)
						*sheetOpen = !*sheetOpen
					})
					surf := a.agentSurfaces(c.Theme(), p)
					phonePopoverOrSheet(c, "fp-more-actions-"+blockID, moreBtn, sheetOpen, tx.FilePreviewMoreActions(), surf.PopoverBg, surf.PopoverBorder, nil, func(_ ui.Element, _ bool) {
						ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(5).Children(func() {
							for idx, item := range overflowItems {
								item := item
								row := ui.ButtonBase(c.Key("fp-more-row-"+blockID+"-"+strconv.Itoa(idx))).
									FillWidth().MinHeight(46).Padding(8, 14).Radius(11).
									Background(p.SurfaceSubtle).Border(0.5, p.Border).
									AlignItems(ui.Center).Justify(ui.Start).Label(item.label)
								if row.Pressed() {
									row.Background(p.Pressed)
								}
								applyTouchPressScale(c, row, 0.98, a.agentMotionDisabled(c))
								row.Children(func() {
									ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
								})
								row.OnClick(func() {
									a.touchHapticSelection(c)
									*sheetOpen = false
									item.run()
								})
							}
						})
					})
				} else {
					moreBtn.Menu(func(menu *ui.Menu) {
						for _, item := range overflowItems {
							if menu.Item(item.label).Chosen() {
								item.run()
							}
						}
					})
				}
				return
			}

			renderFilePreviewTimedCopy(c, p, now, &fp.copiedAt, "fp-copy-"+blockID, copyIcon,
				tx.AgentCopyPath(), tx.FilePreviewCopiedPath(), func() {
					services.WriteClipboard(fp.path)
				})

			if filePreviewCanCopyContext(fp) {
				renderFilePreviewTimedCopy(c, p, now, &fp.contextCopiedAt, "fp-copy-context-"+blockID, copyContextIcon,
					tx.FilePreviewCopyAsContext(), tx.FilePreviewCopiedContext(), func() {
						a.filePreviewCopyContext(c, services, fp)
					})
			}

			if a.canOpenInLocalHostShell(fp.serverID) {
				leafAction(c, p, p.Muted, "fp-reveal-"+blockID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
					if a.runtimeReady {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
					}
				})

				leafAction(c, p, p.Muted, "fp-ext-"+blockID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if a.runtimeReady {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
					}
				})
			}
		})
	})
}

func (a *app) renderFilePreviewDiffView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane) {
	if len(fp.diffRows) == 0 {
		body := tx.FilePreviewEmptyDiffBody()
		if fp.diffMovePath != "" {
			relMove := firstNonEmpty(agentRelPath(fp.projectRoot, fp.diffMovePath), fp.diffMovePath)
			body = "→ " + relMove
		}
		a.renderFilePreviewEmptyCard(c, p, tx, agentDiffIcon, filepath.Base(fp.displayPath(tx)), body, nil)
		return
	}

	tones := a.agentChatTones(t, p)
	ct := a.agentCardColors(t, p, tones)
	edTheme := appEditorTheme(t, p)
	lang := editor.LanguageFor(filepath.Base(fp.path))
	onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty

	digits := max(2, len(strconv.Itoa(fp.diffMaxLine)))
	gutterColW := float32(digits)*7.4 + 6
	gutterW := gutterColW*2 + 4

	scrollWrap := ui.Box(c.Key("fp-diff-wrap-" + blockID)).Grow(1).MinHeight(0).MinWidth(0)
	scrollWrap.Children(func() {
		var sc ui.Element
		if fp.softWrap {
			sc = ui.Scroll(c.Key("fp-diff-scroll-" + blockID))
		} else {
			sc = ui.ScrollBoth(c.Key("fp-diff-scroll-" + blockID))
		}
		sc.Fill().
			TrackScroll(&fp.diffScroll).
			ScrollbarAxes(!fp.softWrap, true).
			KeepScrollbars(true).
			MinWidth(0)
		if !a.useTouchUI(c) {
			sc.ContextMenu(func(menu *ui.Menu) {
				if fp.diffCopyText != "" && menu.Item(tx.AgentCopyDiff()).Chosen() {
					services.WriteClipboard(fp.diffCopyText)
					fp.diffCopiedAt = c.Now()
				}
				if menu.Item(tx.FilePreviewToggleWrap()).Chosen() {
					fp.softWrap = !fp.softWrap
					fp.edState.SoftWrap = fp.softWrap
				}
				if menu.Item(tx.AgentCopyPath()).Chosen() {
					services.WriteClipboard(fp.path)
					fp.copiedAt = c.Now()
					a.queueToast("success", tx.FilePreviewCopiedPath(), "")
				}
				if filePreviewCanCopyContext(fp) {
					if menu.Item(tx.FilePreviewCopyAsContext()).Chosen() {
						a.filePreviewCopyContext(c, services, fp)
						// The context menu closes on click, so the toolbar icon swap is
						// out of sight; confirm at the pointer instead.
						a.queueToast("success", tx.FilePreviewCopiedPath(), "")
					}
				}
				if onDisk && a.canOpenInLocalHostShell(fp.serverID) {
					if menu.Item(tx.FilePreviewRevealInFinder()).Chosen() && a.runtimeReady {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
					}
					if menu.Item(tx.FilePreviewOpenExternal()).Chosen() && a.runtimeReady {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
					}
				}
			})
		}
		sc.Children(func() {
			monoFont := a.monoFontFamily()
			diffTextFont := a.scaledCardMonoFont(12)
			diffMetaFont := a.scaledCardMonoFont(11)
			// Pre-tokenize syntax-highlighted diff spans once per (diffRaw, path, dark theme)
			// so scrolling never re-lexes every line on every frame.
			if fp.diffSpansCache == nil ||
				fp.diffSpansDark != t.Dark ||
				fp.diffSpansRows != len(fp.diffRows) ||
				fp.diffSpansRaw != fp.diffRaw ||
				fp.diffSpansPath != fp.path {
				cache := make([][]ui.Span, len(fp.diffRows))
				var lexState uint64
				var lastKind string
				for idx, r := range fp.diffRows {
					if r.kind == "hunk" {
						lexState = 0
						lastKind = "hunk"
						continue
					}
					var prefixCol, baseTextCol ui.Color
					switch r.kind {
					case "add":
						prefixCol = p.Success
						baseTextCol = p.Text
						if lastKind == "del" {
							lexState = 0
						}
					case "del":
						prefixCol = p.Danger
						baseTextCol = p.Text.Mix(p.Danger, 0.2)
						lexState = 0
					default:
						baseTextCol = tones.Secondary
					}
					lastKind = r.kind
					if len(r.raw) > 0 && (r.kind == "add" || r.kind == "del" || r.raw[0] == ' ') {
						prefix := r.raw[:1]
						code := r.raw[1:]
						var codeSpans []ui.Span
						if r.kind == "del" {
							codeSpans, _ = agentTokenizeLine(lang, edTheme, 0, code, baseTextCol)
						} else {
							codeSpans, lexState = agentTokenizeLine(lang, edTheme, lexState, code, baseTextCol)
						}
						if len(codeSpans) == 1 && code == "" {
							codeSpans = nil
						}
						allSpans := make([]ui.Span, 1+len(codeSpans))
						allSpans[0] = ui.Span{Text: prefix, Color: prefixCol, Weight: 600}
						copy(allSpans[1:], codeSpans)
						cache[idx] = allSpans
					}
				}
				fp.diffSpansCache = cache
				fp.diffSpansDark = t.Dark
				fp.diffSpansRows = len(fp.diffRows)
				fp.diffSpansRaw = fp.diffRaw
				fp.diffSpansPath = fp.path
			}
			listCol := ui.Column(c.Key("fp-diff-list-"+blockID)).Padding(6, 0).MinWidthPercent(100).Selectable()
			a.attachPanelSelectable(c, blockID, textSelectionSource{Kind: "diff", FilePath: fp.path}, listCol)
			if fp.softWrap {
				listCol.FillWidth().MinWidth(0)
			}
			scViewH := sc.LayoutBounds().H
			if scViewH <= 0 {
				scViewH = scrollWrap.LayoutBounds().H
			}
			rowH := fp.diffRowH
			if rowH < 16 {
				rowH = max(float32(20), diffTextFont*1.45+3)
			}
			listCol.Children(func() {
				sectionY := float32(6)
				if fp.diffMovePath != "" {
					relMove := firstNonEmpty(agentRelPath(fp.projectRoot, fp.diffMovePath), fp.diffMovePath)
					ui.Row(c.Key("fp-diff-move-"+blockID)).Padding(4, 12).Gap(6).FillWidth().Background(ct.HunkBg).
						AlignItems(ui.Center).MinWidth(0).Children(func() {
						agentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
						ui.Text(c, "→ "+relMove).Font(monoFont).FontSize(diffMetaFont).TextColor(tones.Secondary).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
					sectionY += 28
				}

				firstRow, lastRow := 0, len(fp.diffRows)
				var topPadH, botPadH float32
				if !fp.softWrap && len(fp.diffRows) > 60 && scViewH > 0 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = virtualRowRange(fp.diffScroll.Y, scViewH, sectionY, rowH, 0, len(fp.diffRows), max(300, scViewH*0.6))
					if active && firstRow == lastRow {
						if topPadH > 0 {
							ui.Box(c.Key("fp-diff-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
						}
						return
					}
				}
				if topPadH > 0 {
					ui.Box(c.Key("fp-diff-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				measured := false
				for rowIdx := firstRow; rowIdx < lastRow; rowIdx++ {
					r := fp.diffRows[rowIdx]
					if r.kind == "hunk" {
						ui.Row(c).Padding(4, 12).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
							ui.Text(c, r.raw).Font(monoFont).FontSize(diffMetaFont).TextColor(tones.Tertiary).
								SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						})
						continue
					}

					var rowBg, barCol, baseTextCol ui.Color
					switch r.kind {
					case "add":
						rowBg = ct.AddBg
						barCol = ct.AddBar
						baseTextCol = p.Text
					case "del":
						rowBg = ct.DelBg
						barCol = ct.DelBar
						baseTextCol = p.Text.Mix(p.Danger, 0.2)
					default:
						baseTextCol = tones.Secondary
					}

					rowEl := ui.Row(c).FillWidth().AlignItems(ui.Stretch)
					if fp.softWrap {
						rowEl.MinWidth(0)
					}
					if rowBg.A > 0 {
						rowEl.Background(rowBg)
					}
					rowEl.Children(func() {
						if barCol.A > 0 {
							ui.Box(c).Width(2.5).Shrink(0).Background(barCol)
						} else {
							ui.Box(c).Width(2.5).Shrink(0)
						}

						inner := ui.Row(c).Padding(1.5, 14, 1.5, 8).Gap(8).AlignItems(ui.Start).Grow(1)
						if fp.softWrap {
							inner.MinWidth(0)
						}
						inner.Children(func() {
							if fp.diffHasHunks {
								oldStr, newStr := "", ""
								if r.oldLine > 0 {
									oldStr = strconv.Itoa(r.oldLine)
								}
								if r.newLine > 0 {
									newStr = strconv.Itoa(r.newLine)
								}
								ui.Row(c).Width(gutterW).Gap(4).Shrink(0).Children(func() {
									ui.Text(c, oldStr).Font(monoFont).FontSize(diffMetaFont).TextColor(tones.Tertiary).
										FontFeatures("tnum").TextAlign(ui.End).SingleLine().Width(gutterColW).Unselectable()
									ui.Text(c, newStr).Font(monoFont).FontSize(diffMetaFont).TextColor(tones.Tertiary).
										FontFeatures("tnum").TextAlign(ui.End).SingleLine().Width(gutterColW).Unselectable()
								})
							}

							if rowIdx < len(fp.diffSpansCache) && len(fp.diffSpansCache[rowIdx]) > 0 {
								rt := ui.RichText(c, fp.diffSpansCache[rowIdx]...).Font(monoFont).FontSize(diffTextFont)
								if fp.softWrap {
									rt.MinWidth(0).Grow(1)
								} else {
									rt.SingleLine().Shrink(0)
								}
							} else {
								display := r.raw
								if display == "" {
									display = " "
								}
								txt := ui.Text(c, display).Font(monoFont).FontSize(diffTextFont).TextColor(baseTextCol)
								if fp.softWrap {
									txt.MinWidth(0).Grow(1)
								} else {
									txt.SingleLine().Shrink(0)
								}
							}
						})
					})
					if !measured && !fp.softWrap {
						if h := rowEl.LayoutBounds().H; h >= 16 && h <= 48 {
							fp.diffRowH = h
							measured = true
						}
					}
				}
				if botPadH > 0 {
					ui.Box(c.Key("fp-diff-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
	})
}

func (a *app) renderFilePreviewCodeView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane) {
	fp.edState.Theme = appEditorTheme(t, p)
	if strings.TrimSpace(a.prefs.Interface.MonoFontFamily) == "" && a.contentFontDelta() == 0 {
		fp.edState.Font = ui.Font{}
	} else {
		fp.edState.Font = ui.Font{Family: a.monoFontFamily(), Size: max(10, 13+a.contentFontDelta())}
	}
	if math.Abs(float64(a.proseLineHeight()-defaultProseLineHeight)) < 0.005 {
		fp.edState.LineHeight = 0
	} else {
		fp.edState.LineHeight = max(1.2, a.proseLineHeight()-0.02)
	}
	fp.edState.SoftWrap = fp.softWrap
	fp.edState.ReadOnly = true
	fp.edState.NoScrollPastEnd = true
	fp.edState.KeepScrollbars = true

	if fp.targetLine > 0 && fp.edState.Buffer != nil {
		total := max(1, fp.edState.Buffer.LineCount())
		start0 := max(0, min(fp.targetLine-1, total-1))
		end0 := start0
		if fp.targetEndLine > fp.targetLine {
			end0 = max(start0, min(fp.targetEndLine-1, total-1))
		}
		wash := p.Accent.Alpha(0.12)
		if t.Dark {
			wash = p.Accent.Alpha(0.18)
		}
		fp.edState.LineBackgrounds = []editor.LineBackground{{First: start0, Last: end0, Color: wash}}
		markEnd := min(end0, start0+50)
		marks := make([]editor.GutterMark, 0, markEnd-start0+1)
		for ln := start0; ln <= markEnd; ln++ {
			marks = append(marks, editor.GutterMark{Line: ln, Color: p.Accent})
		}
		fp.edState.GutterMarks = marks
	} else {
		fp.edState.LineBackgrounds = nil
		fp.edState.GutterMarks = nil
	}

	fp.edState.RenderFindBar = func(ctx *ui.Context, bar ui.Element, f *editor.FindBar) {
		renderEditorFindBar(ctx, p, tx, bar, f)
	}
	fp.edState.RenderGoToLine = func(ctx *ui.Context, bar ui.Element, g *editor.GoToLineBar) {
		renderEditorGoToLine(ctx, p, tx, bar, g)
	}
	if a.useTouchUI(c) {
		fp.edState.ContextMenu = nil
	} else {
		fp.edState.ContextMenu = func(menu *ui.Menu) {
			if menu.Item(tx.FilePreviewGoToLine()).Chosen() {
				fp.edState.Run(editor.GoToLine)
			}
			if menu.Item(tx.AgentCopyPath()).Chosen() {
				services.WriteClipboard(fp.path)
				a.queueToast("success", tx.FilePreviewCopiedPath(), "")
			}
			if filePreviewCanCopyContext(fp) {
				if menu.Item(tx.FilePreviewCopyAsContext()).Chosen() {
					a.filePreviewCopyContext(c, services, fp)
					a.queueToast("success", tx.FilePreviewCopiedPath(), "")
				}
			}
			if fp.targetLine > 0 {
				tgt := filePreviewTarget{Path: fp.path, Line: fp.targetLine, EndLine: fp.targetEndLine, Col: fp.targetCol}
				if menu.Item(tx.FilePreviewCopyPathWithLine()).Chosen() {
					services.WriteClipboard(tgt.FormatPathWithLine())
					a.queueToast("success", tx.FilePreviewCopiedPath(), "")
				}
			}
			if a.canOpenInLocalHostShell(fp.serverID) && menu.Item(tx.FilePreviewRevealInFinder()).Chosen() && a.runtimeReady {
				go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
			}
		}
	}

	if fp.appliedJumpSeq != fp.pendingJumpSeq && fp.edState.ViewportHeight() > 0 {
		if fp.targetLine > 0 {
			fp.edState.GoTo(fp.clampedTargetPos())
			fp.edState.Run(editor.ScrollCursorCenter)
		} else {
			fp.edState.SetScrollY(0)
		}
		fp.appliedJumpSeq = fp.pendingJumpSeq
	}

	edEl := editor.View(c, &fp.edState).Fill().MinHeight(0).MinWidth(0)
	a.syncPanelEditorSelection(c, blockID, textSelectionSource{Kind: "file", FilePath: fp.path}, &fp.edState, edEl)
}

func (a *app) renderFilePreviewAudioView(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	disableMotion := a.agentMotionDisabled(c)
	a.agentScheduleAudioPlaybackRefresh(c, disableMotion)

	audioSource := fp.mediaSourcePath()
	meta := a.agentProbeAudioMeta(audioSource)
	active, playing, pos, dur, playErr := a.agentAudioPlaybackState(audioSource)
	if dur <= 0 {
		dur = meta.Duration
	}
	errMsg := firstNonEmpty(playErr, meta.Err)

	wrap := ui.Column(c.Key("fp-audio-wrap-" + blockID)).Fill().Center().Padding(24)
	wrap.Children(func() {
		card := ui.Column(c.Key("fp-audio-card-"+blockID)).
			WidthPercent(100).MaxWidth(440).Padding(22, 24).Radius(14).Gap(16).
			Background(p.SurfaceSubtle).Border(0.5, p.Border)
		card.Children(func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(34, 34).Radius(10).Center().Shrink(0).
					Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.24)).
					Children(func() {
						agentAudioWaveIcon.standardView(c, p.AccentOnContainer)
					})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, filepath.Base(fp.path)).FontSize(14).FontWeight(600).
						TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, tx.AgentAudioPreviewSubtitle()).FontSize(11.5).
						TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			})

			if meta.Format != "" || meta.SampleRate > 0 || meta.Channels > 0 {
				ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					renderBadge := func(label string) {
						ui.Box(c).Padding(2, 7).Radius(5).Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
							ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
						})
					}
					if meta.Format != "" {
						renderBadge(strings.ToUpper(meta.Format))
					}
					if meta.SampleRate > 0 {
						renderBadge(fmt.Sprintf("%d Hz", meta.SampleRate))
					}
					if meta.Channels > 0 {
						renderBadge(strconv.Itoa(meta.Channels) + "ch")
					}
				})
			}

			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				playLabel := tx.AgentAudioPlay()
				playIcon := agentPlayIcon
				if playing {
					playLabel = tx.AgentAudioStop()
					playIcon = agentPauseIcon
				}
				canPlay := meta.Err == "" || active
				playBg := p.Accent
				playFg := p.AccentOnSolid
				if !canPlay {
					playBg = p.SurfaceRaised
					playFg = p.Muted
				}
				playBtn := ui.ButtonBase(c.Key("fp-audio-play-"+blockID)).
					Size(38, 38).Radius(19).Center().Shrink(0).
					Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!canPlay)
				if canPlay {
					if playBtn.Pressed() {
						playBtn.Background(p.Accent.Alpha(0.84))
						if !disableMotion {
							playBtn.Scale(0.96, 0.96)
						}
					} else if playBtn.Hovered() {
						playBtn.Background(p.Accent.Alpha(0.92))
					}
				}
				playBtn.Children(func() {
					playIcon.standardView(c, playFg)
				})
				playBtn.OnClick(func() {
					if !canPlay {
						return
					}
					a.agentToggleAudioPlayback(audioSource)
				})

				ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
					var frac float32
					if active && dur > 0 {
						frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
					}
					scrub := ui.ButtonBase(c.Key("fp-audio-scrub-" + blockID)).
						FillWidth().Height(20).Radius(6).
						Label(tx.AgentAudioPreviewSubtitle()).Disabled(dur <= 0 || meta.Err != "")
					scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
						trackH := float32(4)
						ty := r.Y + (r.H-trackH)*0.5
						pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.Border.Alpha(0.9), 2)
						if frac > 0 {
							pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
						}
						if active || scrub.Hovered() {
							kx := r.X + r.W*frac - 5
							ky := r.Y + r.H*0.5 - 5
							pt.Fill(ui.Rect{X: kx, Y: ky, W: 10, H: 10}, p.Accent, 5)
						}
					})
					seekAtPointer := func() {
						if dur <= 0 || meta.Err != "" {
							return
						}
						b := scrub.LayoutBounds()
						px, _, ok := scrub.PointerPosition()
						if !ok || b.W <= 0 {
							return
						}
						targetFrac := max(0.0, min(1.0, float64(px)/float64(b.W)))
						if !active {
							a.agentToggleAudioPlayback(audioSource)
						}
						a.agentSeekAudioPlayback(targetFrac)
					}
					if _, _, held := scrub.Dragged(); held {
						seekAtPointer()
					}
					scrub.OnClick(seekAtPointer)

					shownPos := time.Duration(0)
					if active {
						shownPos = pos
					}
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						ui.Text(c, agentFormatAudioClock(shownPos)).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
						ui.Text(c, agentFormatAudioClock(dur)).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
					})
				})
			})

			if errMsg != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.28)).
					Children(func() {
						ui.Text(c, errMsg).FontSize(11.5).TextColor(p.Danger).Selectable()
					})
			}
		})
	})
}

func (a *app) renderFilePreviewStatusFooter(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if a.renderStructuredPreviewFooter(c, p, tx, blockID, fp) {
		return
	}
	langText := fp.langName
	if fp.isShowingDiff() {
		if langText == "" {
			if l := editor.LanguageFor(filepath.Base(fp.path)); l != nil {
				langText = l.Name
			} else {
				langText = tx.FilePreviewPlainText()
			}
		}
		onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			if fp.diffAdditions > 0 || fp.diffDeletions > 0 {
				monoFont := a.monoFontFamily()
				badgeFont := a.scaledCardMonoFont(11)
				if fp.diffAdditions > 0 {
					ui.Text(c, "+"+strconv.Itoa(fp.diffAdditions)).Font(monoFont).FontSize(badgeFont).
						TextColor(p.Success).FontFeatures("tnum").SingleLine()
				}
				if fp.diffDeletions > 0 {
					ui.Text(c, "-"+strconv.Itoa(fp.diffDeletions)).Font(monoFont).FontSize(badgeFont).
						TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			} else {
				ui.Text(c, tx.FilePreviewStatusLines("0")).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			}
			if fp.turnDiffSessionID == "" {
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
				switch {
				case onDisk:
					ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				case fp.diffKind == "delete":
					ui.Text(c, tx.AgentToolDiffDeleted()).FontSize(11).TextColor(p.Muted).SingleLine()
				default:
					ui.Text(c, tx.FilePreviewNotOnDiskYet()).FontSize(11).TextColor(p.Muted).SingleLine()
				}
			}
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindAudio {
		meta := a.agentProbeAudioMeta(fp.mediaSourcePath())
		if meta.Format != "" {
			langText = strings.ToUpper(meta.Format)
		} else if ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(fp.path)), "."); ext != "" {
			langText = ext
		}
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			if langText != "" {
				ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			}
			if meta.SampleRate > 0 {
				ui.Text(c, fmt.Sprintf("%d Hz", meta.SampleRate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			}
			if meta.Channels > 0 {
				ui.Text(c, strconv.Itoa(meta.Channels)+"ch").FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			}
			if meta.Duration > 0 {
				ui.Text(c, agentFormatAudioClock(meta.Duration)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			}
			ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindVideo {
		ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(fp.path)), ".")
		if ext == "" {
			ext = tx.FilePreviewVideoTitle()
		}
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, ext).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			vw, vh, vd := fp.platformVideoFooterMetrics()
			if fp.videoPlayer != nil {
				vw, vh = fp.videoPlayer.Size()
				vd = fp.videoPlayer.Duration()
			}
			if vw > 0 && vh > 0 {
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, fmt.Sprintf("%d × %d px", vw, vh)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			}
			if vd > 0 {
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, formatMediaClock(vd)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			}
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindPDF {
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, "PDF").FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindCSV && fp.csvPreviewMode && fp.csvData != nil {
		label := "CSV"
		if fp.csvData.Delimiter == '\t' || strings.EqualFold(filepath.Ext(fp.path), ".tsv") || strings.EqualFold(filepath.Ext(fp.path), ".tab") {
			label = "TSV"
		}
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, tx.FilePreviewStatusRows(fp.csvData.dataRowCount())).
				FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, tx.FilePreviewStatusColumns(len(fp.csvData.Columns))).
				FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			if fp.tokenEstimate > 0 {
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			}
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindCSV {
		langText = "CSV"
		if strings.EqualFold(filepath.Ext(fp.path), ".tsv") || strings.EqualFold(filepath.Ext(fp.path), ".tab") {
			langText = "TSV"
		}
	}
	if fp.kind == fileKindMarkdown && fp.frontMatter != nil && fp.frontMatter.IsSkill {
		langText = tx.FilePreviewSkillLabel()
	}
	if fp.kind == fileKindMarkdown && fp.agentContext != nil {
		langText = tx.FilePreviewAgentContext()
	}
	botSafe := float32(0)
	if a.viewport.DockedComposer && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
		botSafe = a.viewport.HWBottom
	}
	if fp.kind == fileKindHTML {
		langText = "HTML"
		if fp.htmlPreviewMode {
			row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24+botSafe).Shrink(0).Wrap().Padding(4, 12, 4+botSafe, 12).Gap(8).AlignItems(ui.Center)
			row.Children(func() {
				ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				if fp.tokenEstimate > 0 {
					ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
				ui.Box(c).Grow(1)
			})
			return
		}
	}
	if langText == "" {
		if fp.kind == fileKindImage {
			if ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(fp.path)), "."); ext != "" {
				langText = ext
			}
		}
	}
	if langText == "" {
		langText = tx.FilePreviewPlainText()
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24+botSafe).Shrink(0).Wrap().Padding(4, 12, 4+botSafe, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		if fp.kind == fileKindImage && fp.imgW > 0 && fp.imgH > 0 {
			ui.Text(c, fmt.Sprintf("%d × %d px", fp.imgW, fp.imgH)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		} else {
			ui.Text(c, tx.FilePreviewStatusLines(strconv.Itoa(fp.lineCount))).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		if fp.tokenEstimate > 0 {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}

		ui.Box(c).Grow(1)

		if fp.showingSourceText() && fp.edState.Buffer != nil {
			cur := fp.edState.CursorPos()
			posLabel := tx.FilePreviewStatusCursor(strconv.Itoa(cur.Line+1), strconv.Itoa(cur.Col+1))
			btn := ui.ButtonBase(c.Key("fp-cursor-btn-"+blockID)).Height(18).Padding(0, 6).Radius(4).Center().
				Label(tx.FilePreviewGoToLine()).Tooltip(tx.FilePreviewGoToLine())
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Text(c, posLabel).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			})
			btn.OnClick(func() { fp.edState.Run(editor.GoToLine) })
		}
	})
}

func (a *app) renderFilePreviewEmptyCard(c *ui.Context, p uiPalette, tx locales.Messages, icon iconRef, title, body string, actions func()) {
	ui.Column(c).Fill().Padding(24).Center().Children(func() {
		ui.Column(c).MaxWidth(420).MinWidth(0).Padding(20).Gap(10).Radius(12).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).AlignItems(ui.Center).Selectable().Children(func() {
			ui.Box(c).Size(32, 32).Radius(9).Center().Background(p.SurfaceRaised).Border(0.5, p.Border).
				DrawOver(func(pt *ui.Painter, r ui.Rect) {
					_, _, tertiary := pixelAccents(c.Theme().Dark, p)
					drawPixelCornerBrackets(pt, ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, 4, 1.5, tertiary.Alpha(0.55))
				}).Children(func() {
				icon.standardView(c, p.Muted)
			})
			ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
			if body != "" {
				ui.Text(c, body).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
			}
			if actions != nil {
				ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Justify(ui.Center).Children(actions)
			}
		})
	})
}

func (a *app) renderPreviewShellButton(c *ui.Context, p uiPalette, key string, icon iconRef, label string, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(28).Padding(0, 11).Radius(6).Gap(6).Center().
		Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		icon.standardView(c, p.Text)
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
	})
	btn.OnClick(onClick)
}

type filePreviewMDOptsKey struct {
	dark           bool
	compact        bool
	withMedia      bool
	shareSelection bool
	remoteFS       bool
	connected      bool
	blockID        string
	path           string
	projectRoot    string
	serverID       string
	font           string
	monoFont       string
	fontSize       float32
	lineHeight     float32
	lang           string
	textColor      ui.Color
	borderColor    ui.Color
	loadGen        uint64
}

func (fp *filePreviewPane) markdownViewOptions(c *ui.Context, t *ui.Theme, a *app, blockID string) *markdown.Options {
	return fp.markdownViewOptionsFor(c, t, a, blockID, true, false)
}

func (fp *filePreviewPane) markdownViewOptionsFor(c *ui.Context, t *ui.Theme, a *app, blockID string, withMedia, shareSelection bool) *markdown.Options {
	services := c.Services()
	if fp.mdOptsServerID != fp.serverID || fp.mdOptsPath != fp.path {
		fp.mdOptsLight = nil
		fp.mdOptsDark = nil
		fp.mdOptsLightPlain = nil
		fp.mdOptsDarkPlain = nil
		fp.mdOptsLightKey = filePreviewMDOptsKey{}
		fp.mdOptsDarkKey = filePreviewMDOptsKey{}
		fp.mdOptsLightPlainKey = filePreviewMDOptsKey{}
		fp.mdOptsDarkPlainKey = filePreviewMDOptsKey{}
		fp.mdOptsServerID = fp.serverID
		fp.mdOptsPath = fp.path
		clear(fp.mdCodeLinkCache)
	}
	var slot **markdown.Options
	var keySlot *filePreviewMDOptsKey
	switch {
	case t.Dark && withMedia:
		slot, keySlot = &fp.mdOptsDark, &fp.mdOptsDarkKey
	case t.Dark:
		slot, keySlot = &fp.mdOptsDarkPlain, &fp.mdOptsDarkPlainKey
	case withMedia:
		slot, keySlot = &fp.mdOptsLight, &fp.mdOptsLightKey
	default:
		slot, keySlot = &fp.mdOptsLightPlain, &fp.mdOptsLightPlainKey
	}
	isCompact := a.viewport.IsCompact()
	pal := a.themePalette(t.Dark, uiColors(t.Dark))
	tones := a.agentChatTones(t, pal)
	remoteFS := a.usesGatewayFS(fp.serverID)
	connected := a.hasControlBackendFor(fp.serverID)
	key := filePreviewMDOptsKey{
		dark:           t.Dark,
		compact:        isCompact,
		withMedia:      withMedia,
		shareSelection: shareSelection,
		remoteFS:       remoteFS,
		connected:      connected,
		blockID:        blockID,
		path:           fp.path,
		projectRoot:    fp.projectRoot,
		serverID:       fp.serverID,
		font:           a.uiFontFamily(),
		monoFont:       a.monoFontFamily(),
		fontSize:       a.contentFontSize(),
		lineHeight:     a.proseLineHeight(),
		lang:           a.prefs.Interface.Language,
		textColor:      pal.Text,
		borderColor:    tones.CardBorder,
		loadGen:        fp.loadGen,
	}
	if *slot != nil && *keySlot == key {
		opts := *slot
		if shareSelection {
			opts.Anchor = ""
			opts.AnchorVersion = 0
		} else {
			opts.Anchor = fp.mdAnchor
			opts.AnchorVersion = fp.mdAnchorVer
		}
		return opts
	}
	if *slot == nil {
		*slot = &markdown.Options{
			ShareSelection: shareSelection,
		}
	}
	*keySlot = key
	opts := *slot
	opts.ShareSelection = shareSelection
	opts.WrapCode = isCompact
	fpTx := a.tx(c)
	a.configureMarkdownRichTokens(opts, func() ui.Services { return services }, func() locales.Messages { return fpTx }, t.Dark, pal)
	mdTheme := &markdown.Theme{
		Font:       key.font,
		CodeFont:   key.monoFont,
		FontSize:   key.fontSize,
		LineHeight: key.lineHeight,
	}
	applyMarkdownTableTheme(mdTheme, t.Dark, pal.Text, tones.CardBorder, isCompact, false)
	if isCompact {
		mdTheme.CodeSize = 0.86
		mdTheme.CodeBlockPadding = 0.70
		mdTheme.TableMaxColumn = 15.5
	}
	opts.Theme = mdTheme
	opts.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
		"mermaid": func(mc *ui.Context, b *markdown.CodeBlockView) {
			a.renderMermaidBlock(mc, pal, b)
		},
	}
	a.configureMarkdownCodeBlock(opts, blockID)
	baseDir := filepath.Dir(fp.path)
	rootForRel := fp.projectRoot
	if baseDir != "" {
		rootForRel = baseDir
	}
	var localClient *kongd.Client
	if connected {
		localClient = a.activeKongdClient()
	}
	opts.LoadImage = a.newMarkdownImageLoader(fp.serverID, localClient, baseDir, remoteFS)
	if withMedia {
		a.configureMarkdownMediaBlock(opts, fp.serverID, blockID, rootForRel, remoteFS)
	} else {
		opts.Block = nil
	}
	if shareSelection {
		opts.Anchor = ""
		opts.AnchorVersion = 0
	} else {
		opts.Anchor = fp.mdAnchor
		opts.AnchorVersion = fp.mdAnchorVer
	}
	var existsCheck func(string) bool
	if !remoteFS {
		existsCheck = a.agentCachedFileExists
	}
	if fp.mdCodeLinkRoot != rootForRel ||
		fp.mdCodeLinkProjRoot != fp.projectRoot ||
		fp.mdCodeLinkServerID != fp.serverID ||
		fp.mdCodeLinkRemoteFS != remoteFS ||
		fp.mdCodeLinkLoadGen != fp.loadGen {
		clear(fp.mdCodeLinkCache)
		fp.mdCodeLinkRoot = rootForRel
		fp.mdCodeLinkProjRoot = fp.projectRoot
		fp.mdCodeLinkServerID = fp.serverID
		fp.mdCodeLinkRemoteFS = remoteFS
		fp.mdCodeLinkLoadGen = fp.loadGen
	}
	opts.CodeLink = func(code string) (string, bool) {
		if cached, hit := fp.mdCodeLinkCache[code]; hit {
			return cached.url, cached.ok
		}
		target, ok := resolveInlineCodeFileTarget(code, rootForRel, existsCheck)
		if !ok && fp.projectRoot != "" && fp.projectRoot != rootForRel {
			target, ok = resolveInlineCodeFileTarget(code, fp.projectRoot, existsCheck)
		}
		urlStr := ""
		if ok {
			urlStr = encodeFilePreviewURL(target)
		}
		if fp.mdCodeLinkCache == nil {
			fp.mdCodeLinkCache = make(map[string]filePreviewCodeLinkEntry, 64)
		}
		if len(fp.mdCodeLinkCache) < mdCodeLinkCacheMaxEntries {
			fp.mdCodeLinkCache[code] = filePreviewCodeLinkEntry{url: urlStr, ok: ok}
		}
		return urlStr, ok
	}
	opts.OnLink = func(dest string) {
		if dest == "" {
			return
		}
		if strings.HasPrefix(dest, "#") {
			fp.mdAnchor = strings.TrimPrefix(dest, "#")
			fp.mdAnchorVer++
			services.Invalidate()
			return
		}
		target, ok := parseFilePreviewTarget(dest, rootForRel)
		if ok && !remoteFS && !fileExistsOnDisk(target.Path) && fp.projectRoot != "" && fp.projectRoot != rootForRel {
			if alt, aok := parseFilePreviewTarget(dest, fp.projectRoot); aok && fileExistsOnDisk(alt.Path) {
				target = alt
			}
		}
		if ok {
			a.openPreviewTargetFromPane(blockID, fp, target, fp.projectRoot)
			services.Invalidate()
			return
		}
		if a.runtimeReady {
			go func() { _ = mygo.Shell.OpenExternal(dest) }()
		}
	}
	return opts
}

// ============================================================================
// Reference-Styled Editor Overlay Bars (Find & Go-To-Line)
// ============================================================================

func renderEditorFindBar(c *ui.Context, p uiPalette, tx locales.Messages, bar ui.Element, f *editor.FindBar) {
	bar.Padding(6, 8).Gap(6).Radius(9).Background(p.SurfaceRaised).Border(1, p.BorderStrong).
		Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, .20))
	bar.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("fp-find-query"), f.Query()).
				Width(156).Height(24).Padding(0, 8).
				Background(p.SurfaceSubtle).Border(1, p.Border).Radius(6).
				FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
				Placeholder(tx.FilePreviewFind()).Label(tx.FilePreviewFind())
			f.QueryInput(in)

			toggle := func(key string, on *bool, label, tip string) {
				b := ui.ToggleBase(c.Key(key), on).Height(22).Padding(0, 6).Radius(5).Center().Label(tip).Tooltip(tip).KeepFocus()
				fg := p.Muted
				if *on {
					b.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.35))
					fg = p.AccentOnContainer
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine() })
			}
			toggle("fp-find-case", f.CaseSensitive(), "Aa", tx.FilePreviewFindCase())
			toggle("fp-find-word", f.WholeWord(), "ab", tx.FilePreviewFindWord())
			toggle("fp-find-re", f.Regexp(), ".*", tx.FilePreviewFindRegex())

			if status := f.Status(); status != "" {
				ui.Text(c, status).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").MinWidth(44).SingleLine().Role(ui.RoleStatus)
			}

			stepBtn := func(key, glyph, tip string, onClick func()) {
				b := ui.ButtonBase(c.Key(key)).Size(24, 24).Radius(6).Center().Label(tip).Tooltip(tip).KeepFocus()
				if b.Pressed() {
					b.Background(p.Pressed)
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() { ui.Text(c, glyph).FontSize(13).TextColor(p.Text).SingleLine() })
				b.OnClick(onClick)
			}
			stepBtn("fp-find-prev", "↑", tx.FilePreviewFindPrev(), f.Previous)
			stepBtn("fp-find-next", "↓", tx.FilePreviewFindNext(), f.Next)

			closeBtn := ui.ButtonBase(c.Key("fp-find-close")).Size(24, 24).Radius(6).Center().Label(tx.LayoutClosePane()).KeepFocus()
			if closeBtn.Hovered() {
				closeBtn.Background(p.Hover)
			}
			closeBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
			closeBtn.OnClick(f.Close)
		})
	})
}

func renderEditorGoToLine(c *ui.Context, p uiPalette, tx locales.Messages, bar ui.Element, g *editor.GoToLineBar) {
	bar.Row().Gap(8).AlignItems(ui.Center).Padding(6, 10).Radius(9).
		Background(p.SurfaceRaised).Border(1, p.BorderStrong).
		Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, .20))
	bar.Children(func() {
		total := strconv.Itoa(g.LineCount())
		in := ui.TextInputBase(c.Key("fp-goto-in"), g.Text()).
			Width(180).Height(24).Padding(0, 8).
			Background(p.SurfaceSubtle).Border(1, p.Border).Radius(6).
			FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder("1–" + total).Label(tx.FilePreviewGoToLine())
		g.Input(in)
		cur := g.Cursor()
		ui.Text(c, tx.FilePreviewStatusCursor(strconv.Itoa(cur.Line+1), strconv.Itoa(cur.Col+1))).
			FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
	})
}
