package remotedesktop

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

// renderSnugUnifiedSearchResults matches Snug TouchSearchPage: searches both
// installed + running non-installed apps AND open window titles across all apps.
func (r *Controller) renderSnugUnifiedSearchResults(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	res := rdSearchAppsAndWindows(st.appLib.appSearch, st.appLib.remoteApps, st.windows)
	if len(res.Apps) == 0 && len(res.Windows) == 0 {
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, tx.RemoteDesktopAppSearchNoResults()).FontSize(kit.FontReading).TextColor(sp.secondary)
		})
		return
	}
	winCountByBundle := map[string]int{}
	winCountByPID := map[int]int{}
	for _, w := range st.windows {
		if w.Width < 80 || w.Height < 60 {
			continue
		}
		if w.BundleID != "" {
			winCountByBundle[strings.ToLower(w.BundleID)]++
		}
		if w.PID > 0 {
			winCountByPID[w.PID]++
		}
	}
	ui.Scroll(c.Key("rd-app-search-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(14).Padding(2, 0, 16, 0).Children(func() {
			if len(res.Apps) > 0 {
				ui.Text(c, tx.RemoteDesktopAppSectionApps()).Padding(0, 4).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.secondary)
				ui.Column(c.Key("rd-search-apps-card")).FillWidth().Radius(13).Clip().
					Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
					for idx, item := range res.Apps {
						ap := item
						if idx > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 52).Background(sp.sep)
						}
						iconKey := ap.BundleID
						if iconKey == "" {
							iconKey = ap.Name
						}
						bmp := r.remoteDesktopAppIconBitmap(st, iconKey, ap.IconPNG)
						_, isQuitting := st.appStage.appQuittingPIDs[ap.PID]
						sub := tx.RemoteDesktopAppNotOpen()
						if isQuitting {
							sub = tx.RemoteDesktopAppQuitting()
						} else if ap.Running {
							wc := winCountByBundle[strings.ToLower(ap.BundleID)]
							if wc == 0 && ap.PID > 0 {
								wc = winCountByPID[ap.PID]
							}
							sub = rdWindowCountSummary(tx, wc)
						}
						rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-search-app-%d-%s", idx, iconKey))).
							FillWidth().Padding(10, 13).AlignItems(ui.Start).Label(ap.Name).Disabled(isQuitting)
						rowBtn.Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								renderSnugAppIcon(c, sp, ap.Name, bmp, 30)
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, ap.Name).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine().Ellipsis("…")
									ui.Text(c, sub).FontSize(kit.FontLabel).TextColor(sp.secondary).SingleLine()
								})
								if ap.Running {
									ui.Box(c).Size(6, 6).Radius(3).Background(sp.green).Shrink(0)
								}
							})
						})
						rowBtn.OnClick(func() {
							kit.PlayTouchHapticLight(c)
							st.appLib.appSearch = ""
							r.remoteDesktopOpenRemoteApp(ap)
						})
					}
				})
			}
			if len(res.Windows) > 0 {
				ui.Text(c, tx.RemoteDesktopAppSectionWindows()).Padding(0, 4).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.secondary)
				ui.Column(c.Key("rd-search-windows-card")).FillWidth().Radius(13).Clip().
					Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
					for idx, w := range res.Windows {
						win := w
						if idx > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 14).Background(sp.sep)
						}
						title := strings.TrimSpace(win.Title)
						if title == "" {
							title = win.AppName
						}
						_, isClosing := st.appStage.appClosingWinIDs[win.ID]
						_, isQuitting := st.appStage.appQuittingPIDs[win.PID]
						rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-search-win-%d-%d", win.ID, idx))).
							FillWidth().Padding(10, 13).AlignItems(ui.Start).Label(title).Disabled(isClosing || isQuitting)
						rowBtn.Children(func() {
							ui.Column(c).FillWidth().Gap(2).Children(func() {
								ui.Text(c, title).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(sp.label).SingleLine().Ellipsis("…")
								ui.Text(c, win.AppName).FontSize(kit.FontLabel).TextColor(sp.secondary).SingleLine()
							})
						})
						rowBtn.OnClick(func() {
							kit.PlayTouchHapticLight(c)
							st.appLib.appSearch = ""
							r.remoteDesktopFocusAppWindow(win)
						})
					}
				})
			}
		})
	})
}

