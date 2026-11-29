package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
	"runtime"
	"slices"
)

func (a *app) executeShortcut(id string) bool {
	if handled, ok := a.executeClientControlShortcut(id); ok {
		return handled
	}
	if handled, ok := a.executeWorkspaceTabShortcut(id); ok {
		return handled
	}
	if handled, ok := a.executePaneShortcut(id); ok {
		return handled
	}
	return false
}

func (a *app) executeClientControlShortcut(id string) (bool, bool) {
	switch id {
	case "client.settings":
		a.openSettings()
	case "client.diagnostics":
		a.openLogsSettings()
	case "client.shortcuts.edit":
		a.settings.navigate(settingsCategoryIndex("general"))
		a.settings.navigateSubpage("shortcuts")
		a.openSettings()
	case "client.sidebar.toggle":
		a.toggleSidebar()
	case "client.sidebar.filter.focus":
		return a.focusSidebarSearch(), true
	case "client.navigation.back":
		return a.navigateHistory(-1), true
	case "client.navigation.forward":
		return a.navigateHistory(1), true
	case "session.new":
		a.triggerShortcutNewSession()
	case "session.pin":
		return a.toggleActiveOrSelectedPin(), true
	case "session.switch":
		a.toggleQuickPalette(false)
	case "client.palette.toggle":
		a.toggleQuickPalette(true)
	case "client.close":
		// Close targets the window that received the keyboard. In particular,
		// a shortcut from Settings must never close the main window.
		target := mygo.FocusedWindow()
		if target == nil {
			return false, true
		}
		return a.performCloseShortcut(target), true
	case "client.window.close", "client.window.fullscreen.toggle":
		// Window commands target the window that received the keyboard. In
		// particular, a shortcut from Settings must never close the main window.
		target := mygo.FocusedWindow()
		if target == nil {
			return false, true
		}
		if id == "client.window.fullscreen.toggle" && !a.windowSupportsFullScreen(target) {
			return false, true
		}
		return performShortcutWindowAction(id, target), true
	case "client.tab_style.toggle":
		a.prefs.Interface.Layout = (a.prefs.Interface.Layout + 1) % 3
		a.preferencesChanged()
		a.syncShortcutMenu()
	case "client.screensaver":
		a.toggleScreensaver()
	case "client.layout_guides.toggle":
		a.toggleLayoutGuides()
	case "client.update.check":
		a.checkForUpdatesInteractive(mygo.FocusedWindow())
	case "client.update.install", "client.update.accept":
		a.acceptOrInstallUpdate(mygo.FocusedWindow())
	case "client.update.accept_when_idle":
		a.acceptUpdateWhenIdle(mygo.FocusedWindow())
	case "client.update.status":
		a.showUpdateStatus()
	case "client.update.set_automation", "client.update.set_channel":
		a.openUpdateSettings()
	case "client.creation.open":
		if runtime.GOOS != "darwin" {
			return false, true
		}
		a.openCreationSession(false)
	case "client.creation.workshop":
		if runtime.GOOS != "darwin" {
			return false, true
		}
		a.openCreativeWorkshop()
	case "client.usage.open":
		a.toggleUsage()
	case "client.find.open":
		return a.executeFindShortcut("open"), true
	case "client.find.next":
		return a.executeFindShortcut("next"), true
	case "client.find.previous":
		return a.executeFindShortcut("prev"), true
	case "client.font.increase":
		a.runFontShortcutAction(func() {
			if a.fontShortcutTargetsTerminal() {
				a.prefs.Terminal.FontSize = min(32, a.prefs.Terminal.FontSize+1)
			} else {
				a.prefs.Interface.FontSize = min(20, a.contentFontSizeFloat()+1)
			}
			a.preferencesChanged()
		})
	case "client.font.decrease":
		a.runFontShortcutAction(func() {
			if a.fontShortcutTargetsTerminal() {
				a.prefs.Terminal.FontSize = max(9, a.prefs.Terminal.FontSize-1)
			} else {
				a.prefs.Interface.FontSize = max(12, a.contentFontSizeFloat()-1)
			}
			a.preferencesChanged()
		})
	case "client.font.reset":
		a.runFontShortcutAction(func() {
			if a.fontShortcutTargetsTerminal() {
				a.prefs.Terminal.FontSize = 13
			} else {
				a.prefs.Interface.FontSize = 14
				a.prefs.Interface.UIScale = 100
			}
			a.preferencesChanged()
		})
	default:
		return false, false
	}
	return true, true
}

