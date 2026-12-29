package main

import (
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/internal/ui/workspace"
	"kong/locales"
)

func (a *app) shortcuts() *shortcutsui.Controller {
	if a.subsystems.shortcuts == nil {
		a.subsystems.shortcuts = shortcutsui.New(&shortcutsHost{a: a})
	}
	return a.subsystems.shortcuts
}

func (a *app) executeShortcut(id string) bool      { return a.shortcuts().Execute(id) }
func (a *app) shortcutDisplayFor(id string) string { return a.shortcuts().DisplayFor(id) }

// shortcutSettingsDidNavigate must run after settings navigation or history.
func (a *app) shortcutSettingsDidNavigate() {
	a.shortcuts().SettingsDidNavigate()
}

type shortcutsHost struct {
	a *app
}

func (h *shortcutsHost) Prefs() *prefs.Preferences            { return &h.a.prefs }
func (h *shortcutsHost) Messages() locales.Messages           { return h.a.msg() }
func (h *shortcutsHost) EffectiveLocale(c *ui.Context) string { return h.a.effectiveLocale(c) }
func (h *shortcutsHost) PreferencesChanged()                  { h.a.preferencesChanged() }
func (h *shortcutsHost) ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	return h.a.applyTheme(c)
}
func (h *shortcutsHost) MainWindow() *mygo.Window { return h.a.win }
func (h *shortcutsHost) IsAuxiliaryWindow(target *mygo.Window) bool {
	return target == h.a.winLifecycle.settingsWin || target == h.a.settings.ThemeEditor.Editor
}
func (h *shortcutsHost) IsToolsCategoryActive() bool {
	a := h.a
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.winLifecycle.settingsWin {
		return a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) && settingsui.Categories[a.settings.Nav.Selected].ID == "tools"
	}
	return !a.winLifecycle.runtimeReady && a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) && settingsui.Categories[a.settings.Nav.Selected].ID == "tools"
}
func (h *shortcutsHost) IsShortcutsSubpageActive() bool {
	return h.a.settings.Nav.Selected == settingsui.CategoryIndex("general") && h.a.settings.Nav.Subpage == "shortcuts"
}
func (h *shortcutsHost) OpenSettings() { h.a.openSettings() }
func (h *shortcutsHost) OpenDiagnosticsSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	h.a.settingsCtrl().OpenOnPage()
}
func (h *shortcutsHost) OpenShortcutsSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("general"))
	h.a.settings.NavigateSubpage("shortcuts")
	h.a.settingsCtrl().OpenOnPage()
}
func (h *shortcutsHost) ToggleSideColumn() { h.a.wsCtrl().ToggleSideColumn() }
func (h *shortcutsHost) ToggleSidebar()    { h.a.wsCtrl().ToggleSidebar() }

