package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) terminalBlockTitle(tx locales.Messages, blk *UIBlock) string {
	if blk == nil {
		return tx.TerminalPaneTitle()
	}
	var term *paneTerminal
	var info kongproto.SessionInfo
	var hasInfo bool
	a.term.mu.Lock()
	if v := a.term.views[blk.ID]; v != nil {
		term, info, hasInfo = v.term, v.info, v.hasInfo
	}
	sessionInfo, hasSessionInfo := a.term.sessions[blk.TerminalID]
	a.term.mu.Unlock()

	if term != nil {
		if title := strings.TrimSpace(term.Title()); title != "" {
			return title
		}
	}
	if hasInfo {
		if title := strings.TrimSpace(info.Title); title != "" {
			return title
		}
		if cwd := formatTerminalShortCwd(a.terminalLiveCwd(nil, blk)); cwd != "" {
			if dir := strings.TrimSpace(info.Cwd); dir != "" {
				return filepath.Base(dir)
			}
			if dir := strings.TrimSpace(info.InitialCwd); dir != "" {
				return filepath.Base(dir)
			}
			if base := filepath.Base(cwd); base != "" {
				return base
			}
		}
	}
	if blk.TerminalID != "" && hasSessionInfo {
		if title := strings.TrimSpace(sessionInfo.Title); title != "" {
			return title
		}
	}
	if cwd := strings.TrimSpace(a.terminalBlockCwd(blk)); cwd != "" {
		return filepath.Base(cwd)
	}
	return tx.TerminalPaneTitle()
}

func (a *app) openTerminalFind(blockID string) bool {
	if a.layout == nil {
		return false
	}
	blk := a.layout.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return false
	}
	v := a.ensureTerminalViewStruct(blockID)
	v.staging.findOpen = true
	v.staging.findPendingFocus = true
	if v.term != nil && v.staging.findQuery != "" {
		v.term.Search(v.staging.findQuery)
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) closeTerminalFind(blockID string) {
	v := a.term.views[blockID]
	if v == nil {
		return
	}
	v.staging.findOpen = false
	v.staging.findPendingFocus = false
	if v.term != nil {
		v.term.EndSearch()
	}
	v.staging.findStatus = paneTerminalSearchStatus{}
	v.pendingFocus = true
	a.invalidateAllWindows()
}

func (a *app) activeTerminalBlock() (*UIBlock, *terminalBlockView) {
	if a.layout == nil {
		return nil, nil
	}
	win := a.layout.activeWindow()
	if win == nil {
		return nil, nil
	}
	blk := a.layout.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return nil, nil
	}
	return blk, a.term.views[blk.ID]
}

