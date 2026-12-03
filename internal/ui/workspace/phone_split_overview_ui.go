package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderPhoneSplitOverviewSheet presents the proportional 2D SplitNode diagram
// of the active desktop workspace along with 1-tap vertical companion split controls.
func (w *Controller) RenderPhoneSplitOverviewSheet(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	if w == nil || c == nil {
		return
	}
	const sheetKey = "phone-split-overview-sheet"
	sync, active := w.beginPhoneModalSheet(c, sheetKey, kit.PhoneModalSplitOverview)
	if !active {
		return
	}
	tx := w.host.Tx(c)
	surf := w.host.AgentSurfaces(t, p)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	closeSheet := func() {
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		sync.open = false
		sync.prevWant = false
		kit.ClearPhoneModalUnderlayProgress(c, sheetKey)
	}

	kit.PhonePopoverOrSheet(c, ui.Element{}, kit.PhonePopoverSheetOpts{
		Key:              sheetKey,
		Open:             &sync.open,
		Title:            tx.MobileSplitOverviewTitle(),
		SheetBg:          surf.PopoverBg,
		BorderCol:        surf.PopoverBorder,
		DragHeaderHeight: 84,
	}, func(_ ui.Element, _ bool) {
		wl := w.EnsureLayout()
		win := wl.ActiveWindow()
		var tiled *kit.WindowLayer
		var tiledIDs []string
		if win != nil {
			for _, layer := range win.Layers {
				if layer != nil && layer.Kind == kit.LayerKindTiled && layer.Layout != nil {
					tiled = layer
					kit.CollectLeafBlockIDs(layer.Layout, &tiledIDs)
					break
				}
			}
		}
		primaryID := w.PhonePrimaryBlockID(win, tiled)

		ui.Column(c.Key("phone-split-overview-hdr")).FillWidth().Padding(0, 2).Gap(3).Shrink(0).Children(func() {
			ui.Row(c.Key("phone-split-overview-title-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.MobileSplitOverviewTitle()).FontSize(16).FontWeight(600).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				closeBtn := ui.ButtonBase(c.Key("phone-split-overview-close")).Size(32, 32).Radius(16).
					Center().Shrink(0).Role(ui.RoleButton).Label(tx.UsageClose()).Tooltip(tx.UsageClose())
				closeBg := p.Text.Alpha(0.07)
				if closeBtn.Pressed() {
					closeBg = p.Pressed
				} else if kit.TouchHover(c, closeBtn) {
					closeBg = p.Hover
				}
				closeBtn.Background(closeBg)
				kit.ApplyTouchPressScale(c, closeBtn, 0.92, disableMotion)
				closeBtn.Children(func() {
					kit.CloseIcon.StandardView(c, p.Muted)
				})
				kit.BindTouchClick(c, closeBtn, func() {
					w.TouchHapticLight(c)
					closeSheet()
					c.Services().Invalidate()
				})
			})
			ui.Text(c, tx.MobileSplitOverviewDesc()).FontSize(12).TextColor(p.Muted)
		})

		ui.Box(c.Key("phone-split-overview-map")).FillWidth().Height(188).Padding(8).Radius(14).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Shrink(0).Children(func() {
	if win != nil && tiled != nil && tiled.Layout != nil {
				w.renderPhoneSplitMiniTree(c, phoneSplitMiniTreeArgs{
					pal:           p,
					tx:            tx,
					wl:            wl,
					win:           win,
					node:          tiled.Layout,
					primaryID:     primaryID,
					tiledCount:    len(tiledIDs),
					disableMotion: disableMotion,
					closeSheet:    closeSheet,
				})
			}
		})

		w.renderPhoneSplitQuickPins(c, p, tx, disableMotion, closeSheet)
	})

	w.endPhoneModalSheet(c, sheetKey, sync, kit.PhoneModalSplitOverview)
}

func (w *Controller) phonePaneIcon(blk *kit.UIBlock) kit.IconRef {
	if blk != nil && blk.Kind == kit.BlockKindAgentChat {
		if blk.SessionID != "" {
			if sess, ok := w.host.FindSession(blk.SessionID); ok {
				if sess.IsSubagent() {
					return w.host.SubagentProviderIcon(sess)
				}
				if sess.IsSideChat() {
					return kit.AgentSideChatIcon
				}
			}
		}
		return kit.MobileSessionsIcon
	}
	return w.BlockIcon(blk)
}

