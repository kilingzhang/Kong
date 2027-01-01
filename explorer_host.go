package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	companionui "kong/internal/ui/chat/companion"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) explorer() *explorer.Controller {
	if a.paneMaps.explorerCtrl == nil {
		a.paneMaps.explorerCtrl = explorer.New(&explorerHost{a: a})
	}
	return a.paneMaps.explorerCtrl
}

type explorerHost struct {
	a *app
}

func toExplorerBlockRef(blk *UIBlock) explorer.BlockRef {
	if blk == nil {
		return explorer.BlockRef{}
	}
	return explorer.BlockRef{
		ID:                   blk.ID,
		Kind:                 blk.Kind,
		ServerID:             blk.ServerID,
		ProjectID:            blk.ProjectID,
		SessionID:            blk.SessionID,
		FilePath:             blk.FilePath,
		TurnDiffSessionID:    blk.TurnDiffSessionID,
		ExplorerRoot:         blk.ExplorerRoot,
		ExplorerSelectedPath: blk.ExplorerSelectedPath,
		ExplorerExpanded:     blk.ExplorerExpanded,
		ExplorerShowHidden:   blk.ExplorerShowHidden,
		LastBoundsH:          blk.LastBounds.H,
	}
}

func (h *explorerHost) blockByID(blockID string) *UIBlock {
	if h.a == nil || h.a.layout == nil {
		return nil
	}
	return h.a.layout.Blocks[blockID]
}

// FilesystemPort

func (h *explorerHost) RuntimeReady() bool {
	return h.a != nil && h.a.winLifecycle.runtimeReady
}

func (h *explorerHost) UsesGatewayFS(serverID string) bool {
	return h.a.gwMgr().UsesGatewayFS(serverID)
}

func (h *explorerHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}

func (h *explorerHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
}

func (h *explorerHost) CallServerNode(ctx context.Context, serverID, method string, in, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, in, out)
}

func (h *explorerHost) PreviewNodeCaller(serverID string) previewfs.CallFunc {
	return func(ctx context.Context, method string, in, out any) error {
		err := h.a.gwMgr().CallServerNode(ctx, serverID, method, in, out)
		return err
	}
}

func (h *explorerHost) PreviewNodeFS(ctx context.Context, serverID string) previewfs.FS {
	return previewfs.NodeFS{
		Ctx:     ctx,
		Gateway: h.a.gateway(),
		NodeID:  h.a.gwMgr().TargetNodeID(serverID),
	}
}

func (h *explorerHost) ReadNodeFile(ctx context.Context, serverID string, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	return h.a.gwMgr().ReadNodeFile(ctx, serverID, ask, dst)
}

func (h *explorerHost) ReadNodeImage(ctx context.Context, serverID string, ask kongrpc.ImageAsk, dst io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	return h.a.gwMgr().ReadNodeImage(ctx, serverID, ask, dst)
}

func (h *explorerHost) FetchNodeMediaToCache(ctx context.Context, file pathfmt.MediaFile) (string, error) {
	return h.a.gwMgr().FetchNodeMediaToCache(ctx, file)
}

func (h *explorerHost) RemoteMediaStreamURL(serverID, path string) string {
	return h.a.gwMgr().RemoteMediaStreamURL(serverID, path)
}

func (h *explorerHost) RemoteVideoLook(ctx context.Context, serverID, path string) (kongproto.VideoLook, bool, error) {
	return h.a.gwMgr().RemoteVideoLook(ctx, serverID, path)
}

func (h *explorerHost) RemoteLightVideoURL(serverID, path string) string {
	return h.a.gwMgr().RemoteLightVideoURL(serverID, path)
}

func (h *explorerHost) RemoteVideoProgress(serverID, path string) explorer.VideoProgress {
	bps, here := h.a.gwMgr().RemoteMediaProgress(serverID, path)
	return explorer.VideoProgress{Bps: bps, Here: here}
}

func (h *explorerHost) ProxyNodeFile(ctx context.Context, w http.ResponseWriter, r *http.Request, serverID, remotePath string) error {
	return h.a.gwMgr().ProxyNodeFile(ctx, w, r, serverID, remotePath)
}

func (h *explorerHost) CachedPathForServer(serverID, absPath string) (pathfmt.PathStat, bool) {
	return h.a.gwMgr().AgentCachedPathForServer(serverID, absPath)
}

func (h *explorerHost) EvictCodeLinkStatCache(serverID, absPath string) bool {
	return h.a.gwMgr().EvictCodeLinkStatCache(serverID, absPath)
}