// FocusSidebarSearch starts a search. The phone's is the quick palette, in
// reach of the thumb.
func (h *shortcutsHost) FocusSidebarSearch() bool {
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		h.a.sidebarUI().OpenQuickPalette(false)
		h.a.invalidateAllWindows()
		return true
	}
	return h.a.chatCtrl().FocusSidebarSearch()
}
func (h *shortcutsHost) NavigateHistory(delta int) bool {
	if h.a.navigateFocusedBrowserHistory(delta) {
		return true
	}
	return h.a.chatCtrl().NavigateHistory(delta)
}
func (h *shortcutsHost) TriggerNewSession() { h.a.chatCtrl().TriggerShortcutNewSession() }
func (h *shortcutsHost) ToggleActiveOrSelectedPin() bool {
	return h.a.chatCtrl().ToggleActiveOrSelectedPin()
}
func (h *shortcutsHost) SettleActiveOrSelectedSession() bool {
	return h.a.chatCtrl().SettleActiveOrSelectedAndAdvance()
}
func (h *shortcutsHost) JumpNextAttentionSession() bool {
	return h.a.chatCtrl().JumpNextAttentionSession()
}
func (h *shortcutsHost) ToggleDecisionDeck() bool {
	h.a.sidebarUI().ToggleDecisionDeck()
	return true
}
func (h *shortcutsHost) ToggleSessionOverview() { h.a.ToggleSessionOverview() }
func (h *shortcutsHost) OpenBotApps()           { h.a.openBotApps() }
func (h *shortcutsHost) ShowTasks()             { h.a.showTasks("") }
func (h *shortcutsHost) TaskAtHand() bool {
	return h.a.wsCtrl().EnsureLayout().InTasks() && h.a.issuesUI().AtHand()
}
func (h *shortcutsHost) CopyTaskName() bool          { return h.a.issuesUI().CopyName(h.a.msg()) }
func (h *shortcutsHost) DeleteTask() bool            { return h.a.issuesUI().Delete(h.a.msg()) }
func (h *shortcutsHost) ToggleQuickPalette(cmd bool) { h.a.sidebarUI().ToggleQuickPalette(cmd) }
func (h *shortcutsHost) ToggleScreensaver()          { h.a.shell().ToggleScreensaver() }
func (h *shortcutsHost) ToggleLayoutGuides()         { h.a.shell().ToggleLayoutGuides() }
func (h *shortcutsHost) CheckUpdatesInteractive(w *mygo.Window) {
	h.a.shell().CheckForUpdatesInteractive(w)
}
func (h *shortcutsHost) AcceptOrInstallUpdate(w *mygo.Window) {
	h.a.shell().AcceptOrInstallUpdate(w)
}
func (h *shortcutsHost) AcceptUpdateWhenIdle(w *mygo.Window) {
	h.a.shell().AcceptUpdateWhenIdle(w)
}
func (h *shortcutsHost) ShowUpdateStatus()              { h.a.shell().ShowUpdateStatus() }
func (h *shortcutsHost) CreationOpenSession(v bool)     { h.a.creation.OpenSession(v) }
func (h *shortcutsHost) CreationOpenWorkshop()          { h.a.creation.OpenWorkshop() }
func (h *shortcutsHost) UsageToggle()                   { h.a.usage.Toggle() }
func (h *shortcutsHost) UsageHandleCloseShortcut() bool { return h.a.usage.HandleCloseShortcut() }
func (h *shortcutsHost) VersionClipboardText(fb string) string {
	return h.a.shell().VersionClipboardText(fb)
}
func (h *shortcutsHost) DebugSummaryClipboardText() string {
	return h.a.shell().DebugSummaryClipboardText()
}
func (h *shortcutsHost) ClientStateConfigPath() string { return gateway.ClientStateConfigPath() }
func (h *shortcutsHost) ActionBlockedToast(title, body string) {
	h.a.shell().ActionBlockedToast(title, body)
}
func (h *shortcutsHost) ContentFontSizeFloat() float64 { return h.a.contentFontSizeFloat() }
func (h *shortcutsHost) InvalidateAllWindows()         { h.a.invalidateAllWindows() }
func (h *shortcutsHost) RefreshMain()                  { h.a.refreshMain() }
func (h *shortcutsHost) CycleRightPanelSurface(delta int) bool {
	return h.a.wsCtrl().CycleFocusedRightPanelSurface(delta)
}
func (h *shortcutsHost) HasActiveTerminalBlock() bool {
	blk, _ := h.a.activeTerminalBlock()
	return blk != nil
}
func (h *shortcutsHost) PasteToActiveTerminal(readClipboard func() string) {
	if _, v := h.a.activeTerminalBlock(); v != nil && v.Term != nil {
		if text := readClipboard(); text != "" {
			v.Term.Paste(text)
		}
	}
}
func (h *shortcutsHost) FocusedBlockID() string {
	if win := h.a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil {
		return win.FocusedBlockID
	}
	return ""
}
func (h *shortcutsHost) BindConfigurationMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items []shortcutsui.MenuActionItem) {
	sheetItems := make([]kit.ActionSheetItem, len(items))
	for i, it := range items {
		sheetItems[i] = kit.ActionSheetItem{
			Label: it.Label, Icon: it.Icon, Destructive: it.Destructive, Run: it.Run,
		}
	}
	if kit.IsPhoneWorkspace(c) && h.a.wsCtrl().UseTouchUI(c) {
		h.a.wsCtrl().AttachAdaptiveMenuButton(c, p, btn, key, title, sheetItems)
		return
	}
	btn.PopoverMenuButton(func(m *ui.Menu) { workspace.PopulateUIMenuFromActions(m, sheetItems) })
}

func (h *shortcutsHost) TabNew() bool {
	a := h.a
	if wl := a.wsCtrl().EnsureLayout(); wl != nil {
		if win := wl.ActiveWindow(); win != nil {
			if blk := wl.Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == blockKindRightPanel {
				rp := a.wsCtrl().EnsureRightPanelPane(blk.ID)
				if len(rp.Surfaces) > 0 {
					rp.AddMenuOpen = !rp.AddMenuOpen
					rp.AddMenuHighlightIdx = -1
				} else {
					rp.AddMenuOpen = false
				}
				a.invalidateAllWindows()
				return true
			}
		}
	}
	if blk, _ := a.activeTerminalBlock(); blk != nil {
		a.openNewTerminalInWorkspace("tab", "")
	} else {
		a.wsCtrl().EnsureLayout().AddWindow(blockKindAgentChat)
		a.chatCtrl().RecordWorkspaceNav()
	}
	return true
}

func (h *shortcutsHost) TabClose() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	if wl.Side() != "" || len(wl.SessionWindows()) <= 1 {
		return false
	}
	if win := wl.ActiveWindow(); win != nil {
		wl.CloseWindow(win.ID)
		h.a.chatCtrl().SyncAgentAttachments()
		h.a.chatCtrl().RecordWorkspaceNav()
	}
	return true
}

