package remotedesktop

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// renderSnugAllAppsSpringBoard renders Snug's 4-column iOS SpringBoard icon grid
// OR A-Z + # Mandarin Pinyin grouped list (Snug AppList.grouped / TouchSearchPage).
func (r *Controller) renderSnugAllAppsSpringBoard(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, availW float32, cols int) {
	filtered := rdFilterAllApps(st.appLib.remoteApps, st.appLib.appSearch)
	if len(filtered) == 0 {
		msg := tx.RemoteDesktopAppEmptyAll()
		if !st.appLib.appsLoaded && st.client != nil {
			msg = tx.RemoteDesktopAppLoading()
		}
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(13.5).TextColor(sp.secondary)
		})
		return
	}
	if cols < 3 {
		cols = 4
	}
	const gap = float32(10)
	tileW := (availW - gap*float32(cols-1)) / float32(cols)
	if tileW < 64 {
		tileW = 64
	}
	iconSize := min(float32(56), max(float32(44), tileW*0.66))

	sc := ui.Scroll(c.Key("rd-app-all-scroll")).TrackScroll(&st.appStage.appAllScroll).Grow(1).FillWidth().MinHeight(0)
	scViewH := sc.LayoutBounds().H
	sc.Children(func() {
		ui.Column(c).FillWidth().Gap(12).Padding(2, 0, 16, 0).Children(func() {
			// Compact Grid / A–Z toggle row at top of All Apps.
			ui.Row(c.Key("rd-all-view-toggle")).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(6).Children(func() {
				togglePill := func(key, lbl string, active bool, onClick func()) {
					b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 10).Radius(12).Center().
						Label(lbl).AccessSelected(active)
					fg := sp.secondary
					if active {
						b.Background(sp.tintBg).Border(0.5, sp.tintBorder)
						fg = sp.tintOnBg
					} else {
						b.Background(sp.fieldBg).Border(0.5, sp.sep)
					}
					b.Children(func() {
						ui.Text(c, lbl).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
					})
					b.OnClick(onClick)
				}
				togglePill("rd-all-mode-grid", tx.RemoteDesktopAppListGrid(), !st.appStage.appAllAZMode, func() {
					kit.PlayTouchHapticSelection(c)
					st.appStage.appAllAZMode = false
					r.host.InvalidateAllWindows()
				})
				togglePill("rd-all-mode-az", tx.RemoteDesktopAppListAZ(), st.appStage.appAllAZMode, func() {
					kit.PlayTouchHapticSelection(c)
					st.appStage.appAllAZMode = true
					r.host.InvalidateAllWindows()
				})
			})

			if st.appStage.appAllAZMode {
				r.renderSnugAllAppsAZList(c, sp, tx, st, filtered, scViewH)
				return
			}
			r.renderSnugAllAppsGrid(c, sp, st, rdAllAppsGridArgs{
				apps:     filtered,
				cols:     cols,
				gap:      gap,
				tileW:    tileW,
				iconSize: iconSize,
				scViewH:  scViewH,
			})
		})
	})
}