func (h *explorerHost) InvalidateCodeLinkCachesForServer(serverID string) {
	h.a.chatCtrl().InvalidateCodeLinkCachesForServer(serverID)
}

func (h *explorerHost) CacheRemoteAudioPath(key, localPath string) {
	h.a.voice().CacheRemoteAudioPath(key, localPath)
}

func (h *explorerHost) FileSaveItems(serverID, path string) []kit.ActionSheetItem {
	return h.a.otherFileSaveItems(serverID, path)
}

func (h *explorerHost) AttachContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, el, key, title, items)
}

// WorkspacePort

func (h *explorerHost) Block(blockID string) (explorer.BlockRef, bool) {
	blk := h.blockByID(blockID)
	if blk == nil {
		return explorer.BlockRef{}, false
	}
	return toExplorerBlockRef(blk), true
}

func (h *explorerHost) ExplorerBlocks() []explorer.BlockRef {
	if h.a == nil || h.a.layout == nil {
		return nil
	}
	var out []explorer.BlockRef
	for _, blk := range h.a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindExplorer {
			out = append(out, toExplorerBlockRef(blk))
		}
	}
	return out
}

func (h *explorerHost) ServerLabel(serverID string) string { return h.a.gwMgr().ServerLabel(serverID) }
func (h *explorerHost) FileServers(blockID, path string) (serverID, other string) {
	return h.a.chatCtrl().FileServers(blockID, path)
}

func (h *explorerHost) SelectedProjectID() string {
	return h.a.chatCtrl().State.SidebarSearch.SelectedProjectID
}

func (h *explorerHost) FindProject(projectID string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(projectID)
}

func (h *explorerHost) FindSession(sessionID string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(sessionID)
}

func (h *explorerHost) OpenFileInRightPanel(rpID, projectRoot string, target kit.FilePreviewTarget) bool {
	return h.a.wsCtrl().OpenFileInRightPanel(rpID, projectRoot, target)
}

func (h *explorerHost) ShowOpenFileTab(blockID, projectRoot string, target kit.FilePreviewTarget) bool {
	ws := h.a.wsCtrl()
	return ws.ShowOpenFileTab(ws.RightPanelOwningSubBlock(blockID), projectRoot, target)
}

func (h *explorerHost) HeldKeys() ui.Modifiers { return h.a.heldKeys }
func (h *explorerHost) WebLinkWorksOutside(serverID, rawURL string) bool {
	return h.a.subsystems.browser.WorksOutside(serverID, rawURL)
}
func (h *explorerHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Host == "" ||
		(!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return false
	}
	target := u.String()
	h.a.postHubUIUpdate(func() {
		h.a.openInternalBrowserURL(anchorBlockID, serverID, target)
	})
	return true
}
func (h *explorerHost) OpenWebRoute(serverID string) (kit.WebRoute, bool) {
	lease, ok := h.a.subsystems.browser.OpenRoute(serverID)
	if !ok {
		return nil, false
	}
	return lease, true
}

func (h *explorerHost) EnterPhoneThreadView() {
	h.a.wsCtrl().EnterPhoneThreadView()
}

func (h *explorerHost) EnsureRightPanel(sourceBlockID string) (rpID, sourceID string, ok bool) {
	ws := h.a.wsCtrl()
	wl := ws.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return "", "", false
	}
	src := wl.Blocks[sourceBlockID]
	if rpID = ws.RightPanelOwningSubBlock(sourceBlockID); rpID == "" {
		anchorID := sourceBlockID
		if src == nil {
			anchorID = win.FocusedBlockID
		}
		rpID = ws.EnsureWorkspaceRightPanelOpen(anchorID)
	}
	if src == nil {
		src = wl.Blocks[rpID]
	}
	if src == nil {
		return "", "", false
	}
	return rpID, src.ID, true
}

