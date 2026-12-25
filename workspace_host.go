package main

import (
	"context"
	chat "kong/internal/ui/chat"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	sidebarui "kong/internal/ui/chat/sidebar"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
	shortcutsui "kong/internal/ui/shortcuts"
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
	blockKindOrchestrator  = kit.BlockKindOrchestrator
	blockKindWireInspector = kit.BlockKindWireInspector

	layerKindTiled    = kit.LayerKindTiled
	layerKindFloating = kit.LayerKindFloating

	chatSlotPlaceholder = kit.ChatSlotPlaceholder

	rpKindBrowser       = workspace.RPKindBrowser
	rpKindTerminal      = workspace.RPKindTerminal
	rpKindFiles         = workspace.RPKindFiles
	rpKindDiff          = workspace.RPKindDiff
	rpKindPR            = workspace.RPKindPR
	rpKindPRs           = workspace.RPKindPRs
	rpKindDevice        = workspace.RPKindDevice
	rpKindRemoteDesktop = workspace.RPKindRemoteDesktop
	rpKindSideChat      = workspace.RPKindSideChat
	rpKindWire          = workspace.RPKindWire

	compactDrawerDragIdle  = workspace.CompactDrawerDragIdle
	compactDrawerDragOpen  = workspace.CompactDrawerDragOpen
	compactDrawerDragClose = workspace.CompactDrawerDragClose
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
func (h *workspaceHost) ShortcutsPrefs() prefs.ShortcutPreferences  { return h.a.prefs.Shortcuts }
func (h *workspaceHost) Material() int                              { return h.a.material }
func (h *workspaceHost) Density() int                               { return h.a.density }
func (h *workspaceHost) Motion() int                                { return h.a.motion }
func (h *workspaceHost) Collapsed() bool                            { return h.a.collapsed }
func (h *workspaceHost) SetCollapsed(collapsed bool)                { h.a.collapsed = collapsed }
func (h *workspaceHost) SidebarWidth() float32                      { return h.a.sidebarWidth }
func (h *workspaceHost) SetSidebarWidth(width float32)              { h.a.sidebarWidth = width }
func (h *workspaceHost) PreferencesChanged()                        { h.a.preferencesChanged() }
func (h *workspaceHost) ResolvedUIZoom() float32                    { return h.a.resolvedUIZoom() }
func (h *workspaceHost) MonoFontFamily() string                     { return h.a.monoFontFamily() }

func (h *workspaceHost) MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color) {
	return kit.MainSurfaces(h.a.material, h.a.wsCtrl().IsDesktopPlatform(), t, p)
}

func (h *workspaceHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(h.a.material, t, p)
}

func (h *workspaceHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(h.a.material, t, p)
}

func (h *workspaceHost) RenderAgentMarkdown(c *ui.Context, opts workspace.AgentMarkdownOpts) ui.Element {
	style := chat.AgentMarkdownChatStyle
	if opts.Preview {
		style = chat.AgentMarkdownPreviewStyle
	}
	return h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
		BlockID: opts.BlockID, Source: opts.Source, Style: style,
		Tone: opts.Tone, ToneOverride: opts.ToneOverride, MaxLines: opts.MaxLines,
		Title: opts.Title, FontSize: opts.FontSize, FontWeight: opts.FontWeight,
	})
}

func (h *workspaceHost) SidebarEdgeColor(dark bool, p kit.Palette) (ui.Color, float32) {
	return kit.SidebarEdgeColor(h.a.material, dark, p)
}

