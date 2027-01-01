package main

import (
	"context"
	chat "kong/internal/ui/chat"
	terminalui "kong/internal/ui/terminal"
	"log"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	sidebarui "kong/internal/ui/chat/sidebar"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/internal/ui/threaddetails"
	"kong/internal/ui/workspace"
	"kong/locales"
)

type (
	UIBlock           = kit.UIBlock
	SplitNode         = kit.SplitNode
	WindowLayer       = kit.WindowLayer
	WorkspaceWindow   = kit.WorkspaceWindow
	workspaceLayout   = kit.WorkspaceLayout
	sessionPaneLayout = kit.SessionPaneLayout
	rightPanelSurface = workspace.RightPanelSurface
)

const (
	blockKindAgentChat     = kit.BlockKindAgentChat
	blockKindTerminal      = kit.BlockKindTerminal
	blockKindExplorer      = kit.BlockKindExplorer
	blockKindFilePreview   = kit.BlockKindFilePreview
	blockKindGitChanges    = kit.BlockKindGitChanges
	blockKindRightPanel    = kit.BlockKindRightPanel
	blockKindWireInspector = kit.BlockKindWireInspector

	layerKindTiled    = kit.LayerKindTiled
	layerKindFloating = kit.LayerKindFloating

	chatSlotPlaceholder = kit.ChatSlotPlaceholder

	rpKindFiles         = workspace.RPKindFiles
	rpKindDevice        = workspace.RPKindDevice
	rpKindRemoteDesktop = workspace.RPKindRemoteDesktop
	rpKindSideChat      = workspace.RPKindSideChat
	rpKindWire          = workspace.RPKindWire
)

func (a *app) wsCtrl() *workspace.Controller {
	if a.ws == nil {
		a.ws = workspace.New(&workspaceHost{a: a})
	}
	return a.ws
}

type workspaceHost struct {
	a         *app
	feedCache mobileFeedCache
}

func (h *workspaceHost) Layout() *kit.WorkspaceLayout {
	if wl := h.a.layout; wl != nil {
		if wl.OnCloseBlock == nil {
			wl.OnCloseBlock = h.a.wsCtrl().ParkSideChatPanesForClosingBlock
		}
		if wl.OnDeleteBlock == nil {
			wl.OnDeleteBlock = h.a.deletePaneBlock
		}
		return wl
	}
	return nil
}

func (h *workspaceHost) SetLayout(wl *kit.WorkspaceLayout) {
	h.a.layout = wl
	if wl != nil {
		wl.OnCloseBlock = h.a.wsCtrl().ParkSideChatPanesForClosingBlock
		wl.OnDeleteBlock = h.a.deletePaneBlock
	}
}

func (h *workspaceHost) Viewport() kit.ViewportProfile              { return h.a.viewport }
func (h *workspaceHost) SetViewport(vp kit.ViewportProfile)         { h.a.viewport = vp }
func (h *workspaceHost) InterfacePrefs() prefs.InterfacePreferences { return h.a.prefs.Interface }
func (h *workspaceHost) Material() int                              { return h.a.material }
func (h *workspaceHost) Density() int                               { return h.a.density }
func (h *workspaceHost) Collapsed() bool                            { return h.a.collapsed }
func (h *workspaceHost) SetCollapsed(collapsed bool)                { h.a.collapsed = collapsed }
func (h *workspaceHost) SidebarWidth() float32                      { return h.a.sidebarWidth }
func (h *workspaceHost) SetSidebarWidth(width float32)              { h.a.sidebarWidth = width }
func (h *workspaceHost) PreferencesChanged()                        { h.a.preferencesChanged() }
func (h *workspaceHost) MonoFontFamily() string                     { return h.a.monoFontFamily() }

func (h *workspaceHost) MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected s.Color) {
	return kit.MainSurfaces(h.a.material, h.a.wsCtrl().IsDesktopPlatform(), t, p)
}

func (h *workspaceHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(h.a.material, t, p)
}

func (h *workspaceHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(h.a.material, t, p)
}

