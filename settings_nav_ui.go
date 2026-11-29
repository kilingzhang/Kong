package main

import (
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"runtime"
	"strconv"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type settingsNavRenderCtx struct {
	p           kit.Palette
	m           kit.UIMetrics
	tx          locales.Messages
	s           *settingsState
	nav         *settingsStackNavState
	sidebar     ui.Color
	contentBg   ui.Color
	card        ui.Color
	search      ui.Color
	selected    ui.Color
	availBackW  float32
	navProgress float32
	inWindow    bool
	stacked     bool
}

func (a *app) computeSettingsStackNav(c *ui.Context, rootRow ui.Element, stacked bool) (*settingsStackNavState, float32) {
	s := &a.settings
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	nav := ui.Local(c.Root(), "settings-stack-nav", func() settingsStackNavState { return settingsStackNavState{} })
	if !stacked {
		*nav = settingsStackNavState{}
	} else {
		if !nav.primed {
			nav.primed = true
			nav.lastShowCat = s.showCategories
			nav.lastSubpage = s.subpage
		} else if s.showCategories != nav.lastShowCat || s.subpage != nav.lastSubpage {
			if nav.skipNextAnim || disableMotion {
				nav.skipNextAnim = false
				nav.animating = false
			} else {
				if nav.lastShowCat && !s.showCategories {
					nav.dir = 1
					nav.animating = true
				} else if !nav.lastShowCat && s.showCategories {
					nav.dir = -1
					nav.animating = true
				} else if settingsSubpageDepth(s.subpage) > settingsSubpageDepth(nav.lastSubpage) {
					nav.dir = 1
					nav.animating = true
				} else if settingsSubpageDepth(s.subpage) < settingsSubpageDepth(nav.lastSubpage) {
					nav.dir = -1
					nav.animating = true
				}
			}
			nav.lastShowCat = s.showCategories
			nav.lastSubpage = s.subpage
		}
	}

	var navProgress float32 = 1
	if stacked && nav.animating {
		if nav.dir > 0 {
			navProgress = rootRow.AnimateTo("settings-stack-slide", 1, a.gestureNavAnim(c))
			if navProgress >= 0.995 {
				navProgress = 1
				nav.animating = false
			}
		} else {
			navProgress = rootRow.AnimateTo("settings-stack-slide", 0, a.gestureNavAnim(c))
			if navProgress <= 0.005 {
				navProgress = 0
				nav.animating = false
			}
		}
	}
	return nav, navProgress
}

type settingsCategoryRowArgs struct {
	sc          *settingsNavRenderCtx
	keySuffix   string
	interactive bool
	index       int
	category    settingsCategory
	rowMinH     float32
	rowPadX     float32
	rowRadius   float32
	iconSz      float32
}

func (a *app) renderSettingsCategoryRow(c *ui.Context, args settingsCategoryRowArgs) {
	sc, keySuffix, interactive := args.sc, args.keySuffix, args.interactive
	index, category := args.index, args.category
	rowMinH, rowPadX, rowRadius, iconSz := args.rowMinH, args.rowPadX, args.rowRadius, args.iconSz
	p, m, tx, s, selected, stacked := sc.p, sc.m, sc.tx, sc.s, sc.selected, sc.stacked
	title := settingsCategoryTitle(tx, category.id)
	row := ui.ButtonBase(c.Key(category.id+keySuffix)).Label(title).Role(ui.RoleTab).AccessSelected(s.selected == index && !stacked).
		FillWidth().MinHeight(rowMinH).Padding(6, rowPadX).Radius(rowRadius).Gap(12).AlignItems(ui.Center).Justify(ui.Start)
	if s.selected == index && (!stacked || !s.showCategories) {
		row.Background(selected)
	} else if interactive && row.Pressed() {
		row.Background(p.Pressed)
	} else if interactive && kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	if interactive {
		kit.ApplyTouchPressScale(c, row, 0.985, a.agentMotionDisabled(c))
	}
	row.Children(func() {
		settingsCategoryIcon(c, category, iconSz)
		label := ui.Text(c, title).FontSize(m.FontSize).TextColor(p.Text).SingleLine().Grow(1)
		if s.selected == index && (!stacked || !s.showCategories) {
			label.FontWeight(600)
		} else if stacked {
			label.FontWeight(500)
		}
		if category.id == "devices" {
			targetID := a.effectiveSettingsTarget()
			dotColor := p.Muted.Alpha(.45)
			switch {
			case targetID == localServerID && (a.isDesktopPlatform() || a.hasIngressGatewayTarget()):
				switch {
				case a.server.connected:
					dotColor = p.Success
				case a.server.connecting:
					dotColor = p.Warning
				}
			case targetID != localServerID:
				if conn, ok := a.remoteConnSnapshot(targetID); ok && conn.connected {
					dotColor = p.Success
				} else if ok && conn.connecting {
					dotColor = p.Warning
				}
			}
			ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
		}
		if stacked {
			kit.ForwardIcon.StandardView(c, p.Muted.Alpha(0.7))
		}
	})
	if interactive {
		catID := category.id
		idx := index
		row.OnClick(func() {
			a.touchHapticSelection(c)
			s.navigate(idx)
			s.showCategories = false
			a.shortcutSettingsDidNavigate()
			a.refreshActiveSettingsTargetData(false)
			if catID == "agents" {
				target := a.effectiveSettingsTarget()
				if a.hasControlBackendFor(target) {
					a.autoCheckCLIRuntimesForServerAsync(target)
				}
			}
		})
	}
}

func (a *app) renderSettingsCategorySidebar(c *ui.Context, sc *settingsNavRenderCtx, keySuffix string, interactive bool) ui.Element {
	p, m, tx, s := sc.p, sc.m, sc.tx, sc.s
	sidebar := sc.sidebar
	inWindow, stacked := sc.inWindow, sc.stacked
	categoryList := ui.Column(c.Key("settings-sidebar" + keySuffix)).Shrink(0)
	if stacked {
		categoryList.FillWidth().Grow(1).Background(sc.contentBg)
	} else {
		categoryList.Width(settingsSidebarWidth).Background(sidebar)
	}
	if !interactive {
		categoryList.IgnoreInput(true)
	}
	categoryList.Children(func() {
		a.renderSettingsCategorySearchBox(c, sc, interactive)
		listPadTop, listPadX, listPadBot := float32(4), float32(10), float32(14)
		rowPadX, rowRadius, iconSz := float32(10), float32(8), float32(22)
		if stacked {
			listPadTop, listPadX, listPadBot = 8, 16, max(float32(20), a.viewport.SafeBottom+14)
			rowPadX, rowRadius, iconSz = 14, 0, 26
		}
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			colGap := float32(2)
			if stacked && s.query == "" {
				colGap = 12
			}
			ui.Column(c).FillWidth().Padding(listPadTop, listPadX, listPadBot, listPadX).Gap(colGap).Role(ui.RoleTabList).Label(tx.SettingsCategoriesLabel()).Children(func() {
				rowMinH := m.SettingsCategoryRow
				if (inWindow && stacked) || a.useTouchUI(c) {
					rowMinH = max(rowMinH, 48)
				}
				type indexedCat struct {
					idx int
					cat settingsCategory
				}
				var matched []indexedCat
				for index, category := range settingsCategories {
					if s.matches(category, tx) {
						matched = append(matched, indexedCat{idx: index, cat: category})
					}
				}
				if len(matched) == 0 {
					ui.Text(c, tx.SettingsNoMatches()).FontSize(12).TextColor(p.Muted).Padding(12, 4)
					return
				}
				if stacked {
					var groups [][]indexedCat
					for _, item := range matched {
						if len(groups) == 0 || (s.query == "" && item.cat.gapBefore) {
							groups = append(groups, []indexedCat{item})
						} else {
							groups[len(groups)-1] = append(groups[len(groups)-1], item)
						}
					}
					for gi, grp := range groups {
						grpItems := grp
						ui.Column(c.Key("settings-cat-grp-"+strconv.Itoa(gi)+keySuffix)).FillWidth().Radius(12).Clip().
							Background(sc.card).Border(0.5, p.Border.Alpha(0.65)).Children(func() {
							for ri, item := range grpItems {
								if ri > 0 {
									ui.Box(c).Height(0.5).FillWidth().Margin(0, 0, 0, 52).Background(p.Border.Alpha(0.55))
								}
								a.renderSettingsCategoryRow(c, settingsCategoryRowArgs{
									sc: sc, keySuffix: keySuffix, interactive: interactive,
									index: item.idx, category: item.cat,
									rowMinH: rowMinH, rowPadX: rowPadX, rowRadius: rowRadius, iconSz: iconSz,
								})
							}
						})
					}
					return
				}
				for _, item := range matched {
					if item.cat.gapBefore && s.query == "" {
						ui.Box(c).Height(10)
					}
					a.renderSettingsCategoryRow(c, settingsCategoryRowArgs{
						sc: sc, keySuffix: keySuffix, interactive: interactive,
						index: item.idx, category: item.cat,
						rowMinH: rowMinH, rowPadX: rowPadX, rowRadius: rowRadius, iconSz: iconSz,
					})
				}
			})
		})
	})
	return categoryList
}

