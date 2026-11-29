package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/explorer"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	"kong/internal/ui/simdevices"
	"kong/locales"
	"slices"
	"strings"
)

type rightPanelRenderFlags struct {
	fadeContent          bool
	reserveTitleBarRight bool
	touch                bool
	showBackBtn          bool
}

type rightPanelRenderCtx struct {
	t                *ui.Theme
	p                kit.Palette
	m                kit.UIMetrics
	tx               locales.Messages
	tones            agentTones
	surf             kit.AgentSurfaceSpec
	wl               *workspaceLayout
	win              *WorkspaceWindow
	blk              *UIBlock
	ownerChat        *UIBlock
	rp               *rightPanelPane
	options          []rpLauncherOption
	sid              string
	root             string
	backPrimaryID    string
	headerActionTone ui.Color
	hdrHeight        float32
	contentPaneW     float32
	flags            rightPanelRenderFlags
}

func (a *app) bindRightPanelWindowShortcuts(c *ui.Context, rc *rightPanelRenderCtx) {
	win, blk, ownerChat, rp, options := rc.win, rc.blk, rc.ownerChat, rc.rp, rc.options
	// Single-key shortcuts (B/T/F/D/P/L/M/R/S/W) and ArrowUp/ArrowDown/Enter for "+" add-surface popover or empty launcher.
	typingActive := a.agent.paletteNav.paletteOpen
	rpOverlaysBlocked := a.agent.paletteNav.paletteOpen || a.subsystems.screensaver.open || a.subsystems.onboarding.open || a.usage.Open || a.settings.Window.InWindowOpen || a.agent.sidebarSearch.projectFilterOpen
	if ownerChat != nil {
		if chatPV := a.agent.panes[ownerChat.ID]; chatPV != nil {
			if chatPV.compFocus.composerFocused || chatPV.tdLayout.tdCommitDialogOpen || chatPV.tdMenusB.tdScriptModalOpen || chatPV.anyTDMenuOpen() {
				typingActive = true
			}
			if chatPV.pickerUI.modelPickerOpen || chatPV.wsGitA.workspacePopoverOpen || chatPV.tdLayout.tdCommitDialogOpen || chatPV.tdMenusB.tdScriptModalOpen || chatPV.anyTDMenuOpen() {
				rpOverlaysBlocked = true
			}
		}
	}
	if activeSC := a.activeRightPanelSideChatBlock(blk); activeSC != nil {
		if scPV := a.agent.panes[activeSC.ID]; scPV != nil && (scPV.pickerUI.modelPickerOpen || scPV.wsGitA.workspacePopoverOpen || scPV.triggerUI.composerTriggerKind != "") {
			rpOverlaysBlocked = true
		}
	}
	if rp.addMenuOpen && !a.agent.paletteNav.paletteOpen {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			rp.addMenuOpen = false
			rp.addMenuHighlightIdx = -1
			c.Invalidate()
		})
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.addMenuHighlightIdx = (rp.addMenuHighlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.addMenuHighlightIdx <= 0 {
					rp.addMenuHighlightIdx = len(availIndices) - 1
				} else {
					rp.addMenuHighlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.addMenuHighlightIdx >= 0 && rp.addMenuHighlightIdx < len(availIndices) {
				rp.addMenuOpen = false
				chosen := options[availIndices[rp.addMenuHighlightIdx]]
				rp.addMenuHighlightIdx = -1
				chosen.run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					rp.addMenuOpen = false
					rp.addMenuHighlightIdx = -1
					item.run()
				})
			}
		}
	} else if rp.activeSurfaceID == "" && win != nil && win.FocusedBlockID == blk.ID && !typingActive {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.highlightIdx = (rp.highlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.highlightIdx <= 0 {
					rp.highlightIdx = len(availIndices) - 1
				} else {
					rp.highlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.highlightIdx >= 0 && rp.highlightIdx < len(availIndices) {
				options[availIndices[rp.highlightIdx]].run()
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
	} else if win != nil && win.FocusedBlockID == blk.ID && len(rp.surfaces) >= 2 && !rpOverlaysBlocked {
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() {
			a.cycleRightPanelSurface(blk.ID, -1)
		})
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() {
			a.cycleRightPanelSurface(blk.ID, 1)
		})
		for idx := 0; idx < 9; idx++ {
			targetIdx := idx
			c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(targetIdx), func() {
				a.selectRightPanelSurfaceAt(blk.ID, targetIdx)
			})
		}
	}

}