func (r *Controller) renderSnugAllAppsAZList(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, filtered []kongproto.RemoteHostApp, scViewH float32) {
	// Snug TouchSearchPage empty-query A–Z + # Mandarin Pinyin grouped list.
	winCountByBundle := map[string]int{}
	for _, w := range st.windows {
		if w.Width >= 80 && w.Height >= 60 && w.BundleID != "" {
			winCountByBundle[strings.ToLower(w.BundleID)]++
		}
	}
	letterGroups := rdGroupAppsByLetter(filtered)
	renderLetterGroup := func(lgIdx int) {
		lg := letterGroups[lgIdx]
		ui.Text(c, lg.Letter).Padding(2, 4, 0, 4).FontSize(11.5).FontWeight(700).TextColor(sp.secondary)
		ui.Column(c.Key("rd-az-card-"+lg.Letter)).FillWidth().Radius(13).Clip().
			Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
			for idx, item := range lg.Apps {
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
					sub = rdWindowCountSummary(tx, winCountByBundle[strings.ToLower(ap.BundleID)])
				}
				rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-az-app-%s-%d-%s", lg.Letter, idx, iconKey))).
					FillWidth().Padding(9, 13).AlignItems(ui.Start).Label(ap.Name).Disabled(isQuitting)
				rowBtn.Children(func() {
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
						renderSnugAppIcon(c, sp, ap.Name, bmp, 30)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, ap.Name).FontSize(14).FontWeight(500).TextColor(sp.label).SingleLine().Ellipsis("…")
							ui.Text(c, sub).FontSize(11.5).TextColor(sp.secondary).SingleLine()
						})
						if ap.Running {
							ui.Box(c).Size(6, 6).Radius(3).Background(sp.green).Shrink(0)
						}
					})
				})
				rowBtn.OnClick(func() {
					kit.PlayTouchHapticLight(c)
					r.remoteDesktopOpenRemoteApp(ap)
				})
			}
		})
	}
	if len(filtered) > 40 && scViewH > 0 {
		kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
			CacheKey:  "rd-az-vchunk",
			KeySig:    st.appLib.appSearch + "-" + strconv.Itoa(len(filtered)),
			Total:     len(letterGroups),
			ChunkSize: 1,
			ScrollY:   st.appStage.appAllScroll.Y,
			SectionY:  38,
			ViewH:     scViewH,
			Gap:       12,
			FillWidth: true,
			EstRowH: func(lgIdx int) float32 {
				return 24 + float32(len(letterGroups[lgIdx].Apps))*49
			},
			RenderRow: renderLetterGroup,
		})
		return
	}
	for lgIdx := range letterGroups {
		renderLetterGroup(lgIdx)
	}
}

type rdAllAppsGridArgs struct {
	apps     []kongproto.RemoteHostApp
	cols     int
	gap      float32
	tileW    float32
	iconSize float32
	scViewH  float32
}

func (r *Controller) renderSnugAllAppsGrid(c *ui.Context, sp rdAppModePalette, st *remoteDesktopState, args rdAllAppsGridArgs) {
	filtered, cols, gap, tileW, iconSize, scViewH := args.apps, args.cols, args.gap, args.tileW, args.iconSize, args.scViewH
	numRows := (len(filtered) + cols - 1) / cols
	type rdGridRowMetricKey struct{}
	gm := ui.Local(c.Root(), rdGridRowMetricKey{}, func() float32 { return 0 })
	gridRowH := *gm
	if gridRowH < iconSize+24 {
		gridRowH = iconSize + 36
	}
	firstRow, lastRow := 0, numRows
	var topPadH, botPadH float32
	if numRows > 10 && scViewH > 0 {
		var active bool
		firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(st.appStage.appAllScroll.Y, scViewH, 38, gridRowH, 12, numRows, max(float32(260), scViewH*0.6))
		if active && firstRow == lastRow && topPadH > 0 {
			ui.Box(c.Key("rd-sb-vpad-all")).FillWidth().Height(topPadH).Shrink(0)
			return
		}
	}
	if topPadH > 0 {
		ui.Box(c.Key("rd-sb-vpad-top")).FillWidth().Height(topPadH).Shrink(0)
	}
	measured := false
	for rowIdx := firstRow; rowIdx < lastRow; rowIdx++ {
		start := rowIdx * cols
		end := min(len(filtered), start+cols)
		rowEl := ui.Row(c.Key(fmt.Sprintf("rd-sb-row-%d", start))).FillWidth().Gap(gap).AlignItems(ui.Start)
		rowEl.Children(func() {
			for idx := start; idx < end; idx++ {
				appEntry := filtered[idx]
				iconKey := appEntry.BundleID
				if iconKey == "" {
					iconKey = appEntry.Name
				}
				bmp := r.remoteDesktopAppIconBitmap(st, iconKey, appEntry.IconPNG)
				_, isQuitting := st.appStage.appQuittingPIDs[appEntry.PID]
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-all-app-%d-%s", idx, iconKey))).
					Width(tileW).Padding(4, 2).Radius(12).Label(appEntry.Name).Disabled(isQuitting)
				if btn.Hovered() || btn.Pressed() {
					btn.Background(sp.pillBg)
				}
				btn.Children(func() {
					ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						renderSnugAppIcon(c, sp, appEntry.Name, bmp, iconSize)
						ui.Text(c, appEntry.Name).FontSize(11.5).FontWeight(500).TextColor(sp.label).
							SingleLine().MaxWidth(tileW - 4).Ellipsis("…")
						if appEntry.Running {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(sp.green)
						} else {
							ui.Box(c).Size(5, 5)
						}
					})
				})
				btn.OnClick(func() {
					kit.PlayTouchHapticLight(c)
					r.remoteDesktopOpenRemoteApp(appEntry)
				})
			}
		})
		if !measured {
			if h := rowEl.LayoutBounds().H; h >= iconSize+20 && h <= iconSize+80 {
				*gm = h
				measured = true
			}
		}
	}
	if botPadH > 0 {
		ui.Box(c.Key("rd-sb-vpad-bot")).FillWidth().Height(botPadH).Shrink(0)
	}
}