func (a *app) renderTerminalBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *UIBlock, fadeContent bool) {
	tx := a.tx(c)
	v := a.ensureTerminalViewStruct(blk.ID)
	a.term.mu.Lock()
	termInfo, termHasInfo := v.info, v.hasInfo
	a.term.mu.Unlock()
	if v.term == nil && !v.attaching && v.errMsg == "" {
		a.attachTerminalClient(blk, v)
	}

	if a.isTerminalBlockFocusedAndActive(blk.ID) {
		v.unreadBell = false
	}

	root := ui.Column(c.Key("term-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	if fadeContent {
		root.Opacity(0.68)
	}

	root.Children(func() {
		area := ui.Box(c.Key("term-area-" + blk.ID)).Grow(1).MinHeight(0).FillWidth().Clip()
		if a.resolvedShellDark(t.Dark) != t.Dark {
			lightTh, darkTh := a.resolvedTerminalThemes()
			if a.resolvedShellDark(t.Dark) {
				area.Background(darkTh.Background)
			} else {
				area.Background(lightTh.Background)
			}
		}
		if a.prefs.Interface.FocusMouse && area.Hovered() && !v.hoverFocused {
			v.hoverFocused = true
			if a.layout != nil {
				if win := a.layout.activeWindow(); win != nil && win.FocusedBlockID != blk.ID {
					win.FocusedBlockID = blk.ID
					v.unreadBell = false
					v.pendingFocus = true
				}
			}
		} else if !area.Hovered() {
			v.hoverFocused = false
		}

		area.Children(func() {
			switch {
			case v.term != nil:
				termEl := a.renderTerminalSurface(c.Key("term-view-"+blk.ID), p, v)
				wallNow := time.Now()
				if !v.staging.surfaceSized {
					v.staging.surfaceSized = true
					v.staging.surfaceSizedAt = wallNow
				}
				if v.pendingFocus {
					v.pendingFocus = false
					v.viewHandle.Focus(c)
				}
				if v.staging.pendingInput != "" && !(termHasInfo && termInfo.Exited) {
					waited := wallNow.Sub(v.staging.surfaceSizedAt)
					if waited >= 25*time.Millisecond && terminalReadyForStagedInput(v.term, termInfo.Shell, v.staging.pendingStale, waited) {
						staged := v.staging.pendingInput
						submit := v.staging.pendingSubmit
						v.staging.pendingInput = ""
						v.staging.pendingSubmit = false
						v.staging.pendingStale = ""
						v.term.Paste(staged)
						if submit {
							v.term.Send([]byte("\r"))
						}
						v.viewHandle.Focus(c)
					} else {
						c.After(30 * time.Millisecond)
					}
				}
				if termEl.Pressed() {
					v.unreadBell = false
					v.viewHandle.Focus(c)
				}
				if v.staging.findOpen {
					a.renderTerminalFindOverlay(c, p, m, tx, blk.ID, v)
				}
			case v.errMsg != "":
				ui.Column(c.Key("term-err-" + blk.ID)).Fill().Center().Padding(24).Gap(10).Selectable().Children(func() {
					kit.TerminalIcon.StandardView(c, p.Muted)
					ui.Text(c, tx.TerminalErrorTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
					ui.Text(c, pathfmt.ShortenHomeInText(v.errMsg)).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsButton(c, "term-retry-"+blk.ID, p, tx.TerminalRestartButton()).
						OnClick(func() {
							v.errMsg = ""
							a.reattachTerminalView(blk.ID, v)
						})
				})
			default:
				ui.Column(c.Key("term-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
					kit.TerminalIcon.StandardView(c, p.Muted)
					ui.Text(c, tx.TerminalConnecting()).FontSize(13).TextColor(p.Muted)
				})
			}
		})

		if termHasInfo && termInfo.Exited {
			a.renderTerminalExitedStrip(c, t, p, m, tx, blk, termInfo)
		}
		if kit.PlatformDesktop && (!a.isDesktopPlatform() || a.useTouchUI(c)) && v.term != nil {
			a.renderSimulatedMobileTerminalTouchBar(c, p, v)
		}
	})
}

func (a *app) renderTerminalFindOverlay(c *ui.Context, p kit.Palette, _ kit.UIMetrics, tx locales.Messages, blockID string, v *terminalBlockView) {
	status := v.staging.findStatus
	if v.term != nil {
		status = v.term.SearchStatus()
		v.staging.findStatus = status
	}

	bar := ui.Row(c.Key("term-find-bar-"+blockID)).
		Absolute().Top(10).Right(12).
		Height(34).Padding(0, 8, 0, 10).Gap(6).
		AlignItems(ui.Center).Radius(9).
		Background(p.SurfaceRaised).Border(1, p.BorderStrong)

	bar.Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
		in := ui.TextInputBase(c.Key("term-find-input-"+blockID), &v.staging.findQuery).
			Bind(&v.staging.findHandle).
			Width(170).FontSize(12.5).
			TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder(tx.TerminalFindPlaceholder()).
			Label(tx.TerminalFindPlaceholder())
		if v.staging.findPendingFocus {
			v.staging.findPendingFocus = false
			v.staging.findHandle.Focus(c)
		}
		in.OnChange(func() {
			if v.term != nil {
				v.term.Search(v.staging.findQuery)
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				a.closeTerminalFind(blockID)
				return true
			case ui.KeyEnter:
				if v.term != nil {
					if k.Mods&ui.Shift != 0 {
						v.term.SearchPrevious()
					} else {
						v.term.SearchNext()
					}
					return true
				}
			}
			return false
		})

		countText := ""
		if strings.TrimSpace(v.staging.findQuery) != "" {
			if status.Total > 0 {
				countText = tx.TerminalFindMatches(strconv.Itoa(status.Selected), strconv.Itoa(status.Total))
			} else if !status.Searching {
				countText = tx.TerminalFindNoMatches()
			}
		}
		if countText != "" {
			ui.Text(c, countText).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
		}

		navBtn := func(key string, glyph kit.IconRef, tip string, disabled bool, fn func()) {
			btn := ui.ButtonBase(c.Key(key)).Size(22, 22).Radius(5).Center().KeepFocus().Label(tip).Tooltip(tip).Disabled(disabled)
			if !disabled {
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
			}
			tone := p.Muted
			if disabled {
				tone = p.Tertiary
			} else if btn.Hovered() || btn.Pressed() {
				tone = p.Text
			}
			btn.Children(func() { glyph.StandardView(c, tone) })
			btn.OnClick(fn)
		}

		noMatches := status.Total == 0
		navBtn("term-find-prev-"+blockID, upChevronIcon(), tx.ShortcutActionClientFindPrevious(), noMatches, func() {
			if v.term != nil {
				v.term.SearchPrevious()
			}
		})
		navBtn("term-find-next-"+blockID, downChevronIcon(), tx.ShortcutActionClientFindNext(), noMatches, func() {
			if v.term != nil {
				v.term.SearchNext()
			}
		})
		navBtn("term-find-close-"+blockID, kit.CloseIcon, tx.TerminalFindClose(), false, func() {
			a.closeTerminalFind(blockID)
		})
	})
}

