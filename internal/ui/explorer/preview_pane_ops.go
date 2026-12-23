package explorer

import (
	"context"
	"crypto/sha256"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/assetviewer"
	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
	"kong/locales"
	"os"
	"strings"
	"time"
)

func (ex *Controller) ensureFilePreviewPane(blockID string) *filePreviewPane {
	if ex.previews == nil {
		ex.previews = make(map[string]*filePreviewPane)
	}
	fp := ex.previews[blockID]
	if fp == nil {
		fp = newFilePreviewPane()
		fp.blockID = blockID
		ex.previews[blockID] = fp
	} else if fp.blockID == "" {
		fp.blockID = blockID
	}
	return fp
}

// followPreviewLink goes to a file linked from a preview: to the tab already
// showing it, or else to it in this tab.
func (ex *Controller) followPreviewLink(blockID string, fp *filePreviewPane, target kit.FilePreviewTarget) {
	if target.ServerID == "" {
		target.ServerID = fp.serverID
	}
	if target.IsDir {
		ex.openExplorerInWorkspaceForServer(previewHostBlockID(blockID), target.Path, target.ServerID)
		return
	}
	if !strings.HasSuffix(blockID, "#preview") && ex.host.ShowOpenFileTab(previewHostBlockID(blockID), fp.projectRoot, target) {
		ex.host.RecordWorkspaceNav()
		return
	}
	ex.openPreviewTargetFromPane(blockID, fp, target, fp.projectRoot)
}

// openPreviewTargetFromPane switches a preview pane to another target and
// keeps the block's path in sync so the pane header title and icon follow the
// content the user is now looking at.
func (ex *Controller) openPreviewTargetFromPane(blockID string, fp *filePreviewPane, target kit.FilePreviewTarget, projectRoot string) {
	if fp == nil || target.Path == "" {
		return
	}
	if blk, ok := ex.host.Block(blockID); ok {
		if target.ServerID == "" {
			target.ServerID = blk.DefaultServerID()
		}
		ex.host.SetFilePreviewBlockMeta(blockID, target.ServerID, target.Path, target.TurnDiffSessionID)
	}
	fp.openTarget(ex, target, projectRoot)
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
	case fileKindAsset:
		return !fp.loading && fp.textContent != ""
	}
	return false
}

// supportsPreviewMode reports whether the file has both a rendered view and
// a source view the user can switch between.
func (fp *filePreviewPane) supportsPreviewMode() bool {
	switch fp.kind {
	case fileKindMarkdown, fileKindCSV, fileKindHTML, fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return true
	case fileKindAsset:
		return fp.textContent != ""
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
	case fileKindAsset:
		return fp.richView.asset.previewMode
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
	case fileKindAsset:
		fp.richView.asset.previewMode = on
	}
}

func (fp *filePreviewPane) showingSourceText() bool {
	switch fp.kind {
	case fileKindCode:
		return true
	case fileKindMarkdown, fileKindCSV, fileKindHTML, fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return !fp.previewModeActive()
	case fileKindAsset:
		return fp.textContent != "" && !fp.previewModeActive()
	}
	return false
}

func (fp *filePreviewPane) isShowingDiff() bool {
	return fp.hasDiff() && (fp.diffView.diffViewMode || !fp.diskHasReadableText())
}

func (fp *filePreviewPane) clearDiff() {
	fp.diffView = fpDiffViewState{revision: fp.diffView.revision + 1}
}

