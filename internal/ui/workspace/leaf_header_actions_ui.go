package workspace

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
		)

func (w *Controller) renderLeafHeaderRightChrome(c *ui.Context, hdr ui.Element, hc *leafHeaderCtx, tiledPaneIDs []string, phonePrimaryID string) {
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	wl, win, blk := hc.wl, hc.win, hc.blk
	leafW, availW := hc.leafW, hc.availW
	headerActionTone := hc.headerActionTone
	isTiled, isSingleInLayer := hc.geo.isTiled, hc.geo.isSingleInLayer
	showHeaderActions, isCreationPane := hc.vis.showHeaderActions, hc.vis.isCreationPane
	isRegularAgentChat, wsPopoverOpen := hc.mode.isRegularAgentChat, hc.mode.wsPopoverOpen
	if isCreationPane {
		w.host.RenderCreationHeaderActions(c, t, p, m, tx, blk.ID, hc.creationHdr)
	}
	if blk.Kind == kit.BlockKindAgentChat && isCreationPane && blk.SessionID != "" && !(showHeaderActions && leafW > 0 && leafW < 280) {
		if leafW <= 0 || leafW >= 320 {
			if w.host.SessionTurnDiffNonEmpty(blk.SessionID) {
				diffLbl := tx.AgentHeaderDiffAction()
				diffBtn := ui.ButtonBase(c.Key("turn-diff-hdr-"+blk.ID)).
					Height(22).Padding(0, 9).Radius(11).Gap(4).
					AlignItems(ui.Center).Justify(ui.Center).Label(diffLbl).Shrink(0)
				kit.StylePillControl(c, diffBtn, p.Accent, false, kit.MotionDisabled(w.host.Motion(), c), false)
				diffBtn.Children(func() {
					kit.DiffIcon.StandardView(c, p.Accent).Shrink(0)
					ui.Text(c, diffLbl).FontSize(max(10.5, m.CaptionFont)).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
				diffBtn.OnClick(func() {
					w.host.OpenTurnDiffPreview(blk.ID, blk.SessionID, tx)
				})
			}
		}
	}

	explorerChrome := false
	explorerRootPath := ""
	if blk.Kind == kit.BlockKindExplorer {
		explorerRootPath = w.host.ExplorerRoot(blk.ID)
		explorerChrome = w.host.ExplorerHeaderChromeVisible(blk.ID)
	}
	if !showHeaderActions && !explorerChrome && !wsPopoverOpen {
		return
	}
	actionGap := float32(6)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}
	if isRegularAgentChat && !w.NavA.CompactWorkspace {
		canClosePane := !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1)
		hdrPaneW := leafW
		if isTiled {
			if availW > 0 {
				hdrPaneW = availW
			} else {
				hdrPaneW = w.EstimatedCanvasWidth(c)
			}
		}
		w.host.ThreadDetailsRenderHeaderActions(c, TDHeaderActionsOpts{
			Theme: t, Pal: p, Tx: tx, Layout: wl, Win: win, Blk: blk,
			ActionTone: headerActionTone, ActionGap: actionGap, CanClosePane: canClosePane, LeafW: hdrPaneW,
		})
		return
	}

	var overflow []paneOverflowAction
	addAction := func(color ui.Color, key string, icon kit.IconRef, label string, run func()) {
		if w.NavA.CompactWorkspace {
			overflow = append(overflow, paneOverflowAction{label: label, run: run})
			return
		}
		kit.LeafAction(c, p, color, key, icon, label, run)
	}
	renderActions := func() {
		w.renderLeafPaneActionItems(c, hc, explorerChrome, explorerRootPath, &overflow, addAction)
	}
	if w.NavA.CompactWorkspace {
		renderActions()
		w.renderCompactLeafInspectorPills(c, hc, tiledPaneIDs, phonePrimaryID)
		if len(overflow) > 0 {
			size := w.TouchControlSize(c, 28)
			label := tx.LayoutPaneActions()
			btn := ui.ButtonBase(c.Key("pane-overflow-"+blk.ID)).Size(size, size).
				Center().Shrink(0).Radius(8).Label(label).Tooltip(label)
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, btn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
			btn.Children(func() { (kit.IconRef{Symbol: "ellipsis"}).StandardView(c, headerActionTone) })
			capturedOverflow := overflow
			w.AttachAdaptiveMenuButtonLazy(c, p, btn, "pane-overflow-sheet-"+blk.ID, label, func() []kit.ActionSheetItem {
				overflowItems := make([]kit.ActionSheetItem, 0, len(capturedOverflow))
				for _, action := range capturedOverflow {
					act := action
					overflowItems = append(overflowItems, kit.ActionSheetItem{
						Label: act.label,
						Run: func() {
							w.TouchHapticSelection(c)
							act.run()
						},
					})
				}
				return overflowItems
			})
			if isRegularAgentChat {
				w.host.ThreadDetailsRenderPopoverSheet(c, t, p, tx, blk, btn)
			}
		} else if isRegularAgentChat {
			w.host.ThreadDetailsRenderPopoverSheet(c, t, p, tx, blk, hdr)
		}
	} else {
		ui.Row(c.Key("leaf-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(renderActions)
	}
}

func (w *Controller) appendCompactLeafOverflowActions(c *ui.Context, hc *leafHeaderCtx, overflowPtr *[]paneOverflowAction) {
	tx, wl, win, layer, blk := hc.tx, hc.wl, hc.win, hc.layer, hc.blk
	isTiled, isSingleInLayer := hc.geo.isTiled, hc.geo.isSingleInLayer
	isRegularAgentChat := hc.mode.isRegularAgentChat
	type paneAction = paneOverflowAction
	overflow := *overflowPtr
	if w.NavA.PhoneWorkspace && isTiled && !isSingleInLayer && layer.Layout != nil {
		var paneIDs []string
		kit.CollectLeafBlockIDs(layer.Layout, &paneIDs)
		for _, pid := range paneIDs {
			targetID := pid
			targetBlk := wl.Blocks[targetID]
			if targetBlk == nil {
				continue
			}
			lbl := w.BlockTitle(tx, targetBlk)
			if targetID == blk.ID {
				lbl = "✓ " + lbl
			}
			overflow = append(overflow, paneAction{
				label: lbl,
				run: func() {
					win.FocusedBlockID = targetID
					if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
						win.ZoomedBlockID = ""
					}
					w.host.RecordWorkspaceNav()
					c.Services().Invalidate()
				},
			})
		}
	}
	if w.NavA.CompactWorkspace {
		if isRegularAgentChat {
			if w.host.RDCanQuickOpen(blk.ID) {
				overflow = append(overflow, paneAction{
					label: w.host.RDTooltipForBlock(tx, blk.ID),
					run:   func() { w.host.RDOpenForBlock(blk.ID) },
				})
			}
			if blk.SessionID != "" {
				overflow = append(overflow, paneAction{
					label: tx.WorkspaceForceRefreshTooltip(),
					run:   func() { w.host.ForceRefreshSession(blk.SessionID) },
				})
			}
			overflow = append(overflow,
				paneAction{
					label: tx.WorkspaceMenuTooltip(),
					run:   func() { w.host.ThreadDetailsOpenWorkspacePopover(c, blk.ID, "") },
				},
				paneAction{
					label: tx.WorkspaceToggleTerminalTooltip(),
					run:   func() { w.ToggleWorkspaceTerminalSplit(blk.ID) },
				},
				paneAction{
					label: tx.WorkspaceToggleChangesTooltip(),
					run:   func() { w.ToggleWorkspaceRightPanel(blk.ID) },
				},
			)
		}
		overflow = append(overflow, paneAction{
			label: tx.PaletteTitle(),
			run:   func() { w.host.OpenQuickPalette(false) },
		})
	}

	*overflowPtr = overflow
}

func (w *Controller) renderLeafPaneActionItems(
	c *ui.Context,
	hc *leafHeaderCtx,
	explorerChrome bool,
	explorerRootPath string,
	overflowPtr *[]paneOverflowAction,
	addAction func(ui.Color, string, kit.IconRef, string, func()),
) {
	p, tx, wl, win, blk := hc.p, hc.tx, hc.wl, hc.win, hc.blk
	leafW, headerActionTone := hc.leafW, hc.headerActionTone
	isTiled, isSingleInLayer := hc.geo.isTiled, hc.geo.isSingleInLayer
	showHeaderActions := hc.vis.showHeaderActions
	w.appendCompactLeafOverflowActions(c, hc, overflowPtr)
	if explorerChrome {
		// These used to sit in a second header row inside
		// the Explorer content. Keep them in the single
		// pane header, left of the pane chrome.
		addAction(p.Muted, "explorer-hidden-"+blk.ID, func() kit.IconRef {
			if blk.ExplorerShowHidden {
				return kit.EyeSlashIcon
			}
			return kit.EyeIcon
		}(), func() string {
			if blk.ExplorerShowHidden {
				return tx.ExplorerHideHidden()
			}
			return tx.ExplorerShowHidden()
		}(), func() {
			blk.ExplorerShowHidden = !blk.ExplorerShowHidden
			c.Services().Invalidate()
		})
		addAction(p.Muted, "explorer-refresh-"+blk.ID, kit.RefreshIcon, tx.ExplorerRefresh(), func() {
			w.host.RefreshExplorerPane(blk.ID)
		})
		if w.host.CanOpenInLocalHostShell(w.host.ExplorerServerID(blk.ID)) {
			addAction(p.Muted, "explorer-reveal-"+blk.ID, kit.FolderIcon, tx.ExplorerRevealRoot(), func() {
				if w.host.RuntimeReady() {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(explorerRootPath)
				}
			})
		}
	}
	if blk.Kind == kit.BlockKindGitChanges && showHeaderActions {
		addAction(headerActionTone, "changes-refresh-"+blk.ID, kit.RefreshIcon, tx.ExplorerRefresh(), func() {
			w.host.GitPanelRefreshPane(blk.ID, true)
		})
		wrapTone := headerActionTone
		if w.host.GitPanelSoftWrap(blk.ID) {
			wrapTone = p.Accent
		}
		addAction(wrapTone, "changes-wrap-"+blk.ID, kit.WrapLinesIcon, tx.FilePreviewToggleWrap(), func() {
			w.host.GitPanelToggleSoftWrap(blk.ID)
			c.Services().Invalidate()
		})
		zoomLabel := tx.LayoutZoom()
		zoomGlyph := kit.ZoomIcon
		if win.ZoomedBlockID == blk.ID {
			zoomLabel = tx.LayoutUnzoom()
			zoomGlyph = kit.UnzoomIcon
		}
		if (!isSingleInLayer || win.ZoomedBlockID == blk.ID) && (leafW <= 0 || leafW >= 110) {
			addAction(headerActionTone, "zoom-"+blk.ID, zoomGlyph, zoomLabel, func() {
				wl.ToggleZoom(blk.ID)
			})
		}
		if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
			addAction(headerActionTone, "close-"+blk.ID, kit.CloseIcon, tx.LayoutClosePane(), func() {
				wl.CloseBlock(blk.ID)
				w.host.SyncAgentAttachments()
				w.host.RecordWorkspaceNav()
			})
		}
		return
	}
	if !showHeaderActions {
		return
	}
	// The Explorer header also carries the Explorer's own
	// chrome (hidden toggle, refresh, reveal). Pane chrome
	// joins it only when the title still has room.
	explorerRoom := func(minWidth float32) bool {
		return blk.Kind != kit.BlockKindExplorer || leafW <= 0 || leafW >= minWidth
	}
	splitKind := kit.BlockKindAgentChat
	if blk.Kind == kit.BlockKindExplorer {
		splitKind = kit.BlockKindExplorer
	}
	if blk.Kind == kit.BlockKindTerminal {
		splitKind = kit.BlockKindTerminal
		if leafW <= 0 || leafW >= 200 {
			addAction(headerActionTone, "term-find-"+blk.ID, kit.SearchIcon, tx.TerminalActionFind(), func() {
				w.host.TerminalOpenFind(blk.ID)
			})
			addAction(headerActionTone, "term-clear-"+blk.ID, w.host.TerminalClearIcon(), tx.TerminalActionClear(), func() {
				w.host.TerminalClearBlock(blk.ID, blk.TerminalID)
			})
		}
	}
	showSplits := ((isSingleInLayer && (leafW <= 0 || leafW >= 140)) || (!isSingleInLayer && (leafW <= 0 || leafW >= 240))) && explorerRoom(430)
	if showSplits {
		w.renderLeafSplitActions(hc, splitKind, addAction)
	}
	if isTiled && (leafW <= 0 || leafW >= 280) && explorerRoom(470) {
		addAction(headerActionTone, "float-"+blk.ID, kit.LayerFloating, tx.LayoutAddFloat(), func() {
			w.FloatBlockToNewLayer(wl, blk)
		})
	}
	if !isSingleInLayer && (leafW <= 0 || leafW >= 155) && explorerRoom(360) {
		addAction(headerActionTone, "swap-"+blk.ID, kit.SwapIcon, tx.LayoutSwapNext(), func() {
			wl.SwapWithNext(blk.ID)
		})
	}
	zoomLabel := tx.LayoutZoom()
	zoomGlyph := kit.ZoomIcon
	if win.ZoomedBlockID == blk.ID {
		zoomLabel = tx.LayoutUnzoom()
		zoomGlyph = kit.UnzoomIcon
	}
	if (!isSingleInLayer || win.ZoomedBlockID == blk.ID) && (leafW <= 0 || leafW >= 110) {
		addAction(headerActionTone, "zoom-"+blk.ID, zoomGlyph, zoomLabel, func() {
			wl.ToggleZoom(blk.ID)
		})
	}
	if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
		addAction(headerActionTone, "close-"+blk.ID, kit.CloseIcon, tx.LayoutClosePane(), func() {
			if blk.Kind == kit.BlockKindSwarmBoard {
				w.host.CloseSwarmBoardBlock(blk)
			} else if blk.Kind == kit.BlockKindOrchestrator {
				w.host.CloseOrchestratorPaneBlock(blk)
			} else if blk.Kind == kit.BlockKindWireInspector {
				w.host.CloseWireInspectorBlock(blk)
			}
			wl.CloseBlock(blk.ID)
			w.host.SyncAgentAttachments()
			w.host.RecordWorkspaceNav()
		})
	}
}