func (h *explorerHost) OpenRightPanelExplorer(sourceBlockID, rootOverride, serverID string) (string, bool) {
	rpID, _, ok := h.EnsureRightPanel(sourceBlockID)
	if !ok {
		return "", false
	}
	ws := h.a.wsCtrl()
	surfID := ws.OpenRightPanelSurfaceInPane(rpID, sourceBlockID, rpKindFiles, "", nil)
	var blk *UIBlock
	for _, s := range ws.EnsureRightPanelPane(rpID).Surfaces {
		if s.ID == surfID {
			blk = ws.EnsureLayout().Blocks[s.SubBlockID]
		}
	}
	if blk == nil {
		return "", false
	}
	if root := strings.TrimSpace(rootOverride); root != "" {
		cleanRoot := kit.CleanRemoteOrLocalPath(root)
		blk.ServerID = normalizeServerID(serverID)
		blk.ProjectID = ""
		blk.SessionID = ""
		if blk.ExplorerRoot != cleanRoot {
			blk.ExplorerRoot = cleanRoot
			blk.ExplorerSelectedPath = ""
			blk.ExplorerExpanded = make(map[string]bool)
		} else if blk.ExplorerExpanded == nil {
			blk.ExplorerExpanded = make(map[string]bool)
		}
		return blk.ID, true
	}
	// Otherwise the tab shows the thread's own folder (its worktree when it has
	// one), keeping expanded folders while that folder is unchanged.
	wl := ws.EnsureLayout()
	anchor := ws.ResolveRightPanelOwnerChat(wl, wl.Blocks[rpID])
	if anchor == nil {
		anchor = wl.Blocks[sourceBlockID]
	}
	sid, root, proj, hasProj := ws.AgentBlockEffectiveServerAndRoot(anchor)
	if root != blk.ExplorerRoot || blk.ExplorerExpanded == nil {
		blk.ExplorerExpanded = make(map[string]bool)
	}
	blk.ServerID = sid
	blk.ExplorerRoot = root
	blk.ProjectID = ""
	if hasProj {
		blk.ProjectID = proj.ID
	}
	return blk.ID, true
}

func (h *explorerHost) EnsureRightPanelSplitViewerWidth(rpID string) {
	h.a.wsCtrl().EnsureRightPanelSplitViewerWidth(rpID)
}

func (h *explorerHost) EnsureRightPanelSplitViewerWidthForPane(explorerBlockID string) {
	ws := h.a.wsCtrl()
	if rpID := ws.RightPanelOwningSubBlock(explorerBlockID); rpID != "" {
		ws.EnsureRightPanelSplitViewerWidth(rpID)
	}
}

func (h *explorerHost) AddRecentDocument(path string) {
	if h.RuntimeReady() && strings.TrimSpace(path) != "" {
		_ = mygo.App.AddRecentDocument(path)
	}
}

func (h *explorerHost) SetExplorerServerID(blockID, serverID string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ServerID = serverID
	}
}

func (h *explorerHost) SetExplorerRoot(blockID, rootPath string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ExplorerRoot = rootPath
	}
	ws := h.a.wsCtrl()
	if wb := ws.WorkbenchContainingBlock(blockID); wb != nil && wb.Mode == kit.WorkbenchModeHost && (wb.RootPath == "" || wb.RootPath == "~") {
		wb.RootPath = rootPath
		if rpBlk := ws.FindBlockIncludingHidden(wb.BlockID); rpBlk != nil {
			rpBlk.ExplorerRoot = rootPath
		}
		if wb.DockedChatID != "" {
			if chatBlk := ws.FindBlockIncludingHidden(wb.DockedChatID); chatBlk != nil {
				chatBlk.ExplorerRoot = rootPath
			}
		}
	}
}

func (h *explorerHost) SetExplorerExpanded(blockID string, expanded map[string]bool) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ExplorerExpanded = expanded
	}
}

func (h *explorerHost) ToggleExplorerExpanded(blockID, path string) bool {
	blk := h.blockByID(blockID)
	if blk == nil {
		return false
	}
	if blk.ExplorerExpanded == nil {
		blk.ExplorerExpanded = make(map[string]bool)
	}
	if blk.ExplorerExpanded[path] {
		delete(blk.ExplorerExpanded, path)
		return false
	}
	blk.ExplorerExpanded[path] = true
	return true
}

func (h *explorerHost) ToggleExplorerShowHidden(blockID string) bool {
	blk := h.blockByID(blockID)
	if blk == nil {
		return false
	}
	blk.ExplorerShowHidden = !blk.ExplorerShowHidden
	return blk.ExplorerShowHidden
}

func (h *explorerHost) SetExplorerSelectedPath(blockID, path string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ExplorerSelectedPath = path
	}
}

func pathWithinExplorerRoot(root, target string) bool {
	return kit.PathWithinBase(root, target)
}

