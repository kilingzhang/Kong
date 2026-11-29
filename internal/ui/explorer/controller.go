package explorer

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Controller owns per-pane Explorer and FilePreview state behind Host.
type Controller struct {
	host      Host
	explorers map[string]*explorerPane
	previews  map[string]*filePreviewPane
}

func New(host Host) *Controller {
	return &Controller{
		host:      host,
		explorers: make(map[string]*explorerPane),
		previews:  make(map[string]*filePreviewPane),
	}
}

func (ex *Controller) DestroyExplorerPane(blockID string) {
	ex.destroyExplorerPane(blockID)
}

func (ex *Controller) RefreshExplorerPane(blockID string) {
	ex.refreshExplorerPane(blockID)
}

func (ex *Controller) ExplorerServerID(blockID string) string {
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return kit.LocalServerID
	}
	return ex.explorerServerID(&blk)
}

func (ex *Controller) ExplorerRoot(blockID string) string {
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return ""
	}
	return ex.explorerRoot(&blk)
}

func (ex *Controller) ExplorerRootLabel(blockID string) string {
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return ""
	}
	return ex.explorerRootLabel(&blk, ex.explorerRoot(&blk))
}

func (ex *Controller) ExplorerHeaderChromeVisible(blockID string) bool {
	blk, ok := ex.host.Block(blockID)
	if !ok {
		return false
	}
	return ex.explorerHeaderChromeVisible(&blk, ex.explorerRoot(&blk))
}

func (ex *Controller) OpenExplorerInWorkspace(sourceBlockID, rootOverride string) {
	ex.openExplorerInWorkspace(sourceBlockID, rootOverride)
}

func (ex *Controller) OpenExplorerInWorkspaceForServer(sourceBlockID, rootOverride, serverID string) {
	ex.openExplorerInWorkspaceForServer(sourceBlockID, rootOverride, serverID)
}

func (ex *Controller) InitExplorerSplit(newBlockID, srcBlockID string) {
	serverID, _, explorerRoot, ok := ex.host.InitExplorerSplitMeta(newBlockID, srcBlockID)
	if !ok {
		return
	}
	blk, hasBlk := ex.host.Block(newBlockID)
	if !hasBlk {
		return
	}
	sid := ex.explorerServerID(&blk)
	if serverID != "" && blk.ExplorerRoot != "" {
		sid = serverID
	}
	ex.host.SetExplorerServerID(newBlockID, sid)
	blk.ServerID = sid
	blk.ExplorerRoot = explorerRoot
	root := ex.explorerRoot(&blk)
	ep := ex.ensureExplorerPane(newBlockID)
	ep.serverID = sid
	ep.reset(root)
	if root != "" {
		ep.ensureDir(ex, root, true)
	}
}

func (ex *Controller) SyncExplorersAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
	ex.syncExplorersAfterFileChange(sessionID, changes, completed)
}

func (ex *Controller) RenderExplorerBlock(c *ui.Context, opts RenderExplorerOpts) {
	blk, ok := ex.host.Block(opts.BlockID)
	if !ok {
		return
	}
	ex.renderExplorerBlock(c, opts.Theme, opts.Palette, opts.Metrics, &blk, opts.FadeContent)
}

func (ex *Controller) DestroyFilePreviewPane(blockID string) {
	ex.destroyFilePreviewPane(blockID)
}

func (ex *Controller) DetachPreviewMedia(blockID string) {
	if fp := ex.previews[blockID]; fp != nil {
		fp.closeVideoPlayer(ex)
		fp.closeDocView()
	}
}

func (ex *Controller) OpenFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget) {
	ex.openFilePreviewFromBlock(sourceBlockID, projectRoot, target)
}

func (ex *Controller) OpenPreviewTarget(blockID string, target kit.FilePreviewTarget, projectRoot string) {
	fp := ex.ensureFilePreviewPane(blockID)
	ex.openPreviewTargetFromPane(blockID, fp, target, projectRoot)
}