// renderRDAppModeHomeBar renders the docked bottom HomeBarView when viewing
// a placed Mac app window on iPhone / iPad, following Kong's active theme palette.
func (r *Controller) renderRDAppModeHomeBar(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages, isMobile bool) {
	st := r.remoteDesktopState()
	sp := rdAppModeColors(p, c.Theme().Dark)
	_, right, bottom, left := c.SafeArea()
	botPad := max(float32(6), bottom)
	sideLeft := max(float32(12), left+8)
	sideRight := max(float32(12), right+8)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""

	label := tx.RemoteDesktopAppBackToLibrary()
	if st.appLib.activeAppWindow != nil && strings.TrimSpace(st.appLib.activeAppWindow.AppName) != "" {
		label = strings.TrimSpace(st.appLib.activeAppWindow.AppName)
	}

	ui.Row(c.Key("rd-app-home-bar-wrap")).FillWidth().Shrink(0).
		Height(40+botPad).Padding(4, sideRight, botPad, sideLeft).AlignItems(ui.Center).
		Background(sp.homeBarBg).BorderWidth(0.5, 0, 0, 0).BorderColor(sp.sep).Children(func() {
		// Left: Lossless Snapshot Camera button.
		camBtn := ui.ButtonBase(c.Key("rd-snug-home-camera")).Size(34, 32).Radius(16).Center().
			Label(tx.RemoteDesktopAppSnapshot()).Shrink(0)
		if camBtn.Pressed() || camBtn.Hovered() {
			camBtn.Background(sp.pillBg)
		}
		camBtn.Children(func() { kit.RDCameraIcon.StandardView(c, sp.secondary) })
		camBtn.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			r.remoteDesktopTakeLosslessSnapshot()
		})

		// Center: Grabber + App Name (tap OR swipe up >= 12pt returns to App Library, Snug HomeBarView).
		centerBtn := ui.ButtonBase(c.Key("rd-app-home-bar")).Grow(1).Height(34).Radius(13).Center().
			Label(tx.RemoteDesktopAppLibraryTitle())
		if centerBtn.Pressed() || centerBtn.Hovered() {
			centerBtn.Background(sp.pillBg)
		}
		centerBtn.Children(func() {
			ui.Column(c).Gap(2).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(36, 3.5).Radius(2).Background(sp.homeGrabber)
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					kit.RDChevronUpIcon.StandardView(c, sp.secondary).Shrink(0)
					ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(sp.label).SingleLine().MaxWidth(170).Ellipsis("…")
				})
			})
		})
		centerBtn.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				st.appStage.homeBarSwipeActive = true
				st.appStage.homeBarSwipeStartY = ev.Y
				return true
			case ui.InputPointerMove:
				if st.appStage.homeBarSwipeActive && (st.appStage.homeBarSwipeStartY-ev.Y) >= 12 {
					st.appStage.homeBarSwipeActive = false
					kit.PlayTouchHapticSelection(c)
					r.remoteDesktopOpenAppLibrary(st)
					r.syncRemoteDesktopNativeInteraction()
					r.host.InvalidateAllWindows()
					return true
				}
				return st.appStage.homeBarSwipeActive
			case ui.InputPointerUp:
				if st.appStage.homeBarSwipeActive {
					st.appStage.homeBarSwipeActive = false
					kit.PlayTouchHapticSelection(c)
					r.remoteDesktopOpenAppLibrary(st)
					r.syncRemoteDesktopNativeInteraction()
					r.host.InvalidateAllWindows()
					return true
				}
				return false
			}
			return false
		})
		// Keep OnClick wired for keyboard/accessibility/ui.Tester activation.
		centerBtn.OnClick(func() {
			st.appStage.homeBarSwipeActive = false
			kit.PlayTouchHapticSelection(c)
			r.remoteDesktopOpenAppLibrary(st)
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
		})

		// Right: Keyboard + More (⋯) buttons.
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			kbBtn := ui.ButtonBase(c.Key("rd-snug-home-kb")).Size(34, 32).Radius(16).Center().
				Label(tx.RemoteDesktopKeyboard()).Disabled(!controlling)
			kbCol := sp.secondary
			if !controlling {
				kbCol = sp.tertiary
			} else if kbBtn.Pressed() || kbBtn.Hovered() {
				kbBtn.Background(sp.pillBg)
			}
			kbBtn.Children(func() { kit.RDKeyboardIcon.StandardView(c, kbCol) })
			kbBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.softKB.keyboardOpen = !st.softKB.keyboardOpen
				if st.softKB.keyboardOpen {
					st.menusA.mobileSheetOpen = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(true)
					} else {
						st.softKB.kbPendingFocus = true
						st.softKB.kbFocusBind = true
					}
				} else {
					st.softKB.kbFocusBind = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(false)
					} else {
						r.host.BlurFocusedInputs(c)
					}
				}
				r.host.InvalidateAllWindows()
			})

			moreBtn := ui.ButtonBase(c.Key("rd-snug-home-more")).Size(34, 32).Radius(16).Center().
				Label(tx.RemoteDesktopMoreControls())
			if moreBtn.Pressed() || moreBtn.Hovered() {
				moreBtn.Background(sp.pillBg)
			}
			moreBtn.Children(func() { kit.RDMoreIcon.StandardView(c, sp.secondary) })
			moreBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.menusA.mobileSheetOpen = !st.menusA.mobileSheetOpen
				r.host.InvalidateAllWindows()
			})
		})
	})
}

