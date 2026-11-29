package main

import (
	"crypto/sha256"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"hash/fnv"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func collectWebSearchProtectedSpans(s string) []byteSpan {
	var spans []byteSpan
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			closeIdx := strings.IndexByte(s[i+1:], '`')
			if closeIdx >= 0 {
				spans = append(spans, byteSpan{i, i + 1 + closeIdx + 1})
				i += 1 + closeIdx + 1
				continue
			}
		case s[i] == '[':
			mid := strings.Index(s[i:], "](")
			if mid > 0 {
				endRel := strings.IndexByte(s[i+mid+2:], ')')
				if endRel >= 0 {
					end := i + mid + 2 + endRel + 1
					spans = append(spans, byteSpan{i, end})
					i = end
					continue
				}
			}
		case strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://"):
			end := i
			for end < len(s) && s[end] != ' ' && s[end] != '\t' && s[end] != ')' && s[end] != '>' {
				end++
			}
			spans = append(spans, byteSpan{i, end})
			i = end
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		if sz <= 0 {
			sz = 1
		}
		i += sz
	}
	return spans
}

func clampWebSearchPreviewLine(line string, maxUnits int) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return line, false
	}
	if _, ok, _ := formatWebSearchHeaderMarkdown(trimmed); ok {
		return line, false
	}
	totalUnits := 0
	cutByte := -1
	for idx, r := range line {
		totalUnits += runeDisplayUnits(r)
		if cutByte < 0 && totalUnits > maxUnits {
			cutByte = idx
		}
	}
	if totalUnits <= maxUnits || cutByte <= 0 {
		return line, false
	}
	for _, sp := range collectWebSearchProtectedSpans(line) {
		if sp.start < cutByte && sp.end > cutByte {
			if sp.start >= len(line)/3 && sp.start > 16 {
				cutByte = sp.start
			} else {
				cutByte = sp.end
			}
			break
		}
	}
	prefix := strings.TrimRight(line[:cutByte], " \t.,;:，。；：\\")
	if prefix == "" {
		return line, false
	}
	return prefix + "…", true
}

func atxHeadingMarkerLen(s string) int {
	n := 0
	for n < 6 && n < len(s) && s[n] == '#' {
		n++
	}
	if n > 0 && n < len(s) && s[n] == ' ' {
		return n + 1
	}
	return 0
}

func isMarkdownListStart(s string) bool {
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") || strings.HasPrefix(s, "+ ") {
		return true
	}
	_, _, ok := splitWebSearchOrderedPrefix(s)
	return ok
}

func matchEllipsisSeparator(s string, pos int) (sepLen int, ok bool) {
	if pos > 0 && s[pos-1] != ' ' {
		return 0, false
	}
	switch {
	case strings.HasPrefix(s[pos:], "..."):
		sepLen = 3
	case strings.HasPrefix(s[pos:], "…"):
		sepLen = len("…")
	default:
		return 0, false
	}
	after := pos + sepLen
	if after >= len(s) || (s[after] != ' ' && !isSnippetBlockMarkerAt(s, after)) {
		return 0, false
	}
	for after < len(s) && s[after] == ' ' {
		after++
	}
	return after - pos, true
}

func isSnippetBlockMarkerAt(s string, pos int) bool {
	if pos >= len(s) {
		return false
	}
	sub := s[pos:]
	return atxHeadingMarkerLen(sub) > 0 ||
		strings.HasPrefix(sub, "> ") ||
		strings.HasPrefix(sub, "●") ||
		strings.HasPrefix(sub, "•")
}

func rewriteLeadingBulletRune(s string) string {
	for _, b := range []string{"●", "•"} {
		if strings.HasPrefix(s, b) {
			rest := strings.TrimLeft(s[len(b):], " \t")
			if rest != "" {
				return "- " + rest
			}
		}
	}
	return s
}

