package workspace

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneSplitRailItem struct {
	key     string
	label   string
	icon    kit.IconRef
	active  bool
	onTap   func()
	onClose func()
}

// RenderPhoneSplitPaneRail renders a compact horizontal capsule bar mirroring
// synced desktop SplitNode panes and owned RightPanel surfaces on mobile, plus
// a pinned [⊞ N] overview button.
func (w *Controller) RenderPhoneSplitPaneRail(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	if w == nil || c == nil {
		return
	}
	tx := w.host.Tx(c)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}

	items, tiledCount, rpSurfaceCount := w.collectPhoneSplitRailItems(c, tx, wl, win)
	if tiledCount <= 1 && rpSurfaceCount == 0 && w.PhoneShell.SplitTopKind == kit.MobileVSplitNone {
		return
	}
	if len(items) == 0 {
		return
	}

	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	surf := w.host.AgentSurfaces(t, p)

	rail := ui.Row(c.Key("phone-split-rail")).FillWidth().Height(36).Shrink(0).
		Padding(0, 12).Gap(6).AlignItems(ui.Center)
	rail.Children(func() {
		ui.Box(c.Key("phone-split-rail-hairline")).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
			Background(p.Border.Alpha(0.65)).IgnoreInput(true)

		railScroll := ui.ScrollHorizontal(c.Key("phone-split-rail-scroll")).Grow(1).Shrink(1).MinWidth(0).FillHeight().
			TrackScroll(&w.PhoneShell.SplitRailScroll)
		kit.ApplyHorizontalScrollFadeMask(railScroll, &w.PhoneShell.SplitRailScroll)
		railScroll.Children(func() {
			ui.Row(c.Key("phone-split-rail-track")).FillHeight().Gap(6).AlignItems(ui.Center).Children(func() {
				for _, entry := range items {
					w.renderPhoneSplitRailItem(c, p, tx, entry, surf.SegmentTrackBg, disableMotion)
				}
			})
		})

		overviewOpen := w.PhoneShell.ActiveModal == kit.PhoneModalSplitOverview
		overviewBtn := ui.ButtonBase(c.Key("phone-split-overview-btn")).
			Height(28).Padding(0, 9).Radius(14).Gap(4).
			AlignItems(ui.Center).Center().Shrink(0).
			Role(ui.RoleButton).Label(tx.MobileSplitOverviewTitle()).Tooltip(tx.MobileSplitOverviewTitle()).
			AccessSelected(overviewOpen)
		ovFg := p.Text
		if overviewOpen {
			overviewBtn.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.35))
			ovFg = p.AccentOnContainer
		} else {
			overviewBtn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
			if overviewBtn.Pressed() {
				overviewBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, overviewBtn) {
				overviewBtn.Background(p.Hover)
			}
		}
		kit.ApplyTouchPressScale(c, overviewBtn, 0.94, disableMotion)
		overviewBtn.Children(func() {
			kit.MobileGridOverviewIcon.StandardView(c, ovFg).Shrink(0)
			ui.Text(c, strconv.Itoa(len(items))).FontSize(11.5).FontWeight(600).TextColor(ovFg).
				FontFeatures("tnum").SingleLine()
		})
		kit.BindTouchClick(c, overviewBtn, func() {
			w.TouchHapticSelection(c)
			w.BlurFocusedInputs(c)
			if w.PhoneShell.ActiveModal == kit.PhoneModalSplitOverview {
				w.PhoneShell.ActiveModal = kit.PhoneModalNone
			} else {
				w.PhoneShell.ActiveModal = kit.PhoneModalSplitOverview
			}
			c.Services().Invalidate()
		})
	})
}