func (r *Controller) renderSnugPortraitRunningCards(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	groups := rdGroupRunningWindowsOrdered(st.windows, st.appLib.remoteApps, st.appLib.appSearch, st.appLib.appShownOrder, st.appLib.appShownWinOrder, st.appLib.appOrderLocked)
	if len(groups) == 0 {
		msg := tx.RemoteDesktopAppEmptyRunning()
		if !st.appLib.appsLoaded && st.client != nil {
			msg = tx.RemoteDesktopAppLoading()
		}
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(kit.FontReading).TextColor(sp.secondary)
		})
		return
	}

	// Split into Current App (pinned top, with placed window sorted FIRST per Snug
	// AppCatalog.app(of:)) and Other Apps, matching Snug TouchHomeView.
	var currentGrp *rdRunningAppGroup
	var otherGrps []rdRunningAppGroup
	if st.appLib.activeAppWindow != nil {
		for i := range groups {
			g := groups[i]
			matched := g.pid == st.appLib.activeAppWindow.PID
			if !matched {
				for _, w := range g.windows {
					if w.ID == st.appLib.activeAppWindow.ID {
						matched = true
						break
					}
				}
			}
			if matched && currentGrp == nil {
				grpCopy := rdOrderGroupActiveWindowFirst(g, st.appLib.activeAppWindow.ID)
				currentGrp = &grpCopy
			} else {
				otherGrps = append(otherGrps, g)
			}
		}
	} else {
		otherGrps = groups
	}

	ui.Scroll(c.Key("rd-app-running-scroll")).TrackScroll(&st.appStage.appRunningScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Padding(0, 0, 12, 0).Children(func() {
			if currentGrp != nil {
				ui.Text(c, tx.RemoteDesktopAppSectionCurrent()).Padding(0, 4).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.secondary)
				r.renderSnugAppCard(c, sp, tx, st, *currentGrp)
				if len(otherGrps) > 0 {
					ui.Text(c, tx.RemoteDesktopAppSectionOther()).Padding(4, 4, 0, 4).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.secondary)
				}
			}
			for _, grp := range otherGrps {
				r.renderSnugAppCard(c, sp, tx, st, grp)
			}
		})
	})
}

type rdSnugLibraryArgs struct {
	sp         rdAppModePalette
	tx         locales.Messages
	st         *remoteDesktopState
	viewW      float32
	padTop     float32
	padRight   float32
	padBot     float32
	padLeft    float32
	closePanel func()
}

