package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	companionui "kong/internal/ui/chat/companion"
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

func (h *explorerHost) CallServerNode(ctx context.Context, serverID, method string, in, out any) (uint64, error) {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, in, out)
}

func (h *explorerHost) PreviewNodeCaller(serverID string) previewfs.CallFunc {
	return func(ctx context.Context, method string, in, out any) error {
		_, err := h.a.gwMgr().CallServerNode(ctx, serverID, method, in, out)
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

func (h *explorerHost) ReadNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) ([]byte, int64, bool, error) {
	return h.a.gwMgr().ReadNodeFileBytes(ctx, serverID, path, maxBytes)
}

func (h *explorerHost) ReadNodeFileBytesFast(ctx context.Context, serverID, path string, size, maxBytes int64) ([]byte, error) {
	return h.a.gwMgr().ReadNodeFileBytesFast(ctx, serverID, path, size, maxBytes)
}

func (h *explorerHost) FetchNodeMediaToCache(ctx context.Context, serverID, remotePath string, size int64, modTime time.Time, maxBytes int64, fallbackExt string) (string, error) {
	return h.a.gwMgr().FetchNodeMediaToCache(ctx, serverID, remotePath, size, modTime, maxBytes, fallbackExt)
}

func (h *explorerHost) RemoteMediaStreamURL(serverID, path string) string {
	return h.a.gwMgr().RemoteMediaStreamURL(serverID, path)
}

func (h *explorerHost) CachedFileExists(absPath string) bool {
	return h.a.gwMgr().AgentCachedFileExists(absPath)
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

func (h *explorerHost) BlockWorkspaceServerID(blockID string) string {
	return h.a.blockWorkspaceServerIDByID(blockID)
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

func (h *explorerHost) RightPanelOwningSubBlock(blockID string) string {
	return h.a.wsCtrl().RightPanelOwningSubBlock(blockID)
}

func (h *explorerHost) OpenFileInRightPanel(rpID, projectRoot string, target kit.FilePreviewTarget) bool {
	return h.a.wsCtrl().OpenFileInRightPanel(rpID, projectRoot, target)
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

func (h *explorerHost) EnterPhoneThreadView() {
	h.a.wsCtrl().EnterPhoneThreadView()
}

func (h *explorerHost) EnsureTiledFilePreviewBlock(sourceBlockID string) (blockID, defaultServerID string, ok bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return "", "", false
	}
	var tiled *WindowLayer
	for _, l := range win.Layers {
		if l.Kind == layerKindTiled {
			tiled = l
			break
		}
	}
	if tiled == nil {
		return "", "", false
	}
	var tiledIDs []string
	kit.CollectLeafBlockIDs(tiled.Layout, &tiledIDs)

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
			if ownerChat := h.a.wsCtrl().OwningChatBlockInWindow(win, sourceBlk); ownerChat != nil && slices.Contains(tiledIDs, ownerChat.ID) {
				newID = wl.SplitBlockWithPercent(ownerChat.ID, "horizontal", blockKindFilePreview, kit.GoldenSplitPct)
			} else if chat := h.a.chatCtrl().PrimaryChatBlockInWindow(win); chat != nil && slices.Contains(tiledIDs, chat.ID) {
				newID = wl.SplitBlockWithPercent(chat.ID, "horizontal", blockKindFilePreview, kit.GoldenSplitPct)
			} else {
				newID = wl.SplitBlockSideWithPercent(anchorID, "left", blockKindFilePreview, 28)
			}
		} else {
			newID = wl.SplitBlockWithPercent(anchorID, "horizontal", blockKindFilePreview, kit.GoldenSplitPct)
		}
		if newID == "" {
			return "", "", false
		}
		previewBlk = wl.Blocks[newID]
		h.a.wsCtrl().BindAuxiliaryBlockOwnerFromAnchor(previewBlk, wl.Blocks[anchorID])
	} else {
		win.FocusedBlockID = previewBlk.ID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != previewBlk.ID {
			win.ZoomedBlockID = ""
		}
		if src := wl.Blocks[sourceBlockID]; src != nil {
			h.a.wsCtrl().RebindAuxiliaryBlockOwnerFromAnchor(previewBlk, src)
		}
	}
	if previewBlk == nil {
		return "", "", false
	}
	defSID := localServerID
	if src := wl.Blocks[sourceBlockID]; src != nil {
		defSID = h.a.blockWorkspaceServerID(src)
	} else if chat := h.a.chatCtrl().PrimaryChatBlockInWindow(win); chat != nil {
		defSID = h.a.blockWorkspaceServerID(chat)
	}
	return previewBlk.ID, defSID, true
}

func (h *explorerHost) EnsureTiledExplorerBlock(sourceBlockID, rootOverride, serverID string) (blockID string, retargeted, ok bool) {
	sid := normalizeServerID(serverID)
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return "", false, false
	}
	var tiled *WindowLayer
	for _, layer := range win.Layers {
		if layer.Kind == layerKindTiled {
			tiled = layer
			break
		}
	}
	if tiled == nil {
		return "", false, false
	}
	h.a.wsCtrl().EnterPhoneThreadView()
	var ids []string
	kit.CollectLeafBlockIDs(tiled.Layout, &ids)

	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindExplorer && h.a.wsCtrl().BlockMatchesAnchorOwner(blk, sourceBlockID, win) {
			win.FocusedBlockID = id
			h.a.wsCtrl().BindAuxiliaryBlockOwnerFromAnchor(blk, wl.Blocks[sourceBlockID])
			if strings.TrimSpace(rootOverride) != "" {
				blk.ServerID = sid
				blk.ProjectID = ""
				blk.SessionID = ""
				blk.ExplorerRoot = filepath.Clean(rootOverride)
				blk.ExplorerExpanded = nil
			} else {
				blk.ExplorerRoot = ""
				h.bindExplorerProject(blk, sourceBlockID, win)
				blk.ExplorerExpanded = make(map[string]bool)
			}
			if win.ZoomedBlockID != "" && win.ZoomedBlockID != id {
				win.ZoomedBlockID = ""
			}
			return id, true, true
		}
	}

	anchorID := sourceBlockID
	if anchorID == "" || !slices.Contains(ids, anchorID) {
		if slices.Contains(ids, win.FocusedBlockID) {
			anchorID = win.FocusedBlockID
		} else if len(ids) > 0 {
			anchorID = ids[len(ids)-1]
		}
	}
	if anchorID == "" {
		return "", false, false
	}
	newID := wl.SplitBlockWithPercent(anchorID, "horizontal", blockKindExplorer, kit.GoldenSplitPct)
	if newID == "" {
		return "", false, false
	}
	blk := wl.Blocks[newID]
	if blk == nil {
		return "", false, false
	}
	blk.ExplorerRoot = strings.TrimSpace(rootOverride)
	blk.ExplorerExpanded = make(map[string]bool)
	blk.ExplorerShowHidden = false
	h.a.wsCtrl().BindAuxiliaryBlockOwnerFromAnchor(blk, wl.Blocks[anchorID])
	if blk.ExplorerRoot != "" {
		blk.ServerID = sid
		blk.ProjectID = ""
		blk.SessionID = ""
	} else {
		h.bindExplorerProject(blk, anchorID, win)
	}
	win.FocusedBlockID = newID
	if win.ZoomedBlockID != "" {
		win.ZoomedBlockID = ""
	}
	return newID, false, true
}

