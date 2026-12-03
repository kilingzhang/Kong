package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneThreadNavMeta struct {
	tiledLayer *kit.WindowLayer
	menuLayer  *kit.WindowLayer
	chatBlk    *kit.UIBlock
	menuBlk    *kit.UIBlock
	tiledIDs   []string
	sessTitle  string
	subtitle   string
	wsCount    int
}

// RenderPhoneThreadNavBar renders the iOS 26 phone thread navigation bar with back
// navigation, pending count beacon, a two-line context-menu title, a workspace
// summary pill, and an overflow menu button.
func (w *Controller) RenderPhoneThreadNavBar(c *ui.Context, bar ui.TitleBar, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h float32) {
	if w == nil || c == nil {
		return
	}
	tx := w.host.Tx(c)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	meta := w.resolvePhoneThreadNavMeta(tx, wl, win)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	vp := w.host.Viewport()
	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := max(h, kit.PhoneTopBarRowHeight)
	if vp.IsShort() && vp.KeyboardOpen {
		rowH = min(rowH, float32(36))
	}
	navH := topInset + rowH
	leftPad := max(float32(8), max(vp.SafeLeft, float32(bar.Left))+6)
	rightPad := max(float32(10), max(vp.SafeRight, float32(bar.Right))+8)

	navRow := ui.Row(c.Key("phone-thread-nav-bar")).FillWidth().Height(navH).Shrink(0).
		Padding(topInset, rightPad, 0, leftPad).Gap(4).AlignItems(ui.Center)
	if w.IsDesktopPlatform() {
		navRow.DragWindow()
	}
	navRow.Children(func() {
		ui.Box(c.Key("phone-thread-nav-hairline")).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
			Background(p.Border.Alpha(0.65)).IgnoreInput(true)

		w.renderPhoneThreadNavBackButton(c, p, tx, disableMotion)
		w.renderPhoneThreadNavTitleButton(c, p, tx, wl, win, meta, disableMotion)
		w.renderPhoneThreadNavRightControls(c, p, tx, wl, win, meta, disableMotion)
	})
	if w.phoneThreadDetailsBlock(meta.menuBlk) {
		w.host.ThreadDetailsRenderPopoverSheet(c, t, p, tx, meta.menuBlk, navRow)
	}
}

// phoneThreadDetailsBlock reports whether blk is a regular agent chat pane whose
// ThreadDetails sheet belongs to the thread header. Phone tiled panes skip the
// leaf header, so the thread nav bar renders that sheet instead.
func (w *Controller) phoneThreadDetailsBlock(blk *kit.UIBlock) bool {
	if w == nil || blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return false
	}
	proj, _ := w.host.PaneProject(blk)
	if proj.IsCreation() && w.host.CreationModeEnabled() {
		return false
	}
	if blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if sess.IsCreation() && w.host.CreationModeEnabled() {
				return false
			}
			if sess.IsHiddenChild() {
				return false
			}
		}
	}
	return true
}