func (r *Controller) renderSnugSidebarAllAppsList(c *ui.Context, args rdSnugLibraryArgs, groups []rdRunningAppGroup, allApps []kongproto.RemoteHostApp) {
	sp, tx, st := args.sp, args.tx, args.st
	if len(allApps) == 0 {
		msg := tx.RemoteDesktopAppEmptyAll()
		if !st.appLib.appsLoaded && st.client != nil {
			msg = tx.RemoteDesktopAppLoading()
		}
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(kit.FontBody).TextColor(sp.secondary)
		})
		return
	}
	runningByBundle := make(map[string]rdRunningAppGroup, len(groups))
	for _, g := range groups {
		if g.bundleID != "" {
			runningByBundle[strings.ToLower(g.bundleID)] = g
		}
	}
	sc := ui.Scroll(c.Key("rd-app-left-all-scroll")).TrackScroll(&st.appStage.appAllScroll).Grow(1).FillWidth().MinHeight(0)
	scViewH := sc.LayoutBounds().H
	sc.Children(func() {
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			type rdSideRowMetricKey struct{}
			rm := ui.Local(c.Root(), rdSideRowMetricKey{}, func() float32 { return 0 })
			rowH := *rm
			if rowH < 32 {
				rowH = 42
			}
			firstRow, lastRow := 0, len(allApps)
			var topPadH, botPadH float32
			if len(allApps) > 40 && scViewH > 0 {
				var active bool
				firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(st.appStage.appAllScroll.Y, scViewH, 0, rowH, 3, len(allApps), max(float32(220), scViewH*0.5))
				if active && firstRow == lastRow && topPadH > 0 {
					ui.Box(c.Key("rd-side-vpad-all")).FillWidth().Height(topPadH).Shrink(0)
					return
				}
			}
			if topPadH > 0 {
				ui.Box(c.Key("rd-side-vpad-top")).FillWidth().Height(topPadH).Shrink(0)
			}
			measured := false
			for idx := firstRow; idx < lastRow; idx++ {
				appEntry := allApps[idx]
				iconKey := appEntry.BundleID
				if iconKey == "" {
					iconKey = appEntry.Name
				}
				bmp := r.remoteDesktopAppIconBitmap(st, iconKey, appEntry.IconPNG)
				runGrp, isRunningGrp := runningByBundle[strings.ToLower(appEntry.BundleID)]
				chosen := isRunningGrp && st.appLib.appSelectedKey == runGrp.key
				rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-side-all-%d-%s", idx, iconKey))).
					FillWidth().Padding(7, 9).Radius(10).Label(appEntry.Name).AccessSelected(chosen)
				if chosen {
					rowBtn.Background(sp.tintBg).Border(0.5, sp.tintBorder)
				} else if rowBtn.Hovered() {
					rowBtn.Background(sp.pillBg)
				}
				fg := sp.label
				subFg := sp.secondary
				if chosen {
					fg = sp.tintOnBg
					subFg = sp.tintOnBg
				}
				rowBtn.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(9).Children(func() {
						renderSnugAppIcon(c, sp, appEntry.Name, bmp, 26)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, appEntry.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…")
							if isRunningGrp {
								sub := fmt.Sprintf(tx.RemoteDesktopAppRunningSummary(), rdWindowCountSummary(tx, len(runGrp.windows)))
								ui.Text(c, sub).FontSize(kit.FontCaption).TextColor(subFg).SingleLine().Ellipsis("…")
							}
						})
						if appEntry.Running || isRunningGrp {
							ui.Box(c).Size(6, 6).Radius(3).Background(sp.green).Shrink(0)
						}
					})
				})
				// Snug TouchHomeView.sideRow(installed:): running app selects to inspect
				// its windows in the right detail pane; non-running app opens directly.
				rowBtn.OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					if isRunningGrp {
						st.appLib.appSelectedKey = runGrp.key
						st.appLib.appConfirmKind = ""
						st.appLib.appConfirmKey = ""
						r.host.InvalidateAllWindows()
					} else {
						r.remoteDesktopOpenRemoteApp(appEntry)
					}
				})
				if !measured {
					if h := rowBtn.LayoutBounds().H; h >= 32 && h <= 80 {
						*rm = h
						measured = true
					}
				}
			}
			if botPadH > 0 {
				ui.Box(c.Key("rd-side-vpad-bot")).FillWidth().Height(botPadH).Shrink(0)
			}
		})
	})
}

func (r *Controller) renderSnugSidebarRunningList(c *ui.Context, args rdSnugLibraryArgs, groups []rdRunningAppGroup) {
	sp, tx, st := args.sp, args.tx, args.st
	if len(groups) == 0 {
		msg := tx.RemoteDesktopAppEmptyRunning()
		if !st.appLib.appsLoaded && st.client != nil {
			msg = tx.RemoteDesktopAppLoading()
		}
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(kit.FontBody).TextColor(sp.secondary)
		})
		return
	}
	selectedIdx := 0
	foundSelected := false
	if st.appLib.appSelectedKey != "" {
		for i, g := range groups {
			if g.key == st.appLib.appSelectedKey {
				selectedIdx = i
				foundSelected = true
				break
			}
		}
	}
	if !foundSelected && st.appLib.activeAppWindow != nil {
		for i, g := range groups {
			for _, w := range g.windows {
				if w.ID == st.appLib.activeAppWindow.ID {
					selectedIdx = i
					foundSelected = true
					break
				}
			}
			if foundSelected {
				break
			}
		}
	}
	ui.Scroll(c.Key("rd-app-left-scroll")).TrackScroll(&st.appStage.appRunningScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			for i, g := range groups {
				grp := g
				active := i == selectedIdx
				bmp := r.remoteDesktopAppIconBitmap(st, grp.key, grp.iconPNG)
				btn := ui.ButtonBase(c.Key("rd-app-grp-"+grp.key)).FillWidth().Padding(8, 10).Radius(10).
					Label(grp.appName).AccessSelected(active)
				if active {
					btn.Background(sp.tintBg).Border(0.5, sp.tintBorder)
				} else if btn.Hovered() {
					btn.Background(sp.pillBg)
				}
				fg := sp.label
				subFg := sp.secondary
				if active {
					fg = sp.tintOnBg
					subFg = sp.tintOnBg
				}
				btn.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(9).Children(func() {
						renderSnugAppIcon(c, sp, grp.appName, bmp, 26)
						ui.Text(c, grp.appName).Grow(1).MinWidth(0).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("%d", len(grp.windows))).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(subFg).SingleLine()
					})
				})
				btn.OnClick(func() {
					st.appLib.appSelectedKey = grp.key
					st.appLib.appConfirmKind = ""
					st.appLib.appConfirmKey = ""
					r.host.InvalidateAllWindows()
				})
			}
		})
	})
}