func (w *Controller) collectPhoneSplitRailItems(
	c *ui.Context,
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
) (items []phoneSplitRailItem, tiledCount int, rpSurfaceCount int) {
	var tiledLayer *kit.WindowLayer
	var tiledIDs []string
	for _, layer := range win.Layers {
		if layer != nil && layer.Kind == kit.LayerKindTiled && layer.Layout != nil {
			tiledLayer = layer
			kit.CollectLeafBlockIDs(layer.Layout, &tiledIDs)
			break
		}
	}
	tiledCount = len(tiledIDs)
	primaryID := w.PhonePrimaryBlockID(win, tiledLayer)
	seenRP := make(map[string]struct{})

	appendRPBlock := func(rpBlk *kit.UIBlock) {
		if rpBlk == nil {
			return
		}
		if _, done := seenRP[rpBlk.ID]; done {
			return
		}
		seenRP[rpBlk.ID] = struct{}{}
		rp := w.RightPanels[rpBlk.ID]
		if rp == nil || len(rp.Surfaces) == 0 {
			rpID := rpBlk.ID
			var onClose func()
			if tiledCount > 1 || rpID != primaryID {
				onClose = func() {
					w.closePhoneSecondaryBlock(c, wl, win, rpID, primaryID)
				}
			}
			items = append(items, phoneSplitRailItem{
				key:     "blk-" + rpID,
				label:   w.BlockTitle(tx, rpBlk),
				icon:    w.phonePaneIcon(rpBlk),
				active:  win.FocusedBlockID == rpID,
				onTap:   func() { w.focusPhoneSplitLeaf(c, wl, win, rpID) },
				onClose: onClose,
			})
			return
		}
		rpSurfaceCount += len(rp.Surfaces)
		for _, s := range rp.Surfaces {
			if s == nil {
				continue
			}
			surfItem := s
			rpID := rpBlk.ID
			label := w.phoneRailSurfaceTitle(tx, wl, rpID, surfItem)
			items = append(items, phoneSplitRailItem{
				key:    "rp-" + rpID + "-" + surfItem.ID,
				label:  label,
				icon:   RightPanelSurfaceIcon(surfItem.Kind, surfItem.FilePath),
				active: win.FocusedBlockID == rpID && rp.ActiveSurfaceID == surfItem.ID,
				onTap: func() {
					w.TouchHapticSelection(c)
					w.ActivateRightPanelSurface(rpID, rp, surfItem.ID)
					w.focusPhoneSplitLeaf(c, wl, win, rpID)
				},
				onClose: func() {
					w.TouchHapticLight(c)
					w.BlurFocusedInputs(c)
					w.CloseRightPanelSurface(rpID, rp, surfItem.ID)
				},
			})
		}
	}

	for _, id := range tiledIDs {
		blk := wl.Blocks[id]
		if blk == nil {
			continue
		}
		if blk.Kind == kit.BlockKindRightPanel {
			appendRPBlock(blk)
			continue
		}
		blockID := blk.ID
		var onClose func()
		if tiledCount > 1 && blockID != primaryID {
			onClose = func() {
				w.closePhoneSecondaryBlock(c, wl, win, blockID, primaryID)
			}
		}
		items = append(items, phoneSplitRailItem{
			key:    "blk-" + blockID,
			label:  w.BlockTitle(tx, blk),
			icon:   w.phonePaneIcon(blk),
			active: win.FocusedBlockID == blockID,
			onTap: func() {
				w.focusPhoneSplitLeaf(c, wl, win, blockID)
			},
			onClose: onClose,
		})
	}

	chatBlk := w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
	if ownedRP := w.FindOwnedRightPanelBlock(win, chatBlk); ownedRP != nil {
		appendRPBlock(ownedRP)
	}
	return items, tiledCount, rpSurfaceCount
}

func (w *Controller) phoneRailSurfaceTitle(tx locales.Messages, wl *kit.WorkspaceLayout, rpID string, surfItem *RightPanelSurface) string {
	title := strings.TrimSpace(surfItem.Title)
	if surfItem.Kind == RPKindSideChat && surfItem.SubBlockID != "" {
		if subBlk := wl.Blocks[surfItem.SubBlockID]; subBlk != nil && subBlk.SessionID != "" {
			if sess, ok := w.host.FindSession(subBlk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
				title = strings.TrimSpace(sess.Title)
			}
		}
	} else if surfItem.Kind == RPKindRemoteDesktop {
		if lbl, ok := w.host.RDEmbeddedTitle(rpID, surfItem.ID); ok && strings.TrimSpace(lbl) != "" {
			title = strings.TrimSpace(lbl)
		}
	}
	if title != "" {
		return title
	}
	switch surfItem.Kind {
	case RPKindDiff:
		return tx.RpSurfaceDiff()
	case RPKindTerminal:
		return tx.RpSurfaceTerminal()
	case RPKindFiles:
		return tx.RpSurfaceFiles()
	case RPKindRemoteDesktop:
		return tx.RpSurfaceRemoteDesktop()
	case RPKindSideChat:
		return tx.RpSurfaceSideChat()
	default:
		return tx.WorkspaceToggleChangesTooltip()
	}
}

