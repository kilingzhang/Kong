package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
)

type rightPanelRenderFlags struct {
	fadeContent          bool
	reserveTitleBarRight bool
	touch                bool
	showBackBtn          bool
	fullScreenPhonePage  bool
}

type rightPanelRenderCtx struct {
	t                *ui.Theme
	p                kit.Palette
	m                kit.UIMetrics
	tx               locales.Messages
	tones            kit.AgentTones
	surf             kit.AgentSurfaceSpec
	wl               *kit.WorkspaceLayout
	win              *kit.WorkspaceWindow
	blk              *kit.UIBlock
	ownerChat        *kit.UIBlock
	rp               *RightPanelPane
	options          []rpLauncherOption
	sid              string
	root             string
	backPrimaryID    string
	headerActionTone ui.Color
	hdrHeight        float32
	contentPaneW     float32
	topSafeInset     float32
	safeLeft         float32
	safeRight        float32
	bottomPad        float32
	flags            rightPanelRenderFlags
}

func (w *Controller) bindRightPanelWindowShortcuts(c *ui.Context, rc *rightPanelRenderCtx) {
	win, blk, ownerChat, rp, options := rc.win, rc.blk, rc.ownerChat, rc.rp, rc.options
	// Single-key shortcuts (B/T/F/D/P/L/M/R/S/W) and ArrowUp/ArrowDown/Enter for "+" add-surface popover or empty launcher.
	typingActive, rpOverlaysBlocked := w.host.OverlaysBlockingShortcuts()
	if ownerChat != nil {
		if compFocused, _, tdBlock, rpBlock, _ := w.host.ChatPaneUIState(ownerChat.ID); compFocused || tdBlock {
			typingActive = true
			rpOverlaysBlocked = rpOverlaysBlocked || rpBlock
		} else if rpBlock {
			rpOverlaysBlocked = true
		}
	}
	if activeSC := w.ActiveRightPanelSideChatBlock(blk); activeSC != nil {
		if _, _, _, rpBlock, _ := w.host.ChatPaneUIState(activeSC.ID); rpBlock {
			rpOverlaysBlocked = true
		}
	}
	if rp.AddMenuOpen && !typingActive {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			rp.AddMenuOpen = false
			rp.AddMenuHighlightIdx = -1
			c.Invalidate()
		})
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.AddMenuHighlightIdx = (rp.AddMenuHighlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.AddMenuHighlightIdx <= 0 {
					rp.AddMenuHighlightIdx = len(availIndices) - 1
				} else {
					rp.AddMenuHighlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.AddMenuHighlightIdx >= 0 && rp.AddMenuHighlightIdx < len(availIndices) {
				rp.AddMenuOpen = false
				chosen := options[availIndices[rp.AddMenuHighlightIdx]]
				rp.AddMenuHighlightIdx = -1
				chosen.run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					rp.AddMenuOpen = false
					rp.AddMenuHighlightIdx = -1
					item.run()
				})
			}
		}
	} else if rp.ActiveSurfaceID == "" && win != nil && win.FocusedBlockID == blk.ID && !typingActive {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.HighlightIdx = (rp.HighlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.HighlightIdx <= 0 {
					rp.HighlightIdx = len(availIndices) - 1
				} else {
					rp.HighlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.HighlightIdx >= 0 && rp.HighlightIdx < len(availIndices) {
				options[availIndices[rp.HighlightIdx]].run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					item.run()
				})
			}
		}
	} else if win != nil && win.FocusedBlockID == blk.ID && len(rp.Surfaces) >= 2 && !rpOverlaysBlocked {
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() {
			w.CycleRightPanelSurface(blk.ID, -1)
		})
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() {
			w.CycleRightPanelSurface(blk.ID, 1)
		})
		for idx := 0; idx < 9; idx++ {
			targetIdx := idx
			c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(targetIdx), func() {
				w.SelectRightPanelSurfaceAt(blk.ID, targetIdx)
			})
		}
	}

}

