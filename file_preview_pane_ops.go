package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/locales"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (a *app) ensureFilePreviewPane(blockID string) *filePreviewPane {
	if a.paneMaps.filePreviews == nil {
		a.paneMaps.filePreviews = make(map[string]*filePreviewPane)
	}
	fp := a.paneMaps.filePreviews[blockID]
	if fp == nil {
		fp = newFilePreviewPane()
		a.paneMaps.filePreviews[blockID] = fp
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
	srcFP := a.paneMaps.filePreviews[src.ID]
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
		Diff:              srcFP.diffView.diffRaw,
		DiffKind:          srcFP.diffView.diffKind,
		DiffMovePath:      srcFP.diffView.diffMovePath,
		DiffAdditions:     srcFP.diffView.diffAdditions,
		DiffDeletions:     srcFP.diffView.diffDeletions,
		PreferDiff:        srcFP.diffView.diffHasPayload,
		TurnDiffSessionID: srcFP.turnDiffSessionID,
	}, srcFP.projectRoot)
	if srcFP.diffView.diffHasPayload && !srcFP.isShowingDiff() {
		fp.diffView.diffViewMode = false
	}
}

func (fp *filePreviewPane) hasDiff() bool {
	return fp.diffView.diffHasPayload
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
		return fp.mdView.mdPreviewMode
	case fileKindCSV:
		return fp.richView.csvPreviewMode
	case fileKindHTML:
		return fp.richView.htmlPreviewMode
	case fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return fp.richView.structuredPreviewMode
	}
	return false
}

func (fp *filePreviewPane) setPreviewMode(on bool) {
	switch fp.kind {
	case fileKindMarkdown:
		fp.mdView.mdPreviewMode = on
	case fileKindCSV:
		fp.richView.csvPreviewMode = on
	case fileKindHTML:
		fp.richView.htmlPreviewMode = on
	case fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		fp.richView.structuredPreviewMode = on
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
	return fp.hasDiff() && (fp.diffView.diffViewMode || !fp.diskHasReadableText())
}

func (fp *filePreviewPane) clearDiff() {
	fp.diffView.diffRaw = ""
	fp.diffView.diffKind = ""
	fp.diffView.diffMovePath = ""
	fp.diffView.diffAdditions = 0
	fp.diffView.diffDeletions = 0
	fp.diffView.diffRows = nil
	fp.diffView.diffHasHunks = false
	fp.diffView.diffMaxLine = 0
	fp.diffView.diffCopyText = ""
	fp.diffView.diffHasPayload = false
	fp.diffView.diffViewMode = false
	fp.diffView.diffScroll = ui.ScrollState{}
	fp.diffView.diffCopiedAt = time.Time{}
}

func (fp *filePreviewPane) applyTargetDiff(target filePreviewTarget, resetScroll bool) {
	if !target.PreferDiff && target.Diff == "" && target.DiffKind == "" && target.DiffMovePath == "" {
		fp.clearDiff()
		return
	}
	meta := agentproto.FileChangeMeta{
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

	fp.diffView.diffRaw = target.Diff
	fp.diffView.diffKind = strings.TrimSpace(target.DiffKind)
	fp.diffView.diffMovePath = strings.TrimSpace(target.DiffMovePath)
	fp.diffView.diffAdditions = effAdd
	fp.diffView.diffDeletions = effDel
	fp.diffView.diffRows = rows
	fp.diffView.diffHasHunks = hasHunks
	fp.diffView.diffMaxLine = maxLn
	fp.diffView.diffCopyText = copyText
	fp.diffView.diffHasPayload = true
	fp.diffView.diffViewMode = true
	if resetScroll {
		fp.diffView.diffScroll = ui.ScrollState{}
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
	if fp.mediaView.localMediaPath != "" {
		return fp.mediaView.localMediaPath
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

	if !a.winLifecycle.runtimeReady {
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
	for _, fp := range a.paneMaps.filePreviews {
		if fp == nil || fp.turnDiffSessionID != sessionID {
			continue
		}
		if fp.hasDiff() && fp.diffView.diffRaw == diff {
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
			fp.diffView.diffViewMode = false
		}
		changed = true
	}
	if changed {
		a.invalidateAllWindows()
	}
}

func (a *app) syncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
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
			for _, fp := range a.paneMaps.filePreviews {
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
	for _, fp := range a.paneMaps.filePreviews {
		if fp == nil || fp.path == "" || normalizeServerID(fp.serverID) != sessSID {
			continue
		}
		root := firstNonEmpty(fp.projectRoot, sessionRoot)
		for _, ch := range changes {
			tgt, ok := makeFileChangePreviewTarget(ch, root)
			if !ok || tgt.Path != fp.path {
				continue
			}
			if fp.hasDiff() && (fp.diffView.diffRaw != tgt.Diff || fp.diffView.diffKind != tgt.DiffKind || fp.diffView.diffMovePath != tgt.DiffMovePath) {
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
	sameDiff := fp.diffView.diffRaw == target.Diff && fp.diffView.diffKind == target.DiffKind && fp.diffView.diffMovePath == target.DiffMovePath
	fp.turnDiffSessionID = target.TurnDiffSessionID
	fp.applyTargetDiff(target, !sameFile || !sameDiff)

	if !a.usesGatewayFS(fp.serverID) {
		samePath := sameFile && !fp.loading && fp.kind != fileKindEmpty && fp.kind != fileKindNotFound && fp.kind != fileKindError
		if samePath {
			if info, err := os.Stat(target.Path); err == nil && info.Size() == fp.fileSize && info.ModTime().Equal(fp.modTime) {
				imageHashMatches := true
				if fp.kind == fileKindImage && fp.mediaView.hasImgHash && info.Size() <= filePreviewMaxImageSize {
					if data, rErr := os.ReadFile(target.Path); rErr != nil || sha256.Sum256(data) != fp.mediaView.imgHash {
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
						fp.mediaView.entrancePending = true
						fp.mediaView.entranceAt = time.Time{}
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
	fp.mediaView.entrancePending = true
	fp.mediaView.entranceAt = time.Time{}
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
	git            previewfs.GitFileInfo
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
	pruneRemoteMediaCache(cacheDir, cachePath, remoteMediaCacheMaxBytes, remoteMediaCacheMaxFiles)
	return cachePath, nil
}
