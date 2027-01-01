package workspace

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// renderActions draws the buttons at the right of the header. In a narrow window
// one button opens a menu with them.
func (h *header) renderActions(row ui.Element) {
	blk := h.blk
	if h.creation {
		live.From(h.creationBar, func(fits kit.CreationHeader) {
			h.host.RenderCreationHeaderActions(h.t, h.p, h.m, h.tx, blk.ID, fits)
		})
		live.Show(func() bool {
			return blk.SessionID != "" && h.width() >= 320 && h.host.SessionTurnDiffNonEmpty(blk.SessionID)
		}, h.renderTurnDiff)
	}
	live.Show(func() bool { return h.busy() || h.regular && h.hasPanelOpen() }, func() {
		gap := live.Of(func() float32 {
			if h.width() < 280 {
				return 2
			}
			return 6
		})
		compact := live.Read(func() bool { return h.NavA.CompactWorkspace })
		switch {
		case h.docked:
			ui.Row().Key("wb-dock-actions-"+blk.ID).Style(s.NoShrink(true), s.Gap(gap)).Children(func() {
				live.Show(func() bool { return blk.SessionID != "" }, func() {
					kit.LeafAction(h.p, h.tone, "wb-promote-sess-"+blk.ID, kit.ExternalOpenIcon, h.tx.WorkbenchPromoteSessionTooltip(), func() { h.PromoteWorkbenchChatToSession(blk.WorkbenchKey) })
				})
				kit.LeafAction(h.p, h.tone, "wb-hide-ai-"+blk.ID, kit.CloseIcon, h.tx.WorkbenchHideAIButton(), func() { h.HideWorkbenchChat(blk.WorkbenchKey) })
			})
		case compact:
			h.renderPills()
			h.renderOverflow()
		case h.regular:
			h.host.ThreadDetailsRenderHeaderActions(TDHeaderActionsOpts{
				Theme: h.t, Pal: h.p, Tx: h.tx, Layout: h.wl, Win: h.win, Blk: blk, ActionTone: h.tone, ActionGap: gap, LeafW: live.Of(h.width), CanClosePane: live.Of(h.canClose),
			})
		default:
			ui.Row().Key("leaf-hdr-actions-"+blk.ID).Style(s.NoShrink(true), s.Gap(gap)).Children(func() {
				live.Each(func() []paneAction { return h.actions(h.width()) }, func(a paneAction) string { return a.key }, func(_ string, now func() paneAction) {
					live.From(now, func(a paneAction) {
						tone := h.tone
						if a.on {
							tone = h.p.Accent
						}
						kit.LeafAction(h.p, tone, a.key, a.icon, a.label, a.run)
					})
				})
			})
		}
	})
}

// hasPanelOpen reports whether something the header's buttons open is open,
// which keeps them there without the pointer.
func (h *header) hasPanelOpen() bool {
	_, popover, _, _, _ := h.host.ChatPaneUIState(h.blk.ID)
	return popover || h.host.InterfacePrefs().ThreadDetailsOpen || h.FindOwnedRightPanelBlock(h.win, h.blk) != nil
}

// renderTurnDiff draws the button that opens what the last turn changed.
func (h *header) renderTurnDiff() {
	label := h.tx.AgentHeaderDiffAction()
	btn := ui.ButtonBase().Key("turn-diff-hdr-"+h.blk.ID).Style(s.Height(22), s.Padding(0, 9), s.Radius(11), s.Gap(4), s.NoShrink(true)).Label(label)
	kit.StylePillControl(btn, h.p.Accent).Children(func() {
		kit.DiffIcon.StandardView(h.p.Accent).Style(s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(h.p.Accent), s.SingleLine(true))
	}).OnClick(func() { h.host.OpenTurnDiffPreview(h.blk.ID, h.blk.SessionID, h.tx) })
}

// paneAction is a button of the header.
type paneAction struct {
	key   string
	icon  kit.IconRef
	label string
	on    bool
	run   func()
}

// canClose reports whether the pane may go: the last one of the last window stays.
func (h *header) canClose() bool {
	return !(h.tiled && h.alone() && len(h.win.Layers) == 1 && len(h.wl.SessionWindows()) <= 1)
}