func (a *app) renderRightPanelTopBar(c *ui.Context, rc *rightPanelRenderCtx) {
	p, win, blk := rc.p, rc.win, rc.blk
	hdrHeight, backPrimaryID := rc.hdrHeight, rc.backPrimaryID
	reserveTitleBarRight, showBackBtn := rc.flags.reserveTitleBarRight, rc.flags.showBackBtn

	barPadL := float32(8)
	if showBackBtn {
		barPadL = 4
	}
	barPadR := float32(7)
	if reserveTitleBarRight && a.isDesktopPlatform() {
		if barR := float32(c.TitleBar().Right); barR > 0 {
			barPadR = max(barPadR, barR+8)
		}
	}
	topBar := ui.Row(c.Key("rp-topbar-"+blk.ID)).FillWidth().Height(hdrHeight).Shrink(0).
		Padding(0, barPadR, 0, barPadL).Gap(4).AlignItems(ui.Center)
	if a.isDesktopPlatform() {
		topBar.DragWindow()
	}
	topBar.Children(func() {
		if showBackBtn {
			a.renderPhonePaneBack(c, p, win, backPrimaryID, blk.ID)
		}
		ui.Row(c.Key("rp-tabbar-left-" + blk.ID)).FillHeight().Grow(1).Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			a.renderRightPanelTabStrip(c, rc)
			a.renderRightPanelAddSurfaceControl(c, rc)
		})
		a.renderRightPanelTopBarRight(c, rc)
	})
}

func (a *app) renderRightPanelTabStrip(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp := rc.blk, rc.rp
	contentPaneW := rc.contentPaneW
	touch := rc.flags.touch
	tabH, tabSelH, tabCloseSz := float32(26), float32(24), float32(16)
	if touch {
		tabH, tabSelH, tabCloseSz = 38, 36, 30
	}
	if len(rp.surfaces) > 0 {
		tabsScroll := ui.ScrollHorizontal(c.Key("rp-tabs-scroll-"+blk.ID)).
			FillHeight().Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).
			TrackScroll(&rp.tabScroll).
			ScrollbarAxes(true, false).
			ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20})
		kit.ApplyHorizontalScrollFadeMask(tabsScroll, &rp.tabScroll)
		tabScrollSvcs := c.Services()
		tabsScroll.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || rp.tabScroll.MaxX <= 0.5 {
				return false
			}
			ax, ay := kit.AbsF(ev.DX), kit.AbsF(ev.DY)
			if ay > ax && ev.DY != 0 {
				next := rp.tabScroll.X + ev.DY
				if next < 0 {
					next = 0
				} else if next > rp.tabScroll.MaxX {
					next = rp.tabScroll.MaxX
				}
				if next != rp.tabScroll.X {
					rp.tabScroll.X = next
					tabScrollSvcs.Invalidate()
					return true
				}
			}
			return false
		})
		tabsScroll.Children(func() {
			canReorder := len(rp.surfaces) > 1 && !touch
			narrowTouchTabs := touch && ((contentPaneW > 0 && contentPaneW < 450) || a.viewport.IsCompact())
			var dragMoveID, dragTargetID string
			var dragMoveBefore bool
			for i, s := range rp.surfaces {
				surfItem := s
				idx := i
				isActive := surfItem.ID == rp.activeSurfaceID
				showTabClose := !narrowTouchTabs || isActive || len(rp.surfaces) <= 1
				tabTitle := a.resolveRightPanelTabTitle(rc, surfItem)
				padRight := float32(6)
				if !showTabClose {
					padRight = 10
				}
				tabRow := ui.Row(c.Key("rp-tab-"+surfItem.ID)).Height(tabH).Padding(0, padRight, 0, 10).Radius(8).Gap(5).
					AlignItems(ui.Center).Shrink(0)
				if rp.revealSurfaceID == surfItem.ID {
					tabRow.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollNearest})
					rp.revealSurfaceID = ""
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
							a.closeRightPanelSurface(blk.ID, rp, surfItem.ID)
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
						from := slices.IndexFunc(rp.surfaces, func(x *rightPanelSurface) bool { return x.ID == drag.surfID })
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
				tabIcon := rightPanelSurfaceIcon(surfItem.Kind, surfItem.FilePath)
				tabFg := tones.Secondary
				if isActive {
					tabFg = p.Text
				}
				disableTabMotion := a.agentMotionDisabled(c)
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
						a.touchHapticSelection(c)
						a.activateRightPanelSurface(blk.ID, rp, surfItem.ID)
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
							a.touchHapticLight(c)
							a.closeRightPanelSurface(blk.ID, rp, surfItem.ID)
						})
					}
				})
				a.attachRightPanelTabContextMenu(c, tabRow, rc, surfItem, tabTitle, idx)
			}
			if dragMoveID != "" {
				a.moveRightPanelSurface(blk.ID, rp, dragMoveID, dragTargetID, dragMoveBefore)
			}
		})
	}

}

