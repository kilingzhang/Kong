package main

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	mobileclient "kong/internal/client/mobile"
	"kong/internal/kongrpc"
	chat "kong/internal/ui/chat"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/gitpanel"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	outboxui "kong/internal/ui/chat/outbox"
	sidebarui "kong/internal/ui/chat/sidebar"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/chat/wireinspector"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) ensureChatCtrl() *chat.Controller {
	if a == nil {
		return nil
	}
	if a.subsystems.chat == nil {
		a.subsystems.chat = chat.New(&chatHost{a: a}, nil, &a.gw, &a.prefs)
	}
	return a.subsystems.chat
}

func (a *app) chatCtrl() *chat.Controller {
	c := a.ensureChatCtrl()
	if c != nil && a.subsystems.gwMgr == nil {
		a.gwMgr()
	}
	return c
}

type chatHost struct {
	a *app
}

var _ chat.Host = (*chatHost)(nil)

func (h *chatHost) Material() int                        { return h.a.material }
func (h *chatHost) Motion() int                          { return h.a.motion }
func (h *chatHost) Density() int                         { return h.a.density }
func (h *chatHost) SidebarCollapsed() bool               { return h.a.collapsed }
func (h *chatHost) Viewport() kit.ViewportProfile        { return h.a.viewport }
func (h *chatHost) IsBackgrounded() bool                 { return h.a.backgrounded }
func (h *chatHost) WindowMinimized() bool                { return h.a.winLifecycle.windowMinimized }
func (h *chatHost) WindowUnfocused() bool                { return h.a.winLifecycle.windowUnfocused }
func (h *chatHost) NobodyHere() bool                     { return h.a.nobodyHere() }
func (h *chatHost) RuntimeReady() bool                   { return h.a.winLifecycle.runtimeReady }
func (h *chatHost) MainWindow() *mygo.Window             { return h.a.win }
func (h *chatHost) ServerConnected() bool                { return h.a.server.Connected }
func (h *chatHost) ServerGen() uint64                    { return h.a.server.Gen }
func (h *chatHost) ServerStateDir() string               { return h.a.server.Cfg.StateDir }
func (h *chatHost) ServerStartedAt() time.Time           { return h.a.server.Status.StartedAt }
func (h *chatHost) CurrentLocale() string                { return h.a.currentLocale() }
func (h *chatHost) EffectiveLocale(c *ui.Context) string { return h.a.effectiveLocale(c) }
func (h *chatHost) Msg() locales.Messages                { return h.a.msg() }
func (h *chatHost) Tx(c *ui.Context) locales.Messages    { return h.a.tx(c) }
func (h *chatHost) InvalidateAllWindows()                { h.a.invalidateAllWindows() }
func (h *chatHost) PreferencesChanged()                  { h.a.preferencesChanged() }
func (h *chatHost) ProjectUsed(projectID string) {
	if h.a.prefs.Composer.NoteProjectUsed(projectID, time.Now()) {
		h.a.persistDevicePreferences()
	}
}
func (h *chatHost) AgentRunOnMain(fn func())  { h.a.agentRunOnMain(fn) }
func (h *chatHost) PostHubUIUpdate(fn func()) { h.a.postHubUIUpdate(fn) }
func (h *chatHost) CanApplyAgentRPCResult(sid, sessionID string, sv *chat.SessionView, gen uint64, err error) bool {
	return h.a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err)
}
func (h *chatHost) BlockWorkspaceServerID(blk *kit.UIBlock) string {
	return h.a.blockWorkspaceServerID(blk)
}
func (h *chatHost) BlockWorkspaceServerIDByID(blockID string) string {
	return h.a.blockWorkspaceServerIDByID(blockID)
}
func (h *chatHost) ShortcutDisplayFor(id string) string { return h.a.shortcutDisplayFor(id) }
func (h *chatHost) CloseTerminalsForSession(sessionID string) {
	h.a.closeTerminalsForSession(sessionID)
}
func (h *chatHost) ThemePalette(dark bool, p kit.Palette) kit.Palette {
	return h.a.themePalette(dark, p)
}
func (h *chatHost) MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color) {
	return h.a.mainSurfaces(t, p)
}
func (h *chatHost) AgentCardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) kit.CardPalette {
	return h.a.agentCardColors(t, p, tones)
}
func (h *chatHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}
func (h *chatHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *chatHost) AgentMotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *chatHost) AgentProgress(el ui.Element, key string, open bool, c *ui.Context) float32 {
	return h.a.agentProgress(el, key, open, c)
}
func (h *chatHost) AgentScrollGlideAnim() ui.Animation    { return h.a.agentScrollGlideAnim() }
func (h *chatHost) HD2DEnergyScale(c *ui.Context) float32 { return h.a.hd2dEnergyScale(c) }
func (h *chatHost) IsOverdriveMotion(c *ui.Context) bool  { return h.a.isOverdriveMotion(c) }
func (h *chatHost) UIFontFamily() string                  { return h.a.uiFontFamily() }
func (h *chatHost) MonoFontFamily() string                { return h.a.monoFontFamily() }
func (h *chatHost) ContentFontSize() float32              { return h.a.contentFontSize() }
func (h *chatHost) ProseLineHeight() float32              { return h.a.proseLineHeight() }
func (h *chatHost) AgentChatColumnMaxWidth(paneW float32) float32 {
	return h.a.agentChatColumnMaxWidth(paneW)
}
func (h *chatHost) AgentNewSessionMaxWidth(paneW float32) float32 {
	return h.a.agentNewSessionMaxWidth(paneW)
}
func (h *chatHost) AgentUserBubbleMaxWidth(paneW float32) float32 {
	return h.a.agentUserBubbleMaxWidth(paneW)
}
func (h *chatHost) ScaledDocFont(base float32) float32      { return h.a.scaledDocFont(base) }
func (h *chatHost) ScaledCardMonoFont(base float32) float32 { return h.a.scaledCardMonoFont(base) }
func (h *chatHost) PixelFluidEnv(c *ui.Context, disableMotion bool) kit.PixelFluidEnv {
	return h.a.pixelFluidEnv(c, disableMotion)
}
func (h *chatHost) IsMainSurfaceHidden(c *ui.Context) bool { return h.a.isMainSurfaceHidden(c) }