func (h *explorerHost) RevealFileInExplorer(sourceBlockID, projectRoot, targetPath, serverID string) {
	if strings.TrimSpace(targetPath) == "" {
		return
	}
	targetClean := kit.CleanRemoteOrLocalPath(targetPath)
	if src := h.blockByID(sourceBlockID); src != nil && src.Kind == blockKindExplorer {
		curRoot := h.a.explorer().ExplorerRoot(src.ID)
		if pathWithinExplorerRoot(curRoot, targetClean) {
			h.a.explorer().RevealPathInExplorer(src.ID, targetClean)
			return
		}
	}
	rootOverride := ""
	ws := h.a.wsCtrl()
	wl := ws.EnsureLayout()
	rpID, sourceID, ok := h.EnsureRightPanel(sourceBlockID)
	if !ok {
		return
	}
	if serverID == "" {
		serverID, _ = h.FileServers(sourceID, targetClean)
	}
	var existingRoot string
	if rp := ws.EnsureRightPanelPane(rpID); rp != nil {
		for _, s := range rp.Surfaces {
			if s.Kind == rpKindFiles && s.SubBlockID != "" {
				existingRoot = h.a.explorer().ExplorerRoot(s.SubBlockID)
				break
			}
		}
	}
	anchor := ws.ResolveRightPanelOwnerChat(wl, wl.Blocks[rpID])
	if anchor == nil {
		anchor = wl.Blocks[sourceBlockID]
	}
	_, anchorRoot, _, _ := ws.AgentBlockEffectiveServerAndRoot(anchor)
	switch {
	case pathWithinExplorerRoot(existingRoot, targetClean):
		rootOverride = ""
	case pathWithinExplorerRoot(anchorRoot, targetClean):
		rootOverride = ""
	case pathWithinExplorerRoot(projectRoot, targetClean):
		rootOverride = kit.CleanRemoteOrLocalPath(projectRoot)
	default:
		rootOverride = kit.RemotePathDir(targetClean)
	}
	expID, ok := h.OpenRightPanelExplorer(sourceBlockID, rootOverride, serverID)
	if !ok || expID == "" {
		return
	}
	h.a.explorer().RevealPathInExplorer(expID, targetClean)
	h.RecordWorkspaceNav()
	h.a.invalidateAllWindows()
}

func (h *explorerHost) SetFilePreviewBlockMeta(blockID, serverID, filePath, turnDiffSessionID string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ServerID = serverID
		blk.FilePath = filePath
		blk.TurnDiffSessionID = turnDiffSessionID
	}
	h.a.wsCtrl().SyncRightPanelFileTab(blockID, filePath)
}

func (h *explorerHost) RecordWorkspaceNav() {
	h.a.chatCtrl().RecordWorkspaceNav()
}

func (h *explorerHost) PostUIUpdate(fn func()) {
	h.a.postHubUIUpdate(fn)
}

func (h *explorerHost) InvalidateAllWindows() {
	h.a.invalidateAllWindows()
}

// MediaAndMarkdownPort

func (h *explorerHost) MainWindow() *mygo.Window {
	return h.a.win
}

func (h *explorerHost) OpenImagePreview(view explorer.PictureView) {
	opts := mediaui.ImagePreviewOpenOpts{
		Label:   view.Label,
		Src:     view.Src,
		Width:   view.Width,
		Height:  view.Height,
		Size:    view.Size,
		GIFData: view.GIFData,
		File:    kit.FileToSave{ServerID: view.ServerID, Path: view.Path},
	}
	if view.Small {
		opts.LoadFullRes = func(ctx context.Context) (ui.ImageSource, int64, []byte) {
			return h.a.originalImage(ctx, view.ServerID, view.Path)
		}
	}
	h.a.media().OpenImagePreview(opts)
}

func (h *explorerHost) OpenVideoLightbox(opts explorer.VideoLightboxOpts) {
	h.a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
		Title:          opts.Title,
		Path:           opts.Path,
		Size:           opts.Size,
		BlockID:        opts.BlockID,
		BaseDir:        opts.BaseDir,
		Borrowed:       opts.Borrowed,
		BorrowedReturn: opts.OnReturn,
		WaitDetail:     opts.WaitDetail,
		Loaded:         opts.Loaded,
	})
}

func (h *explorerHost) IsVideoLightboxPlayer(player *ui.VideoPlayer) bool {
	return h.a.media().IsVideoPlayerInLightbox(player)
}

func (h *explorerHost) ReleaseBorrowedVideoPlayer(player *ui.VideoPlayer) {
	h.a.media().ReleaseBorrowedExplorerPlayer(player)
}

func (h *explorerHost) SwapVideoLightboxPlayer(old, player *ui.VideoPlayer) {
	h.a.media().SwapBorrowedPlayer(old, player)
}

func (h *explorerHost) PauseInlineMarkdownVideo() {
	h.a.markdown().PauseInlineVideo()
}

func (h *explorerHost) ProbeAudioMeta(source string) explorer.AudioMeta {
	return explorer.AudioMeta(h.a.voice().ProbeAudioMeta(source))
}

func (h *explorerHost) AudioPlaybackState(source string) (active, playing bool, pos, dur time.Duration, errMsg string) {
	return h.a.voice().AudioPlaybackState(source)
}