func (w *Controller) renderRightPanelTopBar(c *ui.Context, rc *rightPanelRenderCtx) {
	p, win, blk := rc.p, rc.win, rc.blk
	hdrHeight, backPrimaryID := rc.hdrHeight, rc.backPrimaryID
	reserveTitleBarRight, showBackBtn, fullPhone := rc.flags.reserveTitleBarRight, rc.flags.showBackBtn, rc.flags.fullScreenPhonePage

	barPadL := float32(8)
	if showBackBtn {
		barPadL = 4
	}
	barPadR := float32(7)
	if reserveTitleBarRight && w.IsDesktopPlatform() {
		if barR := float32(c.TitleBar().Right); barR > 0 {
			barPadR = max(barPadR, barR+8)
		}
	}
	barPadTop := float32(0)
	totalHdrH := hdrHeight
	if fullPhone {
		barPadTop = rc.topSafeInset
		totalHdrH += rc.topSafeInset
		barPadL = max(float32(8), rc.safeLeft+6)
		barPadR = max(float32(10), rc.safeRight+8)
		if w.IsDesktopPlatform() {
			if barL := float32(c.TitleBar().Left); barL > 0 {
				barPadL = max(barPadL, barL+6)
			}
			if barR := float32(c.TitleBar().Right); barR > 0 {
				barPadR = max(barPadR, barR+8)
			}
		}
	}
	topBar := ui.Row(c.Key("rp-topbar-"+blk.ID)).FillWidth().Height(totalHdrH).Shrink(0).
		Padding(barPadTop, barPadR, 0, barPadL).Gap(4).AlignItems(ui.Center)
	if w.IsDesktopPlatform() {
		topBar.DragWindow()
	}
	topBar.Children(func() {
		if (len(rc.rp.Surfaces) > 0 || showBackBtn) && rc.surf.HeaderHairline.A > 0 {
			ui.Box(c.Key("rp-topbar-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
				Background(rc.surf.HeaderHairline).IgnoreInput(true)
		}
		if showBackBtn {
			w.renderPhonePaneBack(c, p, win, backPrimaryID, blk.ID)
		}
		if fullPhone && len(rc.rp.Surfaces) == 0 {
			ui.Text(c, rc.tx.MobileWorkspacePill()).FontSize(16).FontWeight(600).TextColor(p.Text).
				Padding(0, 4).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		} else {
			ui.Row(c.Key("rp-tabbar-left-" + blk.ID)).FillHeight().Grow(1).Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				w.renderRightPanelTabStrip(c, rc)
				w.renderRightPanelAddSurfaceControl(c, rc)
			})
		}
		w.renderRightPanelTopBarRight(c, rc)
	})
}