func (h *explorerHost) bindExplorerProject(blk *UIBlock, sourceBlockID string, win *WorkspaceWindow) {
	if blk == nil {
		return
	}
	wl := h.a.wsCtrl().EnsureLayout()
	if sourceBlockID != "" {
		if anchor := wl.Blocks[sourceBlockID]; anchor != nil {
			blk.ServerID = kit.ServerIDForBlock(anchor)
			if anchor.ProjectID != "" {
				blk.ProjectID = anchor.ProjectID
				blk.ServerID, _ = splitServerEntityID(anchor.ProjectID)
			} else if anchor.Kind == blockKindAgentChat {
				if proj, ok := h.a.chatCtrl().AgentPaneProject(anchor); ok {
					blk.ProjectID = proj.ID
					blk.ServerID, _ = splitServerEntityID(proj.ID)
				}
			}
		}
	}
	if blk.ProjectID == "" && win != nil {
		if chat := h.a.chatCtrl().PrimaryChatBlockInWindow(win); chat != nil {
			blk.ServerID = kit.ServerIDForBlock(chat)
			if proj, ok := h.a.chatCtrl().AgentPaneProject(chat); ok {
				blk.ProjectID = proj.ID
				blk.ServerID, _ = splitServerEntityID(proj.ID)
			}
		}
	}
}