func (a *app) renderSettingsCategorySearchBox(c *ui.Context, sc *settingsNavRenderCtx, interactive bool) {
	p, m, tx, s, search := sc.p, sc.m, sc.tx, sc.s, sc.search
	inWindow, stacked := sc.inWindow, sc.stacked
	if inWindow {
		topGap := float32(13)
		if stacked {
			topGap = 12
		}
		ui.Box(c).Height(topGap).Shrink(0)
	} else {
		topGap := float32(46)
		if runtime.GOOS != "darwin" && c.TitleBar().Left == 0 {
			topGap = 14
		}
		ui.Box(c).Height(topGap).Shrink(0).DragWindow()
	}
	searchMarginTop, searchMarginX, searchPadX, searchRadius := float32(2), float32(12), float32(9), float32(8)
	searchFontSize := float32(12.5)
	if stacked {
		searchMarginTop = 0
		searchMarginX = 16
		searchPadX = 11
		searchRadius = 10
		if a.useTouchUI(c) {
			searchFontSize = 14
		}
	}
	ui.Row(c).Height(a.touchControlSize(c, m.SettingsSearchHeight)).Margin(searchMarginTop, searchMarginX, 8, searchMarginX).Padding(0, searchPadX).Gap(6).AlignItems(ui.Center).Radius(searchRadius).
		Background(search).Border(1, p.Text.Alpha(.09)).Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted)
		if interactive {
			ui.TextInput(c.Key("settings-search"), &s.query).Bind(&s.searchHandle).Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).Grow(1).MinWidth(0).
				Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(searchFontSize).OnSubmit(func() {
				for i, category := range settingsCategories {
					if s.matches(category, tx) {
						a.touchHapticSelection(c)
						s.navigate(i)
						s.showCategories = false
						a.shortcutSettingsDidNavigate()
						a.refreshActiveSettingsTargetData(false)
						if category.id == "agents" {
							target := a.effectiveSettingsTarget()
							if a.hasControlBackendFor(target) {
								a.autoCheckCLIRuntimesForServerAsync(target)
							}
						}
						break
					}
				}
			})
		} else {
			ph := s.query
			phCol := p.Text
			if ph == "" {
				ph = tx.SettingsSearchPlaceholder()
				phCol = p.Muted
			}
			ui.Text(c, ph).FontSize(searchFontSize).TextColor(phCol).SingleLine().Grow(1).MinWidth(0)
		}
		if interactive && s.query != "" {
			clearBtn := ui.ButtonBase(c.Key("settings-search-clear")).Size(a.touchControlSize(c, 18), a.touchControlSize(c, 18)).Radius(9).Center().Shrink(0).Label(tx.SettingsClearSearch())
			if !a.agentMotionDisabled(c) {
				clearBtn.Transition(ui.ElementTransition{
					Duration:     115 * time.Millisecond,
					ExitDuration: 90 * time.Millisecond,
					Ease:         kit.MotionEaseOut,
					Enter:        &ui.Motion{Scale: 0.8, Opacity: 0},
					Exit:         &ui.Motion{Scale: 0.8, Opacity: 0},
				})
			}
			if clearBtn.Pressed() {
				clearBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, clearBtn) {
				clearBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, clearBtn, 0.92, a.agentMotionDisabled(c))
			clearBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
			clearBtn.OnClick(func() {
				a.touchHapticLight(c)
				s.query = ""
				s.searchHandle.Focus(c)
			})
		}
	})
}

