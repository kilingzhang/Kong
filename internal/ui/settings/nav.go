package settings

import (
	"runtime"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type navRenderCtx struct {
	p           kit.Palette
	m           kit.UIMetrics
	tx          locales.Messages
	s           *Controller
	nav         *StackNavState
	sidebar     ui.Color
	contentBg   ui.Color
	card        ui.Color
	search      ui.Color
	selected    ui.Color
	availBackW  float32
	navProgress float32
	swipeX      float32
	inWindow    bool
	stacked     bool
}

func stackNav(c *ui.Context) *StackNavState {
	return ui.Local(c.Root(), "settings-stack-nav", func() StackNavState { return StackNavState{} })
}

func (s *Controller) computeStackNav(c *ui.Context, rootRow ui.Element, stacked bool) (*StackNavState, float32) {
	disableMotion := s.host.MotionDisabled(c) || c.Instant()
	nav := stackNav(c)
	depth := s.pageDepth()
	if s.Nav.WasStacked != stacked {
		*nav = StackNavState{}
		s.Nav.WasStacked = stacked
	}
	if !stacked {
		*nav = StackNavState{}
	} else {
		if !nav.primed {
			nav.primed = true
			nav.lastDepth = depth
		} else if depth != nav.lastDepth {
			if nav.skipNextAnim || disableMotion {
				nav.skipNextAnim = false
				nav.animating = false
			} else {
				wasAnimating := nav.animating
				nav.dir = 1
				if depth < nav.lastDepth {
					nav.dir = -1
				}
				nav.animating = true
				if !wasAnimating {
					if nav.dir > 0 {
						rootRow.Jump("settings-stack-slide", 0)
					} else {
						rootRow.Jump("settings-stack-slide", 1)
					}
				}
			}
			nav.lastDepth = depth
		}
	}

	var navProgress float32 = 1
	if stacked && nav.animating {
		anim := s.host.GestureNavAnim(c)
		if anim.Duration == 0 {
			anim.Spring.Precision = 0.002
		}
		if nav.dir > 0 {
			navProgress = rootRow.AnimateTo("settings-stack-slide", 1, anim)
			if navProgress >= 0.995 || rootRow.Settled("settings-stack-slide") {
				navProgress = 1
				nav.animating = false
			}
		} else {
			navProgress = rootRow.AnimateTo("settings-stack-slide", 0, anim)
			if navProgress <= 0.005 || rootRow.Settled("settings-stack-slide") {
				navProgress = 0
				nav.animating = false
			}
		}
	}
	return nav, navProgress
}

type settingsCategoryMatchKey struct{}

type categoryRowArgs struct {
	sc          *navRenderCtx
	keySuffix   string
	interactive bool
	index       int
	category    Category
	rowMinH     float32
	rowPadX     float32
	rowRadius   float32
	iconSz      float32
}

func (s *Controller) renderCategoryRow(c *ui.Context, args categoryRowArgs) {
	sc, keySuffix, interactive := args.sc, args.keySuffix, args.interactive
	index, category := args.index, args.category
	rowMinH, rowPadX, rowRadius, iconSz := args.rowMinH, args.rowPadX, args.rowRadius, args.iconSz
	p, tx, selected, stacked := sc.p, sc.tx, sc.selected, sc.stacked
	title := categoryTitle(tx, category.ID)
	highlighted := s.highlightedCategory() == index
	isSelected := highlighted && (!stacked || !s.Nav.ShowCategories)
	useSharedGlide := isSelected && !stacked && interactive
	row := ui.ButtonBase(c.Key(category.ID+keySuffix)).Label(title).Role(ui.RoleTab).AccessSelected(highlighted && !stacked).
		FillWidth().MinHeight(rowMinH).Padding(6, rowPadX).Radius(rowRadius).Gap(12).AlignItems(ui.Center).Justify(ui.Start)
	if isSelected && !useSharedGlide {
		row.Background(selected)
	} else if !isSelected && interactive && row.Pressed() {
		row.Background(p.Pressed)
	} else if !isSelected && interactive && kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	if interactive {
		kit.ApplyHoverColorTransition(c, row)
		kit.ApplyTouchPressScale(c, row, 0.985, s.host.MotionDisabled(c))
	}
	kit.HoldSelection(c, row, func() {
		if useSharedGlide {
			glide := ui.Box(c.Key("settings-cat-glide-" + category.ID + keySuffix)).
				Absolute().Fill().ZIndex(-1).Radius(rowRadius).Background(selected).IgnoreInput(true)
			kit.ApplySharedSelectionMatch(c, glide, settingsCategoryMatchKey{})
		}
		categoryIcon(c, category, iconSz)
		label := ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1)
		if isSelected {
			label.FontWeight(kit.WeightStrong)
		} else if stacked {
			label.FontWeight(kit.WeightMedium)
		}
		if category.ID == "devices" {
			// Devices always opens on this device's list.
			dotColor := p.Muted.Alpha(.45)
			if s.host.PlatformDesktop() || s.host.HasIngressGatewayTarget() {
				dotColor = s.deviceDotColor(p, kit.LocalServerID)
			}
			ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
		}
		if stacked {
			kit.ForwardIcon.StandardView(c, p.Muted.Alpha(0.7))
		}
	})
	if interactive {
		catID := category.ID
		idx := index
		row.OnClick(func() {
			s.host.TouchHapticSelection(c)
			s.Navigate(idx)
			s.Nav.ShowCategories = false
			s.host.ShortcutSettingsDidNavigate()
			s.RefreshActiveSettingsTargetData(false)
			if catID == "agents" {
				target := s.EffectiveSettingsTarget()
				if s.host.HasControlBackendFor(target) {
					s.AutoCheckCLIRuntimesForServerAsync(target)
				}
			}
		})
	}
}