func (w *Controller) resolvePhoneThreadNavMeta(tx locales.Messages, wl *kit.WorkspaceLayout, win *kit.WorkspaceWindow) phoneThreadNavMeta {
	var meta phoneThreadNavMeta
	for _, layer := range win.Layers {
		if layer != nil && layer.Kind == kit.LayerKindTiled {
			meta.tiledLayer = layer
			if layer.Layout != nil {
				kit.CollectLeafBlockIDs(layer.Layout, &meta.tiledIDs)
			}
			break
		}
	}
	meta.menuLayer = meta.tiledLayer
	if meta.menuLayer == nil && len(win.Layers) > 0 {
		meta.menuLayer = win.Layers[0]
	}

	meta.chatBlk = w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
	if meta.chatBlk == nil && meta.tiledLayer != nil {
		if pid := w.PhonePrimaryBlockID(win, meta.tiledLayer); pid != "" {
			meta.chatBlk = wl.Blocks[pid]
		}
	}
	if meta.chatBlk == nil {
		meta.chatBlk = wl.Blocks[win.FocusedBlockID]
	}
	if win.FocusedBlockID != "" {
		meta.menuBlk = wl.Blocks[win.FocusedBlockID]
	}
	if meta.menuBlk == nil {
		meta.menuBlk = meta.chatBlk
	}
	if meta.menuBlk == nil && len(meta.tiledIDs) > 0 {
		meta.menuBlk = wl.Blocks[meta.tiledIDs[0]]
	}

	var sess agentproto.Session
	hasSess := false
	if meta.chatBlk != nil && meta.chatBlk.SessionID != "" {
		sess, hasSess = w.host.FindSession(meta.chatBlk.SessionID)
	}
	meta.sessTitle = w.resolvePhoneThreadNavTitle(tx, wl, win, meta.chatBlk, sess, hasSess)

	sid, rootPath, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(meta.chatBlk)
	if hasSess {
		if s := kit.AgentSessionServerID(sess); s != "" {
			sid = s
		}
	}
	hostLbl := strings.TrimSpace(w.host.MobileServerLabel(sid))
	if hostLbl == "" && hasProj {
		hostLbl = strings.TrimSpace(proj.Name)
	}

	var gitSum kongrpc.FSGitSummaryOutput
	gitErr := ""
	if rootPath != "" {
		gitSum, _, gitErr = w.host.GitSummary(sid, rootPath, "HEAD", false)
	}
	branch := ""
	if hasSess {
		branch = strings.TrimSpace(sess.Branch)
	}
	if branch == "" && gitErr == "" {
		branch = strings.TrimSpace(gitSum.Branch)
	}
	engineLbl := ""
	if hasSess {
		if eng := strings.TrimSpace(sess.EffectiveEngine()); eng != "" {
			engineLbl = strings.TrimSpace(w.host.MobileEngineDisplayLabel(tx, eng))
		}
	}

	parts := make([]string, 0, 3)
	for _, part := range []string{hostLbl, branch, engineLbl} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	meta.subtitle = strings.Join(parts, " · ")

	changedFiles := 0
	if gitErr == "" {
		changedFiles = max(gitSum.ChangedFiles, len(gitSum.Files))
	}
	sidechatCount := 0
	if meta.chatBlk != nil && meta.chatBlk.SessionID != "" {
		sidechatCount = len(w.host.MobileSideChatsFor(meta.chatBlk.SessionID))
	}
	liveTerminalCount := w.countPhoneOwnedTerminals(win, meta.chatBlk)
	meta.wsCount = changedFiles + sidechatCount + liveTerminalCount
	return meta
}

func (w *Controller) resolvePhoneThreadNavTitle(
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	chatBlk *kit.UIBlock,
	sess agentproto.Session,
	hasSess bool,
) string {
	if hasSess && strings.TrimSpace(sess.Title) != "" {
		return strings.TrimSpace(sess.Title)
	}
	if hasSess && chatBlk != nil {
		return w.BlockTitle(tx, chatBlk)
	}
	if w.CanPopCompactPane() {
		if focused := wl.Blocks[win.FocusedBlockID]; focused != nil {
			return w.BlockTitle(tx, focused)
		}
	}
	if chatBlk != nil {
		if chatBlk.Kind == kit.BlockKindAgentChat {
			return tx.AgentUntitledSession()
		}
		return w.BlockTitle(tx, chatBlk)
	}
	return tx.AgentPaneTitle()
}