func (a *app) renderSettingsDetailColumn(c *ui.Context, sc *settingsNavRenderCtx, underlayWrap ui.Element, hasUnderlay bool) {
	p, s, nav := sc.p, sc.s, sc.nav
	contentBg, card := sc.contentBg, sc.card
	availBackW, navProgress := sc.availBackW, sc.navProgress
	stacked := sc.stacked

	contentCol := ui.Column(c.Key("settings-content")).Grow(1).MinWidth(0).ZIndex(2).Background(contentBg)
	hasSliders := settingsCategoryHasSliders(settingsCategories[s.selected].id)
	doStackBack := func(fromGesture bool) {
		if fromGesture {
			nav.skipNextAnim = true
		}
		if s.subpage != "" {
			s.navigate(s.selected)
			a.shortcutSettingsDidNavigate()
		} else {
			s.showCategories = true
		}
		a.touchHapticLight(c)
		c.Invalidate()
	}
	var liveDragX float32
	if stacked && !s.showCategories {
		if touches := contentCol.Touches(); len(touches) > 0 {
			for _, touch := range touches {
				if touch.Phase == ui.TouchEnded && touch.StartX >= 0 && touch.StartX <= 36 {
					dx := touch.X - touch.StartX
					dy := touch.Y - touch.StartY
					absDY := max(dy, -dy)
					if dx >= kit.CompactSidebarTravel && dx > 1.5*absDY {
						doStackBack(true)
						break
					}
				}
			}
		}
		if a.useTouchUI(c) && !hasSliders {
			contentCol.Draggable(&a.compactNavB.settingsBackOffset, ui.DraggableOptions{
				Axis:      ui.Horizontal,
				Bounds:    &ui.Rect{W: availBackW},
				Rigid:     true,
				Snap:      ui.Nearest(ui.Point{}, ui.Point{X: availBackW}),
				Animation: a.gestureNavAnim(c),
			})
			dragX := contentCol.DragOffset().X
			liveDragX = dragX
			if !contentCol.Dragging() && a.compactNavB.settingsBackOffset.X >= availBackW*0.5 &&
				(!contentCol.Transitioning() || dragX >= availBackW*0.92) {
				a.compactNavB.settingsBackOffset = ui.Point{}
				doStackBack(true)
			}
		}
	}
	contentCol.Children(func() {
		if stacked && !s.showCategories && a.useTouchUI(c) && hasSliders {
			edgeBack := ui.Box(c.Key("settings-slider-edge-back")).Absolute().Left(0).Top(0).Bottom(0).
				Width(kit.GestureSettingsEdgeWidth).ZIndex(25)
			edgeBack.Draggable(&a.compactNavB.settingsBackOffset, ui.DraggableOptions{
				Axis: ui.Horizontal, Bounds: &ui.Rect{W: availBackW}, Rigid: true,
				Snap: ui.Nearest(ui.Point{}, ui.Point{X: availBackW}), Animation: a.gestureNavAnim(c),
			})
			edgeDragX := edgeBack.DragOffset().X
			if edgeDragX > liveDragX {
				liveDragX = edgeDragX
			}
			if !edgeBack.Dragging() && a.compactNavB.settingsBackOffset.X >= availBackW*0.5 &&
				(!edgeBack.Transitioning() || edgeDragX >= availBackW*0.92) {
				a.compactNavB.settingsBackOffset = ui.Point{}
				doStackBack(true)
			} else if edgeDragX > 0 {
				contentCol.Translate(edgeDragX, 0)
				edgeBack.Translate(-edgeDragX, 0)
			}
		}
		a.renderSettingsDetailHeader(c, sc)
		scroller := ui.Scroll(c.Key(a.effectiveSettingsTarget() + "/" + settingsCategories[s.selected].id + "/" + s.subpage)).Grow(1).MinHeight(0)
		switch {
		case settingsCategories[s.selected].id == "devices" && s.subpage == "":
			scroller.TrackScroll(&a.server.scroll)
		case settingsCategories[s.selected].id == "agents":
			scroller.TrackScroll(&a.agent.binCodex.binarySettingsScroll)
		case settingsCategories[s.selected].id == "advanced" || settingsCategories[s.selected].id == "creation":
			scroller.TrackScroll(&a.creation.settingsScroll)
		default:
			scroller.TrackScroll(&s.detailScroll)
		}
		bodyPadX, bodyPadBot := float32(24), float32(34)
		if stacked {
			bodyPadX = 16
			bodyPadBot = max(bodyPadBot, a.viewport.SafeBottom+20)
		}
		scroller.Children(func() {
			ui.Column(c).FillWidth().Padding(18, bodyPadX, bodyPadBot, bodyPadX).AlignItems(ui.Center).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(680).Gap(0).Children(func() {
					a.settingsBody(c, p, card)
				})
			})
		})
		a.renderSettingsFloatingErrorBanner(c, sc, bodyPadX)
	})

	if stacked {
		pushActive := nav.animating && nav.dir > 0 && navProgress < 0.995
		dragFrac := max(float32(0), min(1, liveDragX/max(1, availBackW)))
		if pushActive {
			slideX := (1 - navProgress) * availBackW
			contentCol.Translate(slideX, 0).Shadow(-8, 0, 24, 0, ui.RGBA(0, 0, 0, 0.22*(1-navProgress*0.5)))
		} else if dragFrac > 0.002 {
			contentCol.Shadow(-8, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*(1-dragFrac*0.6)))
		}
		if hasUnderlay && (pushActive || dragFrac > 0.002) {
			underlayFrac := dragFrac
			if pushActive {
				underlayFrac = 1 - navProgress
			}
			underlayWrap.Children(func() {
				peek := a.renderSettingsCategorySidebar(c, sc, "-peek", false)
				peek.Fill().Translate(-availBackW*0.22*(1-underlayFrac), 0)
				ui.Box(c.Key("settings-stack-underlay-scrim")).Absolute().Fill().ZIndex(1).IgnoreInput(true).
					Background(ui.RGBA(0, 0, 0, 0.16*(1-underlayFrac)))
			})
		}
	}
}