func (s *Controller) renderCategorySidebar(c *ui.Context, sc *navRenderCtx, keySuffix string, interactive bool) ui.Element {
	p, m, tx := sc.p, sc.m, sc.tx
	sidebar := sc.sidebar
	inWindow, stacked := sc.inWindow, sc.stacked
	categoryList := ui.Column(c.Key("settings-sidebar" + keySuffix)).Shrink(0)
	if stacked {
		categoryList.FillWidth().Grow(1).Background(sc.contentBg)
	} else {
		categoryList.Width(SidebarWidth).Background(sidebar)
	}
	if !interactive {
		categoryList.IgnoreInput(true)
	}
	categoryList.Children(func() {
		s.renderCategorySearchBox(c, sc, interactive)
		listPadTop, listPadX, listPadBot := float32(4), float32(10), float32(14)
		rowPadX, rowRadius, iconSz := float32(10), float32(8), float32(22)
		if stacked {
			navBot := s.host.Viewport().SafeBottom + 14
			if !s.host.Viewport().KeyboardOpen {
				navBot = max(float32(18), s.host.Viewport().HWBottom)
			}
			listPadTop, listPadX, listPadBot = 8, 16, max(float32(20), navBot)
			rowPadX, rowRadius, iconSz = 14, 0, 26
		}
		ui.Scroll(c).Grow(1).MinHeight(0).TrackScroll(&s.Nav.ListScroll).Children(func() {
			colGap := float32(2)
			if stacked && s.Nav.Query == "" {
				colGap = 12
			}
			ui.Column(c).FillWidth().Padding(listPadTop, listPadX, listPadBot, listPadX).Gap(colGap).Role(ui.RoleTabList).Label(tx.SettingsCategoriesLabel()).Children(func() {
				rowMinH := m.SettingsCategoryRow
				if (inWindow && stacked) || s.host.UsesTouchUI(c) {
					rowMinH = max(rowMinH, 48)
				}
				type indexedCat struct {
					idx int
					cat Category
				}
				var matched []indexedCat
				for index, category := range Categories {
					if s.Matches(category, tx) {
						matched = append(matched, indexedCat{idx: index, cat: category})
					}
				}
				if len(matched) == 0 {
					ui.Text(c, tx.SettingsNoMatches()).FontSize(kit.FontLabel).TextColor(p.Muted).Padding(12, 4)
					return
				}
				if stacked {
					var groups [][]indexedCat
					for _, item := range matched {
						if len(groups) == 0 || (s.Nav.Query == "" && item.cat.GapBefore) {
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
								s.renderCategoryRow(c, categoryRowArgs{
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
					if item.cat.GapBefore && s.Nav.Query == "" {
						ui.Box(c).Height(10)
					}
					s.renderCategoryRow(c, categoryRowArgs{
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

func (s *Controller) renderCategorySearchBox(c *ui.Context, sc *navRenderCtx, interactive bool) {
	p, m, tx, search := sc.p, sc.m, sc.tx, sc.search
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
	searchFontSize := kit.FontBody
	if stacked {
		searchMarginTop = 0
		searchMarginX = 16
		searchPadX = 11
		searchRadius = 10
		if s.host.UsesTouchUI(c) {
			searchFontSize = kit.FontReading
		}
	}
	searchFocused := interactive && s.Nav.SearchHandle.Focused(c)
	searchBorder := p.Text.Alpha(.09)
	if searchFocused {
		searchBorder = p.Accent.Alpha(.55)
	}
	searchRow := ui.Row(c.Key("settings-search-box")).Height(s.host.TouchControlSize(c, m.SettingsSearchHeight)).Margin(searchMarginTop, searchMarginX, 8, searchMarginX).Padding(0, searchPadX).Gap(6).AlignItems(ui.Center).Radius(searchRadius).
		Background(search).Border(1, searchBorder)
	kit.ApplyHoverColorTransition(c, searchRow)
	searchRow.Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted)
		if interactive {
			ui.TextInput(c.Key("settings-search"), &s.Nav.Query).Bind(&s.Nav.SearchHandle).Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).Grow(1).MinWidth(0).
				Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(searchFontSize).OnSubmit(func() {
				for i, category := range Categories {
					if s.Matches(category, tx) {
						s.host.TouchHapticSelection(c)
						s.Navigate(i)
						s.Nav.ShowCategories = false
						s.host.ShortcutSettingsDidNavigate()
						s.RefreshActiveSettingsTargetData(false)
						if category.ID == "agents" {
							target := s.EffectiveSettingsTarget()
							if s.host.HasControlBackendFor(target) {
								s.AutoCheckCLIRuntimesForServerAsync(target)
							}
						}
						break
					}
				}
			})
		} else {
			ph := s.Nav.Query
			phCol := p.Text
			if ph == "" {
				ph = tx.SettingsSearchPlaceholder()
				phCol = p.Muted
			}
			ui.Text(c, ph).FontSize(searchFontSize).TextColor(phCol).SingleLine().Grow(1).MinWidth(0)
		}
		if interactive && s.Nav.Query != "" {
			clearBtn := ui.ButtonBase(c.Key("settings-search-clear")).Size(s.host.TouchControlSize(c, 18), s.host.TouchControlSize(c, 18)).Radius(9).Center().Shrink(0).Label(tx.SettingsClearSearch())
			if !s.host.MotionDisabled(c) {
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
			kit.ApplyTouchPressScale(c, clearBtn, 0.92, s.host.MotionDisabled(c))
			clearBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
			clearBtn.OnClick(func() {
				s.host.TouchHapticLight(c)
				s.Nav.Query = ""
				s.Nav.SearchHandle.Focus(c)
			})
		}
	})
}

// renderDetailColumn draws the current page, and where one column shows at a
// time the page Back goes to in underlay, while the current one moves over
// it.
func (s *Controller) renderDetailColumn(c *ui.Context, sc *navRenderCtx, underlay ui.Element) {
	nav := sc.nav
	width, navProgress := sc.availBackW, sc.navProgress

	contentCol := ui.Column(c.Key("settings-content")).Grow(1).MinWidth(0).ZIndex(2).Background(sc.contentBg)
	var contentBody ui.Element
	contentCol.Children(func() {
		contentBody = ui.Column(c.Key("settings-content-body")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).
			Background(sc.contentBg).Clip()
		contentBody.Children(func() {
			s.renderDetailHeader(c, sc)
			bodyPadX := s.renderPageBody(c, sc)
			s.renderFloatingErrorBanner(c, sc, bodyPadX)
		})
	})
	if !sc.stacked {
		return
	}

	pushActive := nav.animating && nav.dir > 0 && navProgress < 0.995
	// gone is how much of the page has left to the right, from 0 to 1.
	gone := max(float32(0), min(1, sc.swipeX/max(1, width)))
	shade := float32(0.24)
	if pushed := 1 - navProgress; pushActive && pushed > gone {
		gone, shade = pushed, 0.22
	}
	if gone <= 0.002 {
		return
	}
	contentBody.Cache()
	contentCol.Translate(gone*width, 0).Shadow(-8, 0, 24, 0, ui.RGBA(0, 0, 0, shade*(1-gone*0.5)))
	underlay.Children(func() {
		s.renderPagePeek(c, sc).Fill().Cache().Translate(-width*0.22*(1-gone), 0)
		ui.Box(c.Key("settings-stack-underlay-scrim")).Absolute().Fill().ZIndex(1).IgnoreInput(true).
			Background(ui.RGBA(0, 0, 0, 0.16*(1-gone)))
	})
}

// renderPagePeek draws the page Back goes to, as going back will show it.
func (s *Controller) renderPagePeek(c *ui.Context, sc *navRenderCtx) ui.Element {
	up := s.pageAbove()
	if up.list {
		return s.renderCategorySidebar(c, sc, "-peek", false)
	}
	page := s.currentPage()
	show := func(to pageRef, peeking bool) {
		s.Nav.Selected, s.Nav.Subpage, s.Scope.TargetServerID, s.Nav.peeking = to.index, to.subpage, to.target, peeking
	}
	show(up, true)
	defer show(page, false)
	peek := ui.Column(c.Key("settings-page-peek")).IgnoreInput(true).Background(sc.contentBg).Clip()
	peek.Children(func() { s.renderPageBody(c, sc) })
	return peek
}

// renderPageBody draws what scrolls on the current page, and returns the
// room it leaves at its sides.
func (s *Controller) renderPageBody(c *ui.Context, sc *navRenderCtx) (padX float32) {
	catID := Categories[s.Nav.Selected].ID
	scroller := ui.Scroll(c.Key(s.EffectiveSettingsTarget() + "/" + catID + "/" + s.Nav.Subpage)).Grow(1).MinHeight(0).
		TrackScroll(s.PageScroll())
	padX, padBot := float32(24), float32(34)
	if sc.stacked {
		padX = 16
		botPad := s.host.Viewport().SafeBottom + 20
		if !s.host.Viewport().KeyboardOpen {
			botPad = max(float32(20), s.host.Viewport().HWBottom+2)
		}
		padBot = max(padBot, botPad)
	}
	scroller.Children(func() {
		ui.Column(c).FillWidth().Padding(18, padX, padBot, padX).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(680).Gap(0).Children(func() {
				s.RenderBody(c, sc.p, sc.card)
			})
		})
	})
	return padX
}

func (s *Controller) renderDetailHeader(c *ui.Context, sc *navRenderCtx) {
	p, m, tx, card := sc.p, sc.m, sc.tx, sc.card
	inWindow, stacked := sc.inWindow, sc.stacked
	if inWindow && stacked {
		return
	}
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
				OnClick(func() { s.Nav.ShowCategories = true })
		} else {
			history := ui.Row(c).Width(55).Height(26).AlignItems(ui.Center).Radius(7).
				Background(card).Border(1, p.Text.Alpha(.10)).Shrink(0)
			history.Children(func() {
				disableMotion := s.host.PillMotionDisabled(c)
				kit.SettingsHistoryButton(c, kit.SettingsHistoryBtnOpts{Key: "history-back", Label: tx.SettingsBack(), Icon: kit.BackIcon, Disabled: s.Nav.Position == 0, Action: func() {
					s.moveHistory(-1)
					s.host.ShortcutSettingsDidNavigate()
					s.RefreshActiveSettingsTargetData(false)
				}, Palette: p, DisableMotion: disableMotion})
				ui.Box(c).Width(1).Height(12).AlignSelf(ui.Center).Background(p.Text.Alpha(.10))
				kit.SettingsHistoryButton(c, kit.SettingsHistoryBtnOpts{Key: "history-forward", Label: tx.SettingsForward(), Icon: kit.ForwardIcon, Disabled: s.Nav.Position+1 >= len(s.Nav.History), Action: func() {
					s.moveHistory(1)
					s.host.ShortcutSettingsDidNavigate()
					s.RefreshActiveSettingsTargetData(false)
				}, Palette: p, DisableMotion: disableMotion})
			})
		}
		if crumbs := s.headerPath(c, tx, p); len(crumbs) > 0 {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
				for _, cr := range crumbs {
					s.renderHeaderCrumb(c, p, cr)
					kit.ForwardIcon.StandardView(c, p.Muted.Alpha(.55))
				}
				ui.Text(c, s.pageTitle(tx)).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
			})
		} else {
			ui.Text(c, s.pageTitle(tx)).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		}
		ui.Box(c).Grow(1)
		if Categories[s.Nav.Selected].ID == "general" && s.Nav.Subpage == "shortcuts" {
			s.host.ShortcutConfigurationMenu(c)
		}
	})
	headerRule := p.Text.Alpha(.065)
	if c.Preferences().HighContrast {
		headerRule = p.Border
	}
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(headerRule)
}

// headerCrumb is one step of the path before the page title.
type headerCrumb struct {
	key   string
	title string
	// dot is the device's status, on a device's crumb.
	dot  *ui.Color
	open func()
	// menu, on a device's crumb, takes the place of open: pressing the
	// crumb shows it.
	menu func(m *ui.Menu)
}

// headerPath is the path before the page title: Devices › {device} first
// when the page is on a device path, then the category and the page above
// for a subpage.
func (s *Controller) headerPath(c *ui.Context, tx locales.Messages, p kit.Palette) []headerCrumb {
	var out []headerCrumb
	if sid, ok := s.shownDevice(); ok {
		dot := s.deviceDotColor(p, sid)
		out = append(out,
			headerCrumb{key: "devices", title: categoryTitle(tx, "devices"), open: func() { s.Navigate(CategoryIndex("devices")) }},
			headerCrumb{key: "device", title: s.deviceName(tx, sid), dot: &dot, menu: func(m *ui.Menu) { s.deviceCrumbMenu(c, m, tx, p, sid) }},
		)
	}
	if s.Nav.Subpage == "" {
		return out
	}
	sel, target := s.Nav.Selected, s.Scope.TargetServerID
	catID := Categories[sel].ID
	out = append(out, headerCrumb{key: "parent-" + catID, title: categoryTitle(tx, catID), open: func() { s.navigateTo(sel, "", target) }})
	if parent := subpageParent(s.Nav.Subpage); parent != "" {
		out = append(out, headerCrumb{key: "sub-" + parent, title: s.subpageTitle(tx, parent), open: func() { s.navigateTo(sel, parent, target) }})
	}
	return out
}

func (s *Controller) renderHeaderCrumb(c *ui.Context, p kit.Palette, cr headerCrumb) {
	btn := ui.ButtonBase(c.Key("settings-breadcrumb-"+cr.key)).Label(cr.title).
		Height(26).Padding(0, 6).Radius(6).Gap(6).AlignItems(ui.Center).Shrink(0)
	if cr.dot != nil {
		btn.Shrink(1).MinWidth(0)
	}
	if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, btn)
	btn.Children(func() {
		if cr.dot != nil {
			ui.Box(c).Size(6, 6).Radius(3).Background(*cr.dot).Shrink(0)
		}
		t := ui.Text(c, cr.title).FontSize(kit.FontReading).TextColor(p.Muted).SingleLine()
		if cr.dot != nil {
			t.MaxWidth(180).Ellipsis("…").Shrink(1).MinWidth(0)
		} else {
			t.Shrink(0)
		}
		if cr.menu != nil {
			kit.ChevronUpDown.StandardView(c, p.Muted.Alpha(.7)).Shrink(0)
		}
	})
	if cr.menu != nil {
		_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(c.Theme())
		btn.PopoverMenuButton(cr.menu, ui.PopoverMenuButtonOptions{
			At:   ui.AnchorBottomStart,
			Self: ui.AnchorTopStart,
			Panel: func(panel ui.Element) {
				panel.Background(popupColor).Border(1, p.BorderStrong).Radius(10).
					NoShadow().Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.28))
			},
		})
		return
	}
	open := cr.open
	btn.OnClick(func() {
		open()
		s.host.ShortcutSettingsDidNavigate()
		s.RefreshActiveSettingsTargetData(false)
	})
}

// deviceCrumbMenu fills the menu of the path's device step: the devices to
// show this page for, and the current one's page.
func (s *Controller) deviceCrumbMenu(c *ui.Context, m *ui.Menu, tx locales.Messages, p kit.Palette, current string) {
	for _, dev := range s.host.ReachableDevices(c, tx, p) {
		on := dev.ServerID == current
		// Another device's settings are read from it, so it has to be
		// online; this device's are always here.
		offline := !on && !dev.Online && dev.ServerID != kit.LocalServerID
		item := m.Item(dev.Name).ID(dev.ServerID).Checked(on).Disabled(offline).
			Trailing(kit.FirstNonEmptyString(dev.Badge, dev.Status)).
			Content(func(x ui.MenuItemContent) {
				ui.Row(x.Context).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Box(x.Context).Size(6, 6).Radius(3).Background(dev.Dot).Shrink(0)
					ui.Text(x.Context, dev.Name).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
			})
		if offline {
			item.Tooltip(tx.DevicesSettingsWhenOnline(dev.Name))
		}
		if item.Chosen() && !on {
			s.host.TouchHapticSelection(c)
			s.switchPathDevice(dev.ServerID)
			s.host.ShortcutSettingsDidNavigate()
			s.RefreshActiveSettingsTargetData(true)
		}
	}
	m.Separator()
	if m.Item(tx.ChatDevicePage()).ID("device-page").Chosen() {
		s.openDevicePage(current)
		s.host.ShortcutSettingsDidNavigate()
	}
}

func (s *Controller) renderFloatingErrorBanner(c *ui.Context, sc *navRenderCtx, bodyPadX float32) {
	p, m, tx, card := sc.p, sc.m, sc.tx, sc.card
	inWindow, stacked := sc.inWindow, sc.stacked
	errText := pathfmt.ShortenHomeInText(s.host.SettingsErrorText(tx))
	if errText == "" {
		return
	}
	errTop := m.SettingsTitleRowHeight + 1
	if inWindow && stacked {
		errTop = 8
	}
	ui.Row(c).Absolute().Left(0).Right(0).Top(errTop).ZIndex(30).
		Justify(ui.Center).Padding(8, bodyPadX).Children(func() {
		bar := ui.Row(c.Key("settings-error-banner")).FillWidth().MaxWidth(680).Padding(8, 12).Radius(9).Gap(8).
			AlignItems(ui.Center).Background(card).Border(1, p.Danger.Alpha(.32)).
			Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.12))
		if !s.host.MotionDisabled(c) {
			bar.Transition(ui.ElementTransition{
				Duration:     175 * time.Millisecond,
				ExitDuration: 120 * time.Millisecond,
				Ease:         kit.MotionEaseOut,
				Enter:        &ui.Motion{Y: -10, Scale: 0.98, Opacity: 0},
				Exit:         &ui.Motion{Y: -8, Opacity: 0},
			})
		}
		bar.Children(func() {
			ui.Text(c, errText).FontSize(kit.FontLabel).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
			dismissSz := s.host.TouchControlSize(c, 20)
			dismiss := ui.ButtonBase(c.Key("settings-error-dismiss")).Size(dismissSz, dismissSz).Radius(7).Center().Shrink(0).
				Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
			if dismiss.Pressed() {
				dismiss.Background(p.Pressed)
			} else if kit.TouchHover(c, dismiss) {
				dismiss.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, dismiss, 0.92, s.host.MotionDisabled(c))
			dismiss.Children(func() {
				kit.CloseIcon.StandardView(c, p.Danger)
			})
			kit.BindTouchClick(c, dismiss, func() {
				s.host.TouchHapticLight(c)
				s.host.ClearSettingsError()
				s.host.InvalidateAllWindows()
			})
		})
	})
}