func (h *workspaceHost) RenderAgentMarkdown(opts workspace.AgentMarkdownOpts) ui.Element {
	style := chat.AgentMarkdownChatStyle
	if opts.Preview {
		style = chat.AgentMarkdownPreviewStyle
	}
	args := chat.AgentMarkdownRenderOpts{
		BlockID: opts.BlockID, Source: opts.Source, Style: style, MaxLines: opts.MaxLines,
		Title: opts.Title, FontSize: opts.FontSize, FontWeight: opts.FontWeight,
	}
	if opts.Tone != nil {
		args.Look = live.Style(func() s.Attr { return s.TextColor(opts.Tone()) })
	}
	return ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() { h.a.chatCtrl().RenderAgentMarkdown(args) })
}

func (h *workspaceHost) SidebarEdgeColor(dark bool, p kit.Palette) (s.Color, float32) {
	return kit.SidebarEdgeColor(h.a.material, dark, p)
}

func (h *workspaceHost) SplitDividerColor(dark bool, p kit.Palette) s.Color {
	return kit.SplitDividerColor(h.a.material, dark, p)
}

func (h *workspaceHost) Window() *mygo.Window { return h.a.win }
func (h *workspaceHost) SetWindow(w *mygo.Window) {
	h.a.win = w
	if w == nil {
		h.a.term.NoteInView(true)
	}
}
func (h *workspaceHost) RuntimeReady() bool          { return h.a.winLifecycle.runtimeReady }
func (h *workspaceHost) SetFullScreen(fs bool)       { h.a.winLifecycle.fullScreen = fs }
func (h *workspaceHost) SetWindowMinimized(min bool) { h.a.winLifecycle.windowMinimized = min }
func (h *workspaceHost) SetWindowUnfocused(unfocused bool) {
	h.a.winLifecycle.windowUnfocused = unfocused
}
func (h *workspaceHost) SetBackgrounded(bg bool)        { h.a.backgrounded = bg }
func (h *workspaceHost) AppliedVibrancy() mygo.Vibrancy { return h.a.winLifecycle.appliedVibrancy }
func (h *workspaceHost) SetAppliedVibrancy(v mygo.Vibrancy) {
	h.a.winLifecycle.appliedVibrancy = v
}

func (h *workspaceHost) ConfigureWindowChrome(w *mygo.Window, onExitFullScreen func()) error {
	if chrome := h.a.ensureWindowChrome(); chrome != nil {
		if err := chrome.Configure(w, onExitFullScreen); err != nil {
			log.Printf("Configure native window chrome: %v", err)
			return err
		}
	}
	return nil
}

func (h *workspaceHost) MainView()             { h.a.view() }
func (h *workspaceHost) Tx() locales.Messages  { return h.a.tx() }
func (h *workspaceHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *workspaceHost) RefreshMain()          { h.a.refreshMain() }
func (h *workspaceHost) UpdateDockVisibility() { h.a.shell().UpdateDockVisibility() }
func (h *workspaceHost) SyncMetalHUD(w *mygo.Window) {
	if h.a.shell().MetalHUDWanted() {
		h.a.shell().SyncMetalHUDMainWindow(w)
	}
}

func (h *workspaceHost) OnSettingsLeftFullScreen(entered bool) {
	if entered {
		h.a.settings.Window.OnFullScreenSpace = false
		return
	}
	if h.a.settings.Window.OnFullScreenSpace {
		h.a.settings.Window.OnFullScreenSpace = false
		h.a.syncSettingsFullScreenSpace()
		if h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed() {
			h.a.winLifecycle.settingsWin.ShowInactive()
		}
	}
}

func (h *workspaceHost) StopAllAudioAndRecording() { h.a.voice().StopAllAudioAndRecording() }
func (h *workspaceHost) CloseMobileBrowser()       { h.a.subsystems.browser.CloseMobilePreview() }

func (h *workspaceHost) OverlaysBlockingShortcuts() (paletteOpen, anyBlocking bool) {
	paletteOpen = h.a.chatCtrl().State.PaletteNav.PaletteOpen
	anyBlocking = h.a.chatCtrl().State.PaletteNav.PaletteOpen ||
		h.a.shell().Screensaver.Open ||
		h.a.shell().Onboarding.Open ||
		h.a.shell().Feedback.Open ||
		h.a.usage.IsBlockingOverlayOpen() ||
		h.a.settings.Window.InWindowOpen ||
		h.a.chatCtrl().State.SidebarSearch.ProjectFilterOpen
	return paletteOpen, anyBlocking
}