func (w *Controller) renderRightPanelTabStrip(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp := rc.blk, rc.rp
	contentPaneW := rc.contentPaneW
	touch := rc.flags.touch
	tabH, tabSelH, tabCloseSz := float32(26), float32(24), float32(16)
	if touch {
		tabH, tabSelH, tabCloseSz = 38, 36, 30
	}
	if len(rp.Surfaces) > 0 {
		tabsScroll := ui.ScrollHorizontal(c.Key("rp-tabs-scroll-"+blk.ID)).
			FillHeight().Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).
			TrackScroll(&rp.TabScroll).
			ScrollbarAxes(true, false).
			ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20})
		kit.ApplyHorizontalScrollFadeMask(tabsScroll, &rp.TabScroll)
		tabScrollSvcs := c.Services()
		tabsScroll.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || rp.TabScroll.MaxX <= 0.5 {
				return false
			}
			ax, ay := kit.AbsF(ev.DX), kit.AbsF(ev.DY)
			if ay > ax && ev.DY != 0 {
				next := rp.TabScroll.X + ev.DY
				if next < 0 {
					next = 0
				} else if next > rp.TabScroll.MaxX {
					next = rp.TabScroll.MaxX
				}
				if next != rp.TabScroll.X {
					rp.TabScroll.X = next
					tabScrollSvcs.Invalidate()
					return true
				}
			}
			return false
		})
		tabsScroll.Children(func() {
			canReorder := len(rp.Surfaces) > 1 && !touch
			narrowTouchTabs := touch && ((contentPaneW > 0 && contentPaneW < 450) || w.host.Viewport().IsCompact())
			var dragMoveID, dragTargetID string
			var dragMoveBefore bool
			for i, s := range rp.Surfaces {
				surfItem := s
				idx := i
				isActive := surfItem.ID == rp.ActiveSurfaceID
				showTabClose := !narrowTouchTabs || isActive || len(rp.Surfaces) <= 1
				tabTitle := w.resolveRightPanelTabTitle(rc, surfItem)
				padRight := float32(6)
				if !showTabClose {
					padRight = 10
				}
				tabRow := ui.Row(c.Key("rp-tab-"+surfItem.ID)).Height(tabH).Padding(0, padRight, 0, 10).Radius(8).Gap(5).
					AlignItems(ui.Center).Shrink(0)
				if rp.RevealSurfaceID == surfItem.ID {
					tabRow.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollNearest})
					rp.RevealSurfaceID = ""
				}
				if isActive {
					tabRow.Background(surf.RowSelected)
				} else if tabRow.Hovered() {
					tabRow.Background(p.Hover)
				}
				tabRow.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Button != 2 {
						return false
					}
					switch ev.Kind {
					case ui.InputPointerDown:
						return true
					case ui.InputPointerUp:
						if !ev.Canceled {
							w.CloseRightPanelSurface(blk.ID, rp, surfItem.ID)
						}
						return true
					}
					return false
				})
				if canReorder {
					drag, dropped := ui.Drop[rightPanelTabDrag](tabRow)
					if !dropped {
						drag, _ = ui.DragOver[rightPanelTabDrag](tabRow)
					}
					if drag.rpID == blk.ID && drag.surfID != "" && drag.surfID != surfItem.ID {
						from := slices.IndexFunc(rp.Surfaces, func(x *RightPanelSurface) bool { return x.ID == drag.surfID })
						if from >= 0 {
							before := from > idx
							if dropped {
								dragMoveID, dragTargetID, dragMoveBefore = drag.surfID, surfItem.ID, before
							} else {
								tabRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
									x := r.X
									if !before {
										x += r.W - 2
									}
									pt.Fill(ui.Rect{X: x, Y: r.Y + 4, W: 2, H: max(0, r.H-8)}, p.Accent, 1)
								})
							}
						}
					}
				}
				tabIcon := RightPanelSurfaceIcon(surfItem.Kind, surfItem.FilePath)
				if surfItem.Kind == RPKindBrowser && surfItem.Page != nil {
					if extIcon, ok := w.host.ExtSurfaceIcon(surfItem.Page); ok {
						tabIcon = extIcon
					}
				}
				tabFg := tones.Secondary
				if isActive {
					tabFg = p.Text
				}
				disableTabMotion := kit.MotionDisabled(w.host.Motion(), c)
				tabRow.Children(func() {
					selBtn := ui.ButtonBase(c.Key("rp-tab-sel-" + surfItem.ID)).Height(tabSelH).Gap(5).
						AlignItems(ui.Center).Label(tabTitle).AccessSelected(isActive)
					if canReorder {
						selBtn.Drag(rightPanelTabDrag{rpID: blk.ID, surfID: surfItem.ID})
						if selBtn.Dragging() {
							tabRow.Opacity(0.42)
						}
					}
					if selBtn.Pressed() && !isActive {
						tabRow.Background(p.Pressed)
					}
					kit.ApplyTouchPressScale(c, tabRow, 0.96, disableTabMotion)
					selBtn.Children(func() {
						tabIcon.StandardView(c, tabFg).Shrink(0)
						tabMaxW := float32(140)
						if narrowTouchTabs {
							if isActive {
								tabMaxW = 156
							} else {
								tabMaxW = 104
							}
						}
						ui.Text(c, tabTitle).FontSize(12.5).FontWeight(func() int {
							if isActive {
								return 600
							}
							return 500
						}()).TextColor(tabFg).SingleLine().MaxWidth(tabMaxW).Ellipsis("…")
					})
					selBtn.OnClick(func() {
						w.TouchHapticSelection(c)
						w.ActivateRightPanelSurface(blk.ID, rp, surfItem.ID)
					})

					if showTabClose {
						closeBtn := ui.ButtonBase(c.Key("rp-tab-close-"+surfItem.ID)).Size(tabCloseSz, tabCloseSz).Radius(6).Center().Shrink(0).
							Label(tx.RpTabClose() + " " + tabTitle).Tooltip(tx.RpTabClose())
						if closeBtn.Pressed() {
							closeBtn.Background(p.Pressed)
						} else if kit.TouchHover(c, closeBtn) {
							closeBtn.Background(p.Hover)
						}
						kit.ApplyTouchPressScale(c, closeBtn, 0.90, disableTabMotion)
						showCloseGlyph := isActive || kit.TouchHover(c, tabRow) || kit.TouchHover(c, closeBtn) || touch
						closeTone := tones.Tertiary
						if !showCloseGlyph {
							closeTone = closeTone.Alpha(0.35)
						}
						closeBtn.Children(func() {
							kit.CloseIcon.StandardView(c, closeTone)
						})
						closeBtn.OnClick(func() {
							w.TouchHapticLight(c)
							w.CloseRightPanelSurface(blk.ID, rp, surfItem.ID)
						})
					}
				})
				w.attachRightPanelTabContextMenu(c, tabRow, rc, surfItem, tabTitle, idx)
			}
			if dragMoveID != "" {
				w.MoveRightPanelSurface(blk.ID, rp, dragMoveID, dragTargetID, dragMoveBefore)
			}
		})
	}

}