func upChevronIcon() kit.IconRef { return kit.IconRef{Symbol: "chevron.up"} }

func downChevronIcon() kit.IconRef { return kit.IconRef{Symbol: "chevron.down"} }

func (a *app) renderTerminalExitedStrip(c *ui.Context, _ *ui.Theme, p kit.Palette, _ kit.UIMetrics, tx locales.Messages, blk *UIBlock, info kongproto.SessionInfo) {
	statusText := tx.TerminalExitedClean()
	if info.ExitCode != 0 {
		statusText = tx.TerminalExitedWithCode(strconv.Itoa(info.ExitCode))
	}

	bar := ui.Row(c.Key("term-exited-"+blk.ID)).
		FillWidth().MinHeight(36).Shrink(0).
		Padding(4, 12).Gap(8).AlignItems(ui.Center).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)

	bar.Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Muted).Shrink(0)
		ui.Text(c, statusText).FontSize(12).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		kit.SettingsButton(c, "term-restart-"+blk.ID, p, tx.TerminalRestartButton()).
			OnClick(func() { a.restartTerminalBlock(blk.ID) })
		wl := a.ensureLayout()
		if len(wl.Blocks) > 1 || len(wl.Windows) > 1 {
			kit.SettingsButton(c, "term-exit-close-"+blk.ID, p, tx.LayoutClosePane()).
				OnClick(func() {
					wl.closeBlock(blk.ID)
					a.recordWorkspaceNav()
				})
		}
	})
}

func leafBlockIDsInWindow(win *WorkspaceWindow) []string {
	if win == nil {
		return nil
	}
	var out []string
	for _, l := range win.Layers {
		collectLeafBlockIDs(l.Layout, &out)
	}
	return out
}

// Session-scoped auxiliary pane ownership, stashing, restoration, and draft
// promotion live uniformly in session_panes.go across all UIBlock kinds.

func (a *app) bindTerminalAgentSession(terminalID, agentSessionID string, remote bool) {
	if terminalID == "" {
		return
	}
	termSID, rawTermID := splitServerEntityID(terminalID)
	sessSID, rawSessID := splitServerEntityID(agentSessionID)
	sid := termSID
	if sid == localServerID && sessSID != localServerID {
		sid = sessSID
	}
	if remote || sid != localServerID {
		if !a.hasControlBackendFor(sid) {
			return
		}
		go func(nodeID, tid, asid string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = a.callServerNode(ctx, nodeID, "terminal.bind_session", kongproto.BindSessionParams{
				TerminalID:     tid,
				AgentSessionID: asid,
			}, nil)
		}(sid, rawTermID, rawSessID)
		return
	}
}

func (a *app) closeBlockInWindow(win *WorkspaceWindow, blockID string) {
	if a.layout == nil || win == nil || blockID == "" {
		return
	}
	wl := a.layout
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		next, removed := removeTreeLeaf(layer.Layout, blockID)
		if !removed {
			continue
		}
		if next == nil {
			if layer.Kind == layerKindTiled {
				chatBlk := wl.createBlock(blockKindAgentChat)
				layer.Layout = &SplitNode{ID: wl.allocID("leaf"), BlockID: chatBlk.ID}
				win.FocusedBlockID = chatBlk.ID
			} else {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			}
		} else {
			layer.Layout = next
		}
		if wl.onDeleteBlock != nil {
			wl.onDeleteBlock(blockID)
		}
		delete(wl.Blocks, blockID)
		if win.ZoomedBlockID == blockID {
			win.ZoomedBlockID = ""
		}
		if win.FocusedBlockID == blockID {
			var rem []string
			if next != nil {
				collectLeafBlockIDs(layer.Layout, &rem)
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					if !l.Minimized {
						collectLeafBlockIDs(l.Layout, &rem)
					}
				}
			}
			if len(rem) > 0 {
				win.FocusedBlockID = rem[0]
			}
		}
		return
	}
}