type phoneSplitMiniTreeArgs struct {
	pal           kit.Palette
	tx            locales.Messages
	wl            *kit.WorkspaceLayout
	win           *kit.WorkspaceWindow
	node          *kit.SplitNode
	primaryID     string
	tiledCount    int
	disableMotion bool
	closeSheet    func()
}

func (w *Controller) renderPhoneSplitMiniTree(c *ui.Context, args phoneSplitMiniTreeArgs) {
	p, tx, wl, win, node := args.pal, args.tx, args.wl, args.win, args.node
	primaryID, tiledCount, disableMotion, closeSheet := args.primaryID, args.tiledCount, args.disableMotion, args.closeSheet
	if node == nil {
		return
	}
	if node.BlockID != "" {
		blk := wl.Blocks[node.BlockID]
		title := node.BlockID
		icon := kit.WorkspaceIcon
		if blk != nil {
			title = w.BlockTitle(tx, blk)
			icon = w.phonePaneIcon(blk)
		}
		focused := win.FocusedBlockID == node.BlockID
		targetID := node.BlockID
		canClose := tiledCount > 1 && targetID != primaryID
		wrap := ui.Box(c.Key("phone-split-mini-wrap-" + targetID)).Fill()
		wrap.Children(func() {
			padTop := float32(6)
			padX := float32(6)
			labelSize := float32(11.5)
			if canClose {
				padTop = 24
			}
			if tiledCount >= 4 {
				padX = 4
				labelSize = 10.5
			}
			leafBtn := ui.ButtonBase(c.Key("phone-split-mini-leaf-"+targetID)).
				Fill().Radius(10).Padding(padTop, padX, 8, padX).Center().Clip().
				Role(ui.RoleButton).Label(title).AccessSelected(focused)
			fg := p.Text
			iconCol := p.Muted
			if focused {
				leafBtn.Background(p.AccentContainer).Border(1.5, p.Accent)
				fg = p.AccentOnContainer
				iconCol = p.Accent
			} else {
				leafBtn.Background(p.Pane).Border(1, p.Border)
				if leafBtn.Pressed() {
					leafBtn.Background(p.Pressed)
				}
			}
			leafBtn.Children(func() {
				ui.Column(c).FillWidth().Center().Gap(4).Children(func() {
					icon.StandardView(c, iconCol)
					weight := 500
					if focused {
						weight = 600
					}
					ui.Text(c, title).FontSize(labelSize).FontWeight(weight).TextColor(fg).
						SingleLine().Ellipsis("…").MaxWidthPercent(100)
				})
			})
			kit.BindTouchClick(c, leafBtn, func() {
				w.focusPhoneSplitLeaf(c, wl, win, targetID)
				closeSheet()
			})

			if canClose {
				closeBtn := ui.ButtonBase(c.Key("phone-split-mini-close-"+targetID)).
					Absolute().Top(4).Right(4).Size(26, 26).Radius(13).Center().
					Role(ui.RoleButton).Label(tx.LayoutClosePane() + " " + title).Tooltip(tx.LayoutClosePane())
				closeBg := p.Text.Alpha(0.08)
				if focused {
					closeBg = p.Accent.Alpha(0.14)
				}
				if closeBtn.Pressed() {
					closeBg = p.Pressed
				} else if kit.TouchHover(c, closeBtn) {
					closeBg = p.Hover
				}
				closeBtn.Background(closeBg)
				kit.ApplyTouchPressScale(c, closeBtn, 0.9, disableMotion)
				closeBtn.Children(func() {
					kit.CloseIcon.View(c, 12, fg)
				})
				kit.BindTouchClick(c, closeBtn, func() {
					w.closePhoneSecondaryBlock(c, wl, win, targetID, primaryID)
					if tiledCount <= 2 {
						closeSheet()
					}
				})
			}
		})
		return
	}

	pct := node.Percent
	if pct <= 0 {
		pct = 50
	} else if pct < 15 {
		pct = 15
	} else if pct > 85 {
		pct = 85
	}

	childArgs := func(n *kit.SplitNode) phoneSplitMiniTreeArgs {
		next := args
		next.node = n
		return next
	}
	if node.Direction == "vertical" {
		ui.Column(c.Key("phone-split-mini-v-"+node.ID)).Fill().Gap(6).Children(func() {
			ui.Box(c).FillWidth().Grow(pct).Basis(0).MinHeight(0).Children(func() {
				w.renderPhoneSplitMiniTree(c, childArgs(node.First))
			})
			ui.Box(c).FillWidth().Grow(100-pct).Basis(0).MinHeight(0).Children(func() {
				w.renderPhoneSplitMiniTree(c, childArgs(node.Second))
			})
		})
		return
	}
	ui.Row(c.Key("phone-split-mini-h-"+node.ID)).Fill().Gap(6).Children(func() {
		ui.Box(c).FillHeight().Grow(pct).Basis(0).MinWidth(0).Children(func() {
			w.renderPhoneSplitMiniTree(c, childArgs(node.First))
		})
		ui.Box(c).FillHeight().Grow(100-pct).Basis(0).MinWidth(0).Children(func() {
			w.renderPhoneSplitMiniTree(c, childArgs(node.Second))
		})
	})
}