func (w *Controller) resolveRightPanelTabTitle(rc *rightPanelRenderCtx, surfItem *RightPanelSurface) string {
	tx, wl, blk := rc.tx, rc.wl, rc.blk
	tabTitle := surfItem.Title
	if surfItem.Kind == RPKindSideChat && surfItem.SubBlockID != "" {
		if subBlk := wl.Blocks[surfItem.SubBlockID]; subBlk != nil && subBlk.SessionID != "" {
			if sess, ok := w.host.FindSession(subBlk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
				tabTitle = strings.TrimSpace(sess.Title)
			}
		}
	} else if surfItem.Kind == RPKindWire {
		tabTitle = tx.RpSurfaceWireInspector()
	} else if surfItem.Kind == RPKindRemoteDesktop {
		if lbl, ok := w.host.RDEmbeddedTitle(blk.ID, surfItem.ID); ok {
			tabTitle = lbl
		} else if strings.TrimSpace(tabTitle) == "" {
			tabTitle = tx.RpSurfaceRemoteDesktop()
		}
	} else if surfItem.Kind == RPKindBrowser && surfItem.Page != nil {
		if resolved := w.host.ExtResolvedTabTitle(surfItem.Page, tabTitle); resolved != "" {
			tabTitle = resolved
		} else if pgTitle := w.host.ExtPageTitle(surfItem.Page); strings.TrimSpace(pgTitle) != "" && strings.TrimSpace(tabTitle) == "" {
			tabTitle = strings.TrimSpace(pgTitle)
		}
	}
	return tabTitle
}

func (w *Controller) attachRightPanelTabContextMenu(
	c *ui.Context, tabRow ui.Element, rc *rightPanelRenderCtx,
	surfItem *RightPanelSurface, tabTitle string, idx int,
) {
	p, tx, win, blk, rp := rc.p, rc.tx, rc.win, rc.blk, rc.rp
	var tabItems []kit.ActionSheetItem
	if surfItem.Kind == RPKindRemoteDesktop && w.IsDesktopPlatform() {
		if w.host.RDIsEmbeddedAt(blk.ID, surfItem.ID) {
			tabItems = append(tabItems,
				kit.ActionSheetItem{
					Label: tx.RemoteDesktopPopOutWindow(),
					Run:   func() { w.host.RDPopOutToWindow() },
				},
				kit.ActionSheetItem{Separator: true},
			)
		}
	}
	if surfItem.Kind == RPKindFile && surfItem.FilePath != "" {
		filePath := surfItem.FilePath
		copyIc := kit.CopyIcon
		tabItems = append(tabItems,
			kit.ActionSheetItem{
				Label: tx.RpTabCopyPath(),
				Icon:  &copyIc,
				Run: func() {
					c.Services().WriteClipboard(filePath)
					w.host.QueueToast("success", tx.ServerCopied(), "")
				},
			},
			kit.ActionSheetItem{Separator: true},
		)
	}
	surfID := surfItem.ID
	closeIc := kit.CloseIcon
	tabItems = append(tabItems, kit.ActionSheetItem{
		Label: tx.RpTabClose(),
		Icon:  &closeIc,
		Run:   func() { w.CloseRightPanelSurface(blk.ID, rp, surfID) },
	})
	if len(rp.Surfaces) > 1 {
		tabItems = append(tabItems, kit.ActionSheetItem{
			Label: tx.RpTabCloseOthers(),
			Run:   func() { w.closeOtherRightPanelSurfaces(blk.ID, rp, surfID) },
		})
	}
	if idx+1 < len(rp.Surfaces) {
		tabItems = append(tabItems, kit.ActionSheetItem{
			Label: tx.RpTabCloseToRight(),
			Run:   func() { w.closeRightOfRightPanelSurface(blk.ID, rp, surfID) },
		})
	}
	if w.HasClosedRightPanelTabs(win, blk) {
		tabItems = append(tabItems,
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{
				Label: tx.RpTabReopenClosed(),
				Run:   func() { w.ReopenLastClosedRightPanelTab(blk.ID) },
			},
		)
	}
	if len(rp.Surfaces) > 1 {
		tabItems = append(tabItems,
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{
				Label:       tx.RpTabCloseAll(),
				Destructive: true,
				Run:         func() { w.CloseAllRightPanelSurfaces(blk.ID, rp) },
			},
		)
	}
	w.AttachAdaptiveContextMenu(c, p, tabRow, "rp-tab-actions-"+blk.ID+"-"+surfItem.ID, tabTitle, tabItems)
}