func (w *Controller) renderLeafSplitActions(
	hc *leafHeaderCtx,
	splitKind string,
	addAction func(ui.Color, string, kit.IconRef, string, func()),
) {
	tx, wl, layer, blk := hc.tx, hc.wl, hc.layer, hc.blk
	leafW, headerActionTone := hc.leafW, hc.headerActionTone
	isCreationPane, isSideChatPane := hc.vis.isCreationPane, hc.vis.isSideChatPane
	peerSplitPct := float32(50)
	if w.host.InterfacePrefs().GoldenSplits {
		peerSplitPct = kit.GoldenSplitPct
	}
	addAction(headerActionTone, "split-h-"+blk.ID, kit.SplitHorizontal, tx.LayoutSplitH(), func() {
		newID := wl.SplitBlockWithPercent(blk.ID, "horizontal", splitKind, peerSplitPct)
		if newID != "" && splitKind == kit.BlockKindTerminal {
			w.host.InitTerminalBlockDefaults(wl.Blocks[newID], blk)
			w.host.TerminalMarkPendingFocus(newID, false)
		}
		if newID != "" && splitKind == kit.BlockKindExplorer {
			w.host.InitExplorerSplit(wl.Blocks[newID].ID, blk.ID)
		}
		if w.host.InterfacePrefs().AutoBalance && !w.host.InterfacePrefs().GoldenSplits {
			kit.BalanceSplitTree(layer.Layout)
		}
		w.host.RecordWorkspaceNav()
	})
	addAction(headerActionTone, "split-v-"+blk.ID, kit.SplitVertical, tx.LayoutSplitV(), func() {
		newID := wl.SplitBlockWithPercent(blk.ID, "vertical", splitKind, peerSplitPct)
		if newID != "" && splitKind == kit.BlockKindTerminal {
			w.host.InitTerminalBlockDefaults(wl.Blocks[newID], blk)
			w.host.TerminalMarkPendingFocus(newID, false)
		}
		if newID != "" && splitKind == kit.BlockKindExplorer {
			w.host.InitExplorerSplit(wl.Blocks[newID].ID, blk.ID)
		}
		if w.host.InterfacePrefs().AutoBalance && !w.host.InterfacePrefs().GoldenSplits {
			kit.BalanceSplitTree(layer.Layout)
		}
		w.host.RecordWorkspaceNav()
	})
	if blk.Kind != kit.BlockKindTerminal && (leafW <= 0 || leafW >= 200) {
		addAction(headerActionTone, "split-term-"+blk.ID, kit.TerminalIcon, tx.LayoutSplitTerminal(), func() {
			newID := wl.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindTerminal, kit.GoldenSplitPct)
			if newID != "" {
				w.host.InitTerminalBlockDefaults(wl.Blocks[newID], blk)
				w.host.TerminalMarkPendingFocus(newID, false)
			}
			w.host.RecordWorkspaceNav()
		})
	}
	if blk.Kind != kit.BlockKindExplorer && (leafW <= 0 || leafW >= 200) {
		addAction(headerActionTone, "split-explorer-"+blk.ID, kit.ExplorerIcon, tx.LayoutSplitExplorer(), func() {
			w.host.OpenExplorerInWorkspace(blk.ID, "")
		})
	}
	if blk.Kind == kit.BlockKindAgentChat && !isSideChatPane && !isCreationPane && blk.SessionID != "" && (leafW <= 0 || leafW >= 240) {
		sideChatTip := tx.AgentSideChatNew()
		if reason := w.host.SideChatDisabledReason(tx, blk.ID); reason != "" {
			sideChatTip = reason
		}
		addAction(headerActionTone, "split-sidechat-"+blk.ID, kit.AgentSideChatIcon, sideChatTip, func() {
			w.host.StartSideChat(blk.ID, "")
		})
		if w.host.SessionHasSwarmBoard(blk.SessionID) {
			addAction(headerActionTone, "open-swarm-board-"+blk.ID, kit.AgentCollabIcon, tx.SwarmBoardOpenTooltip(), func() {
				w.host.EnsureSwarmBoardSplitOpen(blk.ID, blk.SessionID)
			})
		}
	}
}