func (r *Controller) renderSnugLandscapeSidebar(c *ui.Context, args rdSnugLibraryArgs, activeTab string, groups []rdRunningAppGroup, allApps []kongproto.RemoteHostApp) {
	sp, tx, st := args.sp, args.tx, args.st
	sidebarW := min(float32(300), max(float32(236), args.viewW*0.34))
	ui.Column(c.Key("rd-snug-sidebar")).Width(sidebarW).FillHeight().Shrink(0).
		Background(sp.sidebarBg).BorderWidth(0, 0.5, 0, 0).BorderColor(sp.sep).
		Padding(args.padTop, 12, args.padBot, args.padLeft).Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopAppLibraryTitle()).Grow(1).MinWidth(0).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine()
			refBtn := ui.ButtonBase(c.Key("rd-app-refresh")).Size(28, 28).Radius(14).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppRefresh()).Disabled(st.appLib.appsLoading)
			refBtn.Children(func() { kit.RefreshIcon.StandardView(c, sp.secondary) })
			refBtn.OnClick(func() { r.remoteDesktopRefreshAppLibrary() })

			closeBtn := ui.ButtonBase(c.Key("rd-app-mobile-close")).Size(28, 28).Radius(14).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopClose())
			closeBtn.Children(func() { kit.CloseIcon.StandardView(c, sp.secondary) })
			closeBtn.OnClick(func() {
				if args.closePanel != nil {
					args.closePanel()
				} else {
					r.closeRemoteDesktop(true)
				}
			})
		})

		r.renderSnugSearchField(c, sp, tx, st)
		r.renderSnugTabPicker(c, sp, tx, st)

		if activeTab == "all" {
			r.renderSnugSidebarAllAppsList(c, args, groups, allApps)
		} else {
			r.renderSnugSidebarRunningList(c, args, groups)
		}
	})
}