func (w *Controller) countPhoneOwnedTerminals(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) int {
	if w == nil || win == nil {
		return 0
	}
	wl := w.EnsureLayout()
	seen := make(map[string]struct{})
	singleChat := w.CountPrimaryChatBlocksInWindow(win) <= 1
	var chatSessID string
	if chatBlk != nil {
		chatSessID = chatBlk.SessionID
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Layout == nil {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			blk := wl.Blocks[id]
			if blk == nil || blk.Kind != kit.BlockKindTerminal {
				continue
			}
			if chatBlk == nil || singleChat {
				seen[blk.ID] = struct{}{}
				continue
			}
			if owned, _ := w.BlockBelongsToChatSlot(win, blk, chatBlk, chatSessID, singleChat); owned {
				seen[blk.ID] = struct{}{}
			}
		}
	}
	if rpBlk := w.FindOwnedRightPanelBlock(win, chatBlk); rpBlk != nil {
		if rp := w.RightPanels[rpBlk.ID]; rp != nil {
			for _, s := range rp.Surfaces {
				if s != nil && s.Kind == RPKindTerminal {
					key := s.SubBlockID
					if key == "" {
						key = "rp:" + s.ID
					}
					seen[key] = struct{}{}
				}
			}
		}
	}
	for id, blk := range wl.Blocks {
		if blk == nil || blk.Kind != kit.BlockKindTerminal {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		if ownerWin := wl.WindowContainingBlock(id); ownerWin != nil && ownerWin != win {
			continue
		}
		if chatBlk == nil {
			if blk.OwnerSessionID == "" && blk.OwnerChatBlockID == "" {
				seen[id] = struct{}{}
			}
			continue
		}
		if owned, _ := w.BlockBelongsToChatSlot(win, blk, chatBlk, chatSessID, singleChat); owned {
			seen[id] = struct{}{}
		}
	}
	return len(seen)
}

func (w *Controller) renderPhoneThreadNavBackButton(c *ui.Context, p kit.Palette, tx locales.Messages, disableMotion bool) {
	backSize := w.TouchControlSize(c, 32)
	backBtn := ui.ButtonBase(c.Key("phone-thread-nav-back")).
		Size(backSize, backSize).Shrink(0).Radius(10).Center().
		Role(ui.RoleButton).Label(tx.NavBack()).Tooltip(tx.NavBack())
	backCol := p.Text.Alpha(0.86)
	if backBtn.Pressed() {
		backBtn.Background(p.Pressed)
		backCol = p.Text
	} else if kit.TouchHover(c, backBtn) {
		backBtn.Background(p.Hover)
		backCol = p.Text
	}
	kit.ApplyTouchPressScale(c, backBtn, 0.92, disableMotion)
	pending := w.host.MobileTotalPendingCount() > 0
	backBtn.Children(func() {
		kit.NavBackIcon.StandardView(c, backCol)
		if pending {
			ui.Box(c.Key("phone-thread-nav-back-dot")).Absolute().Top(6).Right(6).
				Size(7, 7).Radius(3.5).Background(p.Accent).IgnoreInput(true)
		}
	})
	kit.BindTouchClick(c, backBtn, func() {
		w.TouchHapticLight(c)
		if w.CanPopCompactPane() {
			w.PopToPrimaryPane()
			c.Services().Invalidate()
			return
		}
		w.NavA.PhoneRootSkipAnim = false
		w.ReturnToPhoneSessionList(c)
	})
}

func (w *Controller) renderPhoneThreadNavTitleButton(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	meta phoneThreadNavMeta,
	disableMotion bool,
) {
	blkKey := win.ID
	if meta.menuBlk != nil {
		blkKey = meta.menuBlk.ID
	}
	titleBtn := ui.ButtonBase(c.Key("phone-thread-nav-title-"+blkKey)).
		Grow(1).Shrink(1).MinWidth(0).MinHeight(38).Padding(2, 6).Radius(8).
		AlignItems(ui.Center).Justify(ui.Start).Role(ui.RoleButton).Label(meta.sessTitle)
	if titleBtn.Pressed() {
		titleBtn.Background(p.Pressed)
	} else if kit.TouchHover(c, titleBtn) {
		titleBtn.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, titleBtn, 0.97, disableMotion)
	titleBtn.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(1).AlignItems(ui.Start).Clip().Children(func() {
			ui.Text(c, meta.sessTitle).FontSize(14.5).FontWeight(600).TextColor(p.Text).
				SingleLine().Ellipsis("…").MaxWidthPercent(100)
			if meta.subtitle != "" {
				ui.Text(c, meta.subtitle).FontSize(11).TextColor(p.Muted).
					SingleLine().Ellipsis("…").MaxWidthPercent(100)
			}
		})
	})
	if meta.menuLayer != nil && meta.menuBlk != nil {
		w.AttachAgentHeaderContextMenu(c, titleBtn, AgentHeaderContextMenuArgs{
			Pal: p, Tx: tx, Layout: wl, Win: win, Layer: meta.menuLayer,
			Blk: meta.menuBlk, IsTiled: true, IsSingleInLayer: len(meta.tiledIDs) <= 1,
		})
	}
	titleBtn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.host.OpenQuickPalette(false)
		c.Services().Invalidate()
	})
}