func (h *workspaceHost) OverlaysBlockingNavigation() bool {
	return h.a.shell().Onboarding.Open ||
		h.a.shell().Screensaver.Open ||
		h.a.shell().Feedback.Open ||
		h.a.usage.IsBlockingOverlayOpen() ||
		h.a.settings.Window.InWindowOpen ||
		h.a.chatCtrl().State.PaletteNav.PaletteOpen ||
		h.a.chatCtrl().State.SidebarSearch.ProjectFilterOpen ||
		h.a.media().HasOpenModal()
}

func (h *workspaceHost) SidebarToggleShortcut() (ui.Modifiers, ui.Key, bool) {
	keys := shortcutsui.Key(h.a.prefs.Shortcuts, "client.sidebar.toggle")
	mods, key, ok := shortcutsui.Parse(keys)
	if !ok || shortcutsui.ExecutableWinner(h.a.prefs.Shortcuts, keys) != "client.sidebar.toggle" {
		return 0, 0, false
	}
	return mods, key, true
}

func (h *workspaceHost) SidebarListScrollY() float32 {
	st := &h.a.chatCtrl().State
	if strings.TrimSpace(st.SearchQuery) != "" {
		return st.SidebarShelves.SidebarSearchScroll.Y()
	}
	return st.SidebarShelves.SidebarListScroll.Y()
}

func (h *workspaceHost) ScrollSidebarListToTop() {
	shelves := &h.a.chatCtrl().State.SidebarShelves
	kit.GlideToTop(&shelves.SidebarListScroll)
	kit.GlideToTop(&shelves.SidebarSearchScroll)
}

func (h *workspaceHost) RecordWorkspaceNav() { h.a.chatCtrl().RecordWorkspaceNav() }
func (h *workspaceHost) CanNavigateHistory(dir int) bool {
	return h.a.chatCtrl().CanNavigateHistory(dir)
}
func (h *workspaceHost) HandleContentHistoryGesture(ev ui.ScrollEvent) bool {
	return h.a.handleContentHistoryGesture(ev)
}
func (h *workspaceHost) HistorySwipeOverlay(p kit.Palette) {
	h.a.historySwipeOverlay(p)
}

func (h *workspaceHost) TrackLayoutGuide(label func() string, el ui.Element) {
	h.a.shell().TrackLayoutGuide(label, el)
}

func (h *workspaceHost) SelectedProjectID() string {
	return h.a.chatCtrl().State.SidebarSearch.SelectedProjectID
}
func (h *workspaceHost) AnySessionRunning() bool { return h.a.sidebarUI().AnySessionRunning() }

func (h *workspaceHost) RenderSidebarBody(p kit.Palette, top func() float32) {
	w := h.a.wsCtrl()
	live.Show(func() bool { return !w.UsesPhoneSessionRoot() && w.EnsureLayout().InBots() }, func() {
		h.a.renderBotsSidebar(p)
	}, func() {
		h.a.sidebarUI().RenderBody(p, top)
	})
}

func (h *workspaceHost) OpenQuickPalette(preferCommands bool) {
	h.a.sidebarUI().OpenQuickPalette(preferCommands)
}

func (h *workspaceHost) RenderProjectPickerPopover(anchor ui.Element, opts workspace.ProjectPickerPopoverOpts) {
	h.a.sidebarUI().RenderProjectPickerPopover(opts.Pal, anchor, sidebarui.ProjectPickerProps{
		KeyID: "hdr-proj-sheet-" + opts.BlockID, SheetTitle: h.a.tx().PaletteSectionProjects(),
		Open: opts.Open, CurrentProjID: opts.CurrentProjID, Pick: opts.Pick,
	})
}

func (h *workspaceHost) OpenSettings() { h.a.openSettings() }
func (h *workspaceHost) ShortcutDisplayFor(id string) string {
	return h.a.shortcutDisplayFor(id)
}
func (h *workspaceHost) TriggerShortcutNewSession() { h.a.chatCtrl().TriggerShortcutNewSession() }
func (h *workspaceHost) ShowActionBlockedToast(title, reason string) {
	h.a.shell().ActionBlockedToast(title, reason)
}
func (h *workspaceHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *workspaceHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}