func (a *app) executeWorkspaceTabShortcut(id string) (bool, bool) {
	switch id {
	case "client.tab.new":
		if wl := a.ensureLayout(); wl != nil {
			if win := wl.activeWindow(); win != nil {
				if blk := wl.Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == blockKindRightPanel {
					rp := a.ensureRightPanelPane(blk.ID)
					if len(rp.surfaces) > 0 {
						rp.addMenuOpen = !rp.addMenuOpen
						rp.addMenuHighlightIdx = -1
					} else {
						rp.addMenuOpen = false
					}
					a.invalidateAllWindows()
					return true, true
				}
			}
		}
		kind := blockKindAgentChat
		if blk, _ := a.activeTerminalBlock(); blk != nil {
			kind = blockKindTerminal
		}
		if kind == blockKindTerminal {
			a.openNewTerminalInWorkspace("tab", "")
		} else {
			a.ensureLayout().addWindow(blockKindAgentChat)
			a.recordWorkspaceNav()
		}
	case "client.tab.close":
		wl := a.ensureLayout()
		if len(wl.Windows) <= 1 {
			return false, true
		}
		if win := wl.activeWindow(); win != nil {
			wl.closeWindow(win.ID)
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
		}
	case "client.tab.close_others":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil || len(wl.Windows) <= 1 {
			return false, true
		}
		var closeIDs []string
		for _, w := range wl.Windows {
			if w.ID != win.ID {
				closeIDs = append(closeIDs, w.ID)
			}
		}
		for _, wid := range closeIDs {
			wl.closeWindow(wid)
		}
		a.syncAgentAttachments()
		a.recordWorkspaceNav()
	case "client.tab.next":
		if a.cycleFocusedRightPanelSurface(1) {
			return true, true
		}
		return a.cycleWorkspaceTab(1), true
	case "client.tab.previous":
		if a.cycleFocusedRightPanelSurface(-1) {
			return true, true
		}
		return a.cycleWorkspaceTab(-1), true
	default:
		return false, false
	}
	return true, true
}

func (a *app) executePaneShortcut(id string) (bool, bool) {
	switch id {
	case "pane.split.left":
		return a.executeSplitShortcut("left"), true
	case "pane.split.right":
		return a.executeSplitShortcut("right"), true
	case "pane.split.up":
		return a.executeSplitShortcut("up"), true
	case "pane.split.down":
		return a.executeSplitShortcut("down"), true
	case "pane.split.auto":
		return a.executeSplitShortcut("auto"), true
	case "pane.focus.left":
		return a.executeFocusShortcut("left"), true
	case "pane.focus.right":
		return a.executeFocusShortcut("right"), true
	case "pane.focus.up":
		return a.executeFocusShortcut("up"), true
	case "pane.focus.down":
		return a.executeFocusShortcut("down"), true
	case "pane.float":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		var anchor *UIBlock
		if win != nil {
			anchor = wl.Blocks[win.FocusedBlockID]
		}
		newID, copiedSrc := wl.toggleFloatFocusedPane()
		if newID == "" {
			return false, true
		}
		if copiedSrc != nil {
			a.initFloatedBlockCopy(newID, copiedSrc)
		} else if blk := wl.Blocks[newID]; blk != nil && blk.Kind == blockKindTerminal {
			a.initTerminalBlockDefaults(blk, anchor)
			v := a.ensureTerminalViewStruct(blk.ID)
			v.unreadBell = false
			v.pendingFocus = true
		}
		a.recordWorkspaceNav()
	case "pane.new_floating":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		var anchor *UIBlock
		kind := blockKindAgentChat
		if win != nil {
			anchor = wl.Blocks[win.FocusedBlockID]
			if anchor != nil && anchor.Kind == blockKindTerminal {
				kind = blockKindTerminal
			}
		}
		if kind == blockKindTerminal {
			a.openNewTerminalInWorkspace("float", "")
		} else {
			wl.addFloatingLayer(kind)
			a.recordWorkspaceNav()
		}
	case "pane.minimize_floating":
		return a.ensureLayout().minimizeFocusedFloating(), true
	case "pane.minimize_all_floating":
		return a.ensureLayout().minimizeAllFloating(), true
	case "pane.zoom":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil || win.FocusedBlockID == "" {
			return false, true
		}
		wl.toggleZoom(win.FocusedBlockID)
	case "pane.toggle_terminal":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil {
			return false, true
		}
		return a.toggleWorkspaceTerminalSplit(win.FocusedBlockID), true
	case "pane.toggle_changes":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil {
			return false, true
		}
		a.toggleWorkspaceRightPanel(win.FocusedBlockID)
		return true, true
	case "pane.close":
		return a.closeFocusedPane(), true
	case "pane.close_others":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil {
			return false, true
		}
		keepParentID := ""
		if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
			childSessID := ""
			if blk.Kind == blockKindAgentChat {
				if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
					childSessID = sess.ID
				}
			} else if blk.Kind == blockKindRightPanel {
				if scBlk := a.activeRightPanelSideChatBlock(blk); scBlk != nil && scBlk.SessionID != "" {
					childSessID = scBlk.SessionID
				}
			}
			if childSessID != "" {
				rootID := a.agentRootCompanionParentID(childSessID)
				if parent := a.chatBlockForSessionInWindow(win, rootID); parent != nil {
					keepParentID = parent.ID
				}
			}
		}
		return wl.closeOtherBlocks(win.FocusedBlockID, keepParentID) > 0, true
	case "pane.balance":
		return a.ensureLayout().balanceActiveWindow(), true
	case "pane.golden_ratio":
		ok := a.ensureLayout().applyGoldenRatioActive()
		if ok {
			a.refreshMain()
		}
		return ok, true
	case "pane.copy_id", "pane.paste", "pane.copy", "pane.select_all":
		blk, _ := a.activeTerminalBlock()
		return blk != nil, true
	default:
		return false, false
	}
	return true, true
}