func (ex *Controller) InitFilePreviewFloat(newBlockID, srcBlockID string) {
	if _, ok := ex.host.InitFilePreviewFloatMeta(newBlockID, srcBlockID); !ok {
		return
	}
	srcFP := ex.previews[srcBlockID]
	if srcFP == nil || srcFP.path == "" {
		return
	}
	fp := ex.ensureFilePreviewPane(newBlockID)
	fp.softWrap = srcFP.softWrap
	ex.openPreviewTargetFromPane(newBlockID, fp, kit.FilePreviewTarget{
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

func (ex *Controller) PauseAllVideoPreviews() {
	ex.pauseAllVideoPreviews()
}

func (ex *Controller) SyncTurnDiffPreviewPanes(sessionID, diff string) {
	ex.syncTurnDiffPreviewPanes(sessionID, diff)
}

func (ex *Controller) SyncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
	ex.syncFilePreviewAfterFileChange(sessionID, changes, completed)
}

func (ex *Controller) RenderFilePreviewBlock(c *ui.Context, opts RenderPreviewOpts) {
	blk, ok := ex.host.Block(opts.BlockID)
	if !ok {
		return
	}
	ex.renderFilePreviewBlock(c, opts.Theme, opts.Palette, opts.Metrics, &blk, opts.FadeContent, opts.PaneW)
}

func (ex *Controller) RenderMermaidBlock(c *ui.Context, p kit.Palette, b *markdown.CodeBlockView) {
	ex.renderMermaidBlock(c, p, b)
}

func (ex *Controller) HandlePreviewFindShortcut(blockID, op string) bool {
	fp := ex.previews[blockID]
	if fp == nil {
		return false
	}
	switch op {
	case "open":
		fp.edState.Run(editor.Find)
		return true
	case "next":
		fp.edState.Run(editor.FindNext)
		return true
	case "prev":
		fp.edState.Run(editor.FindPrevious)
		return true
	}
	return false
}

func (ex *Controller) IsMediaScrubberPreview(blockID string) bool {
	fp := ex.ensureFilePreviewPane(blockID)
	return fp != nil && (fp.kind == fileKindAudio || fp.kind == fileKindVideo)
}

func (ex *Controller) PreviewSnapshot(blockID string) (PreviewSnapshot, bool) {
	fp := ex.previews[blockID]
	if fp == nil {
		return PreviewSnapshot{}, false
	}
	return PreviewSnapshot{
		Path:                fp.path,
		ProjectRoot:         fp.projectRoot,
		ServerID:            fp.serverID,
		TurnDiffSessionID:   fp.turnDiffSessionID,
		LocalMediaPath:      fp.mediaView.localMediaPath,
		ErrText:             fp.errText,
		KindName:            fileKindSnapshotName(fp.kind),
		TargetLine:          fp.targetLine,
		TargetEndLine:       fp.targetEndLine,
		TargetCol:           fp.targetCol,
		LineCount:           fp.lineCount,
		TokenEstimate:       fp.tokenEstimate,
		FileSize:            fp.fileSize,
		Loading:             fp.loading,
		HasDiff:             fp.diffView.diffHasPayload,
		ShowingDiff:         fp.isShowingDiff(),
		SoftWrap:            fp.softWrap,
		Truncated:           fp.truncated,
		MarkdownPreviewMode: fp.mdView.mdPreviewMode,
	}, true
}

func fileKindSnapshotName(k fileContentKind) string {
	switch k {
	case fileKindEmpty:
		return "empty"
	case fileKindCode:
		return "code"
	case fileKindMarkdown:
		return "markdown"
	case fileKindImage:
		return "image"
	case fileKindAudio:
		return "audio"
	case fileKindVideo:
		return "video"
	case fileKindCSV:
		return "csv"
	case fileKindHTML:
		return "html"
	case fileKindPDF:
		return "pdf"
	case fileKindJSONL:
		return "jsonl"
	case fileKindNotebook:
		return "notebook"
	case fileKindPatch:
		return "patch"
	case fileKindSQLite:
		return "sqlite"
	case fileKindConfig:
		return "config"
	case fileKindEnv:
		return "env"
	case fileKindBinary:
		return "binary"
	case fileKindDirectory:
		return "directory"
	case fileKindNotFound:
		return "not_found"
	case fileKindError:
		return "error"
	default:
		return "unknown"
	}
}

func (ex *Controller) renderEmptyCard(c *ui.Context, p kit.Palette, _ locales.Messages, icon kit.IconRef, title, body string, actions func()) {
	kit.RenderFilePreviewEmptyCard(c, p, icon, title, body, actions)
}

func (ex *Controller) renderShellBtn(c *ui.Context, p kit.Palette, key string, icon kit.IconRef, label string, onClick func()) {
	kit.RenderPreviewShellButton(c, p, key, icon, label, onClick)
}