type inWindowHeaderOpts struct {
	p          kit.Palette
	tx         locales.Messages
	vp         kit.ViewportProfile
	panelW     float32
	stacked    bool
	phoneStack bool
}

// width is how far a swipe takes what it moves.
func (o inWindowHeaderOpts) width() float32 {
	if !o.phoneStack && o.panelW > 0 {
		return o.panelW
	}
	return max(float32(280), o.vp.UsableW)
}

// pageSwipe is how far a finger has taken the current page to the right, of
// the width that takes it away.
type pageSwipe struct {
	x, width float32
}

// backSwipe is a finger's swipe to the right that goes back. It starts
// anywhere, as in the system's own Settings: what moves sideways itself, a
// strip that scrolls or a slider (kit.KeepSidewaysDrag), keeps its drags.
// While the keyboard is up it starts at the edge alone, so that dragging in
// the text being typed never leaves the page.
func (s *Controller) backSwipe(c *ui.Context, opts inWindowHeaderOpts) ui.DraggableOptions {
	width := opts.width()
	start := ui.Rect{W: 100000, H: 100000}
	if opts.vp.KeyboardOpen {
		start.W = opts.vp.SafeLeft + kit.GestureSettingsEdgeWidth
	}
	return ui.DraggableOptions{
		Axis:   ui.Horizontal,
		Bounds: &ui.Rect{W: width},
		// Set even where it is everything: without it a press on a row
		// would not wait to see whether the finger scrolls.
		StartBounds: &start,
		Rigid:       true,
		Snap:        ui.Nearest(ui.Point{}, ui.Point{X: width}),
		Animation:   s.host.GestureNavAnim(c),
	}
}