func (fp *filePreviewPane) applyTargetDiff(target kit.FilePreviewTarget, resetScroll bool) {
	if !target.PreferDiff && target.Diff == "" && target.DiffKind == "" && target.DiffMovePath == "" {
		fp.clearDiff()
		return
	}
	kind, move := strings.TrimSpace(target.DiffKind), strings.TrimSpace(target.DiffMovePath)
	v := &fp.diffView
	if resetScroll || !v.diffHasPayload || target.Path != fp.path ||
		v.diffRaw != target.Diff || v.diffKind != kind || v.diffMovePath != move {
		scroll, rowHeight, patchUI := v.diffScroll, v.diffRowH, v.patchUI
		fp.clearDiff()
		if !resetScroll {
			v.diffScroll, v.diffRowH, v.patchUI = scroll, rowHeight, patchUI
		}
		if patch := kit.ParsePatchPreview(target.Diff); len(patch.Files) > 1 {
			v.patch = patch
		}

		meta := agentproto.FileChangeMeta{Path: target.Path, Kind: kind, MovePath: move, Diff: target.Diff}
		v.diffRows, v.diffHasHunks, v.parsedAdditions, v.parsedDeletions = kit.ParseFileChangeDiffRows(meta)
		if v.diffHasHunks {
			v.gutter = make([]diffGutterLabels, len(v.diffRows))
		}
		copyLines := make([]string, 0, len(v.diffRows))
		for _, r := range v.diffRows {
			v.diffMaxLine = max(v.diffMaxLine, r.OldLine, r.NewLine)
			copyLines = append(copyLines, r.Raw)
		}
		v.diffCopyText = strings.Join(copyLines, "\n")
		if v.diffCopyText == "" {
			v.diffCopyText = strings.TrimSpace(target.Diff)
		}
		v.diffRaw, v.diffKind, v.diffMovePath = target.Diff, kind, move
		v.diffHasPayload = true
	}

	v.diffAdditions, v.diffDeletions = target.DiffAdditions, target.DiffDeletions
	if v.diffAdditions == 0 && v.diffDeletions == 0 {
		v.diffAdditions, v.diffDeletions = v.parsedAdditions, v.parsedDeletions
	}
	v.diffViewMode = true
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

func (fp *filePreviewPane) reloadDiskData(ex *Controller) {
	fp.cancelPendingLoad()
	fp.closeVideoPlayer(ex)
	if fp.kind == fileKindAudio {
		// The player still holds the old file; stop it before loading the new one.
		if active, _, _, _, _ := ex.host.AudioPlaybackState(fp.mediaSourcePath()); active {
			ex.host.StopAudioPlayback()
		}
	}
	fp.loadGen++
	gen := fp.loadGen
	wantLine := fp.targetLine
	pth := fp.path
	sid := kit.NormalizeServerID(fp.serverID)
	loadCtx, loadCancel := context.WithCancel(context.Background())
	fp.loadCancel = loadCancel

	loadOne := func() fileLoadResult {
		if ex.host.HasControlBackendFor(sid) {
			res := ex.loadFilePreviewContentRemote(loadCtx, sid, pth, wantLine)
			// Unsent composer attachments picked on this device exist locally before upload.
			if (res.kind == fileKindNotFound || res.kind == fileKindError) && loadCtx.Err() == nil && kit.FileExistsOnDisk(pth) {
				return loadFilePreviewData(pth, wantLine)
			}
			return res
		}
		return loadFilePreviewData(pth, wantLine)
	}

	if !ex.host.RuntimeReady() {
		res := loadOne()
		fp.applyLoadResult(ex, res)
		if res.detailsPending {
			fp.applyLoadDetails(ex.loadFilePreviewDetailsRemote(loadCtx, sid, pth, res))
		}
		loadCancel()
		if fp.loadGen == gen {
			fp.loadCancel = nil
		}
		return
	}

	// Reading in place leaves the current content on screen until it lands.
	fp.loading = fp.arrival != arriveInPlace
	go func(p string, g uint64) {
		current := func() bool { return fp.loadGen == g && fp.path == p }
		finish := func() {
			loadCancel()
			if current() {
				fp.loadCancel = nil
			}
		}
		res := loadOne()
		mygo.RunOnMain(func() {
			if !current() {
				loadCancel()
				return
			}
			if !res.detailsPending {
				finish()
			}
			fp.applyLoadResult(ex, res)
			ex.host.InvalidateAllWindows()
		})
		if !res.detailsPending || loadCtx.Err() != nil {
			return
		}
		details := ex.loadFilePreviewDetailsRemote(loadCtx, sid, p, res)
		mygo.RunOnMain(func() {
			defer finish()
			if !current() {
				return
			}
			fp.applyLoadDetails(details)
			ex.host.InvalidateAllWindows()
		})
	}(pth, gen)
}

// syncTurnDiffPreviewPanes refreshes every open turn-diff preview for a
// session, including floating copies, without resetting scroll or forcing a
// view mode the user did not choose.
func (ex *Controller) syncTurnDiffPreviewPanes(sessionID, diff string) {
	if sessionID == "" {
		return
	}
	changed := false
	for _, fp := range ex.previews {
		if fp == nil || fp.turnDiffSessionID != sessionID {
			continue
		}
		if fp.hasDiff() && fp.diffView.diffRaw == diff {
			continue
		}
		wasShowingDiff := fp.isShowingDiff()
		fp.applyTargetDiff(kit.FilePreviewTarget{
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
		ex.host.InvalidateAllWindows()
	}
}

func (ex *Controller) syncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
	if len(changes) == 0 {
		return
	}
	sessSID, _ := kit.SplitServerEntityID(sessionID)
	var sessionRoot string
	if sess, ok := ex.host.FindSession(sessionID); ok {
		sessSID = kit.SessionFilesServerID(sess)
		if proj, ok := ex.host.FindProject(sess.ProjectID); ok {
			sessionRoot = proj.RootPath
		}
	}
	evicted := false
	for _, ch := range changes {
		for _, raw := range []string{ch.Path, ch.MovePath} {
			if raw == "" {
				continue
			}
			if tgt, ok := kit.ParseFilePreviewTarget(raw, sessionRoot); ok {
				if ex.host.EvictCodeLinkStatCache(sessSID, tgt.Path) {
					evicted = true
				}
			}
			for _, fp := range ex.previews {
				if fp != nil && kit.NormalizeServerID(fp.serverID) == sessSID && fp.projectRoot != "" && fp.projectRoot != sessionRoot {
					if tgt, ok := kit.ParseFilePreviewTarget(raw, fp.projectRoot); ok {
						if ex.host.EvictCodeLinkStatCache(sessSID, tgt.Path) {
							evicted = true
						}
					}
				}
			}
		}
	}
	if evicted {
		ex.host.InvalidateCodeLinkCachesForServer(sessSID)
	}
	for _, fp := range ex.previews {
		if fp == nil || fp.path == "" || kit.NormalizeServerID(fp.serverID) != sessSID {
			continue
		}
		root := kit.FirstNonEmptyString(fp.projectRoot, sessionRoot)
		for _, ch := range changes {
			tgt, ok := kit.MakeFileChangePreviewTarget(ch, root)
			if !ok || tgt.Path != fp.path {
				continue
			}
			if fp.hasDiff() && (fp.diffView.diffRaw != tgt.Diff || fp.diffView.diffKind != tgt.DiffKind || fp.diffView.diffMovePath != tgt.DiffMovePath) {
				// Refreshing the diff must not pull a rendered preview back to it.
				showingDiff := fp.diffView.diffViewMode
				fp.applyTargetDiff(tgt, false)
				fp.diffView.diffViewMode = showingDiff
			}
			if completed || fp.kind == fileKindNotFound || !fp.loading {
				if fp.isDirty() {
					fp.edit.externalModified = true
				} else {
					fp.reloadDiskData(ex)
				}
			}
			break
		}
	}
	ex.syncExplorersAfterFileChange(sessionID, changes, completed)
}

func (fp *filePreviewPane) openTarget(ex *Controller, target kit.FilePreviewTarget, projectRoot string) {
	prevShowingDiff := fp.isShowingDiff()
	sid := kit.NormalizeServerID(kit.FirstNonEmptyString(target.ServerID, fp.serverID))
	sameFile := fp.path == target.Path && kit.NormalizeServerID(fp.serverID) == sid
	fp.serverID = sid
	sameDiff := fp.diffView.diffRaw == target.Diff && fp.diffView.diffKind == target.DiffKind && fp.diffView.diffMovePath == target.DiffMovePath
	fp.turnDiffSessionID = target.TurnDiffSessionID
	// Asking again for the file on screen, with nowhere in it to go, keeps the
	// reader's place.
	inPlace := sameFile && !fp.loading && fp.kind != fileKindEmpty && target.Line == 0 && target.Diff == "" && !target.PreferSource
	fp.applyTargetDiff(target, !sameFile || !sameDiff)

	if !ex.host.UsesGatewayFS(fp.serverID) {
		samePath := sameFile && !fp.loading && fp.kind != fileKindEmpty && fp.kind != fileKindNotFound && fp.kind != fileKindError
		if samePath {
			if info, err := os.Stat(target.Path); err == nil && info.Size() == fp.fileSize && info.ModTime().Equal(fp.modTime) {
				imageHashMatches := true
				if fp.kind == fileKindImage && fp.mediaView.hasImgHash && info.Size() <= kit.FilePreviewMaxImageSize {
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
					if !fp.isShowingDiff() && !inPlace {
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
		fp.git = previewfs.GitFileInfo{}
		fp.agentContext = nil
		fp.frontMatter = nil
		fp.edit = fpEditState{}
		fp.outline = fpOutlineState{}
		fp.siblings = fpSiblingState{}
		fp.mediaView.imgZoom = 0
		fp.mediaView.imgBackdrop = 0
		fp.mediaView.imgScroll = ui.ScrollState{}
		fp.edState.ReadOnly = true
		fp.edState.OnInput = nil
	}
	fp.path = target.Path
	fp.projectRoot = projectRoot
	fp.setTargetRange(target.Line, target.EndLine, target.Col)
	fp.arrival = arriveAtTarget
	if target.PreferSource {
		fp.arrival = arriveAsSource
	} else if inPlace {
		fp.arrival = arriveInPlace
	}
	fp.mediaView.entrancePending = !inPlace
	fp.mediaView.entranceAt = time.Time{}
	fp.reloadDiskData(ex)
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
	// assetKind is the viewer of a fileKindAsset result.
	assetKind      assetviewer.Kind
	readOnly       bool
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
	detailsPending bool
	jsonl          *jsonlPreviewData
	notebook       *notebookPreviewData
	patch          *kit.PatchPreviewData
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