func (w *Controller) renderPhoneSplitQuickPins(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	disableMotion bool,
	closeSheet func(),
) {
	type quickPin struct {
		key   string
		label string
		icon  kit.IconRef
		kind  kit.MobileVerticalSplitKind
	}
	pins := []quickPin{
		{key: "term", label: tx.MobileVSplitTerminal(), icon: kit.TerminalIcon, kind: kit.MobileVSplitTerminal},
		{key: "diff", label: tx.MobileVSplitDiff(), icon: kit.DiffIcon, kind: kit.MobileVSplitDiff},
		{key: "remote", label: tx.MobileVSplitRemote(), icon: kit.WSRemoteDesktopIcon, kind: kit.MobileVSplitRemote},
		{key: "close", label: tx.MobileVSplitCloseTop(), icon: kit.CloseIcon, kind: kit.MobileVSplitNone},
	}

	rows := [][]quickPin{
		{pins[0], pins[1]},
		{pins[2], pins[3]},
	}
	ui.Column(c.Key("phone-split-overview-pins")).FillWidth().Gap(8).Shrink(0).Padding(2, 0, 4, 0).Children(func() {
		for rIdx, rowPins := range rows {
			ui.Row(c.Key(rIdx)).FillWidth().Gap(8).Children(func() {
				for _, entry := range rowPins {
					pin := entry
					active := pin.kind != kit.MobileVSplitNone && w.PhoneShell.SplitTopKind == pin.kind
					disabled := pin.kind == kit.MobileVSplitNone && w.PhoneShell.SplitTopKind == kit.MobileVSplitNone
					btn := ui.ButtonBase(c.Key("phone-split-pin-"+pin.key)).
						Grow(1).Basis(0).MinWidth(0).Height(38).Padding(0, 12).Radius(11).Gap(6).
						AlignItems(ui.Center).Justify(ui.Center).
						Role(ui.RoleButton).Label(pin.label).AccessSelected(active).Disabled(disabled)
					fg := p.Text
					if active {
						btn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.45))
						fg = p.AccentOnContainer
					} else if disabled {
						btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
						fg = p.Muted.Alpha(0.64)
					} else {
						btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						}
					}
					if !disabled {
						kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
					}
					btn.Children(func() {
						pin.icon.StandardView(c, fg).Shrink(0)
						ui.Text(c, pin.label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
					})
					if !disabled {
						kit.BindTouchClick(c, btn, func() {
							w.TouchHapticSelection(c)
							if pin.kind != kit.MobileVSplitNone && w.PhoneShell.SplitTopPct <= 0 {
								w.PhoneShell.SplitTopPct = 0.42
							}
							w.PhoneShell.SplitTopKind = pin.kind
							closeSheet()
							c.Services().Invalidate()
						})
					}
				}
			})
		}
	})
}