// bindPageSwipe has a swipe on page, which holds the header and the content,
// go back from the current page. Only the content follows the finger, over
// the page before (renderDetailColumn), so the caller holds the rest still.
func (s *Controller) bindPageSwipe(c *ui.Context, page ui.Element, opts inWindowHeaderOpts) pageSwipe {
	if !opts.stacked || s.Nav.ShowCategories || !s.host.UsesTouchUI(c) {
		return pageSwipe{}
	}
	width, offset := opts.width(), s.host.BackOffset()
	page.Draggable(offset, s.backSwipe(c, opts))
	x := page.DragOffset().X
	if !page.Dragging() && offset.X >= width*0.5 && (!page.Transitioning() || x >= width*0.92) {
		s.Nav.swipedBack = true
		c.Invalidate()
	}
	return pageSwipe{x: x, width: width}
}

// finishPageSwipe goes back from the page a swipe took away.
func (s *Controller) finishPageSwipe(c *ui.Context) {
	if !s.Nav.swipedBack {
		return
	}
	s.Nav.swipedBack = false
	*s.host.BackOffset() = ui.Point{}
	if s.Nav.ShowCategories {
		return
	}
	stackNav(c).skipNextAnim = true
	s.navigateUp()
	if !s.Nav.ShowCategories {
		s.host.ShortcutSettingsDidNavigate()
		s.RefreshActiveSettingsTargetData(false)
	}
	s.host.TouchHapticLight(c)
}