// actions are the buttons that fit in a pane as wide as width.
func (h *header) actions(width float32) (out []paneAction) {
	tx, wl, win, blk, alone := h.tx, h.wl, h.win, h.blk, h.alone()
	add := func(key string, icon kit.IconRef, label string, run func()) {
		out = append(out, paneAction{key: key + "-" + blk.ID, icon: icon, label: label, run: run})
	}
	if blk.Kind == kit.BlockKindGitChanges {
		add("changes-refresh", kit.RefreshIcon, tx.ExplorerRefresh(), func() { h.host.GitPanelRefreshPane(blk.ID, true) })
		add("changes-wrap", kit.WrapLinesIcon, tx.FilePreviewToggleWrap(), func() { h.host.GitPanelToggleSoftWrap(blk.ID) })
		out[len(out)-1].on = h.host.GitPanelSoftWrap(blk.ID)
	} else {
		kind := kit.BlockKindAgentChat
		if blk.Kind == kit.BlockKindTerminal {
			kind = kit.BlockKindTerminal
			if width >= 200 {
				add("term-find", kit.SearchIcon, tx.TerminalActionFind(), func() { h.host.TerminalOpenFind(blk.ID) })
				add("term-clear", h.host.TerminalClearIcon(), tx.TerminalActionClear(), func() { h.host.TerminalClearBlock(blk.ID, blk.TerminalID) })
			}
		}
		if width >= 240 || alone && width >= 140 {
			add("split-h", kit.SplitHorizontal, tx.LayoutSplitH(), func() { h.split("horizontal", kind) })
			add("split-v", kit.SplitVertical, tx.LayoutSplitV(), func() { h.split("vertical", kind) })
			if kind != kit.BlockKindTerminal && width >= 200 {
				add("split-term", kit.TerminalIcon, tx.LayoutSplitTerminal(), func() {
					h.startTerminal(wl.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindTerminal, kit.GoldenSplitPct))
					h.host.RecordWorkspaceNav()
				})
			}
			if width >= 200 {
				add("open-files", kit.ExplorerIcon, tx.LayoutOpenFiles(), func() { h.host.OpenExplorerInWorkspace(blk.ID, "") })
			}
			if h.regular && blk.SessionID != "" && width >= 240 {
				label := tx.AgentSideChatNew()
				if reason := h.host.SideChatDisabledReason(tx, blk.ID); reason != "" {
					label = reason
				}
				add("split-sidechat", kit.AgentSideChatIcon, label, func() { h.host.StartSideChat(blk.ID, "") })
			}
		}
		if h.tiled && width >= 280 {
			add("float", kit.LayerFloating, tx.LayoutAddFloat(), func() { h.FloatBlockToNewLayer(wl, blk) })
		}
		if !alone && width >= 155 {
			add("swap", kit.SwapIcon, tx.LayoutSwapNext(), func() { wl.SwapWithNext(blk.ID) })
		}
	}
	if zoomed := win.ZoomedBlockID == blk.ID; (!alone || zoomed) && width >= 110 {
		label, icon := tx.LayoutZoom(), kit.ZoomIcon
		if zoomed {
			label, icon = tx.LayoutUnzoom(), kit.UnzoomIcon
		}
		add("zoom", icon, label, func() { wl.ToggleZoom(blk.ID) })
	}
	if h.canClose() {
		add("close", kit.CloseIcon, tx.LayoutClosePane(), func() {
			if blk.Kind == kit.BlockKindWireInspector {
				h.host.CloseWireInspectorBlock(blk)
			}
			wl.CloseBlock(blk.ID)
			h.host.SyncAgentAttachments()
			h.host.RecordWorkspaceNav()
		})
	}
	return out
}

// split opens another pane of kind beside this one.
func (h *header) split(direction, kind string) {
	id := h.wl.SplitBlockWithPercent(h.blk.ID, direction, kind, 50)
	if kind == kit.BlockKindTerminal {
		h.startTerminal(id)
	}
	kit.BalanceSplitTree(h.layer.Layout)
	h.host.RecordWorkspaceNav()
}

// startTerminal has the new pane id be a terminal where this one is, "" for none.
func (h *header) startTerminal(id string) {
	if id == "" {
		return
	}
	h.host.InitTerminalBlockDefaults(h.wl.Blocks[id], h.blk)
	h.host.TerminalMarkPendingFocus(id, false)
}

// menu is what a right click on the header of a chat, or a long press, offers.
func (h *header) menu() (items []kit.ActionSheetItem) {
	for _, a := range h.actions(1000) {
		switch a.key {
		case "split-sidechat-" + h.blk.ID:
			if h.host.SideChatDisabledReason(h.tx, h.blk.ID) != "" {
				continue
			}
		case "close-" + h.blk.ID:
			items = append(items, kit.ActionSheetItem{Label: a.label, Icon: &a.icon, Destructive: true, Run: a.run})
			continue
		}
		items = append(items, kit.ActionSheetItem{Label: a.label, Run: a.run})
	}
	return items
}