func (h *explorerHost) ToggleAudioPlayback(source string) {
	h.a.voice().ToggleAudioPlayback(source)
}

func (h *explorerHost) SeekAudioPlayback(frac float64) {
	h.a.voice().SeekAudioPlayback(frac)
}

func (h *explorerHost) StopAudioPlayback() {
	h.a.voice().StopAudioPlayback()
}

func (h *explorerHost) ScheduleAudioPlaybackRefresh(c *ui.Context, disableMotion bool) {
	h.a.chatCtrl().AgentScheduleAudioPlaybackRefresh(c, disableMotion)
}

func (h *explorerHost) NewMarkdownImageLoader(serverID, baseDir string, remoteFS bool) func(string) (ui.ImageSource, error) {
	return h.a.newMarkdownImageLoader([]string{serverID}, baseDir, remoteFS, false)
}

func (h *explorerHost) ConfigureMarkdownRichTokens(opts *markdown.Options, getServices func() ui.Services, getTx func() locales.Messages, dark bool, p kit.Palette) {
	h.a.markdown().ConfigureRichTokens(opts, getServices, getTx, dark, p)
}

func (h *explorerHost) ConfigureMarkdownCodeBlock(opts *markdown.Options, sourceBlockID string) {
	h.a.markdown().ConfigureCodeBlock(opts, sourceBlockID)
}

func (h *explorerHost) ConfigureMarkdownMediaBlock(opts *markdown.Options, serverID, sourceBlockID, baseDir string, remoteFS bool, whole func() string) {
	h.a.markdown().ConfigureMediaBlock(opts, markdownui.MediaBlockArgs{
		ServerID: serverID, BlockID: sourceBlockID, BaseDir: baseDir, RemoteFS: remoteFS, Whole: whole,
	})
}

func (h *explorerHost) FilePreviewMarkdownMaxWidth(paneW float32) float32 {
	return h.a.filePreviewMarkdownMaxWidth(paneW)
}

func (h *explorerHost) AgentChatColumnMaxWidth(canvasW float32) float32 {
	return h.a.agentChatColumnMaxWidth(canvasW)
}

func (h *explorerHost) EstimatedCanvasWidth(c *ui.Context) float32 {
	return h.a.wsCtrl().EstimatedCanvasWidth(c)
}

// ShellChromePort

func (h *explorerHost) IsDesktopPlatform() bool {
	return h.a.wsCtrl().IsDesktopPlatform()
}

func (h *explorerHost) IsCompactViewport() bool {
	return h.a.viewport.IsCompact()
}

func (h *explorerHost) IsPhoneWorkspace() bool {
	return h.a.wsCtrl().NavA.PhoneWorkspace
}

func (h *explorerHost) UseTouchUI(c *ui.Context) bool {
	return h.a.wsCtrl().UseTouchUI(c)
}

func (h *explorerHost) TouchControlSize(c *ui.Context, standard float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, standard)
}

func (h *explorerHost) TouchHapticSelection(c *ui.Context) {
	h.a.wsCtrl().TouchHapticSelection(c)
}

func (h *explorerHost) MotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}

func (h *explorerHost) PillMotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}

func (h *explorerHost) Language() string {
	return h.a.prefs.Interface.Language
}

func (h *explorerHost) Tx(c *ui.Context) locales.Messages {
	return h.a.tx(c)
}

func (h *explorerHost) Msg() locales.Messages {
	return h.a.msg()
}

func (h *explorerHost) ThemePalette(dark bool, p kit.Palette) kit.Palette {
	return h.a.themePalette(dark, p)
}

func (h *explorerHost) ChatTones(t *ui.Theme, p kit.Palette) kit.PreviewTones {
	return kit.PreviewTones(h.a.agentChatTones(t, p))
}

func (h *explorerHost) CardColors(t *ui.Theme, p kit.Palette, tones kit.PreviewTones) kit.PreviewCardColors {
	return kit.PreviewCardColors(h.a.agentCardColors(t, p, agentTones(tones)))
}

func (h *explorerHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}

func (h *explorerHost) InactivePaneSurface(t *ui.Theme, p kit.Palette) ui.Color {
	_, _, inactive, _ := h.a.mainSurfaces(t, p)
	return inactive
}

func (h *explorerHost) UIFontFamily() string {
	return h.a.uiFontFamily()
}

func (h *explorerHost) MonoFontFamily() string {
	return h.a.monoFontFamily()
}

func (h *explorerHost) MonoFontFamilyPref() string {
	return h.a.prefs.Interface.MonoFontFamily
}

func (h *explorerHost) ContentFontSize() float32 {
	return h.a.contentFontSize()
}