func (s *Controller) bindInWindowSwipeDismiss(c *ui.Context, backdrop, panel ui.Element, opts inWindowHeaderOpts) bool {
	backOffset := s.host.BackOffset()
	if !opts.stacked || !s.Nav.ShowCategories || !s.host.UsesTouchUI(c) {
		if !opts.stacked || !s.host.UsesTouchUI(c) {
			*backOffset = ui.Point{}
		}
		return false
	}
	swipeW := opts.width()
	panel.Draggable(backOffset, s.backSwipe(c, opts))
	dragX := panel.DragOffset().X
	if !panel.Dragging() && backOffset.X >= swipeW*0.5 &&
		(!panel.Transitioning() || dragX >= swipeW*0.92) {
		*backOffset = ui.Point{}
		s.Window.InWindowOpen = false
		s.host.CancelShortcutRecording()
		s.host.MarkVisibleActiveSessionRead()
		backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
		panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
		s.host.TouchHapticLight(c)
		c.Invalidate()
		return true
	}
	if dragX > 0.5 {
		scrimMax := float32(0.48)
		if opts.phoneStack {
			scrimMax = 0.36
		}
		backdrop.Background(ui.RGBA(0, 0, 0, scrimMax*max(0, 1-dragX/max(1, swipeW))))
		panel.Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
	}
	return false
}