func (a *app) resolveRightPanelTabTitle(rc *rightPanelRenderCtx, surfItem *rightPanelSurface) string {
	tx, wl, blk := rc.tx, rc.wl, rc.blk
	tabTitle := surfItem.Title
	if surfItem.Kind == rpKindSideChat && surfItem.SubBlockID != "" {
		if subBlk := wl.Blocks[surfItem.SubBlockID]; subBlk != nil && subBlk.SessionID != "" {
			if sess, ok := a.agentFindSession(subBlk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
				tabTitle = strings.TrimSpace(sess.Title)
			}
		}
	} else if surfItem.Kind == rpKindWire {
		tabTitle = tx.RpSurfaceWireInspector()
	} else if surfItem.Kind == rpKindRemoteDesktop {
		if lbl, ok := a.remoteDesktop().EmbeddedTitle(blk.ID, surfItem.ID); ok {
			tabTitle = lbl
		} else if strings.TrimSpace(tabTitle) == "" {
			tabTitle = tx.RpSurfaceRemoteDesktop()
		}
	} else if surfItem.Kind == rpKindBrowser && surfItem.Page != nil {
		if surfItem.Page.ExtensionPreview != nil {
			if resolved := a.subsystems.extUI.ResolvedInlineArtideckTitle(surfItem.Page.ExtensionPreview); resolved != "" &&
				(extensionsui.IsPlaceholderArtifactTitle(surfItem.Page.ExtensionPreview.Card) || strings.TrimSpace(tabTitle) == "" || strings.TrimSpace(tabTitle) == strings.TrimSpace(surfItem.Page.ExtensionPreview.Card.Title)) {
				tabTitle = resolved
			}
		} else if strings.TrimSpace(surfItem.Page.Title) != "" && strings.TrimSpace(tabTitle) == "" {
			tabTitle = strings.TrimSpace(surfItem.Page.Title)
		}
	}
	return tabTitle
}