func (h *workspaceHost) SplitDividerColor(dark bool, p kit.Palette) ui.Color {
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
func (h *workspaceHost) FullScreen() bool            { return h.a.winLifecycle.fullScreen }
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

func (h *workspaceHost) MainView(c *ui.Context)            { h.a.view(c) }
func (h *workspaceHost) CurrentLocale() string             { return h.a.currentLocale() }
func (h *workspaceHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *workspaceHost) Msg() locales.Messages             { return h.a.msg() }
func (h *workspaceHost) InvalidateAllWindows()             { h.a.invalidateAllWindows() }
func (h *workspaceHost) RefreshMain()                      { h.a.refreshMain() }
func (h *workspaceHost) UpdateDockVisibility()             { h.a.shell().UpdateDockVisibility() }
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

func (h *workspaceHost) GestureTrackpadState() (x float32, t time.Time, ignored bool) {
	w := &h.a.winLifecycle
	return w.gestureX, w.gestureTime, w.gestureIgnored
}

func (h *workspaceHost) SetGestureTrackpadState(x float32, t time.Time, ignored bool) {
	w := &h.a.winLifecycle
	w.gestureX, w.gestureTime, w.gestureIgnored = x, t, ignored
}

func (h *workspaceHost) SidebarListScrollY() float32 {
	st := &h.a.chatCtrl().State
	if strings.TrimSpace(st.SearchQuery) != "" {
		return st.SidebarShelves.SidebarSearchScroll.Y
	}
	return st.SidebarShelves.SidebarListScroll.Y
}

func (h *workspaceHost) ScrollSidebarListToTop(disableMotion bool) {
	var anim ui.Animation
	if !disableMotion {
		anim = h.a.agentScrollGlideAnim()
	}
	shelves := &h.a.chatCtrl().State.SidebarShelves
	if shelves.SidebarListScroll.Y > 1 {
		if disableMotion {
			shelves.SidebarListScroll.Y = 0
		} else {
			shelves.SidebarListScroll.ScrollTo(0, 0, anim)
		}
	}
	if shelves.SidebarSearchScroll.Y > 1 {
		if disableMotion {
			shelves.SidebarSearchScroll.Y = 0
		} else {
			shelves.SidebarSearchScroll.ScrollTo(0, 0, anim)
		}
	}
}

func (h *workspaceHost) RecordWorkspaceNav() { h.a.chatCtrl().RecordWorkspaceNav() }
func (h *workspaceHost) CanNavigateHistory(dir int) bool {
	return h.a.chatCtrl().CanNavigateHistory(dir)
}
func (h *workspaceHost) HandleContentHistoryGesture(c *ui.Context, ev ui.InputEvent) bool {
	return h.a.handleContentHistoryGestureWithContext(c, ev)
}
func (h *workspaceHost) HistorySwipeOverlay(c *ui.Context, p kit.Palette) {
	h.a.historySwipeOverlay(c, p)
}
func (h *workspaceHost) TrackLayoutGuide(label string, handle *ui.Handle) {
	h.a.shell().TrackLayoutGuide(label, handle)
}
func (h *workspaceHost) SidebarGuideHandle() *ui.Handle {
	return &h.a.shell().LayoutGuides.Sidebar
}
func (h *workspaceHost) SelectedProjectID() string {
	return h.a.chatCtrl().State.SidebarSearch.SelectedProjectID
}
func (h *workspaceHost) SetProjectFilterOpen(open bool) {
	h.a.chatCtrl().State.SidebarSearch.ProjectFilterOpen = open
}
func (h *workspaceHost) AnySessionRunning() bool { return h.a.sidebarUI().AnySessionRunning() }

func (h *workspaceHost) RenderSidebarBody(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topPad float32) {
	if !h.a.wsCtrl().UsesPhoneSessionRoot() && h.a.wsCtrl().EnsureLayout().InBots() {
		h.a.renderBotsSidebar(c, p)
		return
	}
	h.a.sidebarUI().RenderBody(c, t, p, m, topPad)
}

func (h *workspaceHost) OpenQuickPalette(preferCommands bool) {
	h.a.sidebarUI().OpenQuickPalette(preferCommands)
}

func (h *workspaceHost) ProjectPickerVal(blockID string) (val string, clearVal func()) {
	pv := h.a.chatCtrl().State.Panes[blockID]
	if pv == nil || pv.ProjectPickerVal == "" {
		return "", nil
	}
	val = pv.ProjectPickerVal
	clearVal = func() {
		pv.ProjectPickerVal = ""
	}
	return val, clearVal
}

func (h *workspaceHost) RenderProjectPickerPopover(c *ui.Context, anchor ui.Element, opts workspace.ProjectPickerPopoverOpts) {
	pv := h.a.chatCtrl().State.EnsurePaneView(opts.BlockID)
	h.a.sidebarUI().RenderProjectPickerPopover(c, opts.Theme, opts.Pal, opts.Tones, opts.Tx, anchor, sidebarui.ProjectPickerProps{
		KeyID:         "hdr-proj-sheet-" + opts.BlockID,
		SheetTitle:    opts.Tx.PaletteSectionProjects(),
		Selected:      &pv.ProjectPickerVal,
		Open:          opts.Open,
		CurrentProjID: opts.CurrentProjID,
		AttachFrom:    ui.AnchorBottomStart,
		AttachTo:      ui.AnchorTopStart,
	})
}

func (h *workspaceHost) OpenSettings() { h.a.openSettings() }
func (h *workspaceHost) OpenSettingsCategory(cat string) {
	h.a.settingsCtrl().OpenSettingsCategory(cat)
}
func (h *workspaceHost) ShortcutDisplayFor(id string) string {
	return h.a.shortcutDisplayFor(id)
}
func (h *workspaceHost) TriggerShortcutNewSession() { h.a.chatCtrl().TriggerShortcutNewSession() }
func (h *workspaceHost) ShowActionBlockedToast(title, reason string) {
	h.a.shell().ActionBlockedToast(title, reason)
}
func (h *workspaceHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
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
		rpOverlayBlocking = (pv != nil && (pv.PickerUI.ModelPickerOpen || pv.TriggerUI.ComposerTriggerKind != "")) ||
			td.wsGitA.WorkspacePopoverOpen || td.tdLayout.CommitDialogOpen || td.tdMenusB.ScriptModalOpen || td.anyTDMenuOpen()
		return
	}
	tdBlocking = composerFocused
	rpOverlayBlocking = pv != nil && (pv.PickerUI.ModelPickerOpen || pv.TriggerUI.ComposerTriggerKind != "")
	return
}