func (h *workspaceHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(id)
}
func (h *workspaceHost) MatchProjectByRoot(serverID, rootPath string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentMatchProjectByRoot(serverID, rootPath)
}
func (h *workspaceHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(id)
}
func (h *workspaceHost) SessionActivity(sessionID string) (running, unread bool) {
	c := h.a.chatCtrl()
	if sessionID == "" {
		return false, false
	}
	if sess, ok := c.AgentFindSession(sessionID); ok {
		running = sess.HasActiveWork()
		unread = sess.HasUnread
	}
	return running, unread
}
func (h *workspaceHost) DefaultProject() (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentDefaultProject()
}

// RoomTitle names a room's pane: a group keeps the title of the chat it
// lives in.
func (h *workspaceHost) RoomTitle(roomKey string) string {
	e, ok := h.a.rooms().Room(roomKey)
	if !ok {
		return ""
	}
	if sess, found := h.a.chatCtrl().AgentFindSession(e.Home); found && strings.TrimSpace(sess.Title) != "" {
		return sess.Title
	}
	return e.Title
}
func (h *workspaceHost) RoomPhoneStatus(tx locales.Messages, roomKey string) string {
	return h.a.roomUI().PhoneStatus(roomKey, tx)
}
func (h *workspaceHost) RoomPhoneActions(tx locales.Messages, blockID, roomKey string) (items, last []kit.ActionSheetItem) {
	return h.a.roomUI().PhoneActions(blockID, roomKey, tx)
}
func (h *workspaceHost) RoomShowDetails(blockID, roomKey string) {
	h.a.roomUI().ShowDetails(blockID, roomKey)
}
func (h *workspaceHost) PaneProject(blk *kit.UIBlock) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentPaneProject(blk)
}
func (h *workspaceHost) PaneTargetProjectID(blockID string) string {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		return pv.TargetProjectID
	}
	return ""
}
func (h *workspaceHost) BlockFilesServerID(blk *kit.UIBlock) string {
	return h.a.chatCtrl().BlockFilesServerID(blk)
}
func (h *workspaceHost) HasChatPane(blockID string) bool {
	return h.a.chatCtrl().State.Panes[blockID] != nil
}

func (h *workspaceHost) ChatPaneDraftState(blockID string) (workspace.ClosedSideChatDraftSnapshot, bool) {
	pv := h.a.chatCtrl().State.Panes[blockID]
	if pv == nil {
		return workspace.ClosedSideChatDraftSnapshot{}, false
	}
	return workspace.ClosedSideChatDraftSnapshot{
		Draft:                    pv.Draft,
		Attachments:              pv.Attachments,
		Media:                    pv.Media,
		SelectedSkills:           pv.SelectedSkills,
		Mentions:                 pv.Mentions,
		EngineOverride:           pv.PickerUI.EngineOverride,
		ModelOverride:            pv.PickerUI.ModelOverride,
		EffortOverride:           pv.PickerUI.EffortOverride,
		ServiceTierOverride:      pv.PickerUI.ServiceTierOverride,
		SandboxOverride:          pv.PickerUI.SandboxOverride,
		ContextWindowOverride:    pv.PickerUI.ContextWindowOverride,
		AlwaysThinkingOverride:   pv.AlwaysThinkingOverride,
		UltracodeOverride:        pv.UltracodeOverride,
		ProviderInstanceOverride: pv.ProviderInstanceOverride,
	}, pv.Creating.CreatingSession
}

func (h *workspaceHost) RestoreChatPaneDraftState(blockID string, snap workspace.ClosedSideChatDraftSnapshot) {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	pv.Draft = snap.Draft
	pv.Attachments = append([]string(nil), snap.Attachments...)
	pv.Media = append([]agentproto.MediaInput(nil), snap.Media...)
	pv.SelectedSkills = append([]agentproto.SkillInput(nil), snap.SelectedSkills...)
	pv.Mentions = append([]agentproto.MentionInput(nil), snap.Mentions...)
	pv.PickerUI.EngineOverride = snap.EngineOverride
	pv.PickerUI.ModelOverride = snap.ModelOverride
	pv.PickerUI.EffortOverride = snap.EffortOverride
	pv.PickerUI.ServiceTierOverride = snap.ServiceTierOverride
	pv.PickerUI.SandboxOverride = snap.SandboxOverride
	pv.PickerUI.ContextWindowOverride = snap.ContextWindowOverride
	pv.AlwaysThinkingOverride = snap.AlwaysThinkingOverride
	pv.UltracodeOverride = snap.UltracodeOverride
	pv.ProviderInstanceOverride = snap.ProviderInstanceOverride
}