func (s *Controller) renderInWindowHeader(c *ui.Context, opts inWindowHeaderOpts) {
	p, tx := opts.p, opts.tx
	headerH := s.host.TouchControlSize(c, 44)
	if opts.phoneStack {
		headerH = max(headerH, 54)
	} else if s.host.UsesTouchUI(c) {
		headerH = max(headerH, 52)
	}
	hdrPadL, hdrPadR := float32(16), float32(16)
	if opts.stacked && !s.Nav.ShowCategories {
		hdrPadL = 10
	}
	hdr := ui.Row(c.Key("settings-in-window-hdr")).FillWidth().Height(headerH).Shrink(0).
		Padding(0, hdrPadR, 0, hdrPadL).AlignItems(ui.Center).Gap(8)
	hdr.Children(func() {
		if opts.stacked && !s.Nav.ShowCategories {
			backLabel := tx.SettingsTitle()
			if parentSub := subpageParent(s.Nav.Subpage); parentSub != "" {
				backLabel = s.subpageTitle(tx, parentSub)
			} else if s.Nav.Subpage != "" {
				backLabel = categoryTitle(tx, Categories[s.Nav.Selected].ID)
			} else if target, ok := s.pathDevice(); ok {
				backLabel = s.deviceName(tx, target)
			}
			backBtn := ui.ButtonBase(c.Key("settings-stack-back")).
				MinHeight(s.host.TouchControlSize(c, 36)).AlignItems(ui.Center).Shrink(0).Label(tx.NavBack())
			backBtn.Children(func() {
				pill := ui.Row(c).Height(32).Padding(0, 10, 0, 6).Radius(16).Gap(4).AlignItems(ui.Center)
				if backBtn.Pressed() {
					pill.Background(p.Pressed)
				} else if kit.TouchHover(c, backBtn) {
					pill.Background(p.Hover)
				}
				kit.ApplyInteractivePressScaleTarget(c, backBtn, pill, kit.DesktopPressScaleFromTouch(0.94), 0.94, s.host.MotionDisabled(c))
				pill.Children(func() {
					kit.NavBackIcon.StandardView(c, p.Accent)
					ui.Text(c, backLabel).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine().MaxWidth(110).Ellipsis("…")
				})
			})
			kit.BindTouchClick(c, backBtn, func() {
				s.host.TouchHapticLight(c)
				s.navigateUp()
				s.host.ShortcutSettingsDidNavigate()
			})
		}
		titleText := tx.SettingsTitle()
		// deviceLine names whose settings these are, unless the back button
		// already does.
		deviceLine := ""
		if opts.stacked && !s.Nav.ShowCategories {
			titleText = s.pageTitle(tx)
			if target, ok := s.shownDevice(); ok {
				if _, fromPage := s.pathDevice(); !fromPage || s.Nav.Subpage != "" {
					deviceLine = s.deviceName(tx, target)
				}
			}
		}
		if opts.stacked && !s.Nav.ShowCategories {
			titleBtn := ui.ButtonBase(c.Key("settings-stack-title-top")).Grow(1).MinWidth(0).Height(headerH).
				Center().TabStop(false).FocusRing(false).Label(titleText)
			kit.ApplyTouchPressScale(c, titleBtn, 0.97, s.host.MotionDisabled(c))
			titleBtn.Children(func() {
				ui.Column(c).MinWidth(0).AlignItems(ui.Center).Children(func() {
					ui.Text(c, titleText).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).
						TextColor(p.Text).SingleLine().Ellipsis("…").TextAlign(ui.Center)
					if deviceLine != "" {
						ui.Text(c, deviceLine).FontSize(kit.FontLabel).TextColor(p.Muted).
							SingleLine().Ellipsis("…").TextAlign(ui.Center)
					}
				})
			})
			kit.BindTouchClick(c, titleBtn, func() {
				if target := s.PageScroll(); target.Y > 1 {
					s.host.TouchHapticLight(c)
					if s.host.MotionDisabled(c) {
						target.Y = 0
					} else {
						target.ScrollTo(0, 0, s.host.ScrollGlideAnim())
					}
					c.Invalidate()
				}
			})
		} else {
			ui.Text(c, titleText).Grow(1).MinWidth(0).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).
				TextColor(p.Text).SingleLine().Ellipsis("…")
		}
		kit.SettingsHeaderActionButton(c, "settings-done", p, tx.SettingsDone()).OnClick(func() {
			s.Window.InWindowOpen = false
			s.host.CancelShortcutRecording()
			s.host.MarkVisibleActiveSessionRead()
		})
	})
}