// overflow is the menu that has the buttons of a narrow window.
func (h *header) overflow() (items []kit.ActionSheetItem) {
	tx, blk := h.tx, h.blk
	add := func(label string, run func()) {
		items = append(items, kit.ActionSheetItem{Label: label, Run: run})
	}
	if ids, _ := h.among(); h.NavA.PhoneWorkspace {
		for _, id := range ids {
			if other := h.wl.Blocks[id]; other != nil {
				label := h.BlockTitle(tx, other)
				if id == blk.ID {
					label = "✓ " + label
				}
				add(label, func() { h.goToPane(id) })
			}
		}
	}
	if h.regular {
		if h.host.RDCanQuickOpen(blk.ID) {
			add(h.host.RDTooltipForBlock(tx, blk.ID), func() { h.host.RDOpenForBlock(blk.ID) })
		}
		if blk.SessionID != "" {
			add(tx.WorkspaceForceRefreshTooltip(), func() { h.host.ForceRefreshSession(blk.SessionID) })
		}
		add(tx.WorkspaceMenuTooltip(), func() { h.host.ThreadDetailsOpenWorkspacePopover(blk.ID, "") })
		add(tx.WorkspaceToggleTerminalTooltip(), func() { h.ToggleWorkspaceTerminalSplit(blk.ID) })
		add(tx.WorkspaceToggleChangesTooltip(), func() { h.ToggleWorkspaceRightPanel(blk.ID) })
	}
	add(tx.PaletteTitle(), func() { h.host.OpenQuickPalette(false) })
	if h.busy() {
		for _, a := range h.actions(h.width()) {
			add(a.label, a.run)
		}
	}
	return items
}

func (h *header) renderOverflow() {
	label := h.tx.LayoutPaneActions()
	btn := h.barButton("pane-overflow-"+h.blk.ID, label, kit.IconRef{Symbol: "ellipsis"}, kit.WorkspaceControlSize(28), h.tone)
	h.AttachAdaptiveMenuButtonLazy(h.p, btn, "pane-overflow-sheet-"+h.blk.ID, label, h.overflow)
	if h.regular {
		h.host.ThreadDetailsRenderPopoverSheet(h.t, h.p, h.tx, h.blk, btn)
	}
}

// pillHeight is the height of a pill in the header.
func (h *header) pillHeight() float32 {
	height := h.barHeight()
	if h.touch {
		return min(40, max(36, height-6))
	}
	return min(36, max(28, height-8))
}

// renderPills draws what a narrow window has beside the menu: the way to the
// other panes, and the remote desktop.
func (h *header) renderPills() {
	blk := h.blk
	count := live.Of(func() string {
		ids, _ := h.among()
		return h.tx.AgentInspectorCountLabel(len(ids) - 1)
	})
	pill := func(key string, look ...s.Attr) ui.Element {
		btn := ui.ButtonBase().Key(key).Style(s.Height(live.Of(h.pillHeight)), s.NoShrink(true)).Style(look...).Label(count)
		kit.ApplyTouchPressScale(btn, 0.94, h.still)
		return btn.Children(func() {
			ui.Text(count).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
		})
	}
	type way struct {
		other  string // the pane the pill goes to on a phone
		aside  bool   // it has a pane come in at the right
		remote bool
	}
	live.From(func() (to way) {
		ids, primary := h.among()
		if first := len(ids) > 1 && blk.ID == primary; first && h.NavA.PhoneWorkspace {
			if i := slices.IndexFunc(ids, func(id string) bool { return id != primary }); i >= 0 {
				to.other = ids[i]
			}
		} else if first {
			to.aside = h.host.Viewport().SlideOverInspector && h.win.ZoomedBlockID == ""
		}
		to.remote = h.regular && !h.IsDesktopPlatform() && h.host.RDCanQuickOpen(blk.ID)
		return to
	}, func(to way) {
		p := h.p
		if to.other != "" {
			pill("pane-switch-"+to.other, s.Padding(0, 11), s.Radius(live.Of(func() float32 { return h.pillHeight() / 2 })), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border), s.TextColor(p.Text),
				kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					h.goToPane(to.other)
				})
		}
		if to.aside {
			open := func() bool { return h.IsSlideOverInspectorOpen(h.win) }
			pill("inspector-toggle-"+h.win.ID, s.Padding(0, 10), s.Radius(8), s.TextColor(p.Muted),
				kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)),
				kit.Holds(open, s.Background(p.SelectedInactive), s.BorderWidth(0.5), s.BorderColor(p.Border), s.TextColor(p.Text))).
				Tooltip(h.tx.AgentInspectorOpenLabel()).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					h.SetSlideOverInspectorOpen(h.win, !open())
				})
		}
		if to.remote {
			on := live.Of(func() bool { return h.host.RDIsActiveForBlock(blk.ID) })
			tip := live.Of(func() string { return h.host.RDTooltipForBlock(h.tx, blk.ID) })
			btn := h.barButton("pane-desktop-"+blk.ID, "", kit.WSRemoteDesktopIcon, kit.WorkspaceControlSize(28), h.tone).
				Style(kit.Holds(on, s.Background(p.AccentContainer), s.TextColor(p.AccentOnContainer))).Label(tip).Tooltip(tip).AccessSelected(on)
			btn.OnClick(func() {
				kit.PlayTouchHapticLight()
				h.host.RDOpenForBlock(blk.ID)
			})
		}
	})
}
