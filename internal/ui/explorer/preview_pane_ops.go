package explorer

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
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
		ex.openExplorerInWorkspaceForServer(previewHostBlockID(blockID), target.Path, target.ServerID, target.OtherServerID)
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

// onDisk reports whether there is a file at the path, as far as is known.
func (fp *filePreviewPane) onDisk() bool {
	return !fp.load.waiting && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty
}

func (fp *filePreviewPane) diskHasReadableText() bool {
	switch fp.kind {
	case fileKindCode, fileKindMarkdown, fileKindCSV, fileKindHTML,
		fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig:
		return !fp.load.waiting
	case fileKindAsset:
		return !fp.load.waiting && fp.textContent != ""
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

// showRendered goes to the rendered view, which shows an edit that is not saved
// yet as well.
func (fp *filePreviewPane) showRendered() {
	switch dirty := fp.isDirty(); {
	case dirty || fp.edit.editing && !fp.previewModeActive() && fp.canWriteFormatted():
		if fp.mdView.formatted = fp.canWriteFormatted(); dirty {
			fp.showUnsaved()
		}
	case fp.edit.editing && !fp.edit.saving:
		fp.endEdit()
	}
	fp.setPreviewMode(true)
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
	fp.diffView = fpDiffViewState{
		revision: fp.diffView.revision + 1, diffScroll: new(ui.ScrollState), patchUI: patchUIState{Scroll: new(ui.ScrollState)},
	}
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
		scroll, patchUI := v.diffScroll, v.patchUI
		fp.clearDiff()
		if !resetScroll {
			v.diffScroll, v.patchUI = scroll, patchUI
		}
		if patch := kit.ParsePatchPreview(target.Diff); len(patch.Files) > 1 {
			v.patch = patch
		}

		meta := agentproto.FileChangeMeta{Path: target.Path, Kind: kind, MovePath: move, Diff: target.Diff}
		v.diffRows, v.diffHasHunks, v.parsedAdditions, v.parsedDeletions = kit.ParseFileChangeDiffRows(meta)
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

// changedFiles tells where the files a session changes are.
type changedFiles struct {
	filesServer, chatServer string
	root                    string
}

func (ex *Controller) changedFilesOf(sessionID string) changedFiles {
	chat, _ := kit.SplitServerEntityID(sessionID)
	at := changedFiles{filesServer: chat, chatServer: chat}
	if sess, ok := ex.host.FindSession(sessionID); ok {
		at.filesServer = kit.SessionFilesServerID(sess)
		if proj, ok := ex.host.FindProject(sess.ProjectID); ok {
			at.root = proj.RootPath
		}
	}
	return at
}

// on reports whether a change of path is one on serverID: in the folder on the
// computer that has it, elsewhere also on the one that runs the agent.
func (at changedFiles) on(serverID, path string) bool {
	return serverID == at.filesServer || serverID == at.chatServer && !kit.PathInFolder(at.root, path)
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
	at := ex.changedFilesOf(sessionID)
	evicted := false
	evict := func(raw, root string) {
		tgt, ok := kit.ParseFilePreviewTarget(raw, root)
		if !ok {
			return
		}
		for _, sid := range []string{at.filesServer, at.chatServer} {
			if at.on(sid, tgt.Path) && ex.host.EvictCodeLinkStatCache(sid, tgt.Path) {
				evicted = true
			}
		}
	}
	for _, ch := range changes {
		for _, raw := range []string{ch.Path, ch.MovePath} {
			if raw == "" {
				continue
			}
			evict(raw, at.root)
			for _, fp := range ex.previews {
				if fp != nil && kit.NormalizeServerID(fp.serverID) == at.filesServer && fp.projectRoot != "" && fp.projectRoot != at.root {
					evict(raw, fp.projectRoot)
				}
			}
		}
	}
	if evicted {
		ex.host.InvalidateCodeLinkCachesForServer(at.filesServer)
	}
	for _, fp := range ex.previews {
		if fp == nil || fp.path == "" || !at.on(kit.NormalizeServerID(fp.serverID), fp.path) {
			continue
		}
		root := kit.FirstNonEmptyString(fp.projectRoot, at.root)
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
			fp.changed(ex)
			break
		}
	}
	ex.syncExplorersAfterFileChange(sessionID, changes, completed)
}

func (fp *filePreviewPane) setTargetRange(line, endLine, col int) {
	fp.targetLine = line
	fp.targetEndLine = endLine
	fp.targetCol = col
}

// triggerJump goes to the line that the file was opened at, or to its start. A
// view that is still to come starts there.
func (fp *filePreviewPane) triggerJump() {
	switch {
	case fp.edState.Buffer == nil:
	case fp.targetLine > 0:
		fp.edState.GoTo(fp.clampedTargetPos())
	default:
		fp.edState.Select(0, 0)
		fp.edState.SetScrollY(0)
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

// hasFooter reports whether there is something to say of a file of this kind
// under it.
func (k fileContentKind) hasFooter() bool {
	switch k {
	case fileKindEmpty, fileKindNotFound, fileKindDirectory, fileKindError:
		return false
	}
	return true
}

// partShown says that only a part of a large file shows, and "" for all of it.
func (fp *filePreviewPane) partShown(tx locales.Messages) string {
	if fp.isShowingDiff() {
		return ""
	}
	if data := fp.richView.csvData; fp.kind == fileKindCSV && fp.richView.csvPreviewMode && data != nil {
		switch {
		case data.TruncatedRows:
			return tx.FilePreviewCSVRowsLimit(filePreviewCSVMaxRows)
		case data.TruncatedColumns:
			return tx.FilePreviewCSVColumnsLimit(filePreviewCSVMaxCols)
		}
	}
	if !fp.truncated {
		return ""
	}
	part := false
	switch fp.kind {
	case fileKindCode, fileKindMarkdown, fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig, fileKindEnv:
		part = true
	case fileKindCSV:
		part = fp.richView.csvPreviewMode
	case fileKindHTML, fileKindAsset:
		part = !fp.previewModeActive()
	}
	if !part {
		return ""
	}
	return tx.FilePreviewLargeFileNotice("2 MB")
}

// loadingText tells how much of a large file has come.
func (fp *filePreviewPane) loadingText(tx locales.Messages) string {
	if on := fp.load.arrived; on != nil {
		if size := on.size.Load(); size >= loadingCounted {
			return tx.FilePreviewLoadingProgress(kit.FormatByteSize(min(on.arrived.Load(), size)), kit.FormatByteSize(size))
		}
	}
	return tx.FilePreviewLoading()
}