func (h *explorerHost) ContentFontDelta() float32 {
	return h.a.contentFontDelta()
}

func (h *explorerHost) ScaledCardMonoFont(base float32) float32 {
	return h.a.scaledCardMonoFont(base)
}

func (h *explorerHost) ProseLineHeight() float32 {
	return h.a.proseLineHeight()
}

func (h *explorerHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}

func (h *explorerHost) AttachPanelSelectable(c *ui.Context, blockID string, source kit.TextSelectionSource, el ui.Element) {
	h.a.chatCtrl().AttachPanelSelectable(c, blockID, source, el)
}

func (h *explorerHost) SyncPanelEditorSelection(c *ui.Context, blockID string, source kit.TextSelectionSource, ed *editor.State, edEl ui.Element) {
	h.a.chatCtrl().SyncPanelEditorSelection(c, blockID, source, ed, edEl)
}

func (h *explorerHost) CanAddToChat(blockID string) bool {
	chats := h.a.chatCtrl()
	return chats.FileChatTarget(blockID) != nil || chats.Host.CanSummonWorkbenchChatForBlock(blockID)
}

func (h *explorerHost) PanelSelection(blockID string) (kit.TextSelectionSource, string, bool) {
	return h.a.chatCtrl().PanelSelection(blockID)
}

func (h *explorerHost) AddToChat(c *ui.Context, blockID string, source kit.TextSelectionSource, text string) {
	chats := h.a.chatCtrl()
	target := chats.FileChatTarget(blockID)
	if target == nil {
		target = chats.Host.SummonWorkbenchChatForBlock(blockID)
	}
	if target == nil {
		return
	}
	// Adding a file reference and annotating it are one action: the comment
	// editor opens on the citation that was just inserted.
	chats.AddFileToChatAndComment(c, target, source, text, ui.Rect{})
}

var _ explorer.Host = (*explorerHost)(nil)

func (a *app) companion() *companionui.Controller {
	if a.subsystems.companion == nil {
		a.subsystems.companion = companionui.NewController(&companionHost{a: a})
	}
	return a.subsystems.companion
}

type companionHost struct {
	a *app
}

func (h *companionHost) LocalServerID() string { return localServerID }
func (h *companionHost) SplitServerEntityID(id string) (string, string) {
	return splitServerEntityID(id)
}
func (h *companionHost) ServerGenFor(serverID string) uint64 {
	return h.a.gwMgr().ServerGenFor(serverID)
}
func (h *companionHost) EnsureServerReadyForAction(sid string) {
	h.a.gwMgr().EnsureServerReadyForAction(sid)
}
func (h *companionHost) CallAgentRPC(ctx context.Context, serverID, method string, params, out any) error {
	_, err := h.a.gwMgr().CallAgentRPC(ctx, serverID, method, params, out)
	return err
}
func (h *companionHost) RunAgentRPC(fn func()) { h.a.gwMgr().RunAgentRPC(fn) }
func (h *companionHost) RunMain(fn func())     { h.a.chatCtrl().AgentRunMain(fn) }
func (h *companionHost) RuntimeReady() bool    { return h.a.winLifecycle.runtimeReady }

func (h *companionHost) FindSession(sessionID string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(sessionID)
}
func (h *companionHost) FindSessionAny(sessionID string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSessionAny(sessionID)
}
func (h *companionHost) AllSessions() []agentproto.Session {
	return h.a.chatCtrl().State.Index.Sessions
}
func (h *companionHost) SessionViewSnapshot(sessionID string) companionui.SessionStatusSnapshot {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return companionui.SessionStatusSnapshot{}
	}
	return companionui.SessionStatusSnapshot{
		Status:                  sv.Status,
		ActiveTurnID:            sv.ActiveTurnID,
		SideChatCompletedTurnID: sv.SideChatCompletedTurnID,
		HasItems:                len(sv.Items) > 0,
		QueuedTurnCount:         len(sv.Sched.QueuedTurns),
		PendingRequests:         sv.PendingRequests,
	}
}
func (h *companionHost) DeleteSession(sessionID string) { h.a.chatCtrl().AgentDeleteSession(sessionID) }
func (h *companionHost) RecordMutationAgentIndex(serverID string, snap *agentproto.IndexSnapshot) {
	h.a.gwMgr().RecordMutationAgentIndex(serverID, snap)
}
func (h *companionHost) ApplySideChatClose(serverID, sessionID string, snap *agentproto.IndexSnapshot, deleted bool) {
	if !deleted {
		return
	}
	h.a.chatCtrl().AgentCleanupSessionPastedImages(sessionID)
	h.a.closeTerminalsForSession(sessionID)
	delete(h.a.chatCtrl().State.Sessions, sessionID)
	h.a.gwMgr().RecordMutationAgentIndex(serverID, snap)
	h.a.chatCtrl().PruneStaleBlockSessions()
	h.a.chatCtrl().SyncAgentAttachments()
	h.a.invalidateAllWindows()
}
func (h *companionHost) ApplySideChatPromote(serverID, sessionID string, snap *agentproto.IndexSnapshot, rehydrate bool) {
	h.a.gwMgr().RecordMutationAgentIndex(serverID, snap)
	h.a.chatCtrl().PruneStaleBlockSessions()
	h.a.chatCtrl().BindActivePaneToSession(sessionID)
	if rehydrate {
		h.a.chatCtrl().AgentRehydrateSessionWithReset(sessionID, false)
	}
	h.a.invalidateAllWindows()
}