func expandWebSearchSnippetBlocks(raw string) []string {
	cur := rewriteLeadingBulletRune(strings.TrimSpace(raw))
	if cur == "" {
		return nil
	}
	var out []string
	for cur != "" {
		if atxHeadingMarkerLen(cur) > 0 {
			splitAt := -1
			afterAt := -1
			inCode := false
			for i := 0; i < len(cur); {
				if cur[i] == '`' {
					inCode = !inCode
					i++
					continue
				}
				if !inCode && i > 0 && (cur[i] == '.' || strings.HasPrefix(cur[i:], "…")) {
					if sepLen, ok := matchEllipsisSeparator(cur, i); ok {
						splitAt = i
						afterAt = i + sepLen
						break
					}
				}
				_, sz := utf8.DecodeRuneInString(cur[i:])
				if sz <= 0 {
					sz = 1
				}
				i += sz
			}
			if splitAt > 0 {
				head := strings.TrimRight(cur[:splitAt], " \t")
				rest := strings.TrimLeft(cur[afterAt:], " \t")
				if head != "" {
					out = append(out, head)
				}
				cur = rewriteLeadingBulletRune(rest)
				continue
			}
			out = append(out, cur)
			break
		}

		splitAt := -1
		afterAt := -1
		inCode := false
		for i := 0; i < len(cur); {
			if cur[i] == '`' {
				inCode = !inCode
				i++
				continue
			}
			if !inCode && i > 0 && (cur[i] == '.' || strings.HasPrefix(cur[i:], "…")) {
				if sepLen, ok := matchEllipsisSeparator(cur, i); ok && isSnippetBlockMarkerAt(cur, i+sepLen) {
					splitAt = i
					afterAt = i + sepLen
					break
				}
			}
			_, sz := utf8.DecodeRuneInString(cur[i:])
			if sz <= 0 {
				sz = 1
			}
			i += sz
		}
		if splitAt > 0 {
			head := strings.TrimRight(cur[:splitAt], " \t")
			rest := strings.TrimLeft(cur[afterAt:], " \t")
			if head != "" {
				out = append(out, head)
			}
			cur = rewriteLeadingBulletRune(rest)
			continue
		}
		out = append(out, cur)
		break
	}
	return out
}

func formatAgentWebSearchMarkdown(lines []string) string {
	type wsKind int
	const (
		wsKindNone wsKind = iota
		wsKindHeader
		wsKindOrderedHeader
		wsKindProse
		wsKindList
		wsKindBlock
		wsKindFence
	)
	type wsChunk struct {
		kind wsKind
		text string
	}

	var chunks []wsChunk
	inFence := false
	fenceTok := ""

	pushChunk := func(k wsKind, text string) {
		if text == "" {
			return
		}
		n := len(chunks)
		if n > 0 {
			last := &chunks[n-1]
			switch {
			case k == wsKindFence && last.kind == wsKindFence:
				last.text += "\n" + text
				return
			case k == wsKindProse && (last.kind == wsKindHeader || last.kind == wsKindProse):
				last.text += "  \n" + text
				last.kind = wsKindProse
				return
			case k == wsKindProse && last.kind == wsKindOrderedHeader:
				last.text += "  \n   " + text
				return
			case k == wsKindList && last.kind == wsKindList:
				last.text += "\n" + text
				return
			case k == wsKindOrderedHeader && last.kind == wsKindOrderedHeader:
				last.text += "\n" + text
				return
			}
		}
		chunks = append(chunks, wsChunk{kind: k, text: text})
	}

	for _, rawLine := range lines {
		indented := strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t")
		if !indented {
			if inFence {
				inFence = false
				fenceTok = ""
			}
			trimmed := strings.TrimSpace(rawLine)
			if trimmed == "" {
				continue
			}
			if hdr, ok, ord := formatWebSearchHeaderMarkdown(trimmed); ok {
				if ord {
					pushChunk(wsKindOrderedHeader, hdr)
				} else {
					pushChunk(wsKindHeader, hdr)
				}
				continue
			}
		}

		content := rawLine
		if strings.HasPrefix(content, "  ") {
			content = content[2:]
		} else if strings.HasPrefix(content, "\t") {
			content = content[1:]
		}
		if strings.TrimSpace(content) == "" {
			continue
		}

		if inFence {
			trimmed := strings.TrimSpace(content)
			if strings.HasPrefix(trimmed, fenceTok) {
				pushChunk(wsKindFence, trimmed)
				inFence = false
				fenceTok = ""
			} else {
				pushChunk(wsKindFence, content)
			}
			continue
		}

		trimmedContent := strings.TrimSpace(content)
		if strings.HasPrefix(trimmedContent, "```") || strings.HasPrefix(trimmedContent, "~~~") {
			fenceTok = trimmedContent[:3]
			inFence = true
			pushChunk(wsKindFence, trimmedContent)
			continue
		}

		for _, sub := range expandWebSearchSnippetBlocks(content) {
			switch {
			case atxHeadingMarkerLen(sub) > 0 || strings.HasPrefix(sub, "> ") || sub == ">":
				pushChunk(wsKindBlock, sub)
			case isMarkdownListStart(sub):
				pushChunk(wsKindList, sub)
			default:
				pushChunk(wsKindProse, sub)
			}
		}
	}

	if inFence && len(chunks) > 0 && chunks[len(chunks)-1].kind == wsKindFence {
		chunks[len(chunks)-1].text += "\n" + fenceTok
	}

	parts := make([]string, len(chunks))
	for i := range chunks {
		parts[i] = chunks[i].text
	}
	return strings.Join(parts, "\n\n")
}