func (s *Controller) RenderInWindow(c *ui.Context, p kit.Palette) {
	if !s.Window.InWindowOpen {
		s.Nav.WasStacked = false
		s.Nav.swipedBack = false
		return
	}
	s.finishPageSwipe(c)
	tx := s.host.Tx(c)
	vp := s.host.EnsureViewport(c)
	phoneStack := vp.PhoneLayout
	stacked := phoneStack || vp.UsableW < 680
	_, density, _, _, _ := s.host.AppearanceMirrors()
	m := kit.Metrics(*density == 1)
	_, content, _, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
	dialog := ui.DialogBase(c.Key("settings-in-window"), &s.Window.InWindowOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, .48))
		var panelW, panelH float32
		if phoneStack {
			backdrop.Background(ui.RGBA(0, 0, 0, 0)).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
			panel.Fill().Radius(0).Clip().Background(content)
		} else {
			_, _ = s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 900)
			panelW = min(float32(900), max(float32(300), vp.UsableW-32))
			panelH = min(float32(680), max(float32(280), vp.WindowH-vp.SafeTop-vp.SafeBottom-24))
			panel.Width(panelW).Height(panelH).Radius(m.WindowRadius).Clip().Background(content).
				Border(1, p.Border).Shadow(0, 20, 52, 0, ui.RGBA(0, 0, 0, 0.30))
		}
		hdrOpts := inWindowHeaderOpts{p: p, tx: tx, vp: vp, panelW: panelW, stacked: stacked, phoneStack: phoneStack}
		if s.bindInWindowSwipeDismiss(c, backdrop, panel, hdrOpts) {
			return
		}
		panel.Children(func() {
			// Each page is an element of its own, so the one a swipe goes
			// back to does not take over how far the last one moved.
			pageKey := "settings-pages"
			if at := s.currentPage(); stacked && !s.Nav.ShowCategories {
				pageKey = "settings-page/" + at.target + "/" + Categories[at.index].ID + "/" + at.subpage
			}
			page := ui.Column(c.Key(pageKey)).Fill()
			swipe := s.bindPageSwipe(c, page, hdrOpts)
			page.Children(func() {
				col := ui.Column(c).Fill().Translate(-swipe.x, 0)
				if phoneStack {
					top := kit.PhoneTopSafeInset(vp, s.host.PlatformDesktop())
					if s.host.PlatformDesktop() {
						top = max(top, float32(c.TitleBar().Height))
					}
					col.Padding(top, vp.SafeRight, 0, vp.SafeLeft)
				}
				col.Children(func() {
					s.renderInWindowHeader(c, hdrOpts)
					ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
					ui.Column(c).Grow(1).MinHeight(0).Children(func() {
						s.renderContent(c, p, m, true, stacked, swipe)
					})
				})
			})
		})
	})
	if dialog.Dismissed() {
		s.host.CancelShortcutRecording()
		s.host.MarkVisibleActiveSessionRead()
	}
	s.renderOverlays(c, p)
}