func (h *shortcutsHost) TabCloseOthers() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if !win.HasSessions() || len(wl.SessionWindows()) <= 1 {
		return false
	}
	var closeIDs []string
	for _, w := range wl.SessionWindows() {
		if w.ID != win.ID {
			closeIDs = append(closeIDs, w.ID)
		}
	}
	for _, wid := range closeIDs {
		wl.CloseWindow(wid)
	}
	h.a.chatCtrl().SyncAgentAttachments()
	h.a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) CycleWorkspaceTab(delta int) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	wins := wl.SessionWindows()
	if wl.Side() != "" || len(wins) <= 1 {
		return false
	}
	idx := max(0, slices.IndexFunc(wins, func(w *WorkspaceWindow) bool { return w.ID == wl.ActiveWindowID }))
	next := (idx + delta + len(wins)) % len(wins)
	wl.ActiveWindowID = wins[next].ID
	if blk := wl.Blocks[wins[next].FocusedBlockID]; blk != nil && blk.Kind == blockKindTerminal {
		h.a.term.MarkPendingFocus(blk.ID, true)
	}
	h.a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) SplitPane(side string) bool {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if !win.HasSessions() {
		return false
	}
	anchor := wl.Blocks[win.FocusedBlockID]
	kind := blockKindAgentChat
	if anchor != nil && anchor.Kind == blockKindTerminal {
		kind = blockKindTerminal
	}
	newID := wl.SplitBlockSideWithPercent(win.FocusedBlockID, side, kind, 50)
	if newID == "" {
		return false
	}
	wl.BalanceActiveWindow()
	if kind == blockKindTerminal {
		a.initTerminalBlockDefaults(wl.Blocks[newID], anchor)
		a.term.MarkPendingFocus(newID, false)
	}
	a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) FocusPane(dir string) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	nextID := wl.FocusBlockInDirection(dir)
	if nextID == "" {
		return false
	}
	if blk := wl.Blocks[nextID]; blk != nil && blk.Kind == blockKindTerminal {
		h.a.term.MarkPendingFocus(blk.ID, true)
	}
	h.a.invalidateAllWindows()
	return true
}

func (h *shortcutsHost) FloatFocusedPane() bool {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if !win.HasSessions() {
		return false
	}
	anchor := wl.Blocks[win.FocusedBlockID]
	newID, copiedSrc := wl.ToggleFloatFocusedPane()
	if newID == "" {
		return false
	}
	if copiedSrc != nil {
		a.wsCtrl().InitFloatedBlockCopy(newID, copiedSrc)
	} else if blk := wl.Blocks[newID]; blk != nil && blk.Kind == blockKindTerminal {
		a.initTerminalBlockDefaults(blk, anchor)
		a.term.MarkPendingFocus(blk.ID, true)
	}
	a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) NewFloatingPane() {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ShowSessions()
	kind := blockKindAgentChat
	if win != nil {
		if anchor := wl.Blocks[win.FocusedBlockID]; anchor != nil && anchor.Kind == blockKindTerminal {
			kind = blockKindTerminal
		}
	}
	if kind == blockKindTerminal {
		a.openNewTerminalInWorkspace("float", "")
	} else {
		wl.AddFloatingLayer(kind)
		a.chatCtrl().RecordWorkspaceNav()
	}
}

func (h *shortcutsHost) MinimizeFocusedFloating() bool {
	return h.a.wsCtrl().EnsureLayout().MinimizeFocusedFloating()
}
func (h *shortcutsHost) MinimizeAllFloating() bool {
	return h.a.wsCtrl().EnsureLayout().MinimizeAllFloating()
}
func (h *shortcutsHost) ZoomFocusedPane() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	wl.ToggleZoom(win.FocusedBlockID)
	return true
}
func (h *shortcutsHost) ToggleTerminalSplit() bool {
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	return win.HasSessions() && h.a.wsCtrl().ToggleWorkspaceTerminalSplit(win.FocusedBlockID)
}
func (h *shortcutsHost) ToggleRightPanel() bool {
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil {
		return false
	}
	if blk := h.a.wsCtrl().EnsureLayout().BotChatBlock(); win.IsBots() && (blk == nil || h.a.wsCtrl().FindOwnedRightPanelBlock(win, blk) == nil) {
		// Beside a Bot's chat is its profile. The panel shows only with a file in it.
		return h.a.botsUI().ToggleProfile()
	}
	if win.IsPage() && !h.a.wsCtrl().HasPanelBesidePage(win) {
		return true // the panel beside a page shows what was opened from it
	}
	h.a.wsCtrl().ToggleWorkspaceRightPanel(win.FocusedBlockID)
	return true
}
func (h *shortcutsHost) CloseFocusedPane() bool { return h.a.closeFocusedPane() }
func (h *shortcutsHost) BalanceActiveWindow() bool {
	return h.a.wsCtrl().EnsureLayout().BalanceActiveWindow()
}
func (h *shortcutsHost) ApplyGoldenRatio() bool {
	return h.a.wsCtrl().EnsureLayout().ApplyGoldenRatioActive()
}