func (w *Controller) renderCompactLeafInspectorPills(c *ui.Context, hc *leafHeaderCtx, tiledPaneIDs []string, phonePrimaryID string) {
	p, tx, win, blk := hc.p, hc.tx, hc.win, hc.blk
	hdrHeight, headerActionTone := hc.hdrHeight, hc.headerActionTone
	isTiled := hc.geo.isTiled
	isRegularAgentChat := hc.mode.isRegularAgentChat
	if w.NavA.PhoneWorkspace && isTiled && len(tiledPaneIDs) > 1 && blk.ID == phonePrimaryID {
		var firstSecondary string
		for _, pid := range tiledPaneIDs {
			if pid != phonePrimaryID {
				firstSecondary = pid
				break
			}
		}
		if firstSecondary != "" {
			pillH := min(float32(36), max(float32(28), hdrHeight-8))
			if w.UseTouchUI(c) {
				pillH = min(float32(40), max(float32(36), hdrHeight-6))
			}
			pillLabel := tx.AgentInspectorCountLabel(len(tiledPaneIDs) - 1)
			pill := ui.ButtonBase(c.Key("pane-switch-"+firstSecondary)).
				Height(pillH).Padding(0, 11).Radius(pillH/2).Center().Shrink(0).
				Background(p.SurfaceSubtle).Border(0.5, p.Border).
				Label(pillLabel)
			fg := p.Text
			if pill.Pressed() {
				pill.Background(p.Pressed)
			} else if kit.TouchHover(c, pill) {
				pill.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, pill, 0.94, kit.MotionDisabled(w.host.Motion(), c))
			pill.Children(func() {
				ui.Text(c, pillLabel).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
			targetID := firstSecondary
			pill.OnClick(func() {
				w.TouchHapticSelection(c)
				win.FocusedBlockID = targetID
				if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
					win.ZoomedBlockID = ""
				}
				w.host.RecordWorkspaceNav()
				c.Services().Invalidate()
			})
		}
	}
	if w.host.Viewport().SlideOverInspector && isTiled && len(tiledPaneIDs) > 1 && win.ZoomedBlockID == "" && blk.ID == phonePrimaryID {
		inspOpen := w.IsSlideOverInspectorOpen(win)
		inspH := min(float32(36), max(float32(28), hdrHeight-8))
		if w.UseTouchUI(c) {
			inspH = min(float32(40), max(float32(36), hdrHeight-6))
		}
		inspLabel := tx.AgentInspectorCountLabel(len(tiledPaneIDs) - 1)
		inspBtn := ui.ButtonBase(c.Key("inspector-toggle-"+win.ID)).
			Height(inspH).Padding(0, 10).Radius(8).Center().Shrink(0).
			Label(inspLabel).Tooltip(tx.AgentInspectorOpenLabel())
		fg := p.Muted
		if inspOpen {
			inspBtn.Background(p.SelectedInactive).Border(0.5, p.Border)
			fg = p.Text
		} else if inspBtn.Pressed() {
			inspBtn.Background(p.Pressed)
			fg = p.Text
		} else if kit.TouchHover(c, inspBtn) {
			inspBtn.Background(p.Hover)
			fg = p.Text
		}
		kit.ApplyTouchPressScale(c, inspBtn, 0.94, kit.MotionDisabled(w.host.Motion(), c))
		inspBtn.Children(func() {
			ui.Text(c, inspLabel).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
		})
		inspBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.SetSlideOverInspectorOpen(win, !w.IsSlideOverInspectorOpen(win))
			c.Services().Invalidate()
		})
	}
	if isRegularAgentChat && !w.IsDesktopPlatform() && w.host.RDCanQuickOpen(blk.ID) {
		size := w.TouchControlSize(c, 28)
		desktopTip := w.host.RDTooltipForBlock(tx, blk.ID)
		desktopActive := w.host.RDIsActiveForBlock(blk.ID)
		dBtn := ui.ButtonBase(c.Key("pane-desktop-"+blk.ID)).Size(size, size).
			Center().Shrink(0).Radius(8).Label(desktopTip).Tooltip(desktopTip).
			AccessSelected(desktopActive)
		dTone := headerActionTone
		if desktopActive {
			dBtn.Background(p.AccentContainer)
			dTone = p.AccentOnContainer
		} else if dBtn.Pressed() {
			dBtn.Background(p.Pressed)
			dTone = p.Text
		} else if kit.TouchHover(c, dBtn) {
			dBtn.Background(p.Hover)
			dTone = p.Text
		}
		kit.ApplyTouchPressScale(c, dBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
		dBtn.Children(func() { kit.WSRemoteDesktopIcon.StandardView(c, dTone) })
		dBtn.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			w.host.RDOpenForBlock(blk.ID)
		})
	}
}