func (h *companionHost) BlockByID(blockID string) (companionui.BlockRef, bool) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return companionui.BlockRef{}, false
	}
	return toCompanionBlockRef(blk), true
}
func (h *companionHost) FindBlockIncludingHidden(blockID string) (companionui.BlockRef, bool) {
	blk := h.a.wsCtrl().FindBlockIncludingHidden(blockID)
	if blk == nil {
		return companionui.BlockRef{}, false
	}
	return toCompanionBlockRef(blk), true
}
func (h *companionHost) AllLayoutBlocks() []companionui.BlockRef {
	wl := h.a.wsCtrl().EnsureLayout()
	out := make([]companionui.BlockRef, 0, len(wl.Blocks))
	for _, blk := range wl.Blocks {
		if blk != nil {
			out = append(out, toCompanionBlockRef(blk))
		}
	}
	return out
}
func (h *companionHost) WindowContainingBlock(blockID string) (string, []string, bool) {
	win := h.a.wsCtrl().EnsureLayout().WindowContainingBlock(blockID)
	if win == nil {
		return "", nil, false
	}
	return win.ID, kit.LeafBlockIDsInWindow(win), true
}
func (h *companionHost) ActiveWindowID() string {
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil {
		return ""
	}
	return win.ID
}
func (h *companionHost) SetActiveWindowID(windowID string) {
	h.a.wsCtrl().EnsureLayout().ActiveWindowID = windowID
}
func findWorkspaceWindowByID(wl *workspaceLayout, windowID string) *WorkspaceWindow {
	if wl == nil || windowID == "" {
		return nil
	}
	for _, w := range wl.Windows {
		if w != nil && w.ID == windowID {
			return w
		}
	}
	return nil
}