func (r *Controller) renderSnugLandscapeDetailPane(c *ui.Context, args rdSnugLibraryArgs, groups []rdRunningAppGroup) {
	sp, tx, st := args.sp, args.tx, args.st
	ui.Column(c.Key("rd-snug-detail")).Grow(1).MinWidth(0).FillHeight().
		Padding(args.padTop, args.padRight, args.padBot, 16).Gap(14).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if st.appLib.activeAppWindow != nil {
				r.renderSnugBackCapsule(c, sp, st)
			} else if st.label != "" {
				ui.Text(c, st.label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(sp.secondary).SingleLine()
			}
			ui.Box(c).Grow(1)

			if st.appLib.appModeUsed {
				rstBtn := ui.ButtonBase(c.Key("rd-app-restore-wins")).Height(30).Padding(0, 11).Radius(15).Center().
					Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppRestoreWindows())
				rstBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppRestoreWindows()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(sp.label).SingleLine()
				})
				rstBtn.OnClick(func() { r.remoteDesktopRestoreAppWindows(true) })
			}

			deskBtn := ui.ButtonBase(c.Key("rd-app-to-desktop")).Height(30).Padding(0, 12).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopViewModeDesktop())
			deskBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopViewModeDesktop()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine()
			})
			deskBtn.OnClick(func() { r.remoteDesktopSetViewMode(rdViewModeDesktop) })

			moreBtn := ui.ButtonBase(c.Key("rd-app-mobile-more")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopMoreControls())
			moreBtn.Children(func() { kit.RDMoreIcon.StandardView(c, sp.secondary) })
			moreBtn.OnClick(func() {
				r.openMobileControlSheet(c, st)
			})
		})

		r.renderSnugNoticeBanner(c, sp, tx, st)
		if rdNormalizeSearch(st.appLib.appSearch) != "" {
			r.renderSnugUnifiedSearchResults(c, sp, tx, st)
		} else if len(groups) > 0 {
			// Snug TouchHomeView.split detail pane: always displays the selected
			// running app's AppCard (with placed window sorted first).
			sel := groups[0]
			matched := false
			if st.appLib.appSelectedKey != "" {
				for _, g := range groups {
					if g.key == st.appLib.appSelectedKey {
						sel = g
						matched = true
						break
					}
				}
			}
			if !matched && st.appLib.activeAppWindow != nil {
				for _, g := range groups {
					if g.pid == st.appLib.activeAppWindow.PID {
						sel = g
						break
					}
				}
			}
			if st.appLib.activeAppWindow != nil && sel.pid == st.appLib.activeAppWindow.PID {
				sel = rdOrderGroupActiveWindowFirst(sel, st.appLib.activeAppWindow.ID)
			}
			ui.Scroll(c.Key("rd-app-right-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(10).Children(func() {
					r.renderSnugAppCard(c, sp, tx, st, sel)
					ui.Text(c, tx.RemoteDesktopAppLandscapeHint()).Padding(0, 4).FontSize(kit.FontLabel).TextColor(sp.tertiary)
				})
			})
		} else {
			msg := tx.RemoteDesktopAppEmptyRunning()
			if !st.appLib.appsLoaded && st.client != nil {
				msg = tx.RemoteDesktopAppLoading()
			}
			ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
				ui.Text(c, msg).FontSize(kit.FontReading).TextColor(sp.secondary)
			})
		}
	})
}

func (r *Controller) renderSnugLandscapeLibrary(c *ui.Context, args rdSnugLibraryArgs) {
	st := args.st
	activeTab := st.appLib.appTab
	if activeTab == "" {
		activeTab = "running"
	}
	groups := rdGroupRunningWindowsOrdered(st.windows, st.appLib.remoteApps, st.appLib.appSearch, st.appLib.appShownOrder, st.appLib.appShownWinOrder, st.appLib.appOrderLocked)
	allApps := rdFilterAllApps(st.appLib.remoteApps, st.appLib.appSearch)

	ui.Row(c).Fill().Gap(0).Children(func() {
		// Left Sidebar (SurfaceSubtle, receding one luminance level per DESIGN.md §2.3).
		r.renderSnugLandscapeSidebar(c, args, activeTab, groups, allApps)

		// Right Detail Pane (Canvas, brightest focus level per DESIGN.md §2.3).
		r.renderSnugLandscapeDetailPane(c, args, groups)
	})
}

type rdSnugConfirmArgs struct {
	sp         rdAppModePalette
	tx         locales.Messages
	st         *remoteDesktopState
	keyPrefix  string
	title      string
	confirmLbl string
	onConfirm  func()
}

// renderSnugConfirmButtons renders Snug's two-tap inline destructive confirmation
// bar ("Close this window?" / "Quit this app?" + Cancel + Danger Confirm button).
func (r *Controller) renderSnugConfirmButtons(c *ui.Context, args rdSnugConfirmArgs) {
	sp, tx, st, keyPrefix, title, confirmLbl, onConfirm :=
		args.sp, args.tx, args.st, args.keyPrefix, args.title, args.confirmLbl, args.onConfirm
	ui.Row(c.Key(keyPrefix+"-confirm")).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
		Background(sp.dangerBg).Children(func() {
		ui.Text(c, title).Grow(1).MinWidth(0).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(sp.dangerOnBg).SingleLine().Ellipsis("…")
		cancelBtn := ui.ButtonBase(c.Key(keyPrefix+"-cancel")).Height(28).Padding(0, 10).Radius(14).Center().
			Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppConfirmCancel()).Shrink(0)
		cancelBtn.Children(func() {
			ui.Text(c, tx.RemoteDesktopAppConfirmCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine()
		})
		cancelBtn.OnClick(func() {
			st.appLib.appConfirmKind = ""
			st.appLib.appConfirmKey = ""
			r.host.InvalidateAllWindows()
		})

		okBtn := ui.ButtonBase(c.Key(keyPrefix+"-ok")).Height(28).Padding(0, 12).Radius(14).Center().
			Background(sp.danger).Label(confirmLbl).Shrink(0)
		okBtn.Children(func() {
			ui.Text(c, confirmLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.tintOnSolid).SingleLine()
		})
		okBtn.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			onConfirm()
		})
	})
}