func (h *workspaceHost) ChatPaneUIState(blockID string) (composerFocused, wsPopoverOpen, tdBlocking, rpOverlayBlocking bool, creationPopoverOpen *bool) {
	pv := h.a.chatCtrl().State.Panes[blockID]
	td := h.a.paneTD(blockID, false)
	if pv == nil && td == nil {
		return false, false, false, false, nil
	}
	if pv != nil {
		composerFocused = pv.CompFocus.ComposerFocused
		creationPopoverOpen = &pv.ReqDeck.CreationPopoverOpen
	}
	if td != nil {
		wsPopoverOpen = td.wsGitA.WorkspacePopoverOpen
		tdBlocking = composerFocused || td.tdLayout.CommitDialogOpen || td.tdMenusB.ScriptModalOpen || td.anyTDMenuOpen()
		rpOverlayBlocking = (pv != nil && (pv.PickerUI.Models.Open || pv.TriggerUI.ComposerTriggerKind != "")) ||
			td.wsGitA.WorkspacePopoverOpen || td.tdLayout.CommitDialogOpen || td.tdMenusB.ScriptModalOpen || td.anyTDMenuOpen()
		return
	}
	tdBlocking = composerFocused
	rpOverlayBlocking = pv != nil && (pv.PickerUI.Models.Open || pv.TriggerUI.ComposerTriggerKind != "")
	return
}

func (h *workspaceHost) SessionTurnDiffNonEmpty(sessionID string) bool {
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil {
		return strings.TrimSpace(sv.TurnDiff) != ""
	}
	return false
}

func (h *workspaceHost) FocusChatComposer(blockID string) {
	h.a.chatCtrl().State.EnsurePaneView(blockID).FocusComposer()
}
func (h *workspaceHost) BlurChatInputs() bool {
	changed := false
	for _, pv := range h.a.chatCtrl().State.Panes {
		if pv != nil && pv.CompFocus.ComposerFocused {
			pv.CompFocus.ComposerFocused, changed = false, true
		}
	}
	return changed
}
func (h *workspaceHost) ParkAndSavePaneDraft(blk *kit.UIBlock) {
	if blk == nil {
		return
	}
	pv := h.a.chatCtrl().State.Panes[blk.ID]
	if pv == nil {
		return
	}
	if blk.SessionID != "" {
		chat.ApplyAgentPaneDraftToSession(h.a.chatCtrl().State.EnsureSessionView(blk.SessionID), pv)
	}
	h.a.chatCtrl().SavePersistedPaneDraft(blk, pv, "")
}
func (h *workspaceHost) SwitchBlockSession(blk *kit.UIBlock, sessionID string) {
	h.a.chatCtrl().SwitchBlockSession(blk, sessionID)
}
func (h *workspaceHost) BindWorkspaceSession(sessionID, preferredBlockID string) {
	h.a.chatCtrl().BindWorkspaceSession(sessionID, preferredBlockID)
}
func (h *workspaceHost) RenderWorkbenchSessionSwitcher(anchor ui.Element, opts workspace.WorkbenchSessionSwitcherOpts) {
	h.a.chatCtrl().RenderWorkbenchSessionSwitcher(anchor, chat.WorkbenchSessionSwitcherArgs{
		BlockID: opts.BlockID, Open: opts.Open, Now: func() chat.WorkbenchPlace { return chat.WorkbenchPlace(opts.Now()) },
	})
}
func (h *workspaceHost) ChatBlockForSessionInWindow(win *kit.WorkspaceWindow, sessionID string) *kit.UIBlock {
	return h.a.chatCtrl().ChatBlockForSessionInWindow(win, sessionID)
}
func (h *workspaceHost) PrimaryChatBlockInWindow(win *kit.WorkspaceWindow) *kit.UIBlock {
	return h.a.chatCtrl().PrimaryChatBlockInWindow(win)
}
func (h *workspaceHost) MarkVisibleActiveSessionRead() { h.a.chatCtrl().MarkVisibleActiveSessionRead() }
func (h *workspaceHost) SyncAgentAttachments()         { h.a.chatCtrl().SyncAgentAttachments() }
func (h *workspaceHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *workspaceHost) DeletePaneBlock(blockID string) { h.a.deletePaneBlock(blockID) }
func (h *workspaceHost) OpenProjectPicker(blockID string) {
	h.a.chatCtrl().AgentOpenProjectPicker(blockID)
}
func (h *workspaceHost) OpenRemoteProjectPicker(sid, id string) { h.a.openRemoteProjectPicker(sid, id) }
func (h *workspaceHost) SelectProjectForPane(blockID, pid string) {
	h.a.chatCtrl().AgentSelectProjectForPane(blockID, pid)
}
func (h *workspaceHost) ForceRefreshSession(sessionID string) {
	h.a.chatCtrl().AgentForceRefreshSession(sessionID)
}
func (h *workspaceHost) OpenTurnDiffPreview(blockID, sessionID string, tx locales.Messages) {
	h.a.chatCtrl().AgentOpenTurnDiffPreview(blockID, sessionID, tx)
}