func (a *app) attachRightPanelTabContextMenu(
	c *ui.Context, tabRow ui.Element, rc *rightPanelRenderCtx,
	surfItem *rightPanelSurface, tabTitle string, idx int,
) {
	p, tx, win, blk, rp := rc.p, rc.tx, rc.win, rc.blk, rc.rp
	var tabItems []phoneActionSheetItem
	if surfItem.Kind == rpKindRemoteDesktop {
		if a.remoteDesktop().IsEmbeddedAt(blk.ID, surfItem.ID) {
			tabItems = append(tabItems,
				phoneActionSheetItem{
					label: tx.RemoteDesktopPopOutWindow(),
					run:   func() { a.remoteDesktop().PopOutToWindow() },
				},
				phoneActionSheetItem{separator: true},
			)
		}
	}
	if surfItem.Kind == rpKindFile && surfItem.FilePath != "" {
		filePath := surfItem.FilePath
		copyIc := kit.CopyIcon
		tabItems = append(tabItems,
			phoneActionSheetItem{
				label: tx.RpTabCopyPath(),
				icon:  &copyIc,
				run:   func() { c.Services().WriteClipboard(filePath) },
			},
			phoneActionSheetItem{separator: true},
		)
	}
	surfID := surfItem.ID
	closeIc := kit.CloseIcon
	tabItems = append(tabItems, phoneActionSheetItem{
		label: tx.RpTabClose(),
		icon:  &closeIc,
		run:   func() { a.closeRightPanelSurface(blk.ID, rp, surfID) },
	})
	if len(rp.surfaces) > 1 {
		tabItems = append(tabItems, phoneActionSheetItem{
			label: tx.RpTabCloseOthers(),
			run:   func() { a.closeOtherRightPanelSurfaces(blk.ID, rp, surfID) },
		})
	}
	if idx+1 < len(rp.surfaces) {
		tabItems = append(tabItems, phoneActionSheetItem{
			label: tx.RpTabCloseToRight(),
			run:   func() { a.closeRightOfRightPanelSurface(blk.ID, rp, surfID) },
		})
	}
	if a.hasClosedRightPanelTabs(win, blk) {
		tabItems = append(tabItems,
			phoneActionSheetItem{separator: true},
			phoneActionSheetItem{
				label: tx.RpTabReopenClosed(),
				run:   func() { a.reopenLastClosedRightPanelTab(blk.ID) },
			},
		)
	}
	if len(rp.surfaces) > 1 {
		tabItems = append(tabItems,
			phoneActionSheetItem{separator: true},
			phoneActionSheetItem{
				label:       tx.RpTabCloseAll(),
				destructive: true,
				run:         func() { a.closeAllRightPanelSurfaces(blk.ID, rp) },
			},
		)
	}
	a.attachAdaptiveContextMenu(c, p, tabRow, "rp-tab-actions-"+blk.ID+"-"+surfItem.ID, tabTitle, tabItems)
}

func (a *app) renderRightPanelAddSurfaceControl(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp, options := rc.blk, rc.rp, rc.options
	headerActionTone := rc.headerActionTone
	touch := rc.flags.touch
	addBtnSize := a.touchControlSize(c, 24)
	addBtn := ui.ButtonBase(c.Key("rp-add-"+blk.ID)).Size(addBtnSize, addBtnSize).Radius(6).Center().Shrink(0).
		Label(tx.RpAddSurfaceTooltip()).Tooltip(tx.RpAddSurfaceTooltip())
	if rp.addMenuOpen {
		addBtn.Background(p.AccentContainer)
	} else if addBtn.Pressed() {
		addBtn.Background(p.Pressed)
	} else if addBtn.Hovered() {
		addBtn.Background(p.Hover)
	}
	addFg := headerActionTone
	if rp.addMenuOpen {
		addFg = p.Accent
	} else if addBtn.Hovered() {
		addFg = p.Text
	}
	addBtn.Children(func() {
		kit.NewTabIcon.ActionView(c, addFg)
	})
	addBtn.OnClick(func() {
		rp.addMenuOpen = !rp.addMenuOpen
		rp.addMenuHighlightIdx = -1
		c.Services().Invalidate()
	})
	if rp.addMenuOpen || kit.IsPhoneWorkspace(c) {
		kit.PhonePopoverOrSheet(c, addBtn, kit.PhonePopoverSheetOpts{Key: "rp-add-pop-" + blk.ID, Open: &rp.addMenuOpen, Title: tx.RpOpenASurface(),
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
					isAddHighlighted := item.available && rp.addMenuHighlightIdx == myRank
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
						row.Tooltip(tip + " (" + item.shortcut + ")")
					}
					if item.available {
						if row.Pressed() {
							row.Background(p.Pressed)
						} else if row.Hovered() || isAddHighlighted {
							row.Background(surf.RowHover)
						}
						if sheet {
							kit.ApplyTouchPressScale(c, row, 0.98, a.agentMotionDisabled(c))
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
						if !touch && !sheet {
							renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
						}
					})
					row.OnClick(func() {
						if !item.available {
							return
						}
						a.touchHapticSelection(c)
						rp.addMenuOpen = false
						rp.addMenuHighlightIdx = -1
						item.run()
					})
				}
			}
			if sheet {
				ui.Scroll(c.Key("rp-add-sheet-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Padding(0, 0, 10, 0).Children(renderMenuRows)
				})
				return
			}
			panel.Margin(4, 0, 0, 0).Width(232).Padding(5).Gap(2).Radius(11).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24)).Children(renderMenuRows)
		})
	}
}