func (a *app) renderSettingsDetailHeader(c *ui.Context, sc *settingsNavRenderCtx) {
	p, m, tx, s, card := sc.p, sc.m, sc.tx, sc.s, sc.card
	inWindow, stacked := sc.inWindow, sc.stacked
	if !(inWindow && stacked) {
		hdrPadRight := float32(24)
		if !inWindow {
			if barR := float32(c.TitleBar().Right); barR > 0 {
				hdrPadRight = max(hdrPadRight, barR+12)
			}
		}
		header := ui.Row(c).FillWidth().Height(m.SettingsTitleRowHeight).Shrink(0).Padding(0, hdrPadRight, 0, 24).Gap(12).AlignItems(ui.Center)
		if !inWindow {
			header.DragWindow()
		}
		header.Children(func() {
			if stacked {
				kit.SettingsHeaderActionButton(c, "settings-show-categories", p, tx.SettingsCategoriesLabel()).
					OnClick(func() { s.showCategories = true })
			} else {
				history := ui.Row(c).Width(55).Height(26).AlignItems(ui.Center).Radius(7).
					Background(card).Border(1, p.Text.Alpha(.10)).Shrink(0)
				history.Children(func() {
					disableMotion := a.pillMotionDisabled(c)
					kit.SettingsHistoryButton(c, kit.SettingsHistoryBtnOpts{Key: "history-back", Label: tx.SettingsBack(), Icon: kit.BackIcon, Disabled: s.position == 0, Action: func() { s.moveHistory(-1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) }, Palette: p, DisableMotion: disableMotion})
					ui.Box(c).Width(1).Height(12).AlignSelf(ui.Center).Background(p.Text.Alpha(.10))
					kit.SettingsHistoryButton(c, kit.SettingsHistoryBtnOpts{Key: "history-forward", Label: tx.SettingsForward(), Icon: kit.ForwardIcon, Disabled: s.position+1 >= len(s.history), Action: func() { s.moveHistory(1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) }, Palette: p, DisableMotion: disableMotion})
				})
			}
			if s.subpage != "" {
				catID := settingsCategories[s.selected].id
				parentTitle := settingsCategoryTitle(tx, catID)
				parentSub := settingsSubpageParent(s.subpage)
				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					crumb := ui.ButtonBase(c.Key("settings-breadcrumb-parent-"+catID)).Label(parentTitle).
						Height(26).Padding(0, 6).Radius(6).Center().Shrink(0)
					if kit.TouchHover(c, crumb) {
						crumb.Background(p.Hover)
					}
					crumb.Children(func() {
						ui.Text(c, parentTitle).FontSize(14).TextColor(p.Muted).SingleLine().Shrink(0)
					})
					crumb.OnClick(func() { s.navigate(s.selected); a.shortcutSettingsDidNavigate() })
					kit.ForwardIcon.StandardView(c, p.Muted.Alpha(.55))
					if parentSub != "" {
						midTitle := s.subpageTitle(tx, parentSub)
						mid := ui.ButtonBase(c.Key("settings-breadcrumb-sub-"+parentSub)).Label(midTitle).
							Height(26).Padding(0, 6).Radius(6).Center().Shrink(0)
						if kit.TouchHover(c, mid) {
							mid.Background(p.Hover)
						}
						mid.Children(func() {
							ui.Text(c, midTitle).FontSize(14).TextColor(p.Muted).SingleLine().Shrink(0)
						})
						mid.OnClick(func() { s.navigateSubpage(parentSub); a.shortcutSettingsDidNavigate() })
						kit.ForwardIcon.StandardView(c, p.Muted.Alpha(.55))
					}
					ui.Text(c, s.pageTitle(tx)).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				})
			} else {
				ui.Text(c, s.pageTitle(tx)).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
			}
			ui.Box(c).Grow(1)
			if isNodeScopedSettingsPage(settingsCategories[s.selected].id, s.subpage) && len(a.settingsDeviceTargets(tx)) > 1 {
				a.renderSettingsTargetHeaderPill(c, p, tx)
			}
			if settingsCategories[s.selected].id == "general" && s.subpage == "shortcuts" {
				a.shortcutConfigurationMenu(c)
			}
		})
		headerRule := p.Text.Alpha(.065)
		if c.Preferences().HighContrast {
			headerRule = p.Border
		}
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(headerRule)
	}
}