func agentMarkdownPreviewSlice(lines []string, headEnd int) string {
	if headEnd <= 0 || len(lines) == 0 {
		return ""
	}
	if headEnd > len(lines) {
		headEnd = len(lines)
	}
	inFence := false
	fenceTok := ""
	for i := 0; i < headEnd; i++ {
		tr := strings.TrimSpace(lines[i])
		if !inFence {
			if strings.HasPrefix(tr, "```") {
				inFence, fenceTok = true, "```"
			} else if strings.HasPrefix(tr, "~~~") {
				inFence, fenceTok = true, "~~~"
			}
		} else if strings.HasPrefix(tr, fenceTok) {
			inFence, fenceTok = false, ""
		}
	}
	src := strings.Join(lines[:headEnd], "\n")
	if inFence && fenceTok != "" {
		src += "\n" + fenceTok
	}
	return src
}

func agentLooksLikeMarkdown(raw string) bool {
	trimmedAll := strings.TrimSpace(raw)
	if trimmedAll == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(trimmedAll, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	hasPipeHeader := false
	for _, rawLine := range lines {
		tr := strings.TrimSpace(rawLine)
		if tr == "" {
			continue
		}
		if atxHeadingMarkerLen(tr) > 0 ||
			strings.HasPrefix(tr, "```") ||
			strings.HasPrefix(tr, "~~~") ||
			strings.HasPrefix(tr, "> ") ||
			strings.HasPrefix(tr, "- ") ||
			strings.HasPrefix(tr, "* ") ||
			strings.HasPrefix(tr, "+ ") {
			return true
		}
		if _, _, ok := splitWebSearchOrderedPrefix(tr); ok {
			return true
		}
		if strings.HasPrefix(tr, "|") && strings.HasSuffix(tr, "|") {
			if hasPipeHeader && (strings.Contains(tr, "---") || strings.Contains(tr, ":--")) {
				return true
			}
			hasPipeHeader = true
		} else {
			hasPipeHeader = false
		}
		if strings.Contains(tr, "https://") || strings.Contains(tr, "http://") {
			return true
		}
		if mid := strings.Index(tr, "]("); mid > 0 && strings.LastIndexByte(tr[:mid], '[') >= 0 && strings.IndexByte(tr[mid+2:], ')') > 0 {
			return true
		}
		if idx := strings.Index(tr, "**"); idx >= 0 {
			if rest := tr[idx+2:]; strings.Contains(rest, "**") {
				innerEnd := strings.Index(rest, "**")
				if innerEnd > 0 && strings.TrimSpace(rest[:innerEnd]) != "" {
					return true
				}
			}
		}
		if idx := strings.IndexByte(tr, '`'); idx >= 0 {
			if closeIdx := strings.IndexByte(tr[idx+1:], '`'); closeIdx > 0 {
				return true
			}
		}
	}
	return false
}

func (a *app) prepareAgentWebSearchCard(
	c *ui.Context, p kit.Palette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	query := kit.FirstNonEmptyString(item.Query, tx.AgentToolWebSearchDefault())
	outLines := kit.SplitLines(item.Output)
	win := computeAgentLineWindow(len(outLines), 5, 0, 1)
	queryClamped := agentCommandClamped(query)

	previewClamped := false
	for i := 0; i < win.headEnd; i++ {
		if _, clamped := clampWebSearchPreviewLine(outLines[i], webSearchPreviewMaxUnits); clamped {
			previewClamped = true
			break
		}
	}
	hasMore := win.hiddenCount > 0 || queryClamped || previewClamped

	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("ws-"+item.ID, tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), query)); ok {
		actions = append(actions, copyAct)
	}

	if len(outLines) == 0 && !queryClamped {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if queryClamped && (fullView || len(outLines) == 0) {
				qBox := ui.Box(c.Key("ws-query-"+item.ID)).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0)
				if len(outLines) > 0 {
					qBox.Background(ct.SubHeaderBg)
				}
				qBox.Children(func() {
					ui.Text(c, query).FontSize(11.5).FontWeight(500).TextColor(p.Text).FillWidth().MinWidth(0)
				})
				if len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
			}
			if len(outLines) == 0 {
				return
			}
			w := win
			if fullView {
				w = computeAgentLineWindow(len(outLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			}
			shown := make([]string, w.headEnd)
			for i := 0; i < w.headEnd; i++ {
				line := outLines[i]
				if !fullView {
					line, _ = clampWebSearchPreviewLine(line, webSearchPreviewMaxUnits)
				}
				shown[i] = line
			}
			mdSrc := formatAgentWebSearchMarkdown(shown)
			ui.Column(c.Key("ws-md-"+item.ID)).Padding(7, rPad, 7, 9).Gap(2.5).FillWidth().MinWidth(0).Children(func() {
				if mdSrc != "" {
					workbench.RenderMarkdown(c, mdSrc, cardMdOpts, false)
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Image View Card ----

type agentThumbReadResult struct {
	found        bool
	tooLarge     bool
	transientErr bool
	isPreview    bool
	remotePath   string
	ext          string
	data         []byte
	totalSize    int64
	origW        int
	origH        int
	hash         [32]byte
}

func (a *app) invalidateImageThumbFreshnessForServer(serverID string) {
	if a == nil || len(a.agent.statCaches.imageThumbCache) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	prefix := ""
	if sid != localServerID {
		prefix = "@" + sid + "/"
	}
	for key, entry := range a.agent.statCaches.imageThumbCache {
		if entry == nil {
			continue
		}
		if sid == localServerID {
			if strings.HasPrefix(key, "@") {
				continue
			}
		} else if !strings.HasPrefix(key, prefix) {
			continue
		}
		entry.checkedAt = time.Time{}
	}
}

func (a *app) invalidateImageThumbFreshnessForPaths(serverID string, changes []agentproto.FileChangeMeta) {
	if a == nil || len(a.agent.statCaches.imageThumbCache) == 0 || len(changes) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	prefix := ""
	if sid != localServerID {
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
	for key, entry := range a.agent.statCaches.imageThumbCache {
		if entry == nil {
			continue
		}
		if sid == localServerID {
			if strings.HasPrefix(key, "@") {
				continue
			}
		} else if !strings.HasPrefix(key, prefix) {
			continue
		}
		for _, cp := range changedPaths {
			if strings.Contains(key, cp) || (entry.remotePath != "" && strings.HasSuffix(entry.remotePath, cp)) {
				entry.checkedAt = time.Time{}
				break
			}
		}
	}
}

func (a *app) evictImageThumbCacheIfNeeded() {
	if a == nil || len(a.agent.statCaches.imageThumbCache) < agentMaxThumbCacheEntries {
		return
	}
	type keyedEntry struct {
		key  string
		used time.Time
	}
	items := make([]keyedEntry, 0, len(a.agent.statCaches.imageThumbCache))
	for k, e := range a.agent.statCaches.imageThumbCache {
		var used time.Time
		if e != nil {
			used = e.lastUsedAt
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
	drop := len(items) / 2
	if drop < 1 {
		drop = 1
	}
	for i := 0; i < drop; i++ {
		delete(a.agent.statCaches.imageThumbCache, items[i].key)
	}
}

func (a *app) agentLoadImageThumb(absPath string) *agentThumbEntry {
	return a.agentLoadImageThumbForServer(localServerID, absPath)
}

func (a *app) agentLoadImageThumbForBlock(blockID, absPath string) *agentThumbEntry {
	return a.agentLoadImageThumbForServer(a.blockWorkspaceServerIDByID(blockID), absPath)
}

func (a *app) agentMarkdownImageCacheSpec(serverID, baseDir, rawDest string) (sid, cacheKey string, isDataURI bool, candidates []string, ok bool) {
	trimmed := strings.TrimSpace(rawDest)
	if trimmed == "" {
		return "", "", false, nil, false
	}
	sid = normalizeServerID(serverID)
	if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/") {
		h := fnv.New64a()
		_, _ = h.Write([]byte(trimmed))
		return sid, fmt.Sprintf("data:%016x:%d", h.Sum64(), len(trimmed)), true, []string{trimmed}, true
	}
	remoteFS := a.usesGatewayFS(sid)
	candidates = resolveMarkdownImageCandidatesForFS(trimmed, baseDir, remoteFS)
	if len(candidates) == 0 {
		return "", "", false, nil, false
	}
	cacheKey = candidates[0]
	if len(candidates) > 1 {
		cacheKey = strings.Join(candidates, "\x00")
	}
	if remoteFS {
		cacheKey = qualifyServerEntityID(sid, cacheKey)
	}
	return sid, cacheKey, false, candidates, true
}

func (a *app) agentLoadMarkdownImage(serverID, baseDir, rawDest string) *agentThumbEntry {
	sid, cacheKey, isDataURI, candidates, ok := a.agentMarkdownImageCacheSpec(serverID, baseDir, rawDest)
	if !ok {
		return nil
	}
	allowLocalFallback := a.canOpenInLocalHostShell(sid)
	return a.agentLoadImageCandidatesForServer(sid, cacheKey, isDataURI, allowLocalFallback, candidates)
}

func (a *app) agentRetryMarkdownImage(serverID, baseDir, rawDest string) {
	sid, cacheKey, isDataURI, candidates, ok := a.agentMarkdownImageCacheSpec(serverID, baseDir, rawDest)
	if !ok || isDataURI || a == nil {
		return
	}
	if a.agent.statCaches.imageThumbCache != nil {
		if entry, exists := a.agent.statCaches.imageThumbCache[cacheKey]; exists && entry != nil {
			entry.checkedAt = time.Time{}
		}
	}
	allowLocalFallback := a.canOpenInLocalHostShell(sid)
	a.agentLoadImageCandidatesForServer(sid, cacheKey, false, allowLocalFallback, candidates)
}

func (a *app) agentLoadImageThumbForServer(serverID, absPath string) *agentThumbEntry {
	trimmed := strings.TrimSpace(absPath)
	if trimmed == "" {
		return nil
	}
	sid := normalizeServerID(serverID)
	remoteFS := a.usesGatewayFS(sid)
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
		cacheKey = qualifyServerEntityID(sid, trimmed)
	}
	return a.agentLoadImageCandidatesForServer(sid, cacheKey, isDataURI, true, []string{trimmed})
}

func (a *app) agentRevalidateImageThumbForServer(serverID, absPath string, entry *agentThumbEntry) {
	trimmed := strings.TrimSpace(absPath)
	if trimmed == "" || entry == nil {
		return
	}
	isDataURI := len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/")
	if isDataURI || !kit.IsImageFileExt(trimmed) {
		return
	}
	a.agentRevalidateImageCandidates(normalizeServerID(serverID), true, []string{trimmed}, entry)
}

func (a *app) agentLoadImageCandidatesForServer(sid, cacheKey string, isDataURI, allowLocalFallback bool, candidates []string) *agentThumbEntry {
	if a == nil || len(candidates) == 0 {
		return nil
	}
	if a.agent.statCaches.imageThumbCache == nil {
		a.agent.statCaches.imageThumbCache = make(map[string]*agentThumbEntry)
	}
	now := time.Now()
	if entry, ok := a.agent.statCaches.imageThumbCache[cacheKey]; ok {
		entry.lastUsedAt = now
		if !isDataURI {
			a.agentRevalidateImageCandidates(sid, allowLocalFallback, candidates, entry)
		}
		return entry
	}

	remoteFS := a.usesGatewayFS(sid)
	hasBackend := a.hasControlBackendFor(sid)
	if remoteFS && !isDataURI && !hasBackend {
		localExists := false
		if allowLocalFallback {
			for _, pth := range candidates {
				if info, err := os.Stat(pth); err == nil && !info.IsDir() {
					localExists = true
					break
				}
			}
		} else if a.winLifecycle.runtimeReady {
			for _, pth := range candidates {
				if cp := a.remoteImageDiskCachePath(sid, pth); cp != "" {
					if info, err := os.Stat(cp); err == nil && !info.IsDir() && info.Size() > 0 {
						localExists = true
						break
					}
				}
			}
		}
		if !localExists {
			// Avoid caching a permanent failure while a remote host is temporarily disconnected.
			return nil
		}
	}

	a.evictImageThumbCacheIfNeeded()
	entry := &agentThumbEntry{lastUsedAt: now}
	a.agent.statCaches.imageThumbCache[cacheKey] = entry

	if isDataURI {
		decodeDataURI := func(uri string) agentThumbEntry {
			_, ext, isImg, _, data, ok := decodeAgentDataURI(uri)
			if !ok || !isImg || len(data) == 0 || int64(len(data)) > kit.FilePreviewMaxImageSize {
				return agentThumbEntry{loaded: true, checkedAt: time.Now()}
			}
			hash := sha256.Sum256(data)
			return decodeAgentThumbBytes(ext, data, int64(len(data)), hash)
		}
		if !a.winLifecycle.runtimeReady {
			res := decodeDataURI(candidates[0])
			res.lastUsedAt = now
			*entry = res
			return entry
		}
		entry.loading = true
		go func(uri string, dst *agentThumbEntry) {
			res := decodeDataURI(uri)
			mygo.RunOnMain(func() {
				lastUsed := dst.lastUsedAt
				*dst = res
				dst.lastUsedAt = lastUsed
				a.invalidateAllWindows()
			})
		}(candidates[0], entry)
		return entry
	}

	a.agentRevalidateImageCandidates(sid, allowLocalFallback, candidates, entry)
	return entry
}