func (h *explorerHost) InitExplorerSplitMeta(newBlockID, srcBlockID string) (serverID, projectID, explorerRoot string, ok bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	nb := wl.Blocks[newBlockID]
	src := wl.Blocks[srcBlockID]
	if nb == nil || src == nil {
		return "", "", "", false
	}
	nb.ServerID = kit.ServerIDForBlock(src)
	nb.ProjectID = src.ProjectID
	nb.ExplorerRoot = src.ExplorerRoot
	nb.ExplorerExpanded = make(map[string]bool)
	return nb.ServerID, nb.ProjectID, nb.ExplorerRoot, true
}

func (h *explorerHost) InitFilePreviewFloatMeta(newBlockID, srcBlockID string) (serverID string, ok bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	nb := wl.Blocks[newBlockID]
	src := wl.Blocks[srcBlockID]
	if nb == nil || src == nil {
		return "", false
	}
	nb.ServerID = kit.ServerIDForBlock(src)
	nb.SessionID = src.SessionID
	nb.ProjectID = src.ProjectID
	nb.FilePath = src.FilePath
	return nb.ServerID, true
}

func (h *explorerHost) SetExplorerServerID(blockID, serverID string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ServerID = serverID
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

func (h *explorerHost) SetExplorerSelectedPath(blockID, path string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ExplorerSelectedPath = path
	}
}

func (h *explorerHost) SetFilePreviewBlockMeta(blockID, serverID, filePath, turnDiffSessionID string) {
	if blk := h.blockByID(blockID); blk != nil {
		blk.ServerID = serverID
		blk.FilePath = filePath
		blk.TurnDiffSessionID = turnDiffSessionID
	}
}

func (h *explorerHost) RecordWorkspaceNav() {
	h.a.chatCtrl().RecordWorkspaceNav()
}

func (h *explorerHost) InvalidateAllWindows() {
	h.a.invalidateAllWindows()
}

// MediaAndMarkdownPort

func (h *explorerHost) MainWindow() *mygo.Window {
	return h.a.win
}

func (h *explorerHost) OpenImagePreview(label string, src ui.ImageSource, w, hPx int, size int64, gifData []byte) {
	h.a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
		Label:   label,
		Src:     src,
		Width:   w,
		Height:  hPx,
		Size:    size,
		GIFData: gifData,
	})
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
	})
}

func (h *explorerHost) IsVideoLightboxPlayer(player *ui.VideoPlayer) bool {
	return h.a.media().IsVideoPlayerInLightbox(player)
}

func (h *explorerHost) ReleaseBorrowedVideoPlayer(player *ui.VideoPlayer) {
	h.a.media().ReleaseBorrowedExplorerPlayer(player)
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
	var localClient *kongrpc.Client
	if h.a.gwMgr().HasControlBackendFor(serverID) {
		localClient = h.a.activeKongdClient()
	}
	return h.a.newMarkdownImageLoader(serverID, localClient, baseDir, remoteFS)
}

func (h *explorerHost) ConfigureMarkdownRichTokens(opts *markdown.Options, getServices func() ui.Services, getTx func() locales.Messages, dark bool, p kit.Palette) {
	h.a.markdown().ConfigureRichTokens(opts, getServices, getTx, dark, p)
}

func (h *explorerHost) ConfigureMarkdownCodeBlock(opts *markdown.Options, sourceBlockID string) {
	h.a.markdown().ConfigureCodeBlock(opts, sourceBlockID)
}

func (h *explorerHost) ConfigureMarkdownMediaBlock(opts *markdown.Options, serverID, sourceBlockID, baseDir string, remoteFS bool) {
	h.a.markdown().ConfigureMediaBlock(opts, serverID, sourceBlockID, baseDir, remoteFS)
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

func (h *explorerHost) InactivePaneSurface(t *ui.Theme, p kit.Palette) (ui.Color, bool) {
	_, _, inactive, _ := h.a.mainSurfaces(t, p)
	return inactive, h.a.prefs.Interface.Tint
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

func (h *explorerHost) RenderPanelSelectionOverlay(c *ui.Context, wrap ui.Element, opts explorer.SelectionOverlayOpts) {
	h.a.chatCtrl().RenderPanelSelectionOverlay(c, wrap, chat.PanelSelectionOverlayArgs{
		T:          opts.Theme,
		P:          opts.Palette,
		Tones:      agentTones(opts.Tones),
		Tx:         opts.Tx,
		Blk:        h.blockByID(opts.BlockID),
		SurfaceKey: opts.SurfaceKey,
	})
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
func (h *companionHost) AllSessions() []agentproto.Session { return h.a.chatCtrl().State.Index.Sessions }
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
	h.a.subsystems.extUI.CloseInlineArtideckSession(sessionID)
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