func (w *Controller) renderRightPanelAddSurfaceControl(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp, options := rc.blk, rc.rp, rc.options
	headerActionTone := rc.headerActionTone
	touch := rc.flags.touch
	addBtnSize := w.TouchControlSize(c, 24)
	addRadius := float32(6)
	if touch {
		addRadius = 10
	}
	addBtn := ui.ButtonBase(c.Key("rp-add-"+blk.ID)).Size(addBtnSize, addBtnSize).Radius(addRadius).Center().Shrink(0).
		Label(tx.RpAddSurfaceTooltip()).Tooltip(tx.RpAddSurfaceTooltip())
	if rp.AddMenuOpen {
		addBtn.Background(p.AccentContainer)
	} else if addBtn.Pressed() {
		addBtn.Background(p.Pressed)
	} else if addBtn.Hovered() {
		addBtn.Background(p.Hover)
	}
	if touch {
		kit.ApplyTouchPressScale(c, addBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
	}
	addFg := headerActionTone
	if rp.AddMenuOpen {
		addFg = p.Accent
	} else if addBtn.Hovered() {
		addFg = p.Text
	}
	addBtn.Children(func() {
		kit.NewTabIcon.ActionView(c, addFg)
	})
	addBtn.OnClick(func() {
		w.TouchHapticSelection(c)
		nextOpen := !rp.AddMenuOpen
		if nextOpen {
			w.BlurFocusedInputs(c)
		}
		rp.AddMenuOpen = nextOpen
		rp.AddMenuHighlightIdx = -1
		c.Services().Invalidate()
	})
	if rp.AddMenuOpen || kit.IsPhoneWorkspace(c) {
		kit.PhonePopoverOrSheet(c, addBtn, kit.PhonePopoverSheetOpts{Key: "rp-add-pop-" + blk.ID, Open: &rp.AddMenuOpen, Title: tx.RpOpenASurface(),
			SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
			renderMenuRows := func() {
				if sheet {
					ui.Box(c).FillWidth().Padding(2, 4, 8, 4).Children(func() {
						ui.Text(c, tx.RpOpenASurface()).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
					})
				}
				rowH, rowRadius, rowPadX := float32(30), float32(8), float32(10)
				if sheet {
					rowH, rowRadius, rowPadX = 48, 12, 14
				} else if touch {
					rowH = 44
				}
				hasAnyAvailable := false
				for _, opt := range options {
					if opt.available {
						hasAnyAvailable = true
						break
					}
				}
				availRank := 0
				for _, opt := range options {
					if sheet && hasAnyAvailable && !opt.available {
						continue
					}
					item := opt
					myRank := -1
					if item.available {
						myRank = availRank
						availRank++
					}
					isAddHighlighted := item.available && rp.AddMenuHighlightIdx == myRank
					row := ui.ButtonBase(c.Key("rp-add-opt-"+blk.ID+"-"+item.kind)).
						FillWidth().Height(rowH).Padding(0, rowPadX).Radius(rowRadius).Gap(12).AlignItems(ui.Center).
						Label(item.label).Disabled(!item.available)
					if sheet {
						row.Background(p.SurfaceSubtle).Border(0.5, p.Border)
					}
					if !item.available && item.disabledReason != "" {
						row.Tooltip(item.disabledReason)
					} else if !touch {
						tip := item.label
						if item.tooltip != "" {
							tip = item.tooltip
						}
						if item.shortcut != "" {
							row.Tooltip(tip + " (" + item.shortcut + ")")
						} else {
							row.Tooltip(tip)
						}
					}
					if item.available {
						if row.Pressed() {
							row.Background(p.Pressed)
						} else if row.Hovered() || isAddHighlighted {
							row.Background(surf.RowHover)
						}
						if sheet {
							kit.ApplyTouchPressScale(c, row, 0.98, kit.MotionDisabled(w.host.Motion(), c))
						}
					}
					fg := p.Text
					icTone := tones.Secondary
					if !item.available {
						fg = tones.Tertiary.Alpha(0.55)
						icTone = tones.Tertiary.Alpha(0.45)
					}
					row.Children(func() {
						if sheet {
							ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
								Background(p.Accent.Alpha(0.11)).Children(func() {
								item.icon.StandardView(c, p.Accent)
							})
							ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						} else {
							item.icon.StandardView(c, icTone).Shrink(0)
							ui.Text(c, item.label).FontSize(13).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}
						if sheet {
							w.renderRightPanelOptionTrailing(c, rc, item, true)
						} else if !touch && item.shortcut != "" {
							renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
						}
					})
					row.OnClick(func() {
						if !item.available {
							return
						}
						w.TouchHapticSelection(c)
						rp.AddMenuOpen = false
						rp.AddMenuHighlightIdx = -1
						item.run()
					})
				}
			}
			if sheet {
				ui.Scroll(c.Key("rp-add-sheet-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Padding(0, 0, 10, 0).Children(func() {
						renderMenuRows()
						w.renderRightPanelExistingSideChatsSection(c, rc, true)
						w.renderRightPanelReopenClosedButton(c, rc, true)
					})
				})
				return
			}
			panel.Margin(4, 0, 0, 0).Width(232).Padding(5).Gap(2).Radius(11).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24)).Children(renderMenuRows)
		})
	}
}