func (h *workspaceHost) RenderAgentChatBlock(t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, paneW func() float32) {
	h.a.chatCtrl().RenderAgentChatBlock(t, p, m, blk, paneW)
}

func (h *workspaceHost) CreationModeEnabled() bool        { return h.a.creationModeEnabled() }
func (h *workspaceHost) CreationVirtualProjectID() string { return creationui.VirtualProjectID }
func (h *workspaceHost) CreationHeaderState(width float32, showActions, alone bool) kit.CreationHeader {
	return creationui.ComputeHeaderLayout(width, showActions, alone, h.a.creation.EffectiveStatus().PendingReady)
}
func (h *workspaceHost) RenderCreationHeaderStatusPill(opts workspace.CreationHeaderStatusPillOpts) {
	h.a.creation.RenderHeaderStatusPill(creationui.HeaderStatusPillArgs{
		Theme: opts.Theme, Palette: opts.Pal, Tx: opts.Tx, BlockID: opts.BlockID, PopoverOpen: opts.PopoverOpen, Layout: opts.Layout,
	})
}
func (h *workspaceHost) RenderCreationHeaderActions(t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages, blockID string, layout kit.CreationHeader) {
	h.a.creation.RenderHeaderActions(t, p, m, tx, blockID, layout)
}
func (h *workspaceHost) OpenCreationSession()  { h.a.creation.OpenSession(false) }
func (h *workspaceHost) OpenCreationWorkshop() { h.a.creation.OpenWorkshop() }

func (h *workspaceHost) RenderFilePreviewBlock(t *ui.Theme, p kit.Palette, _ kit.UIMetrics, blockID string, paneW func() float32) {
	h.a.explorer().RenderFilePreviewBlock(explorer.PaneOpts{Theme: t, Palette: p, BlockID: blockID, PaneW: paneW})
}
func (h *workspaceHost) RenderExplorerBlock(t *ui.Theme, p kit.Palette, _ kit.UIMetrics, blockID string, paneW func() float32) {
	h.a.explorer().RenderExplorerBlock(explorer.PaneOpts{Theme: t, Palette: p, BlockID: blockID, PaneW: paneW})
}
func (h *workspaceHost) OpenExplorerInWorkspace(blockID, rootPath string) {
	h.a.explorer().OpenExplorerInWorkspace(blockID, rootPath)
}
func (h *workspaceHost) OpenPreviewTarget(blockID string, target kit.FilePreviewTarget, projectRoot string) {
	h.a.explorer().OpenPreviewTarget(blockID, target, projectRoot)
}
func (h *workspaceHost) DetachPreviewMedia(blockID string) {
	h.a.explorer().DetachPreviewMedia(blockID)
}

