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
	known     seen[knownFolder]
	knownGit  map[pathAt]explorerGitMarks
	// noAhead are the servers that cannot list folders ahead yet.
	noAhead map[string]bool
	files   seen[*fileCopy]
	// docTranslationOnly is how the reader last chose to read translated
	// documents, nil until they did.
	docTranslationOnly *bool
}

func New(host Host) *Controller {
	return &Controller{
		host:      host,
		explorers: make(map[string]*explorerPane),
		previews:  make(map[string]*filePreviewPane),
		known:     newSeen[knownFolder](knownEntries),
		knownGit:  make(map[pathAt]explorerGitMarks),
		noAhead:   make(map[string]bool),
		files:     newKnownFiles(),
	}
}

func inlinePreviewBlockID(explorerBlockID string) string {
	return explorerBlockID + "#preview"
}

func (ex *Controller) DestroyExplorerPane(blockID string) {
	ex.destroyExplorerPane(blockID)
	ex.destroyFilePreviewPane(inlinePreviewBlockID(blockID))
}

func (ex *Controller) RefreshExplorerPane(blockID string) {
	ex.refreshExplorerPane(blockID)
}

func (ex *Controller) RevealPathInExplorer(blockID, targetPath string) {
	ex.revealPathInExplorer(blockID, targetPath)
}

func (ex *Controller) HandleExplorerFindShortcut(blockID, op string) bool {
	return ex.handleExplorerFindShortcut(blockID, op)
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

func (ex *Controller) OpenExplorerInWorkspace(sourceBlockID, rootOverride string) {
	ex.openExplorerInWorkspace(sourceBlockID, rootOverride)
}

func (ex *Controller) OpenSystemPath(targetPath string, isDir bool) {
	ex.openSystemPath(targetPath, isDir)
}

func (ex *Controller) RetryDisconnectedExplorers(serverID string) {
	ex.retryDisconnectedExplorers(serverID)
}

// RetryAllDisconnectedExplorers is for this app's own connection being back,
// and with it every computer it reaches.
func (ex *Controller) RetryAllDisconnectedExplorers() {
	servers := map[string]bool{kit.LocalServerID: true}
	for _, blk := range ex.host.ExplorerBlocks() {
		servers[kit.NormalizeServerID(ex.explorerServerID(&blk))] = true
	}
	for _, fp := range ex.previews {
		servers[kit.NormalizeServerID(fp.serverID)] = true
	}
	for server := range servers {
		ex.retryDisconnectedExplorers(server)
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
	ex.renderExplorerBlock(c, opts.Theme, opts.Palette, &blk, opts.FadeContent, opts.PaneW)
}

func (ex *Controller) DestroyFilePreviewPane(blockID string) {
	ex.destroyFilePreviewPane(blockID)
}

func (ex *Controller) DetachPreviewMedia(blockID string) {
	for _, id := range []string{blockID, inlinePreviewBlockID(blockID)} {
		if fp := ex.previews[id]; fp != nil {
			fp.closeVideoPlayer(ex)
			fp.closeDocView()
		}
	}
}

func (ex *Controller) OpenFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget) {
	ex.openFilePreviewFromBlock(sourceBlockID, projectRoot, target)
}

func (ex *Controller) OpenPreviewTarget(blockID string, target kit.FilePreviewTarget, projectRoot string) {
	fp := ex.ensureFilePreviewPane(blockID)
	ex.openPreviewTargetFromPane(blockID, fp, target, projectRoot)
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
	ex.renderFilePreviewBlock(c, opts.Theme, opts.Palette, &blk, opts.FadeContent, opts.PaneW)
}

func (ex *Controller) RenderMermaidBlock(c *ui.Context, p kit.Palette, b *markdown.CodeBlockView) {
	ex.renderMermaidBlock(c, p, b)
}

func (ex *Controller) HandlePreviewFindShortcut(blockID, op string) bool {
	fp := ex.previews[blockID]
	if fp == nil || fp.edState.Buffer == nil {
		return false
	}
	if op == "open" && fp.kind == fileKindMarkdown && fp.mdView.mdPreviewMode {
		fp.mdView.mdPreviewMode = false
		fp.diffView.diffViewMode = false
	}
	switch op {
	case "open":
		fp.edState.Run(editor.Find)
		ex.host.InvalidateAllWindows()
		return true
	case "next":
		fp.edState.Run(editor.FindNext)
		ex.host.InvalidateAllWindows()
		return true
	case "prev":
		fp.edState.Run(editor.FindPrevious)
		ex.host.InvalidateAllWindows()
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
		Loading:             fp.load.waiting || fp.partly(),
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
	case fileKindAsset:
		return "asset"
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