func (a *app) renderRightPanelTopBarRight(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx := rc.p, rc.tx
	wl, win, blk, ownerChat, rp := rc.wl, rc.win, rc.blk, rc.ownerChat, rc.rp
	headerActionTone, contentPaneW := rc.headerActionTone, rc.contentPaneW
	touch := rc.flags.touch
	// Right: [Reload ↻ (Artideck)] [Maximize ↗/↙] [Terminal _] [RightPanel |]
	var activeTopSurf *rightPanelSurface
	for _, s := range rp.surfaces {
		if s.ID == rp.activeSurfaceID {
			activeTopSurf = s
			break
		}
	}
	rightGap := float32(4)
	hdrBtnSize := a.touchControlSize(c, 24)
	if touch && (a.viewport.SlideOverInspector || (contentPaneW > 0 && contentPaneW < 460)) {
		rightGap = 2
		hdrBtnSize = 38
	}
	disableMotion := a.agentMotionDisabled(c)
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
				a.touchHapticSelection(c)
				if run != nil {
					run()
				}
			})
		}

		if activeTopSurf != nil && activeTopSurf.Kind == rpKindBrowser && activeTopSurf.Page != nil && activeTopSurf.Page.InlineArtideck != nil {
			artideckPage := activeTopSurf.Page
			reloadBtn := ui.ButtonBase(c.Key("rp-artideck-reload-"+activeTopSurf.ID)).Size(hdrBtnSize, hdrBtnSize).Radius(8).Center().Shrink(0).
				Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(artideckPage.BrowserRefreshing)
			fg := headerActionTone
			if artideckPage.BrowserRefreshing {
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
				a.touchHapticSelection(c)
				a.reloadRightPanelBrowser(artideckPage)
				c.Services().Invalidate()
			})
		}

		if !a.compactNavA.phoneWorkspace {
			isZoomed := win != nil && win.ZoomedBlockID == blk.ID
			maxIcon := kit.RpMaximizeIcon
			maxTip := tx.RpMaximizeTooltip()
			if isZoomed {
				maxIcon = kit.RpMinimizeIcon
				maxTip = tx.RpRestoreTooltip()
			}
			renderHdrBtn("rp-max-"+blk.ID, maxIcon, maxTip, isZoomed, func() {
				wl.toggleZoom(blk.ID)
				c.Services().Invalidate()
			})

			anchorID := blk.ID
			if ownerChat != nil {
				anchorID = ownerChat.ID
			}
			termOpen := a.findOwnedTerminalBlock(win, ownerChat) != nil
			renderHdrBtn("rp-term-"+blk.ID, kit.WSTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), termOpen, func() {
				a.toggleWorkspaceTerminalSplit(anchorID)
			})
		}

		renderHdrBtn("rp-close-panel-"+blk.ID, kit.WSChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), true, func() {
			a.toggleWorkspaceRightPanel(blk.ID)
		})
	})
}

func (a *app) renderRightPanelEmptyLauncher(c *ui.Context, rc *rightPanelRenderCtx) {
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
	disableLauncherMotion := a.agentMotionDisabled(c)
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
				ui.Box(c).FillWidth().Padding(0, 0, 10, 0).Center().Children(func() {
					ui.Text(c, tx.RpOpenASurface()).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
				})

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
					isHighlighted := item.available && rp.highlightIdx == myRank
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
							if !touch {
								renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
							}
						})
						btn.OnClick(func() {
							if item.available {
								a.touchHapticSelection(c)
								item.run()
							}
						})
					})
				}
			})
		})
	})
}