func (w *Controller) renderPhoneThreadNavRightControls(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	meta phoneThreadNavMeta,
	disableMotion bool,
) {
	wsLabel := tx.MobileWorkspacePill()
	if meta.wsCount > 0 {
		wsLabel = tx.MobileWorkspacePillCount(meta.wsCount)
	}
	wsOpen := w.PhoneShell.ActiveModal == kit.PhoneModalWorkspace
	pill := ui.ButtonBase(c.Key("phone-thread-nav-ws")).
		Height(32).Padding(0, 11).Radius(16).Gap(4).Center().Shrink(0).
		Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.28)).
		Role(ui.RoleButton).Label(wsLabel).AccessSelected(wsOpen)
	if pill.Pressed() {
		pill.Background(p.AccentContainer.Mix(p.Text, 0.08))
	}
	kit.ApplyTouchPressScale(c, pill, 0.94, disableMotion)
	pill.Children(func() {
		ui.Text(c, wsLabel).FontSize(12.5).FontWeight(600).TextColor(p.AccentOnContainer).
			FontFeatures("tnum").SingleLine()
	})
	kit.BindTouchClick(c, pill, func() {
		w.TouchHapticSelection(c)
		w.BlurFocusedInputs(c)
		if w.PhoneShell.ActiveModal == kit.PhoneModalWorkspace {
			w.PhoneShell.ActiveModal = kit.PhoneModalNone
		} else {
			w.PhoneShell.ActiveModal = kit.PhoneModalWorkspace
		}
		c.Services().Invalidate()
	})

	blkKey := win.ID
	if meta.menuBlk != nil {
		blkKey = meta.menuBlk.ID
	}
	moreSize := w.TouchControlSize(c, 30)
	moreBtn := ui.ButtonBase(c.Key("phone-thread-nav-more-"+blkKey)).
		Size(moreSize, moreSize).Radius(9).Center().Shrink(0).
		Role(ui.RoleButton).Label(tx.LayoutPaneActions()).Tooltip(tx.LayoutPaneActions())
	moreTone := p.Muted
	if moreBtn.Pressed() {
		moreBtn.Background(p.Pressed)
		moreTone = p.Text
	} else if kit.TouchHover(c, moreBtn) {
		moreBtn.Background(p.Hover)
		moreTone = p.Text
	}
	kit.ApplyTouchPressScale(c, moreBtn, 0.92, disableMotion)
	moreBtn.Children(func() {
		(kit.IconRef{Symbol: "ellipsis"}).StandardView(c, moreTone)
	})
	items := w.buildPhoneNavOverflowActions(tx, wl, win, meta.menuLayer, meta.menuBlk, len(meta.tiledIDs) <= 1)
	w.AttachAdaptiveMenuButton(c, p, moreBtn, "phone-thread-more-"+blkKey, tx.LayoutPaneActions(), items)
}