func (w *Controller) focusPhoneSplitLeaf(c *ui.Context, wl *kit.WorkspaceLayout, win *kit.WorkspaceWindow, blockID string) {
	if w == nil || wl == nil || win == nil || blockID == "" {
		return
	}
	w.TouchHapticSelection(c)
	wl.ActiveWindowID = win.ID
	win.FocusedBlockID = blockID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != blockID {
		win.ZoomedBlockID = ""
	}
	if blk := wl.Blocks[blockID]; blk != nil && (blk.Kind == kit.BlockKindAgentChat || blk.Kind == kit.BlockKindRightPanel) {
		w.host.SyncAgentAttachments()
	}
	w.host.RecordWorkspaceNav()
	c.Services().Invalidate()
}

func (w *Controller) renderPhoneSplitRailItem(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	item phoneSplitRailItem,
	trackBg ui.Color,
	disableMotion bool,
) {
	fg := p.Muted
	bg := trackBg
	borderCol := p.Border
	if item.active {
		bg = p.AccentContainer
		borderCol = p.Accent.Alpha(0.35)
		fg = p.AccentOnContainer
	}
	if item.onClose == nil {
		btn := ui.ButtonBase(c.Key("phone-split-pill-"+item.key)).
			Height(28).Padding(0, 10).Radius(14).Gap(5).
			AlignItems(ui.Center).Shrink(0).
			Background(bg).Border(0.5, borderCol).
			Role(ui.RoleButton).Label(item.label).AccessSelected(item.active)
		if !item.active {
			if btn.Pressed() {
				btn.Background(p.Pressed)
				fg = p.Text
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
				fg = p.Text
			}
		}
		kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
		btn.Children(func() {
			item.icon.StandardView(c, fg).Shrink(0)
			weight := 500
			if item.active {
				weight = 600
			}
			ui.Text(c, item.label).FontSize(12).FontWeight(weight).TextColor(fg).
				MaxWidth(132).SingleLine().Ellipsis("…")
		})
		kit.BindTouchClick(c, btn, item.onTap)
		return
	}

	wrap := ui.Row(c.Key("phone-split-pill-wrap-"+item.key)).
		Height(28).Radius(14).Padding(0, 3, 0, 0).AlignItems(ui.Center).Shrink(0).
		Background(bg).Border(0.5, borderCol)
	wrap.Children(func() {
		btn := ui.ButtonBase(c.Key("phone-split-pill-"+item.key)).
			Height(28).Padding(0, 5, 0, 10).Radius(14, 0, 0, 14).Gap(5).
			AlignItems(ui.Center).Shrink(0).
			Role(ui.RoleButton).Label(item.label).AccessSelected(item.active)
		if !item.active {
			if btn.Pressed() {
				wrap.Background(p.Pressed)
				fg = p.Text
			} else if kit.TouchHover(c, btn) {
				wrap.Background(p.Hover)
				fg = p.Text
			}
		}
		kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
		btn.Children(func() {
			item.icon.StandardView(c, fg).Shrink(0)
			weight := 500
			if item.active {
				weight = 600
			}
			ui.Text(c, item.label).FontSize(12).FontWeight(weight).TextColor(fg).
				MaxWidth(120).SingleLine().Ellipsis("…")
		})
		kit.BindTouchClick(c, btn, item.onTap)

		closeLabel := tx.LayoutClosePane() + " " + item.label
		closeBtn := ui.ButtonBase(c.Key("phone-split-pill-close-"+item.key)).
			Size(22, 22).Radius(11).Center().Shrink(0).
			Role(ui.RoleButton).Label(closeLabel).Tooltip(tx.LayoutClosePane())
		if closeBtn.Pressed() {
			closeBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, closeBtn) {
			closeBtn.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, closeBtn, 0.9, disableMotion)
		closeBtn.Children(func() {
			kit.CloseIcon.StandardView(c, fg)
		})
		kit.BindTouchClick(c, closeBtn, item.onClose)
	})
}

func (w *Controller) closePhoneSecondaryBlock(
	c *ui.Context,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	blockID string,
	fallbackFocusID string,
) {
	if w == nil || wl == nil || win == nil || blockID == "" {
		return
	}
	w.TouchHapticLight(c)
	w.BlurFocusedInputs(c)
	if !wl.CloseBlock(blockID) {
		return
	}
	if fallbackFocusID != "" && wl.Blocks[fallbackFocusID] != nil && (win.FocusedBlockID == "" || wl.Blocks[win.FocusedBlockID] == nil) {
		win.FocusedBlockID = fallbackFocusID
	}
	w.host.SyncAgentAttachments()
	w.host.RecordWorkspaceNav()
	c.Services().Invalidate()
}