func (w *Controller) renderRightPanelTopBarRight(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx := rc.p, rc.tx
	wl, win, blk, ownerChat, rp := rc.wl, rc.win, rc.blk, rc.ownerChat, rc.rp
	headerActionTone, contentPaneW := rc.headerActionTone, rc.contentPaneW
	touch := rc.flags.touch
	// Right: [Reload ↻ (Artideck)] [Maximize ↗/↙] [Terminal _] [RightPanel |]
	var activeTopSurf *RightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID {
			activeTopSurf = s
			break
		}
	}
	rightGap := float32(4)
	hdrBtnSize := w.TouchControlSize(c, 24)
	if touch && (w.host.Viewport().SlideOverInspector || (contentPaneW > 0 && contentPaneW < 460)) {
		rightGap = 2
		hdrBtnSize = 38
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	ui.Row(c.Key("rp-topbar-right-" + blk.ID)).Shrink(0).Gap(rightGap).AlignItems(ui.Center).Children(func() {
		renderHdrBtn := func(key string, icon kit.IconRef, label string, active bool, run func()) {
			btn := ui.ButtonBase(c.Key(key)).Size(hdrBtnSize, hdrBtnSize).Radius(8).Center().Shrink(0).
				Label(label).Tooltip(label)
			if active {
				btn.Background(p.AccentContainer)
			} else if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, btn, 0.92, disableMotion)
			fg := headerActionTone
			if active {
				fg = p.Accent
			} else if kit.TouchHover(c, btn) || btn.Pressed() {
				fg = p.Text
			}
			btn.Children(func() {
				icon.ActionView(c, fg)
			})
			btn.OnClick(func() {
				w.TouchHapticSelection(c)
				if run != nil {
					run()
				}
			})
		}

		if activeTopSurf != nil && activeTopSurf.Kind == RPKindBrowser && activeTopSurf.Page != nil && w.host.ExtUsesEmbeddedPageChrome(activeTopSurf.Page) {
			artideckPage := activeTopSurf.Page
			refreshing := w.host.ExtBrowserRefreshing(artideckPage)
			reloadBtn := ui.ButtonBase(c.Key("rp-artideck-reload-"+activeTopSurf.ID)).Size(hdrBtnSize, hdrBtnSize).Radius(8).Center().Shrink(0).
				Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(refreshing)
			fg := headerActionTone
			if refreshing {
				fg = headerActionTone.Alpha(0.42)
			} else if reloadBtn.Pressed() {
				reloadBtn.Background(p.Pressed)
				fg = p.Text
			} else if kit.TouchHover(c, reloadBtn) {
				reloadBtn.Background(p.Hover)
				fg = p.Text
			}
			kit.ApplyTouchPressScale(c, reloadBtn, 0.92, disableMotion)
			reloadBtn.Children(func() {
				kit.RefreshIcon.ActionView(c, fg)
			})
			reloadBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.ExtReloadBrowser(artideckPage)
				c.Services().Invalidate()
			})
		}

		if !w.NavA.PhoneWorkspace && !rc.flags.fullScreenPhonePage {
			isZoomed := win != nil && win.ZoomedBlockID == blk.ID
			maxIcon := kit.RpMaximizeIcon
			maxTip := tx.RpMaximizeTooltip()
			if isZoomed {
				maxIcon = kit.RpMinimizeIcon
				maxTip = tx.RpRestoreTooltip()
			}
			renderHdrBtn("rp-max-"+blk.ID, maxIcon, maxTip, isZoomed, func() {
				wl.ToggleZoom(blk.ID)
				c.Services().Invalidate()
			})

			anchorID := blk.ID
			if ownerChat != nil {
				anchorID = ownerChat.ID
			}
			termOpen := w.FindOwnedTerminalBlock(win, ownerChat) != nil
			renderHdrBtn("rp-term-"+blk.ID, kit.WSTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), termOpen, func() {
				w.ToggleWorkspaceTerminalSplit(anchorID)
			})
		}

		if !rc.flags.fullScreenPhonePage {
			renderHdrBtn("rp-close-panel-"+blk.ID, kit.WSChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), true, func() {
				w.ToggleWorkspaceRightPanel(blk.ID)
			})
		}
	})
}