// renderSnugAppCard renders one Snug TouchAppCard styled with Kong's SurfaceRaised
// card, 13pt radius (DESIGN.md Fibonacci ladder), hairline borders, and theme Accent.
func (r *Controller) renderSnugPlacedWindowControls(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, w kongproto.RemoteHostWindow) {
	zoomable := st.appStage.activeAppZoomable || rdIsZoomableApp(w.BundleID)
	ui.Row(c.Key("rd-snug-placed-controls")).FillWidth().Padding(0, 13, 10, 13).Gap(8).AlignItems(ui.Center).Children(func() {
		if zoomable {
			canSmaller := st.appStage.activeAppZoom > -4
			canLarger := st.appStage.activeAppZoom < 8
			zOut := ui.ButtonBase(c.Key("rd-snug-zoom-out")).Height(30).Padding(0, 12).Radius(8).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppZoomSmaller()).Disabled(!canSmaller)
			zOutCol := sp.label
			if !canSmaller {
				zOutCol = sp.tertiary
			}
			zOut.Children(func() {
				ui.Text(c, "A−").FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(zOutCol).SingleLine()
			})
			zOut.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				r.remoteDesktopRunWindowAction(w.PID, w.ID, "zoom_out")
			})

			zoomLabel := tx.RemoteDesktopAppZoomDefault()
			if st.appStage.activeAppZoom > 0 {
				zoomLabel = fmt.Sprintf(tx.RemoteDesktopAppZoomLevel(), fmt.Sprintf("+%d", st.appStage.activeAppZoom))
			} else if st.appStage.activeAppZoom < 0 {
				zoomLabel = fmt.Sprintf(tx.RemoteDesktopAppZoomLevel(), fmt.Sprintf("%d", st.appStage.activeAppZoom))
			}
			ui.Text(c, zoomLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(sp.secondary).SingleLine()

			zIn := ui.ButtonBase(c.Key("rd-snug-zoom-in")).Height(30).Padding(0, 12).Radius(8).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppZoomLarger()).Disabled(!canLarger)
			zInCol := sp.label
			if !canLarger {
				zInCol = sp.tertiary
			}
			zIn.Children(func() {
				ui.Text(c, "A+").FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(zInCol).SingleLine()
			})
			zIn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				r.remoteDesktopRunWindowAction(w.PID, w.ID, "zoom_in")
			})
		}

		ui.Box(c).Grow(1)

		putBack := ui.ButtonBase(c.Key("rd-snug-put-back")).Height(30).Padding(0, 12).Radius(8).Center().
			Background(sp.cardBg).Border(0.5, sp.tintBorder).Label(tx.RemoteDesktopAppPutBack())
		putBack.Children(func() {
			ui.Text(c, tx.RemoteDesktopAppPutBack()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.tintOnBg).SingleLine()
		})
		putBack.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			r.remoteDesktopRunWindowAction(w.PID, w.ID, "put_back")
		})
	})
}