func (h *chatHost) OpenMobileQRScanner()                        { h.a.openMobileQRScanner() }
func (h *chatHost) AgentPickImages(blockID string, camera bool) { h.a.agentPickImages(blockID, camera) }
func (h *chatHost) BindPlatformAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element, blockID string) {
	h.a.bindPlatformAttachmentPicker(c, p, btn, blockID)
}
func (h *chatHost) VoiceHostOwnerKey(blockID string) string { return h.a.voiceHostOwnerKey(blockID) }
func (h *chatHost) PreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string) {
	h.a.agentPreviewMedia(blockID, projectRoot, m, label)
}
func (h *chatHost) PreviewMediaAt(location chat.UserMessageLocation, m agentproto.MediaInput, label string) {
	h.a.agentPreviewMediaAt(location, m, label)
}
func (h *chatHost) PreviewImagesAt(location chat.UserMessageLocation, images []agentproto.MediaInput, labels []string, index int) {
	h.a.agentPreviewImagesAt(location, images, labels, index)
}
func (h *chatHost) PreviewComposerMedia(blockID, projectRoot string, mediaIdx int, m agentproto.MediaInput, label string, attached []agentproto.MediaInput) {
	h.a.agentPreviewComposerMedia(blockID, projectRoot, mediaIdx, m, label, attached)
}
func (h *chatHost) NewMarkdownImageLoader(serverIDs []string, baseDir string, remoteFS, web bool) func(string) (ui.ImageSource, error) {
	return h.a.newMarkdownImageLoader(serverIDs, baseDir, remoteFS, web)
}