func (w *Controller) renderRightPanelEmptyLauncher(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp, options := rc.blk, rc.rp, rc.options
	hdrHeight := rc.hdrHeight
	touch := rc.flags.touch
	launchRowH := float32(32)
	launchGap := float32(2)
	if touch {
		launchRowH = 48
		launchGap = 7
	}
	launcherBotPad := max(float32(20), hdrHeight*0.5)
	disableLauncherMotion := kit.MotionDisabled(w.host.Motion(), c)
	phone := kit.IsPhoneWorkspace(c)
	hasAnyAvailable := false
	for _, opt := range options {
		if opt.available {
			hasAnyAvailable = true
			break
		}
	}
	ui.Scroll(c.Key("rp-empty-launcher-" + blk.ID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(20, 20, launcherBotPad, 20).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(348).Gap(launchGap).Children(func() {
				if rc.flags.fullScreenPhonePage {
					ui.Text(c, tx.RpOpenASurface()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).
						Padding(0, 6, 4, 6).SingleLine()
				} else {
					ui.Box(c).FillWidth().Padding(0, 0, 10, 0).Center().Children(func() {
						ui.Text(c, tx.RpOpenASurface()).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
					})
				}

				availRank := 0
				for _, opt := range options {
					if phone && hasAnyAvailable && !opt.available {
						continue
					}
					item := opt
					myRank := -1
					if item.available {
						myRank = availRank
						availRank++
					}
					isHighlighted := item.available && rp.HighlightIdx == myRank
					ui.Row(c.Key("rp-launch-wrap-" + blk.ID + "-" + item.kind)).FillWidth().AlignItems(ui.Center).Children(func() {
						btn := ui.ButtonBase(c.Key("rp-launch-"+blk.ID+"-"+item.kind)).
							Grow(1).MinWidth(0).Height(launchRowH).Padding(0, 14).Radius(12).Gap(12).AlignItems(ui.Center).
							Label(item.label).Disabled(!item.available)
						if touch && item.available {
							btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
						}
						if !item.available && item.disabledReason != "" {
							btn.Tooltip(item.disabledReason)
						} else if item.tooltip != "" {
							btn.Tooltip(item.tooltip)
						}
						if item.available {
							if btn.Pressed() {
								btn.Background(p.Pressed)
							} else if kit.TouchHover(c, btn) || isHighlighted {
								btn.Background(surf.RowHover)
							}
							kit.ApplyTouchPressScale(c, btn, 0.97, disableLauncherMotion)
						}
						fg := p.Text
						icTone := tones.Secondary
						if !item.available {
							fg = tones.Tertiary.Alpha(0.52)
							icTone = tones.Tertiary.Alpha(0.45)
						}
						btn.Children(func() {
							if touch && item.available {
								ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
									Background(p.Accent.Alpha(0.11)).Children(func() {
									item.icon.StandardView(c, p.Accent)
								})
								ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							} else {
								item.icon.StandardView(c, icTone).Shrink(0)
								ui.Text(c, item.label).FontSize(13.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
							if touch || rc.flags.fullScreenPhonePage {
								w.renderRightPanelOptionTrailing(c, rc, item, false)
							} else if item.shortcut != "" {
								renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
							}
						})
						btn.OnClick(func() {
							if item.available {
								w.TouchHapticSelection(c)
								item.run()
							}
						})
					})
				}
				w.renderRightPanelExistingSideChatsSection(c, rc, false)
				w.renderRightPanelReopenClosedButton(c, rc, false)
			})
		})
	})
}