func (a *app) runFontShortcutAction(fn func()) {
	if (a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.winLifecycle.settingsWin) || a.settings.inWindowOpen {
		if fn != nil {
			fn()
		}
		return
	}
	fn()
}

func (a *app) fontShortcutTargetsTerminal() bool {
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.winLifecycle.settingsWin {
		return a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) && settingsCategories[a.settings.selected].id == "tools"
	}
	if !a.winLifecycle.runtimeReady && a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) && settingsCategories[a.settings.selected].id == "tools" {
		return true
	}
	if blk, _ := a.activeTerminalBlock(); blk != nil {
		return true
	}
	return false
}

func (a *app) cycleWorkspaceTab(delta int) bool {
	wl := a.ensureLayout()
	if len(wl.Windows) <= 1 {
		return false
	}
	idx := slices.IndexFunc(wl.Windows, func(w *WorkspaceWindow) bool { return w.ID == wl.ActiveWindowID })
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta + len(wl.Windows)) % len(wl.Windows)
	wl.ActiveWindowID = wl.Windows[next].ID
	if blk := wl.Blocks[wl.Windows[next].FocusedBlockID]; blk != nil && blk.Kind == blockKindTerminal {
		v := a.ensureTerminalViewStruct(blk.ID)
		v.unreadBell = false
		v.pendingFocus = true
	}
	a.recordWorkspaceNav()
	return true
}

func (a *app) executeSplitShortcut(side string) bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	anchor := wl.Blocks[win.FocusedBlockID]
	kind := blockKindAgentChat
	if anchor != nil && anchor.Kind == blockKindTerminal {
		kind = blockKindTerminal
	}
	splitPct := float32(50)
	if a.prefs.Interface.GoldenSplits {
		splitPct = kit.GoldenSplitPct
	}
	newID := wl.splitBlockSideWithPercent(win.FocusedBlockID, side, kind, splitPct)
	if newID == "" {
		return false
	}
	if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
		wl.balanceActiveWindow()
	}
	if kind == blockKindTerminal {
		a.initTerminalBlockDefaults(wl.Blocks[newID], anchor)
		v := a.ensureTerminalViewStruct(newID)
		v.pendingFocus = true
	}
	a.recordWorkspaceNav()
	return true
}

func (a *app) executeFocusShortcut(dir string) bool {
	wl := a.ensureLayout()
	nextID := wl.focusBlockInDirection(dir)
	if nextID == "" {
		return false
	}
	if blk := wl.Blocks[nextID]; blk != nil && blk.Kind == blockKindTerminal {
		v := a.ensureTerminalViewStruct(blk.ID)
		v.unreadBell = false
		v.pendingFocus = true
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) executeFindShortcut(op string) bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return false
	}
	switch blk.Kind {
	case blockKindTerminal:
		switch op {
		case "open":
			return a.openTerminalFind(blk.ID)
		case "next":
			if v := a.term.views[blk.ID]; v != nil && v.term != nil && v.staging.findOpen {
				v.term.SearchNext()
				return true
			}
		case "prev":
			if v := a.term.views[blk.ID]; v != nil && v.term != nil && v.staging.findOpen {
				v.term.SearchPrevious()
				return true
			}
		}
	case blockKindFilePreview:
		if fp := a.paneMaps.filePreviews[blk.ID]; fp != nil {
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
		}
	}
	return false
}