// MARK: - Desktop Mode WindowSpot & Bring / Put Back (Snug WindowSpot + Desk.bring)

type rdWindowSpotKind int

const (
	rdSpotHidden rdWindowSpotKind = iota
	rdSpotOnThisDisplay
	rdSpotOtherDisplay
	rdSpotFullScreen
)

// rdWindowSpot implements Snug WindowSpot.init(frame:shown:displays:): classifies
// where a window lives relative to the currently streamed display using its center
// point in global display coordinates.
func rdWindowSpot(w kongproto.RemoteHostWindow, displays []kongproto.RemoteHostDisplay, currentDisplayID uint32) (rdWindowSpotKind, string) {
	if w.Minimized || w.Width <= 0 || w.Height <= 0 {
		return rdSpotHidden, ""
	}
	cx := w.X + float64(w.Width)*0.5
	cy := w.Y + float64(w.Height)*0.5
	var host *kongproto.RemoteHostDisplay
	for i := range displays {
		d := &displays[i]
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if cx >= d.X && cx < d.X+float64(d.Width) && cy >= d.Y && cy < d.Y+float64(d.Height) {
			host = d
			break
		}
	}
	if host == nil {
		return rdSpotHidden, ""
	}
	if w.IsOnScreen {
		if currentDisplayID != 0 && host.ID == currentDisplayID {
			return rdSpotOnThisDisplay, host.Name
		}
		return rdSpotOtherDisplay, host.Name
	}
	if math.Abs(w.X-host.X) <= 2 && math.Abs(w.Y-host.Y) <= 2 &&
		math.Abs(float64(w.Width-host.Width)) <= 2 && math.Abs(float64(w.Height-host.Height)) <= 2 {
		return rdSpotFullScreen, host.Name
	}
	return rdSpotHidden, ""
}

func rdWindowSpotLabel(tx locales.Messages, spot rdWindowSpotKind, displayName string) string {
	switch spot {
	case rdSpotOnThisDisplay:
		return tx.RemoteDesktopWindowSpotHere()
	case rdSpotFullScreen:
		return tx.RemoteDesktopWindowSpotFullScreen()
	case rdSpotOtherDisplay:
		if strings.TrimSpace(displayName) != "" {
			return strings.TrimSpace(displayName)
		}
		return tx.RemoteDesktopWindowSpotOther()
	default:
		return tx.RemoteDesktopWindowSpotHidden()
	}
}

type rdDesktopWindowRowOpts struct {
	key              string
	ch               rdChromePalette
	tx               locales.Messages
	title            string
	spotLabel        string
	selected         bool
	disabled         bool
	canBring         bool
	brought          bool
	onThisDisplay    bool
	onViewOnly       func()
	onBringOrPutBack func()
}