func (w *Controller) renderRightPanelActiveSurface(c *ui.Context, rc *rightPanelRenderCtx) {
	t, p, m, tx, tones, surf := rc.t, rc.p, rc.m, rc.tx, rc.tones, rc.surf
	wl, blk, ownerChat, rp := rc.wl, rc.blk, rc.ownerChat, rc.rp
	sid := rc.sid
	contentPaneW := rc.contentPaneW
	fadeContent := rc.flags.fadeContent
	// Render active surface body
	var activeSurf *RightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID {
			activeSurf = s
			break
		}
	}
	if activeSurf == nil {
		return
	}
	// Only the visible Device tab streams video; pause hidden tabs without closing sessions.
	w.host.SimDevPauseOtherViews(rp.Surfaces, activeSurf.ID)
	bodyHost := ui.Column(c.Key("rp-body-" + activeSurf.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0)
	bodyHost.Children(func() {
		switch activeSurf.Kind {
		case RPKindBrowser:
			var devPorts []int
			if ownerChat != nil {
				devPorts = w.host.CachedLocalDevServerPorts(ownerChat.ID)
			}
			activeSurf.Page = w.host.ExtRenderBrowserSurface(c, activeSurf.Page, ExtBrowserRenderOpts{
				Theme: t, Pal: p, Tones: tones, Surf: surf, Tx: tx,
				SurfID: activeSurf.ID, DevPorts: devPorts, MonoFont: w.host.MonoFontFamily(),
				OnSync: func() { w.host.ExtSyncSurfaceTitle(activeSurf) },
			})
		case RPKindTerminal:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.host.TerminalRenderBlock(c, t, p, m, subBlk, fadeContent)
			}
		case RPKindFiles:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.renderRightPanelFilesSurface(c, rc, subBlk)
			}
		case RPKindFile:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.host.RenderFilePreviewBlock(c, t, p, m, subBlk.ID, fadeContent, contentPaneW)
			}
		case RPKindDiff:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.host.GitPanelRenderBlock(c, t, p, m, subBlk.ID, fadeContent, contentPaneW)
			}
		case RPKindPR:
			w.renderRightPanelSinglePRSurface(c, rc, activeSurf)
		case RPKindPRs:
			w.renderRightPanelLinkedPRsSurface(c, rc)
		case RPKindDevice:
			anchorID := blk.ID
			threadID := ""
			if ownerChat != nil {
				anchorID = ownerChat.ID
				threadID = strings.TrimSpace(ownerChat.SessionID)
			}
			w.host.SimDevRenderPanelSurface(c, SimDevPanelSurfaceOpts{
				Theme: t, Pal: p, Tones: tones, Surf: surf, Tx: tx,
				RPID: blk.ID, SurfID: activeSurf.ID, Title: &activeSurf.Title,
				DevView: &activeSurf.DevView, DevMenus: &activeSurf.DevMenus,
				ThreadID: threadID, AnchorID: anchorID, ServerID: sid,
			})
		case RPKindRemoteDesktop:
			w.renderRightPanelRemoteDesktopSurface(c, rc, activeSurf)
		case RPKindSideChat:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.renderRightPanelSideChatSurface(c, rc, subBlk)
			}
		case RPKindWire:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				if ownerChat != nil && ownerChat.SessionID != "" && subBlk.OwnerSessionID != ownerChat.SessionID {
					subBlk.SessionID = ownerChat.SessionID
					subBlk.OwnerSessionID = ownerChat.SessionID
				}
				w.host.WireRenderBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
			}
		}
		if activeSurf.Kind != RPKindSideChat {
			w.host.RenderPanelSelectionOverlay(c, bodyHost, PanelSelectionOverlayOpts{
				Theme: t, Pal: p, Tones: tones, Tx: tx, Blk: blk, OwnerChat: ownerChat, SurfaceKey: activeSurf.ID,
			})
		}
	})
}