func (w *Controller) buildPhoneNavOverflowActions(
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	layer *kit.WindowLayer,
	blk *kit.UIBlock,
	isSingleInLayer bool,
) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if w.NavA.PhoneWorkspace && !isSingleInLayer && layer != nil && layer.Layout != nil && wl != nil && win != nil {
		var paneIDs []string
		kit.CollectLeafBlockIDs(layer.Layout, &paneIDs)
		focusedID := win.FocusedBlockID
		for _, pid := range paneIDs {
			targetID := pid
			targetBlk := wl.Blocks[targetID]
			if targetBlk == nil {
				continue
			}
			ic := w.phonePaneIcon(targetBlk)
			items = append(items, kit.ActionSheetItem{
				Label:   w.BlockTitle(tx, targetBlk),
				Icon:    &ic,
				Checked: targetID == focusedID,
				Run: func() {
					win.FocusedBlockID = targetID
					if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
						win.ZoomedBlockID = ""
					}
					w.host.RecordWorkspaceNav()
					w.host.InvalidateAllWindows()
				},
			})
		}
		if len(items) > 0 {
			items = append(items, kit.ActionSheetItem{Separator: true})
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil {
		if ctxItems := w.buildPhoneFocusedPaneOverflowActions(tx, blk); len(ctxItems) > 0 {
			items = append(items, ctxItems...)
			items = append(items, kit.ActionSheetItem{Separator: true})
		}
		peerSplitPct := float32(50)
		if w.host.InterfacePrefs().GoldenSplits {
			peerSplitPct = kit.GoldenSplitPct
		}
		splitH := kit.SplitHorizontal
		splitV := kit.SplitVertical
		termIc := kit.TerminalIcon
		expIc := kit.ExplorerIcon
		items = append(items,
			kit.ActionSheetItem{
				Label: tx.LayoutSplitH(),
				Icon:  &splitH,
				Run: func() {
					wl.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindAgentChat, peerSplitPct)
					if w.host.InterfacePrefs().AutoBalance && !w.host.InterfacePrefs().GoldenSplits {
						kit.BalanceSplitTree(layer.Layout)
					}
					w.host.RecordWorkspaceNav()
				},
			},
			kit.ActionSheetItem{
				Label: tx.LayoutSplitV(),
				Icon:  &splitV,
				Run: func() {
					wl.SplitBlockWithPercent(blk.ID, "vertical", kit.BlockKindAgentChat, peerSplitPct)
					if w.host.InterfacePrefs().AutoBalance && !w.host.InterfacePrefs().GoldenSplits {
						kit.BalanceSplitTree(layer.Layout)
					}
					w.host.RecordWorkspaceNav()
				},
			},
			kit.ActionSheetItem{
				Label: tx.LayoutSplitTerminal(),
				Icon:  &termIc,
				Run: func() {
					newID := wl.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindTerminal, kit.GoldenSplitPct)
					if newID != "" {
						w.host.InitTerminalBlockDefaults(wl.Blocks[newID], blk)
						w.host.TerminalMarkPendingFocus(newID, false)
					}
					w.host.RecordWorkspaceNav()
				},
			},
			kit.ActionSheetItem{
				Label: tx.LayoutSplitExplorer(),
				Icon:  &expIc,
				Run:   func() { w.host.OpenExplorerInWorkspace(blk.ID, "") },
			},
		)
		if blk.SessionID != "" {
			if w.host.SideChatDisabledReason(tx, blk.ID) == "" {
				scIc := kit.AgentSideChatIcon
				items = append(items, kit.ActionSheetItem{
					Label: tx.AgentSideChatNew(),
					Icon:  &scIc,
					Run:   func() { w.host.StartSideChat(blk.ID, "") },
				})
			}
			if w.host.SessionHasSwarmBoard(blk.SessionID) {
				swarmIc := kit.AgentCollabIcon
				items = append(items, kit.ActionSheetItem{
					Label: tx.SwarmBoardOpenTooltip(),
					Icon:  &swarmIc,
					Run:   func() { w.host.EnsureSwarmBoardSplitOpen(blk.ID, blk.SessionID) },
				})
			}
			refIc := kit.RefreshIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.WorkspaceForceRefreshTooltip(),
				Icon:  &refIc,
				Run:   func() { w.host.ForceRefreshSession(blk.SessionID) },
			})
		}
		if layer.Kind == kit.LayerKindTiled {
			floatIc := kit.LayerFloating
			items = append(items, kit.ActionSheetItem{
				Label: tx.LayoutAddFloat(),
				Icon:  &floatIc,
				Run:   func() { w.FloatBlockToNewLayer(wl, blk) },
			})
		}
		if !isSingleInLayer {
			swapIc := kit.SwapIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.LayoutSwapNext(),
				Icon:  &swapIc,
				Run:   func() { wl.SwapWithNext(blk.ID) },
			})
		}
		zoomLabel := tx.LayoutZoom()
		zoomIc := kit.ZoomIcon
		if win.ZoomedBlockID == blk.ID {
			zoomLabel = tx.LayoutUnzoom()
			zoomIc = kit.UnzoomIcon
		}
		if !isSingleInLayer || win.ZoomedBlockID == blk.ID {
			items = append(items, kit.ActionSheetItem{
				Label: zoomLabel,
				Icon:  &zoomIc,
				Run:   func() { wl.ToggleZoom(blk.ID) },
			})
		}
		canClose := !(layer.Kind == kit.LayerKindTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1)
		if canClose {
			items = append(items, kit.ActionSheetItem{Separator: true})
			closeIc := kit.CloseIcon
			items = append(items, kit.ActionSheetItem{
				Label:       tx.LayoutClosePane(),
				Icon:        &closeIc,
				Destructive: true,
				Run: func() {
					wl.CloseBlock(blk.ID)
					w.host.SyncAgentAttachments()
					w.host.RecordWorkspaceNav()
				},
			})
		}
	}
	items = append(items, kit.ActionSheetItem{Separator: true})
	searchIc := kit.SearchIcon
	items = append(items, kit.ActionSheetItem{
		Label: tx.PaletteTitle(),
		Icon:  &searchIc,
		Run:   func() { w.host.OpenQuickPalette(false) },
	})
	return items
}