// rdDesktopWindowRow renders a Desktop Mode window picker item with Snug's
// WindowSpot subtitle and one-tap "Bring here" / "Put Back" action button.
func (r *Controller) rdDesktopWindowRow(c *ui.Context, o rdDesktopWindowRowOpts) {
	key, ch, tx, title, spotLabel, selected, disabled, canBring, brought, onThisDisplay, onViewOnly, onBringOrPutBack :=
		o.key, o.ch, o.tx, o.title, o.spotLabel, o.selected, o.disabled, o.canBring, o.brought, o.onThisDisplay, o.onViewOnly, o.onBringOrPutBack
	ui.Row(c.Key(key + "-wrap")).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
		btn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).MinHeight(34).Padding(6, 8).Radius(8).
			AlignItems(ui.Center).Label(title).Disabled(disabled).AccessSelected(selected)
		if selected {
			btn.Background(ch.pillHover)
		} else if btn.Hovered() {
			btn.Background(ch.pillBg)
		}
		btn.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					if spotLabel != "" {
						ui.Text(c, spotLabel).FontSize(10.5).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					}
				})
				if selected {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald).Shrink(0)
				}
			})
		})
		btn.OnClick(onViewOnly)

		if canBring && (brought || !onThisDisplay) {
			actLbl := tx.RemoteDesktopWindowBring()
			actKey := key + "-bring"
			if brought {
				actLbl = tx.RemoteDesktopAppPutBack()
				actKey = key + "-putback"
			}
			act := ui.ButtonBase(c.Key(actKey)).Height(26).Padding(0, 9).Radius(7).Center().Shrink(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(actLbl).Disabled(disabled)
			if act.Hovered() {
				act.Background(ch.pillHover)
			}
			act.Children(func() {
				col := ch.accent
				if brought {
					col = ch.fgPrimary
				}
				ui.Text(c, actLbl).FontSize(11).FontWeight(600).TextColor(col).SingleLine()
			})
			act.OnClick(onBringOrPutBack)
		}
	})
}

// remoteDesktopBringDesktopWindow implements Snug Desk.bring: centers a window
// from another display/Space onto the currently streamed Desktop Mode display
// without resizing or zooming, recording it for one-tap Put Back or disconnect restore.
func (r *Controller) remoteDesktopBringDesktopWindow(win kongproto.RemoteHostWindow, displayID uint32) {
	st := r.remoteDesktopState()
	if st.appStage.desktopBroughtWinIDs == nil {
		st.appStage.desktopBroughtWinIDs = map[uint32]bool{}
	}
	st.appStage.desktopBroughtWinIDs[win.ID] = true
	r.host.InvalidateAllWindows()
	if st.client == nil || win.PID <= 0 || win.ID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	action := "bring"
	if displayID != 0 {
		action = fmt.Sprintf("bring:%d", displayID)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       win.PID,
			"window_id": win.ID,
			"action":    action,
		}, nil)
		cancel()
		if err != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.desktopBroughtWinIDs, win.ID)
			})
			return
		}
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		rCtx, rCancel := context.WithTimeout(context.Background(), 4*time.Second)
		if _, wErr := client.Call(rCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); wErr == nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.windows = winOut.Windows
			})
		}
		rCancel()
	}()
}

// remoteDesktopPutBackDesktopWindow implements Snug Desk.putBackBrought: returns
// a previously brought Desktop Mode window to its original display/position.
func (r *Controller) remoteDesktopPutBackDesktopWindow(win kongproto.RemoteHostWindow) {
	st := r.remoteDesktopState()
	delete(st.appStage.desktopBroughtWinIDs, win.ID)
	r.host.InvalidateAllWindows()
	if st.client == nil || win.PID <= 0 || win.ID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       win.PID,
			"window_id": win.ID,
			"action":    "put_back",
		}, nil)
		cancel()
		if err != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.desktopBroughtWinIDs == nil {
					cur.appStage.desktopBroughtWinIDs = map[uint32]bool{}
				}
				cur.appStage.desktopBroughtWinIDs[win.ID] = true
			})
			return
		}
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopAppToastRestored())
		})
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		rCtx, rCancel := context.WithTimeout(context.Background(), 4*time.Second)
		if _, wErr := client.Call(rCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); wErr == nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.windows = winOut.Windows
			})
		}
		rCancel()
	}()
}