func (s *shortcutState) matchesPrefs(p *shortcutPreferences) bool {
	if !s.cacheValid || len(s.snapRecorded) != len(p.Recorded) {
		return false
	}
	for k, v := range p.Recorded {
		sv, ok := s.snapRecorded[k]
		if !ok || sv != v {
			return false
		}
	}
	return slices.Equal(s.snapOrder, p.Order) && slices.Equal(s.snapFileBindings, p.FileBindings)
}

func (a *app) ensureCompiledShortcuts(s *shortcutState) {
	if s.matchesPrefs(&a.prefs.Shortcuts) {
		return
	}
	s.cacheValid = true
	s.cacheGen++
	clear(s.snapRecorded)
	if len(a.prefs.Shortcuts.Recorded) > 0 {
		if s.snapRecorded == nil {
			s.snapRecorded = make(map[string]string, len(a.prefs.Shortcuts.Recorded))
		}
		for k, v := range a.prefs.Shortcuts.Recorded {
			s.snapRecorded[k] = v
		}
	}
	s.snapOrder = append(s.snapOrder[:0], a.prefs.Shortcuts.Order...)
	s.snapFileBindings = append(s.snapFileBindings[:0], a.prefs.Shortcuts.FileBindings...)
	s.compiledSpecs = s.compiledSpecs[:0]
	for _, action := range shortcutActions {
		id := action.ID
		key := a.prefs.Shortcuts.key(id)
		if !shortcutSupported(id) || a.prefs.Shortcuts.executableWinner(key) != id {
			continue
		}
		mods, k, ok := parseShortcut(key)
		if !ok {
			continue
		}
		s.compiledSpecs = append(s.compiledSpecs, compiledShortcutSpec{id: id, mods: mods, key: k})
	}
	s.compiledExtraCmdEq = a.prefs.Shortcuts.executableWinner("cmd+=") == "" &&
		a.prefs.Shortcuts.key("client.font.increase") == "cmd+shift+="
}

func (a *app) shortcutCacheForContext(s *shortcutState, svcs ui.Services) *shortcutCtxCache {
	var cc *shortcutCtxCache
	for _, item := range s.ctxCaches {
		if item.svcs == svcs {
			cc = item
			break
		}
	}
	if cc == nil {
		cc = &shortcutCtxCache{svcs: svcs}
		if len(s.ctxCaches) >= 8 {
			copy(s.ctxCaches, s.ctxCaches[1:])
			s.ctxCaches[len(s.ctxCaches)-1] = cc
		} else {
			s.ctxCaches = append(s.ctxCaches, cc)
		}
	}
	if cc.gen != s.cacheGen {
		ctxCache := cc
		ctxCache.gen = s.cacheGen
		ctxCache.entries = ctxCache.entries[:0]
		for _, spec := range s.compiledSpecs {
			id := spec.id
			entry := compiledShortcutEntry{mods: spec.mods, key: spec.key}
			switch id {
			case "client.version.copy":
				entry.fn = func() {
					ctxCache.svcs.WriteClipboard(a.versionClipboardText(a.msg().ServerNotStarted()))
				}
			case "client.debug.copy":
				entry.fn = func() {
					ctxCache.svcs.WriteClipboard(a.debugSummaryClipboardText())
				}
			case "client.config.copy_path":
				entry.fn = func() {
					ctxCache.svcs.WriteClipboard(clientStateConfigPath())
				}
			case "pane.copy_id":
				entry.fn = func() {
					if win := a.ensureLayout().activeWindow(); win != nil && win.FocusedBlockID != "" {
						ctxCache.svcs.WriteClipboard(win.FocusedBlockID)
					}
				}
			case "pane.paste":
				entry.fn = func() {
					if _, v := a.activeTerminalBlock(); v != nil && v.term != nil {
						if text := ctxCache.svcs.ReadClipboard(); text != "" {
							v.term.Paste(text)
						}
					}
				}
			default:
				entry.fn = func() {
					a.executeShortcut(id)
				}
			}
			ctxCache.entries = append(ctxCache.entries, entry)
		}
		if s.compiledExtraCmdEq {
			if ctxCache.extraFn == nil {
				ctxCache.extraFn = func() {
					a.executeShortcut("client.font.increase")
				}
			}
		} else {
			ctxCache.extraFn = nil
		}
	}
	return cc
}