func (h *shortcutsHost) CloseOtherPanes() bool {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	keepParentID := ""
	if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
		childSessID := ""
		if blk.Kind == blockKindAgentChat {
			if sess, ok := a.chatCtrl().AgentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
				childSessID = sess.ID
			}
		} else if blk.Kind == blockKindRightPanel {
			if scBlk := a.wsCtrl().ActiveRightPanelSideChatBlock(blk); scBlk != nil && scBlk.SessionID != "" {
				childSessID = scBlk.SessionID
			}
		}
		if childSessID != "" {
			rootID := a.companion().RootCompanionParentID(childSessID)
			if parent := a.chatCtrl().ChatBlockForSessionInWindow(win, rootID); parent != nil {
				keepParentID = parent.ID
			}
		}
	}
	return wl.CloseOtherBlocks(win.FocusedBlockID, keepParentID) > 0
}

func (h *shortcutsHost) HandleFindShortcut(op string) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return false
	}
	if blk.Kind == blockKindRightPanel {
		if page := h.a.wsCtrl().ActiveRightPanelBrowserPage(blk); page != nil {
			return h.a.subsystems.browser.HandleFindShortcut(browserPage(page), op)
		}
	}
	if sub := h.a.wsCtrl().ActiveRightPanelSubBlock(blk); sub != nil {
		if sub.Kind == blockKindFilePreview || sub.Kind == blockKindExplorer || sub.Kind == blockKindTerminal {
			blk = sub
		}
	}
	switch blk.Kind {
	case kit.BlockKindTasks:
		if op == "open" {
			h.a.issuesUI().StartSearch()
			h.a.invalidateAllWindows()
		}
		return op == "open"
	case blockKindTerminal:
		return h.a.term.HandleFindShortcut(blk.ID, op)
	case blockKindFilePreview:
		if h.a.explorer().HandlePreviewFindShortcut(blk.ID, op) {
			return true
		}
	case blockKindExplorer:
		if h.a.explorer().HandleExplorerFindShortcut(blk.ID, op) {
			return true
		}
	}
	return false
}

// closeFocusedPane closes the active tab of a focused Right Panel (closing the
// Right Panel itself when its last tab closes), or closes the pane that has the
// focus in the active workspace window, and the workspace window with it when
// that was its last pane.
func (a *app) closeFocusedPane() bool {
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && kit.IsWorkbenchDockedChatBlock(blk) {
		return a.wsCtrl().HideWorkbenchChat(blk.WorkbenchKey)
	}
	if blk != nil && blk.Kind == blockKindRightPanel && kit.IsStandaloneWorkbenchBlock(blk) {
		if a.wsCtrl().CloseActiveRightPanelSurface(blk.ID) {
			return true
		}
		return a.wsCtrl().CloseWorkbench(blk.WorkbenchKey)
	}
	if blk != nil && blk.Kind == blockKindRightPanel && a.wsCtrl().CloseActiveRightPanelSurface(blk.ID) {
		return true
	}
	// Never close the sole draft primary chat pane and leave an orphaned Right Panel behind.
	if blk != nil && blk.Kind == blockKindAgentChat && !a.wsCtrl().IsCompanionBlock(blk) && blk.SessionID == "" && a.wsCtrl().CountPrimaryChatBlocksInWindow(win) == 1 {
		if rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, blk); rpBlk != nil {
			if a.wsCtrl().CloseActiveRightPanelSurface(rpBlk.ID) {
				return true
			}
			if wl.CloseBlock(rpBlk.ID) {
				win.FocusedBlockID = blk.ID
				a.chatCtrl().SyncAgentAttachments()
				a.chatCtrl().RecordWorkspaceNav()
				a.invalidateAllWindows()
				return true
			}
		}
	}
	isSideChat := blk != nil && (len(blk.SideChatTabs) > 0 || (blk.Kind == blockKindRightPanel && a.wsCtrl().RightPanelHasSideChat(blk.ID)))
	if blk != nil && !isSideChat {
		if sess, ok := a.chatCtrl().AgentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	if isSideChat {
		if !a.companion().CloseSideChatPaneBlock(blk.ID) {
			return false
		}
	} else if !wl.CloseBlock(win.FocusedBlockID) {
		return false
	} else {
		a.chatCtrl().SyncAgentAttachments()
	}
	a.chatCtrl().RecordWorkspaceNav()
	a.invalidateAllWindows()
	return true
}