func (h *workspaceHost) SessionTurnDiffNonEmpty(sessionID string) bool {
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil {
		return strings.TrimSpace(sv.TurnDiff) != ""
	}
	return false
}

func (h *workspaceHost) FocusChatComposer(blockID string) {
	h.a.chatCtrl().State.EnsurePaneView(blockID).CompFocus.ComposerHandle.Focus()
}
func (h *workspaceHost) BlurChatInputs(c *ui.Context) bool {
	changed := false
	for _, pv := range h.a.chatCtrl().State.Panes {
		if pv != nil {
			if pv.CompFocus.ComposerFocusBind || pv.CompFocus.ComposerFocused {
				changed = true
			}
			pv.CompFocus.ComposerFocusBind = false
			pv.CompFocus.ComposerFocused = false
			pv.CompFocus.ComposerHandle.CancelFocus(c)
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
func (h *workspaceHost) RenderWorkbenchSessionSwitcher(c *ui.Context, anchor ui.Element, opts workspace.WorkbenchSessionSwitcherOpts) {
	h.a.chatCtrl().RenderWorkbenchSessionSwitcher(c, anchor, chat.WorkbenchSessionSwitcherArgs{
		Theme:    opts.Theme,
		Pal:      opts.Pal,
		Tones:    kit.AgentTones(opts.Tones),
		Tx:       opts.Tx,
		BlockID:  opts.BlockID,
		ServerID: opts.ServerID,
		RootPath: opts.RootPath,
		ProjID:   opts.ProjID,
		SessID:   opts.SessID,
		Open:     opts.Open,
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
func (h *workspaceHost) CloseOrchestratorPaneBlock(blk *kit.UIBlock) {
	h.a.closeOrchestratorPaneBlock(blk)
}

func (h *workspaceHost) RenderAgentChatBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool, paneW float32) {
	h.a.chatCtrl().RenderAgentChatBlock(c, t, p, m, blk, fadeContent, paneW)
}
func (h *workspaceHost) RenderOrchestratorPaneBlock(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock) {
	h.a.orchestrator().RenderPaneBlock(c, h.a.orchestratorPaneArgs(c, t, p, blk))
}

func (h *workspaceHost) CreationModeEnabled() bool        { return h.a.creationModeEnabled() }
func (h *workspaceHost) CreationVirtualProjectID() string { return creationui.VirtualProjectID }
func (h *workspaceHost) CreationHeaderState(creationW float32, showActions, isSingleInLayer bool) (any, bool) {
	hl := creationui.ComputeHeaderLayout(creationW, showActions, isSingleInLayer, h.a.creation.EffectiveStatus().PendingReady)
	return hl, hl.ShowStatusPill
}
func (h *workspaceHost) RenderCreationHeaderStatusPill(c *ui.Context, opts workspace.CreationHeaderStatusPillOpts) {
	hl, ok := opts.Layout.(creationui.HeaderLayout)
	if !ok {
		return
	}
	h.a.creation.RenderHeaderStatusPill(c, creationui.HeaderStatusPillArgs{
		Theme:       opts.Theme,
		Palette:     opts.Pal,
		Tx:          opts.Tx,
		BlockID:     opts.BlockID,
		PopoverOpen: opts.PopoverOpen,
		Layout:      hl,
	})
}
func (h *workspaceHost) RenderCreationHeaderActions(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages, blockID string, layout any) {
	hl, ok := layout.(creationui.HeaderLayout)
	if !ok {
		return
	}
	h.a.creation.RenderHeaderActions(c, t, p, m, tx, blockID, hl)
}
func (h *workspaceHost) OpenCreationSession()  { h.a.creation.OpenSession(false) }
func (h *workspaceHost) OpenCreationWorkshop() { h.a.creation.OpenWorkshop() }

func (h *workspaceHost) RenderFilePreviewBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32) {
	h.a.explorer().RenderFilePreviewBlock(c, explorer.RenderPreviewOpts{
		Theme: t, Palette: p, BlockID: blockID, FadeContent: fadeContent, PaneW: paneW,
	})
}
func (h *workspaceHost) RenderExplorerBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32) {
	h.a.explorer().RenderExplorerBlock(c, explorer.RenderExplorerOpts{
		Theme: t, Palette: p, BlockID: blockID, FadeContent: fadeContent, PaneW: paneW,
	})
}
func (h *workspaceHost) ExplorerRoot(blockID string) string {
	return h.a.explorer().ExplorerRoot(blockID)
}
func (h *workspaceHost) ExplorerServerID(blockID string) string {
	return h.a.explorer().ExplorerServerID(blockID)
}
func (h *workspaceHost) RefreshExplorerPane(blockID string) {
	h.a.explorer().RefreshExplorerPane(blockID)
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
func (h *workspaceHost) IsMediaScrubberPreview(id string) bool {
	return h.a.explorer().IsMediaScrubberPreview(id)
}

func (h *workspaceHost) TerminalRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool) {
	h.a.term.RenderBlock(c, t, p, m, h.a.terminalBlockMeta(blk), fadeContent)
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
func (h *workspaceHost) TerminalBlurAllViews(c *ui.Context) bool { return h.a.term.BlurAllViews(c) }
func (h *workspaceHost) TerminalBlockCwd(blk *kit.UIBlock) string {
	return h.a.terminalBlockCwd(blk)
}
func (h *workspaceHost) TerminalStageInput(blockID, cmd string, autoRun, focus bool) {
	h.a.term.StageInput(blockID, cmd, autoRun, focus)
}
func (h *workspaceHost) ThreadDetailsRenderHeaderActions(c *ui.Context, opts workspace.TDHeaderActionsOpts) {
	args := h.a.fillTDHeaderActionsArgs(opts.Layout, opts.Win, opts.Blk, threaddetailsHeaderArgs(opts.Theme, opts.Pal, opts.Tx, opts.ActionTone, opts.ActionGap, opts.CanClosePane, opts.LeafW))
	h.a.threadDetails().RenderHeaderActions(c, args)
}
func (h *workspaceHost) ThreadDetailsRenderPopoverSheet(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, anchor ui.Element) {
	h.a.threadDetails().RenderPopoverSheet(c, t, p, tx, tdBlockRef(blk), anchor)
}
func (h *workspaceHost) ThreadDetailsOpenWorkspacePopover(c *ui.Context, blockID, tab string) {
	h.a.threadDetails().OpenWorkspacePopover(c, blockID, tab)
}
func (h *workspaceHost) CachedLocalDevServerPorts(chatBlockID string) []int {
	raw := h.a.threadDetails().CachedLocalDevServers(chatBlockID)
	ports := make([]int, 0, len(raw))
	for _, srv := range raw {
		ports = append(ports, srv.Port)
	}
	return ports
}