// SubsystemHost methods
func (h *chatHost) Approvals() *approvalsui.Controller                  { return h.a.approvals() }
func (h *chatHost) Companion() *companionui.Controller                  { return h.a.companion() }
func (h *chatHost) GitPanel() *gitpanel.Controller                      { return h.a.gitPanel() }
func (h *chatHost) Markdown() *markdownui.Controller                    { return h.a.markdown() }
func (h *chatHost) Media() *mediaui.Controller                          { return h.a.media() }
func (h *chatHost) Outbox() *outboxui.Controller                        { return h.a.outbox() }
func (h *chatHost) SidebarUI() *sidebarui.Controller                    { return h.a.sidebarUI() }
func (h *chatHost) ToolCards() *toolcards.Controller                    { return h.a.toolCards() }
func (h *chatHost) Translation() *translationui.Controller              { return h.a.translation() }
func (h *chatHost) Voice() *voiceui.Controller                          { return h.a.voice() }
func (h *chatHost) WireInspector() *wireinspector.Controller            { return h.a.wireInspector() }
func (h *chatHost) WorktreeUI() *worktreeui.Controller                  { return h.a.worktreeUI() }
func (h *chatHost) MobileRuntime() *mobileclient.Controller             { return h.a.mobileRuntime() }
func (h *chatHost) ProfileSync() *gateway.ProfileSync                   { return h.a.profileSync() }
func (h *chatHost) ScheduledTasks() *agentchat.ScheduledTasksController { return h.a.scheduledTasks() }
func (h *chatHost) Gateway() gateway.Client                             { return h.a.gateway() }
func (h *chatHost) ActiveKongdClient() *kongrpc.Client                  { return h.a.activeKongdClient() }

func (h *chatHost) Bots() *agentchat.BotsController   { return h.a.bots() }
func (h *chatHost) Rooms() *agentchat.RoomsController { return h.a.rooms() }
func (h *chatHost) ConnectBotApp(serverID, appID, accountID string) {
	h.a.botsUI().ConnectApp(h.a.msg(), serverID, appID, accountID)
}
func (h *chatHost) OpenBotApp(serverID, appID string) { h.a.botsUI().OpenApp(serverID, appID) }
func (h *chatHost) BotFace(c *ui.Context, e agentchat.BotEntry) kit.BotFace {
	return h.a.botsUI().Face(c, e)
}
func (h *chatHost) ShowBotProfile() { h.a.botsUI().SetProfileOpen(true) }
func (h *chatHost) OpenBotScreen(chatSessionID, screenSessionID string) {
	h.a.botsUI().OpenScreen(chatSessionID, screenSessionID, true)
}

