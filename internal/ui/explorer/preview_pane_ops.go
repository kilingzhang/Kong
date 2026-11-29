package explorer

import (
	"context"
	"crypto/sha256"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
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
		ex.previews[blockID] = fp
	}
	return fp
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

func (fp *filePreviewPane) applyTargetDiff(target kit.FilePreviewTarget, resetScroll bool) {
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
	rows, hasHunks, adds, dels := kit.ParseFileChangeDiffRows(meta)
	maxLn := 0
	copyLines := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.OldLine > maxLn {
			maxLn = r.OldLine
		}
		if r.NewLine > maxLn {
			maxLn = r.NewLine
		}
		copyLines = append(copyLines, r.Raw)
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

func (fp *filePreviewPane) reloadDiskData(ex *Controller) {
	fp.cancelPendingLoad()
	fp.closeVideoPlayer(ex)
	fp.loadGen++
	gen := fp.loadGen
	wantLine := fp.targetLine
	pth := fp.path
	sid := kit.NormalizeServerID(fp.serverID)
	loadCtx, loadCancel := context.WithCancel(context.Background())
	fp.loadCancel = loadCancel

	loadOne := func() fileLoadResult {
		if ex.host.HasControlBackendFor(sid) {
			res := ex.loadFilePreviewDataRemote(loadCtx, sid, pth, wantLine)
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
		loadCancel()
		if fp.loadGen == gen {
			fp.loadCancel = nil
		}
		fp.applyLoadResult(ex, res)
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
			fp.applyLoadResult(ex, res)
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
				fp.applyTargetDiff(tgt, false)
			}
			if completed || fp.kind == fileKindNotFound || !fp.loading {
				fp.reloadDiskData(ex)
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