func (r *Controller) renderSnugAppWindowRow(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, w kongproto.RemoteHostWindow, idx int, isQuitting bool) {
	winKey := fmt.Sprintf("%d", w.ID)
	isOnScreen := st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.ID == w.ID
	confirmingClose := st.appLib.appConfirmKind == "close" && st.appLib.appConfirmKey == winKey
	_, isClosing := st.appStage.appClosingWinIDs[w.ID]

	ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 14).Background(sp.sep)

	title := strings.TrimSpace(w.Title)
	if title == "" {
		title = w.AppName
	}

	rowBg := ui.Transparent
	if isOnScreen {
		rowBg = sp.tintBg
	}

	ui.Column(c.Key(fmt.Sprintf("rd-app-win-%d-%d", w.ID, idx))).FillWidth().Background(rowBg).Children(func() {
		ui.Row(c).FillWidth().MinHeight(46).Padding(8, 13).Gap(8).AlignItems(ui.Center).Children(func() {
			mainBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-app-win-open-%d-%d", w.ID, idx))).
				Grow(1).MinWidth(0).AlignItems(ui.Start).Label(title).Disabled(isQuitting || isClosing)
			mainBtn.Children(func() {
				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).Shrink(1).MinWidth(0).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(sp.label).SingleLine().Ellipsis("…")
						if isOnScreen {
							ui.Box(c).Height(18).Padding(0, 7).Radius(8).Center().Shrink(0).
								Background(sp.tint).Children(func() {
								ui.Text(c, tx.RemoteDesktopAppOnScreenTag()).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(sp.tintOnSolid).SingleLine()
							})
						}
						if w.Minimized {
							ui.Box(c).Height(18).Padding(0, 7).Radius(8).Center().Shrink(0).
								Background(sp.pillBg).Border(0.5, sp.sep).Children(func() {
								ui.Text(c, tx.RemoteDesktopAppMinimizedTag()).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(sp.secondary).SingleLine()
							})
						}
					})
					ui.Text(c, fmt.Sprintf("%d × %d", w.Width, w.Height)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(sp.tertiary).SingleLine()
				})
			})
			mainBtn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				if isOnScreen {
					r.remoteDesktopReturnToPlaced()
				} else {
					r.remoteDesktopFocusAppWindow(w)
				}
			})

			if isClosing {
				ui.Text(c, tx.RemoteDesktopAppClosing()).FontSize(kit.FontCaption).TextColor(sp.secondary).SingleLine().Shrink(0)
			} else {
				cls := ui.ButtonBase(c.Key(fmt.Sprintf("rd-app-win-close-%d-%d", w.ID, idx))).
					Size(28, 28).Radius(14).Center().Background(sp.pillBg).Label(tx.RemoteDesktopAppCloseWindow()).Shrink(0).Disabled(isQuitting)
				if confirmingClose {
					cls.Background(sp.dangerBg)
				}
				cls.Children(func() {
					icCol := sp.secondary
					if confirmingClose {
						icCol = sp.dangerOnBg
					}
					kit.CloseIcon.StandardView(c, icCol)
				})
				cls.OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					if confirmingClose {
						st.appLib.appConfirmKind = ""
						st.appLib.appConfirmKey = ""
					} else {
						st.appLib.appConfirmKind = "close"
						st.appLib.appConfirmKey = winKey
					}
					r.host.InvalidateAllWindows()
				})
			}
		})

		// PlacedControls directly under the active on-screen window:
		// Zoom controls ([A−] [Default / Text +2] [A+]) ONLY for zoomable apps
		// (Snug TouchAppCard PlacedControls), plus [Put Back].
		if isOnScreen && !confirmingClose {
			r.renderSnugPlacedWindowControls(c, sp, tx, st, w)
		}

		if confirmingClose {
			r.renderSnugConfirmButtons(c, rdSnugConfirmArgs{
				sp: sp, tx: tx, st: st, keyPrefix: "rd-close-" + winKey,
				title: tx.RemoteDesktopAppConfirmCloseTitle(), confirmLbl: tx.RemoteDesktopAppConfirmCloseBtn(),
				onConfirm: func() { r.remoteDesktopRunWindowAction(w.PID, w.ID, "close") },
			})
		}
	})
}