func (w *Controller) buildPhoneFocusedPaneOverflowActions(tx locales.Messages, blk *kit.UIBlock) []kit.ActionSheetItem {
	if w == nil || blk == nil {
		return nil
	}
	switch blk.Kind {
	case kit.BlockKindTerminal:
		findIc := kit.SearchIcon
		clearIc := w.host.TerminalClearIcon()
		return []kit.ActionSheetItem{
			{
				Label: tx.TerminalActionFind(),
				Icon:  &findIc,
				Run:   func() { w.host.TerminalOpenFind(blk.ID) },
			},
			{
				Label: tx.TerminalActionClear(),
				Icon:  &clearIc,
				Run:   func() { w.host.TerminalClearBlock(blk.ID, blk.TerminalID) },
			},
		}
	case kit.BlockKindExplorer:
		hidIc := kit.EyeIcon
		hidLbl := tx.ExplorerShowHidden()
		if blk.ExplorerShowHidden {
			hidIc = kit.EyeSlashIcon
			hidLbl = tx.ExplorerHideHidden()
		}
		refIc := kit.RefreshIcon
		return []kit.ActionSheetItem{
			{
				Label:   hidLbl,
				Icon:    &hidIc,
				Checked: blk.ExplorerShowHidden,
				Run: func() {
					blk.ExplorerShowHidden = !blk.ExplorerShowHidden
					w.host.InvalidateAllWindows()
				},
			},
			{
				Label: tx.ExplorerRefresh(),
				Icon:  &refIc,
				Run:   func() { w.host.RefreshExplorerPane(blk.ID) },
			},
		}
	case kit.BlockKindGitChanges:
		wrapIc := kit.WrapLinesIcon
		refIc := kit.RefreshIcon
		return []kit.ActionSheetItem{
			{
				Label:   tx.FilePreviewToggleWrap(),
				Icon:    &wrapIc,
				Checked: w.host.GitPanelSoftWrap(blk.ID),
				Run:     func() { w.host.GitPanelToggleSoftWrap(blk.ID) },
			},
			{
				Label: tx.ExplorerRefresh(),
				Icon:  &refIc,
				Run:   func() { w.host.GitPanelRefreshPane(blk.ID, true) },
			},
		}
	default:
		return nil
	}
}