func (h *workspaceHost) TerminalRenderBlock(p kit.Palette, blk *kit.UIBlock) {
	h.a.term.RenderBlock(p, func() terminalui.BlockMeta { return h.a.terminalBlockMeta(blk) })
}
func (h *workspaceHost) TerminalBlockTitle(tx locales.Messages, blk *kit.UIBlock) string {
	return h.a.term.BlockTitle(tx, h.a.terminalBlockMeta(blk))
}
func (h *workspaceHost) TerminalLiveCwd(blk *kit.UIBlock) string {
	if blk == nil {
		return ""
	}
	return h.a.term.LiveCwd(blk.ID, h.a.terminalBlockCwd(blk))
}
func (h *workspaceHost) TerminalHasUnreadBell(blockID string) bool {
	if v := h.a.term.View(blockID); v != nil {
		return v.UnreadBell
	}
	return false
}
func (h *workspaceHost) TerminalClearIcon() kit.IconRef { return h.a.termClearIcon() }
func (h *workspaceHost) InitTerminalBlockDefaults(dst, src *kit.UIBlock) {
	h.a.initTerminalBlockDefaults(dst, src)
}
func (h *workspaceHost) InitTerminalBlockOn(blk *kit.UIBlock, serverID string) {
	h.a.initTerminalBlockOn(blk, serverID)
}
func (h *workspaceHost) TerminalMarkPendingFocus(blockID string, userInitiated bool) {
	h.a.term.MarkPendingFocus(blockID, userInitiated)
}
func (h *workspaceHost) TerminalOpenFind(blockID string)        { h.a.term.OpenFind(blockID) }
func (h *workspaceHost) TerminalClearBlock(blockID, tid string) { h.a.term.ClearBlock(blockID, tid) }
func (h *workspaceHost) TerminalDetachView(blockID string)      { h.a.term.DetachView(blockID) }
func (h *workspaceHost) TerminalUpdateAgentSession(blockID, tid, sid string) {
	h.a.term.UpdateAgentSession(blockID, tid, sid)
}
func (h *workspaceHost) TerminalBlurAllViews() bool { return h.a.term.BlurAllViews() }
func (h *workspaceHost) TerminalBlockCwd(blk *kit.UIBlock) string {
	return h.a.terminalBlockCwd(blk)
}
func (h *workspaceHost) TerminalStageInput(blockID, cmd string, autoRun, focus bool) {
	h.a.term.StageInput(blockID, cmd, autoRun, focus)
}
func (h *workspaceHost) ThreadDetailsRenderHeaderActions(opts workspace.TDHeaderActionsOpts) {
	wl, win, blk, w := opts.Layout, opts.Win, opts.Blk, h.a.wsCtrl()
	h.a.threadDetails().RenderHeaderActions(threaddetails.HeaderActionsArgs{
		Theme: opts.Theme, Palette: opts.Pal, Tx: opts.Tx, HeaderActionTone: opts.ActionTone, ActionGap: opts.ActionGap, LeafW: opts.LeafW,
		Block: live.Of(func() threaddetails.BlockRef { return tdBlockRef(blk) }),
		Pane: live.Of(func() threaddetails.HeaderPane {
			zoomed := win.ZoomedBlockID == blk.ID
			return threaddetails.HeaderPane{
				TermOpen:             w.FindOwnedTerminalBlock(win, blk) != nil,
				RightPanelOpen:       w.FindOwnedRightPanelBlock(win, blk) != nil && !zoomed,
				HiddenRightPanelTabs: w.HiddenRightPanelTabCount(win, blk),
				Zoomed:               zoomed,
				CanClose:             opts.CanClosePane(),
			}
		}),
		OnToggleZoom: func() { wl.ToggleZoom(blk.ID) },
		OnClosePane: func() {
			wl.CloseBlock(blk.ID)
			h.a.chatCtrl().SyncAgentAttachments()
			h.a.chatCtrl().RecordWorkspaceNav()
		},
	})
}
func (h *workspaceHost) ThreadDetailsRenderPopoverSheet(t *ui.Theme, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, anchor ui.Element) {
	h.a.threadDetails().RenderPopoverSheet(t, p, tx, live.Of(func() threaddetails.BlockRef { return tdBlockRef(blk) }), anchor)
}
func (h *workspaceHost) ThreadDetailsOpenWorkspacePopover(blockID, tab string) {
	h.a.threadDetails().OpenWorkspacePopover(blockID, tab)
}
func (h *workspaceHost) CachedLocalDevServerPorts(chatBlockID string) []int {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[chatBlockID]
	if blk == nil {
		return nil
	}
	raw := h.a.threadDetails().CachedLocalDevServers(blk.ID, blk.SessionID)
	ports := make([]int, 0, len(raw))
	for _, srv := range raw {
		ports = append(ports, srv.Port)
	}
	return ports
}

func (h *workspaceHost) MobileRefreshing() *bool {
	return &h.a.chatCtrl().State.SidebarShelves.SidebarRefreshing
}