func (a *app) closeTerminalsForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	if a.layout != nil {
		for _, w := range a.layout.Windows {
			var toClose []string
			for _, id := range leafBlockIDsInWindow(w) {
				if b := a.layout.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID == sessionID {
					toClose = append(toClose, id)
				}
			}
			for _, bid := range toClose {
				a.closeBlockInWindow(w, bid)
			}
		}
	}
	stashKey := sessionPaneOwnerKey(sessionID, "", "")
	if st := a.term.sessionLayouts[stashKey]; st != nil {
		delete(a.term.sessionLayouts, stashKey)
		for bid := range st.Blocks {
			a.deletePaneBlock(bid)
		}
	}
	a.destroyHiddenRightPanel(stashKey)
	a.term.mu.Lock()
	var remoteExtraIDs []string
	for tid, info := range a.term.sessions {
		if info.AgentSessionID == sessionID && len(a.matchingTerminalBlockIDs(tid)) == 0 {
			remoteExtraIDs = append(remoteExtraIDs, tid)
		}
	}
	a.term.mu.Unlock()
	for _, tid := range remoteExtraIDs {
		a.closeTerminalBackendSession(tid, true)
	}
}

func (a *app) reconcileServerSessionTerminals(list []kongproto.SessionInfo) {
	if len(list) == 0 || a.layout == nil {
		return
	}
	wl := a.layout
	for _, info := range list {
		if info.ID == "" || info.AgentSessionID == "" {
			continue
		}
		if len(a.matchingTerminalBlockIDs(info.ID)) > 0 {
			continue
		}
		if _, ok := a.agentFindSession(info.AgentSessionID); !ok {
			continue
		}
		var liveWin *WorkspaceWindow
		var liveChat *UIBlock
		for _, w := range wl.Windows {
			for _, id := range leafBlockIDsInWindow(w) {
				if b := wl.Blocks[id]; b != nil && b.Kind == blockKindAgentChat && b.SessionID == info.AgentSessionID {
					liveWin = w
					liveChat = b
					break
				}
			}
			if liveChat != nil {
				break
			}
		}
		if liveWin != nil && liveChat != nil {
			prevWinID := wl.ActiveWindowID
			prevFocus := liveWin.FocusedBlockID
			wl.ActiveWindowID = liveWin.ID
			anchorID := liveChat.ID
			direction := "horizontal"
			for _, id := range leafBlockIDsInWindow(liveWin) {
				if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID == info.AgentSessionID {
					anchorID = id
					direction = "vertical"
				}
			}
			newID := wl.splitBlock(anchorID, direction, blockKindTerminal)
			if newID != "" {
				if blk := wl.Blocks[newID]; blk != nil {
					sid, _ := splitServerEntityID(info.ID)
					blk.ServerID = sid
					blk.TerminalID = info.ID
					blk.ProjectID = info.ProjectID
					a.setTerminalBlockCwd(blk, info.Cwd)
					a.setAuxiliaryBlockOwner(blk, info.AgentSessionID, "")
				}
			}
			liveWin.FocusedBlockID = prevFocus
			wl.ActiveWindowID = prevWinID
			continue
		}

		stashKey := sessionPaneOwnerKey(info.AgentSessionID, "", "")
		if a.term.sessionLayouts == nil {
			a.term.sessionLayouts = make(map[string]*sessionPaneLayout)
		}
		st := a.term.sessionLayouts[stashKey]
		if st == nil {
			st = &sessionPaneLayout{Blocks: make(map[string]*UIBlock)}
			a.term.sessionLayouts[stashKey] = st
		} else if st.Blocks == nil {
			st.Blocks = make(map[string]*UIBlock)
		}
		blk := wl.createBlock(blockKindTerminal)
		delete(wl.Blocks, blk.ID)
		sid, _ := splitServerEntityID(info.ID)
		blk.ServerID = sid
		blk.TerminalID = info.ID
		blk.ProjectID = info.ProjectID
		a.setTerminalBlockCwd(blk, info.Cwd)
		a.setAuxiliaryBlockOwner(blk, info.AgentSessionID, "")
		st.Blocks[blk.ID] = blk
		if st.TiledTree == nil {
			st.TiledTree = &SplitNode{
				ID:        wl.allocID("split"),
				Direction: "horizontal",
				Percent:   50,
				First:     &SplitNode{ID: wl.allocID("leaf"), BlockID: chatSlotPlaceholder},
				Second:    &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID},
			}
		} else {
			var ids []string
			collectLeafBlockIDs(st.TiledTree, &ids)
			target := chatSlotPlaceholder
			if len(ids) > 0 {
				target = ids[len(ids)-1]
			}
			next, ok := splitTreeLeaf(st.TiledTree, target, blk.ID, "vertical", wl.allocID("split"), wl.allocID("leaf"), wl.allocID("leaf"))
			if ok {
				st.TiledTree = next
			}
		}
	}
}