// WorkspaceHost methods
func (h *chatHost) EnsureLayout() *kit.WorkspaceLayout    { return h.a.wsCtrl().EnsureLayout() }
func (h *chatHost) WorkspaceLayout() *kit.WorkspaceLayout { return h.a.layout }
func (h *chatHost) IsDesktopPlatform() bool               { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *chatHost) UseTouchUI(c *ui.Context) bool         { return h.a.wsCtrl().UseTouchUI(c) }
func (h *chatHost) UsesPhoneSessionRoot() bool            { return h.a.wsCtrl().UsesPhoneSessionRoot() }
func (h *chatHost) CompactWorkspace() bool                { return h.a.wsCtrl().NavA.CompactWorkspace }
func (h *chatHost) CompactSidebarOpen() bool              { return h.a.wsCtrl().NavA.CompactSidebarOpen }
func (h *chatHost) SetCompactSidebarOpen(open bool)       { h.a.wsCtrl().NavA.CompactSidebarOpen = open }
func (h *chatHost) PhoneOnSessionList() bool              { return h.a.wsCtrl().NavA.PhoneOnSessionList }
func (h *chatHost) EnterPhoneThreadView()                 { h.a.wsCtrl().EnterPhoneThreadView() }
func (h *chatHost) ToggleSidebar()                        { h.a.wsCtrl().ToggleSidebar() }
func (h *chatHost) UpdateViewportProfile(c *ui.Context) kit.ViewportProfile {
	return h.a.wsCtrl().UpdateViewportProfile(c)
}
func (h *chatHost) TouchControlSize(c *ui.Context, standard float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, standard)
}
func (h *chatHost) TouchHapticLight(c *ui.Context)     { h.a.wsCtrl().TouchHapticLight(c) }
func (h *chatHost) TouchHapticMedium(c *ui.Context)    { h.a.wsCtrl().TouchHapticMedium(c) }
func (h *chatHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *chatHost) TouchHapticSuccess(c *ui.Context)   { h.a.wsCtrl().TouchHapticSuccess(c) }
func (h *chatHost) TouchHapticWarning(c *ui.Context)   { h.a.wsCtrl().TouchHapticWarning(c) }
func (h *chatHost) BlurFocusedInputs(c *ui.Context)    { h.a.wsCtrl().BlurFocusedInputs(c) }
func (h *chatHost) AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenu(c, p, el, key, title, items)
}
func (h *chatHost) AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, buildItems func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, el, key, title, buildItems)
}
func (h *chatHost) AttachAdaptiveMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveMenuButton(c, p, btn, key, title, items)
}
func (h *chatHost) PhoneChatMenu(blk *kit.UIBlock) func(c *ui.Context, p kit.Palette, btn ui.Element) {
	return h.a.wsCtrl().PhoneChatMenu(blk)
}
func (h *chatHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxDesktopW)
}
func (h *chatHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, opts)
}
func (h *chatHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
func (h *chatHost) AgentBlockEffectiveServerAndRoot(blk *kit.UIBlock) (string, string, agentproto.Project, bool) {
	return h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
}
func (h *chatHost) ChatBlockOwnerKey(blk *kit.UIBlock, overrideSessionID, overrideDraftProjID string) string {
	return h.a.wsCtrl().ChatBlockOwnerKey(blk, overrideSessionID, overrideDraftProjID)
}
func (h *chatHost) IsCompanionBlock(blk *kit.UIBlock) bool { return h.a.wsCtrl().IsCompanionBlock(blk) }
func (h *chatHost) IsUntouchedDraftSideChat(subBlk *kit.UIBlock) bool {
	return h.a.wsCtrl().IsUntouchedDraftSideChat(subBlk)
}
func (h *chatHost) OwningChatBlockInWindow(win *kit.WorkspaceWindow, blk *kit.UIBlock) *kit.UIBlock {
	return h.a.wsCtrl().OwningChatBlockInWindow(win, blk)
}
func (h *chatHost) ActiveRightPanelSideChatBlock(rpBlk *kit.UIBlock) *kit.UIBlock {
	return h.a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
}
func (h *chatHost) ActiveRightPanelSubBlock(rpBlk *kit.UIBlock) *kit.UIBlock {
	return h.a.wsCtrl().ActiveRightPanelSubBlock(rpBlk)
}
func (h *chatHost) RightPanelOwningSubBlock(subBlockID string) string {
	return h.a.wsCtrl().RightPanelOwningSubBlock(subBlockID)
}
func (h *chatHost) CloseRightPanelSubBlock(subBlockID string) bool {
	if rpID := h.a.wsCtrl().RightPanelOwningSubBlock(subBlockID); rpID != "" {
		if rp := h.a.wsCtrl().RightPanels[rpID]; rp != nil {
			for _, s := range rp.Surfaces {
				if s.SubBlockID == subBlockID {
					h.a.wsCtrl().CloseRightPanelSurface(rpID, rp, s.ID)
					return true
				}
			}
		}
	}
	return false
}
func (h *chatHost) FindParkedOrHiddenBlock(blockID, sessionOwnerKey string) *kit.UIBlock {
	if sessionOwnerKey != "" {
		if parked := h.a.wsCtrl().SessionLayouts[sessionOwnerKey]; parked != nil && parked.Blocks[blockID] != nil {
			return parked.Blocks[blockID]
		}
		if hidden := h.a.wsCtrl().HiddenRightPanels[sessionOwnerKey]; hidden != nil && hidden.SubBlocks[blockID] != nil {
			return hidden.SubBlocks[blockID]
		}
		return nil
	}
	for _, hidden := range h.a.wsCtrl().HiddenRightPanels {
		if hidden != nil && hidden.SubBlocks[blockID] != nil {
			return hidden.SubBlocks[blockID]
		}
	}
	return nil
}
func (h *chatHost) PromoteDraftPanesToSession(chatBlk *kit.UIBlock, newSessionID string) {
	h.a.wsCtrl().PromoteDraftPanesToSession(chatBlk, newSessionID)
}
func (h *chatHost) StashSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, chatSessionID, ownerKey string) {
	h.a.wsCtrl().StashSessionPanesForChatBlock(win, chatBlk, chatSessionID, ownerKey)
}
func (h *chatHost) RestoreSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, ownerKey string) {
	h.a.wsCtrl().RestoreSessionPanesForChatBlock(win, chatBlk, ownerKey)
}
func (h *chatHost) SessionLayouts() map[string]*kit.SessionPaneLayout {
	return h.a.wsCtrl().SessionLayouts
}
func (h *chatHost) PruneParkedSideChatPanes(ownerKey string, stash *kit.SessionPaneLayout) {
	h.a.wsCtrl().PruneParkedSideChatPanes(ownerKey, stash)
}
func (h *chatHost) PruneStaleRightPanelSideChats() { h.a.wsCtrl().PruneStaleRightPanelSideChats() }
func (h *chatHost) ReconcilePaneProjectPicker(blk *kit.UIBlock) {
	h.a.wsCtrl().ReconcilePaneProjectPicker(blk)
}
func (h *chatHost) ParkActiveWorkbenchForSessionSwitch(win *kit.WorkspaceWindow) bool {
	return h.a.wsCtrl().ParkActiveWorkbenchForSessionSwitch(win)
}
func (h *chatHost) SyncWorkbenchProjectID(wbKey, projectID string) {
	ws := h.a.wsCtrl()
	if wb := ws.Workbenches[wbKey]; wb != nil && projectID != "" {
		wb.ProjectID = projectID
		if blk := ws.FindBlockIncludingHidden(wb.BlockID); blk != nil {
			blk.ProjectID = projectID
		}
		if wb.DockedChatID != "" {
			if cblk := ws.FindBlockIncludingHidden(wb.DockedChatID); cblk != nil {
				cblk.ProjectID = projectID
			}
		}
	}
}
func (h *chatHost) WorkbenchDockedChatForBlock(blockID string) *kit.UIBlock {
	ws := h.a.wsCtrl()
	wb := ws.WorkbenchContainingBlock(blockID)
	if wb == nil || !wb.ChatOpen || wb.DockedChatID == "" {
		return nil
	}
	return h.a.layout.Blocks[wb.DockedChatID]
}
func (h *chatHost) CanSummonWorkbenchChatForBlock(blockID string) bool {
	return h.a.wsCtrl().WorkbenchContainingBlock(blockID) != nil
}
func (h *chatHost) SummonWorkbenchChatForBlock(blockID string) *kit.UIBlock {
	ws := h.a.wsCtrl()
	wb := ws.WorkbenchContainingBlock(blockID)
	if wb == nil {
		return nil
	}
	chatID := ws.SummonWorkbenchChat(wb.Key)
	if chatID == "" {
		return nil
	}
	return h.a.layout.Blocks[chatID]
}