func (a *app) renderRightPanelActiveSurface(c *ui.Context, rc *rightPanelRenderCtx) {
	t, p, m, tx, tones, surf := rc.t, rc.p, rc.m, rc.tx, rc.tones, rc.surf
	wl, blk, ownerChat, rp := rc.wl, rc.blk, rc.ownerChat, rc.rp
	sid := rc.sid
	contentPaneW := rc.contentPaneW
	fadeContent := rc.flags.fadeContent
	// Render active surface body
	var activeSurf *rightPanelSurface
	for _, s := range rp.surfaces {
		if s.ID == rp.activeSurfaceID {
			activeSurf = s
			break
		}
	}
	if activeSurf == nil {
		return
	}
	// Only the visible Device tab streams video; pause hidden tabs without closing sessions.
	for _, s := range rp.surfaces {
		if s.Kind != rpKindDevice || s.devView.DeviceView == nil || s.devView.DeviceView.IsDestroyed() {
			continue
		}
		wantPaused := s.ID != activeSurf.ID
		if s.devView.DeviceViewPaused != wantPaused {
			s.devView.DeviceViewPaused = wantPaused
			if wantPaused {
				a.subsystems.simDevices.EvalWebView(s.devView.DeviceView, "window.__kongDevice && window.__kongDevice.pause()")
			} else {
				a.subsystems.simDevices.EvalWebView(s.devView.DeviceView, "window.__kongDevice && window.__kongDevice.resume()")
			}
		}
	}
	bodyHost := ui.Column(c.Key("rp-body-" + activeSurf.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0)
	bodyHost.Children(func() {
		switch activeSurf.Kind {
		case rpKindBrowser:
			a.renderRightPanelBrowserSurface(c, rc, activeSurf)
		case rpKindTerminal:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				a.term.RenderBlock(c, t, p, m, a.terminalBlockMeta(subBlk), fadeContent)
			}
		case rpKindFiles:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				a.renderRightPanelFilesSurface(c, rc, subBlk)
			}
		case rpKindFile:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				a.explorer().RenderFilePreviewBlock(c, explorer.RenderPreviewOpts{Theme: t, Palette: p, Metrics: m, BlockID: subBlk.ID, FadeContent: fadeContent, PaneW: contentPaneW})
			}
		case rpKindDiff:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				a.gitPanel().RenderBlock(c, t, p, m, subBlk.ID, fadeContent, contentPaneW)
			}
		case rpKindPR:
			a.renderRightPanelSinglePRSurface(c, rc, activeSurf)
		case rpKindPRs:
			a.renderRightPanelLinkedPRsSurface(c, rc)
		case rpKindDevice:
			anchorID := blk.ID
			threadID := ""
			if ownerChat != nil {
				anchorID = ownerChat.ID
				threadID = strings.TrimSpace(ownerChat.SessionID)
			}
			a.subsystems.simDevices.RenderPanelSurface(c, simdevices.PanelSurfaceCtx{
				Theme: t, Palette: p,
				Tones:    simdevices.ChatTones{Secondary: tones.Secondary, Tertiary: tones.Tertiary},
				Surfaces: surf, Tx: tx,
				RPID: blk.ID, SurfaceID: activeSurf.ID,
				Title: &activeSurf.Title, View: &activeSurf.devView, Menus: &activeSurf.devMenus,
				ThreadID: threadID, AnchorID: anchorID, ServerID: sid,
			})
		case rpKindRemoteDesktop:
			a.renderRightPanelRemoteDesktopSurface(c, rc, activeSurf)
		case rpKindSideChat:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				a.renderRightPanelSideChatSurface(c, rc, subBlk)
			}
		case rpKindWire:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				if ownerChat != nil && ownerChat.SessionID != "" && subBlk.OwnerSessionID != ownerChat.SessionID {
					subBlk.SessionID = ownerChat.SessionID
					subBlk.OwnerSessionID = ownerChat.SessionID
				}
				a.wireInspector().RenderBlock(c, t, p, m, wireinspector.BlockRef{
					ID:             subBlk.ID,
					SessionID:      subBlk.SessionID,
					OwnerSessionID: subBlk.OwnerSessionID,
				}, fadeContent, contentPaneW)
			}
		}
		if activeSurf.Kind != rpKindSideChat {
			a.renderPanelSelectionOverlay(c, bodyHost, panelSelectionOverlayArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, ownerChat: ownerChat, surfaceKey: activeSurf.ID})
		}
	})
}