func (a *app) renderSettingsFloatingErrorBanner(c *ui.Context, sc *settingsNavRenderCtx, bodyPadX float32) {
	p, m, tx, card := sc.p, sc.m, sc.tx, sc.card
	inWindow, stacked := sc.inWindow, sc.stacked
	// Errors float below the header instead of sitting at the top of the
	// scrolled page: they stay visible on long pages and never shift the
	// control the user just used.
	if errText := pathfmt.ShortenHomeInText(a.settingsErrorText(tx)); errText != "" {
		errTop := m.SettingsTitleRowHeight + 1
		if inWindow && stacked {
			errTop = 8
		}
		ui.Row(c).Absolute().Left(0).Right(0).Top(errTop).ZIndex(30).
			Justify(ui.Center).Padding(8, bodyPadX).Children(func() {
			bar := ui.Row(c.Key("settings-error-banner")).FillWidth().MaxWidth(680).Padding(8, 12).Radius(9).Gap(8).
				AlignItems(ui.Center).Background(card).Border(1, p.Danger.Alpha(.32)).
				Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.12))
			if !a.agentMotionDisabled(c) {
				bar.Transition(ui.ElementTransition{
					Duration:     175 * time.Millisecond,
					ExitDuration: 120 * time.Millisecond,
					Ease:         kit.MotionEaseOut,
					Enter:        &ui.Motion{Y: -10, Scale: 0.98, Opacity: 0},
					Exit:         &ui.Motion{Y: -8, Opacity: 0},
				})
			}
			bar.Children(func() {
				ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				dismissSz := a.touchControlSize(c, 20)
				dismiss := ui.ButtonBase(c.Key("settings-error-dismiss")).Size(dismissSz, dismissSz).Radius(7).Center().Shrink(0).
					Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
				if dismiss.Pressed() {
					dismiss.Background(p.Pressed)
				} else if kit.TouchHover(c, dismiss) {
					dismiss.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, dismiss, 0.92, a.agentMotionDisabled(c))
				dismiss.Children(func() {
					kit.CloseIcon.StandardView(c, p.Danger)
				})
				dismiss.OnClick(func() {
					a.touchHapticLight(c)
					a.clearSettingsError()
					a.invalidateAllWindows()
				})
			})
		})
	}
}