func (r *Controller) renderSnugAppCard(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, grp rdRunningAppGroup) {
	bmp := r.remoteDesktopAppIconBitmap(st, grp.key, grp.iconPNG)
	confirmingQuit := st.appLib.appConfirmKind == "quit" && st.appLib.appConfirmKey == grp.key
	quitStarted, isQuitting := st.appStage.appQuittingPIDs[grp.pid]
	canForceQuit := isQuitting && time.Since(quitStarted) >= 8*time.Second

	ui.Column(c.Key("rd-app-card-"+grp.key)).FillWidth().Radius(13).Clip().
		Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
		// App Card Header (tapping app icon/name follows Snug AppList.action:
		// pulls frontmost window if open, or opens the app if running with 0 windows).
		ui.Row(c).FillWidth().Padding(11, 13).Gap(10).AlignItems(ui.Center).Children(func() {
			headBtn := ui.ButtonBase(c.Key("rd-app-head-" + grp.key)).Grow(1).MinWidth(0).AlignItems(ui.Start).Label(grp.appName).Disabled(isQuitting)
			headBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					renderSnugAppIcon(c, sp, grp.appName, bmp, 30)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, grp.appName).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine().Ellipsis("…")
						subText := tx.RemoteDesktopAppNoWindows()
						switch len(grp.windows) {
						case 0:
							subText = tx.RemoteDesktopAppNoWindows()
						case 1:
							subText = tx.RemoteDesktopAppOneWindow()
						default:
							subText = fmt.Sprintf(tx.RemoteDesktopAppWindowCount(), len(grp.windows))
						}
						if isQuitting {
							subText = tx.RemoteDesktopAppQuitting()
						}
						ui.Text(c, subText).FontSize(kit.FontCaption).TextColor(sp.secondary).SingleLine()
					})
				})
			})
			headBtn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				if len(grp.windows) > 0 {
					r.remoteDesktopFocusAppWindow(grp.windows[0])
				} else {
					r.remoteDesktopOpenRemoteApp(kongproto.RemoteHostApp{
						Name:     grp.appName,
						BundleID: grp.bundleID,
						Path:     grp.path,
						Running:  true,
						PID:      grp.pid,
					})
				}
			})

			if canForceQuit {
				fqBtn := ui.ButtonBase(c.Key("rd-app-force-quit-"+grp.key)).Height(26).Padding(0, 10).Radius(13).Center().
					Background(sp.danger).Label(tx.RemoteDesktopAppForceQuit()).Shrink(0)
				fqBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppForceQuit()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.tintOnSolid).SingleLine()
				})
				fqBtn.OnClick(func() {
					kit.PlayTouchHapticLight(c)
					r.remoteDesktopRunWindowAction(grp.pid, 0, "force_quit")
				})
			} else if !isQuitting {
				newBtn := ui.ButtonBase(c.Key("rd-app-new-"+grp.key)).Height(26).Padding(0, 9).Radius(13).Center().
					Background(sp.pillBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppNewWindow()).Shrink(0)
				newBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppNewWindow()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(sp.label).SingleLine()
				})
				newBtn.OnClick(func() {
					kit.PlayTouchHapticLight(c)
					r.remoteDesktopNewAppWindow(grp)
				})

				if rdCanQuitApp(grp.bundleID) {
					quitBtn := ui.ButtonBase(c.Key("rd-app-quit-"+grp.key)).Height(26).Padding(0, 9).Radius(13).Center().
						Background(sp.dangerBg).Label(tx.RemoteDesktopAppQuit()).Shrink(0)
					quitBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopAppQuit()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.dangerOnBg).SingleLine()
					})
					quitBtn.OnClick(func() {
						kit.PlayTouchHapticSelection(c)
						if confirmingQuit {
							st.appLib.appConfirmKind = ""
							st.appLib.appConfirmKey = ""
						} else {
							st.appLib.appConfirmKind = "quit"
							st.appLib.appConfirmKey = grp.key
						}
						r.host.InvalidateAllWindows()
					})
				}
			}
		})

		if confirmingQuit && !isQuitting && rdCanQuitApp(grp.bundleID) {
			r.renderSnugConfirmButtons(c, rdSnugConfirmArgs{
				sp: sp, tx: tx, st: st, keyPrefix: "rd-quit-" + grp.key,
				title: tx.RemoteDesktopAppConfirmQuitTitle(), confirmLbl: tx.RemoteDesktopAppQuit(),
				onConfirm: func() { r.remoteDesktopRunWindowAction(grp.pid, 0, "quit") },
			})
		}

		// Window Rows separated by inset hairlines.
		for idx, win := range grp.windows {
			r.renderSnugAppWindowRow(c, sp, tx, st, win, idx, isQuitting)
		}
	})
}