func (h *companionHost) WindowZoomedBlockID(windowID string) string {
	if win := findWorkspaceWindowByID(h.a.wsCtrl().EnsureLayout(), windowID); win != nil {
		return win.ZoomedBlockID
	}
	return ""
}
func (h *companionHost) ClearWindowZoom(windowID string) {
	if win := findWorkspaceWindowByID(h.a.wsCtrl().EnsureLayout(), windowID); win != nil {
		win.ZoomedBlockID = ""
	}
}
func (h *companionHost) UnzoomWindowExcept(windowID, keepBlockID string) {
	if win := findWorkspaceWindowByID(h.a.wsCtrl().EnsureLayout(), windowID); win != nil && win.ZoomedBlockID != "" && win.ZoomedBlockID != keepBlockID {
		win.ZoomedBlockID = ""
	}
}
func (h *companionHost) BlockOwnerSlot(blockID string) (string, string, bool, bool) {
	return h.a.wsCtrl().BlockOwnerSlot(h.a.wsCtrl().EnsureLayout().Blocks[blockID])
}
func (h *companionHost) MarkCompanionBlockOwner(blockID, rootSessionID, rootBlockID string) {
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		blk.Companion = true
		h.a.wsCtrl().SetAuxiliaryBlockOwner(blk, rootSessionID, rootBlockID)
	}
}
func (h *companionHost) FocusWorkspaceBlock(windowID, blockID string) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	return wl.FocusWorkspaceBlock(findWorkspaceWindowByID(wl, windowID), blockID)
}
func (h *companionHost) SwitchBlockSession(blockID, sessionID string) {
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		h.a.chatCtrl().SwitchBlockSession(blk, sessionID)
	}
}
func (h *companionHost) ResetAndSwitchBlockSession(blockID, sessionID string) {
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		blk.SessionID = ""
		h.a.chatCtrl().SwitchBlockSession(blk, sessionID)
	}
}
func (h *companionHost) SetBlockSideChatTabs(blockID string, tabs []string) {
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		blk.SideChatTabs = tabs
	}
}
func (h *companionHost) SplitCompanionChatRight(windowID, rootBlockID, rootSessionID, childSessionID string) (string, bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	newID := wl.SplitBlockSideWithPercent(rootBlockID, "right", blockKindAgentChat, 62)
	newBlk := wl.Blocks[newID]
	if newBlk == nil {
		return "", false
	}
	newBlk.Companion = true
	h.a.wsCtrl().SetAuxiliaryBlockOwner(newBlk, rootSessionID, rootBlockID)
	newBlk.SideChatTabs = []string{childSessionID}
	return newID, true
}
func (h *companionHost) CloseBlockWithReplacement(windowID, blockID string) bool {
	return h.a.wsCtrl().EnsureLayout().CloseBlockWithReplacement(blockID, true)
}
func (h *companionHost) ToggleZoomBlock(blockID string) {
	h.a.wsCtrl().EnsureLayout().ToggleZoom(blockID)
}
func (h *companionHost) BindActivePaneToSession(sessionID string) {
	h.a.chatCtrl().BindActivePaneToSession(sessionID)
}
func (h *companionHost) BindWorkspaceChat(rootID, preferredParentBlockID string) string {
	if blk := h.a.chatCtrl().BindWorkspaceChat(rootID, preferredParentBlockID); blk != nil {
		return blk.ID
	}
	return ""
}
func (h *companionHost) ChatBlockForSessionInWindow(windowID, rootID string) string {
	if blk := h.a.chatCtrl().ChatBlockForSessionInWindow(findWorkspaceWindowByID(h.a.wsCtrl().EnsureLayout(), windowID), rootID); blk != nil {
		return blk.ID
	}
	return ""
}
func (h *companionHost) FindRightPanelSideChat(sideChatID string) (string, string, string, string, bool) {
	win, rpBlk, rp, surf, subBlk := h.a.wsCtrl().FindRightPanelSideChat(sideChatID)
	if win == nil || rpBlk == nil || rp == nil || surf == nil || subBlk == nil {
		return "", "", "", "", false
	}
	return win.ID, rpBlk.ID, surf.ID, subBlk.ID, true
}
func (h *companionHost) OpenRightPanelSurface(parentBlockID, sideChatID string) string {
	return h.a.wsCtrl().OpenRightPanelSurface(parentBlockID, rpKindSideChat, sideChatID)
}
func (h *companionHost) ActivateRightPanelSideChat(winID, rpBlockID, surfID, subBlockID string) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := findWorkspaceWindowByID(wl, winID)
	rp := h.a.wsCtrl().RightPanels[rpBlockID]
	if win == nil || rp == nil {
		return false
	}
	wl.ActiveWindowID = win.ID
	if !wl.FocusWorkspaceBlock(win, rpBlockID) {
		return false
	}
	rp.ActiveSurfaceID = surfID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != rpBlockID {
		win.ZoomedBlockID = ""
	}
	h.a.chatCtrl().State.EnsurePaneView(subBlockID).CompFocus.ComposerHandle.Focus()
	h.a.chatCtrl().RecordWorkspaceNav()
	h.a.chatCtrl().SyncAgentAttachments()
	h.a.invalidateAllWindows()
	return true
}
func (h *companionHost) CloseRightPanelForSubBlock(subBlockID string) {
	if rpID := h.a.wsCtrl().RightPanelOwningSubBlock(subBlockID); rpID != "" {
		if rp := h.a.wsCtrl().RightPanels[rpID]; rp != nil {
			for _, s := range rp.Surfaces {
				if s.SubBlockID == subBlockID {
					h.a.wsCtrl().CloseRightPanelSurface(rpID, rp, s.ID)
					return
				}
			}
		}
	}
}
func (h *companionHost) RightPanelOwningSubBlock(subBlockID string) string {
	return h.a.wsCtrl().RightPanelOwningSubBlock(subBlockID)
}
func (h *companionHost) FocusPaneComposer(blockID string) {
	h.a.chatCtrl().State.EnsurePaneView(blockID).CompFocus.ComposerHandle.Focus()
}
func (h *companionHost) RecordWorkspaceNav()   { h.a.chatCtrl().RecordWorkspaceNav() }
func (h *companionHost) SyncAgentAttachments() { h.a.chatCtrl().SyncAgentAttachments() }
func (h *companionHost) SideChatDeleteConfirm() *companionui.SideChatDeleteConfirm {
	return &h.a.chatCtrl().State.MediaModals.SideChatDeleteConfirm
}

var _ companionui.Host = (*companionHost)(nil)
