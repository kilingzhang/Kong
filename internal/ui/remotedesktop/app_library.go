package remotedesktop

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The app library: the computer's apps and their windows, in the place of its
// picture.

// rdLibrary is what the parts of the library share.
type rdLibrary struct {
	r  *Controller
	st *remoteDesktopState
	sp rdAppModePalette
	tx locales.Messages
	// open are the running apps with their windows, and apps all of the
	// computer's, both as far as they match what is searched for.
	open func() []rdRunningAppGroup
	apps func() []kongproto.RemoteHostApp
}

const (
	rdLibraryEdge = float32(14)
	// rdLibraryWide is the width from which the apps stand beside their windows.
	rdLibraryWide = float32(680)
	// rdLibraryColumns is how many apps stand side by side, rdLibraryGap apart.
	rdLibraryColumns = 4
	rdLibraryGap     = float32(10)
	// rdForceQuitAfter is how long an app may take to quit by itself.
	rdForceQuitAfter = 8 * time.Second
)

// renderRDAppLibrary shows all of the computer's apps in the place of its
// picture. The bar below leads away from it.
func (r *Controller) renderRDAppLibrary(p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	c, lib := ui.Current(), &st.appLib
	l := rdLibrary{r: r, st: st, sp: rdAppModeColors(p, kit.IsDark()), tx: tx,
		open: live.Memo(func() []rdRunningAppGroup {
			return rdGroupRunningWindowsOrdered(st.windows, lib.remoteApps, lib.appSearch, lib.appShownOrder, lib.appShownWinOrder, lib.appOrderLocked)
		}),
		apps: live.Memo(func() []kongproto.RemoteHostApp { return rdFilterAllApps(lib.remoteApps, lib.appSearch) }),
	}
	page := ui.Box().Key("rd-app-library-overlay").Style(rdCover(), s.Background(l.sp.bg)).OnClick(func() {})
	width := func() float32 {
		if w := page.Size().Get().Width; w > 0 {
			return w
		}
		return c.Size().Get().Width
	}
	page.Children(func() {
		ui.Show(func() bool { return width() >= rdLibraryWide }, func() { l.wide(width) }, func() { l.narrow(width) })
	})
}

// low is the room below the apps, which the words about a locked computer take.
func (l rdLibrary) low() s.Attr {
	return s.PaddingBottom(live.Of(func() float32 {
		if l.st.saysLocked() {
			return rdLockBannerRoom
		}
		return 0
	}))
}

func (l rdLibrary) searching() bool { return rdNormalizeSearch(l.st.appLib.appSearch) != "" }
func (l rdLibrary) showsAll() bool  { return l.st.appLib.appTab == "all" }
func (l rdLibrary) placed() bool    { return l.st.appLib.activeAppWindow != nil }

// ask has a card ask whether to close a window or quit an app, or ask no more.
func (l rdLibrary) ask(kind, key string) {
	l.st.appLib.appConfirmKind, l.st.appLib.appConfirmKey = kind, key
}

func (l rdLibrary) asks(kind, key string) bool {
	return l.st.appLib.appConfirmKind == kind && l.st.appLib.appConfirmKey == key
}

// empty says that there is nothing to show, or not yet.
func (l rdLibrary) empty(size float32, text string) {
	ui.Box().Style(s.Grow(1), s.Width(s.Fill), rdCenter()).Children(func() {
		ui.Text(live.Of(func() string {
			if !l.st.appLib.appsLoaded && l.st.client != nil {
				return l.tx.RemoteDesktopAppLoading()
			}
			return text
		})).Style(s.FontSize(size), s.TextColor(l.sp.secondary))
	})
}

func (l rdLibrary) heading(text string, top float32) {
	ui.Text(text).Style(s.Padding(top, 4, 0, 4), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(l.sp.secondary))
}

func (l rdLibrary) scroll(key string, at *ui.ScrollState) ui.Element {
	return ui.ScrollView().Key(key).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).TrackScroll(at)
}

func (l rdLibrary) card(key string) ui.Element {
	return ui.Column().Key(key).Style(s.Width(s.Fill), s.Radius(13), s.Overflow(s.Clip), s.Background(l.sp.cardBg), rdRim(l.sp.sep))
}

// rule is the hairline between two lines of a card.
func (l rdLibrary) rule(inset float32) {
	ui.Box().Style(s.Height(.5), s.NoShrink(true), s.MarginLeft(inset), s.Background(l.sp.sep))
}

// pill is a small round button with words on it.
func (l rdLibrary) pill(key, label string, h, pad float32, look s.Attr, press func()) ui.Element {
	return ui.ButtonBase().Key(key).Label(label).Style(s.Height(h), s.Padding(0, pad), s.Radius(h/2), rdCenter(), s.NoShrink(true), look).
		OnClick(press).Children(func() { ui.Text(label).Style(s.SingleLine(true)) })
}

func (l rdLibrary) words(size float32, weight s.Weight, col, ground, rim s.Color) s.Attr {
	return s.Of(s.FontSize(size), s.FontWeight(weight), s.TextColor(col), s.Background(ground), rdRim(rim))
}

// round is a button with only an icon.
func (l rdLibrary) round(key, label string, size float32, icon *kit.IconRef, press func()) ui.Element {
	return ui.ButtonBase().Key(key).Label(label).Style(rdSize(size, size), s.Radius(size/2), rdCenter(), s.NoShrink(true), s.Background(l.sp.pillBg), s.TextColor(l.sp.secondary)).
		OnClick(press).Children(func() { icon.StandardView(s.Color{}) })
}

func (l rdLibrary) refresh(size float32) {
	l.round("rd-app-refresh", l.tx.RemoteDesktopAppRefresh(), size, &kit.RefreshIcon, func() {
		kit.PlayTouchHapticLight()
		l.r.remoteDesktopRefreshAppLibrary()
	}).Disabled(live.Of(func() bool { return l.st.appLib.appsLoading })).Style(s.Background(l.sp.cardBg), rdRim(l.sp.sep))
}

// back leads to the window that is on the screen.
func (l rdLibrary) back() {
	name := live.Of(func() string {
		if at := l.st.appLib.activeAppWindow; at != nil && strings.TrimSpace(at.AppName) != "" {
			return strings.TrimSpace(at.AppName)
		}
		return l.tx.RemoteDesktopAppBackToLibrary()
	})
	ui.ButtonBase().Key("rd-snug-back-active").Label(name).Style(s.Height(30), s.Padding(0, 11, 0, 8), s.Radius(15), s.Gap(4), s.Align(s.Center), s.MinWidth(0),
		s.Background(l.sp.tintBg), rdRim(l.sp.tintBorder)).OnClick(func() {
		kit.PlayTouchHapticLight()
		l.r.remoteDesktopReturnToPlaced()
	}).Children(func() {
		kit.BackIcon.StandardView(l.sp.tintOnBg).Style(s.NoShrink(true))
		ui.Text(name).Style(rdWords(kit.FontBody, kit.WeightStrong, l.sp.tintOnBg), s.MaxWidth(140), s.Ellipsis("…"))
	})
}

func (l rdLibrary) search() {
	value := live.Field(func() *string { return &l.st.appLib.appSearch })
	ui.Row().Key("rd-snug-search-wrap").Style(s.Width(s.Fill), s.Height(36), s.NoShrink(true), s.Padding(0, 10), s.Gap(7), s.Radius(10), s.Background(l.sp.fieldBg), rdRim(l.sp.sep)).Children(func() {
		kit.SearchIcon.StandardView(l.sp.secondary).Style(s.NoShrink(true))
		ui.TextInputBase(value).Placeholder(l.tx.RemoteDesktopAppSearchPlaceholder()).OnChange(func() { l.ask("", "") }).
			Key("rd-app-search").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.FontSize(kit.FontReading), s.TextColor(l.sp.label))
		ui.Show(func() bool { return value.Get() != "" }, func() {
			l.round("rd-app-search-clear", l.tx.RemoteDesktopAppConfirmCancel(), 20, &kit.CloseIcon, func() { value.Set("") })
		})
	})
}

func (l rdLibrary) tabs() {
	ui.Row().Key("rd-snug-tab-picker").Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(2), s.Gap(2), s.Radius(10), s.Background(l.sp.fieldBg), rdRim(l.sp.sep)).Children(func() {
		tab := func(id, label string, on func() bool) {
			on = live.Of(on)
			ui.ButtonBase().Key("rd-app-tab-"+id).Label(label).AccessSelected(on).Style(s.Grow(1), s.Height(27), s.Radius(8), rdCenter(), rdInk(kit.FontBody, kit.WeightStrong, l.sp.secondary),
				s.When(on, s.Background(l.sp.segActive), rdRim(l.sp.borderStrong), s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: l.sp.shadow}), s.TextColor(l.sp.label))).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					l.st.appLib.appTab = id
					l.ask("", "")
				}).Children(func() { rdLabel(label) })
		}
		tab("running", l.tx.RemoteDesktopAppTabRunning(), func() bool { return !l.showsAll() })
		tab("all", l.tx.RemoteDesktopAppTabAll(), l.showsAll)
	})
}

// narrow has everything one below the other.
func (l rdLibrary) narrow(width func() float32) {
	ui.Column().Style(rdFill(), s.PaddingTop(rdLibraryEdge), s.PaddingX(rdLibraryEdge), l.low(), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8)).Children(func() {
			live.Show(l.placed, func() {
				l.back()
				ui.Box().Style(s.Grow(1))
			}, func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(l.tx.RemoteDesktopAppLibraryTitle()).Style(rdWords(kit.FontDisplay, kit.WeightStrong, l.sp.label))
					live.Show(func() bool { return l.st.label != "" }, func() {
						ui.Text(live.Of(func() string { return l.st.label })).Style(s.FontSize(kit.FontLabel), s.TextColor(l.sp.secondary), s.SingleLine(true), s.Ellipsis("…"))
					})
				})
			})
			l.refresh(30)
		})
		l.search()
		l.r.renderSnugNoticeBanner(l.sp, l.tx, l.st)
		live.Show(l.searching, l.found, func() {
			l.tabs()
			live.Show(l.showsAll, func() { l.all(width) }, l.running)
		})
	})
}

// wide has the apps at the left and the windows of the chosen one beside them.
func (l rdLibrary) wide(width func() float32) {
	ui.Row().Style(rdFill(), s.Align(s.Stretch)).Children(func() {
		ui.Column().Key("rd-snug-sidebar").Style(s.Width(func() float32 { return min(300, max(236, width()*.34)) }), s.NoShrink(true),
			s.PaddingTop(rdLibraryEdge), s.PaddingRight(12), s.PaddingLeft(rdLibraryEdge), l.low(), s.Gap(10),
			s.Background(l.sp.sidebarBg), s.BorderWidth(0, .5, 0, 0), s.BorderColor(l.sp.sep)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(6)).Children(func() {
				ui.Text(l.tx.RemoteDesktopAppLibraryTitle()).Style(s.Grow(1), s.MinWidth(0), rdWords(kit.FontTitle, kit.WeightStrong, l.sp.label))
				l.refresh(28)
			})
			l.search()
			l.tabs()
			live.Show(l.showsAll, l.sideAll, l.sideRunning)
		})
		ui.Column().Key("rd-snug-detail").Style(s.Grow(1), s.MinWidth(0), s.PaddingTop(rdLibraryEdge), s.PaddingRight(rdLibraryEdge), s.PaddingLeft(16), l.low(), s.Gap(14)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8)).Children(func() {
				live.Show(l.placed, l.back, func() {
					ui.Text(live.Of(func() string { return l.st.label })).Style(rdWords(kit.FontBody, kit.WeightMedium, l.sp.secondary))
				})
				ui.Box().Style(s.Grow(1))
				live.Show(func() bool { return l.st.appLib.appModeUsed }, func() {
					l.pill("rd-app-restore-wins", l.tx.RemoteDesktopAppRestoreWindows(), 30, 11, l.words(kit.FontLabel, kit.WeightMedium, l.sp.label, l.sp.cardBg, l.sp.sep),
						func() { l.r.remoteDesktopRestoreAppWindows(true) })
				})
			})
			l.r.renderSnugNoticeBanner(l.sp, l.tx, l.st)
			live.Show(l.searching, l.found, func() {
				live.Show(func() bool { return len(l.open()) > 0 }, func() {
					l.scroll("rd-app-right-scroll", ui.NewScrollState()).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							live.Each(func() []rdRunningAppGroup { return l.chosen() }, func(g rdRunningAppGroup) string { return g.key }, func(_ string, g func() rdRunningAppGroup) { l.app(g) })
							ui.Text(l.tx.RemoteDesktopAppLandscapeHint()).Style(s.Padding(0, 4), s.FontSize(kit.FontLabel), s.TextColor(l.sp.tertiary))
						})
					})
				}, func() { l.empty(kit.FontReading, l.tx.RemoteDesktopAppEmptyRunning()) })
			})
		})
	})
}

// onScreen reports whether one of g's windows is the one on the screen.
func (l rdLibrary) onScreen(g rdRunningAppGroup) bool {
	at := l.st.appLib.activeAppWindow
	return at != nil && (g.pid == at.PID || slices.ContainsFunc(g.windows, func(w kongproto.RemoteHostWindow) bool { return w.ID == at.ID }))
}

// chosen is the running app whose windows show beside the list: the one the user
// picked, else the one on the screen, else the first. The window on the screen
// comes first.
func (l rdLibrary) chosen() []rdRunningAppGroup {
	open := l.open()
	if len(open) == 0 {
		return nil
	}
	i := slices.IndexFunc(open, func(g rdRunningAppGroup) bool { return g.key == l.st.appLib.appSelectedKey })
	if i < 0 {
		i = max(0, slices.IndexFunc(open, l.onScreen))
	}
	return []rdRunningAppGroup{l.placedFirst(open[i])}
}

func (l rdLibrary) placedFirst(g rdRunningAppGroup) rdRunningAppGroup {
	if at := l.st.appLib.activeAppWindow; at != nil {
		return rdOrderGroupActiveWindowFirst(g, at.ID)
	}
	return g
}

// running shows a card for each running app, the one on the screen first.
func (l rdLibrary) running() {
	parts := func() (now, others []rdRunningAppGroup) {
		for _, g := range l.open() {
			if len(now) == 0 && l.onScreen(g) {
				now = append(now, l.placedFirst(g))
			} else {
				others = append(others, g)
			}
		}
		return now, others
	}
	now, others := live.Two(parts)
	cards := func(groups func() []rdRunningAppGroup) {
		live.Each(groups, func(g rdRunningAppGroup) string { return g.key }, func(_ string, g func() rdRunningAppGroup) { l.app(g) })
	}
	at, _ := l.st.appStage.scrolls()
	live.Show(func() bool { return len(l.open()) > 0 }, func() {
		l.scroll("rd-app-running-scroll", at).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.PaddingBottom(12)).Children(func() {
				live.Show(func() bool { return len(now()) > 0 }, func() {
					l.heading(l.tx.RemoteDesktopAppSectionCurrent(), 0)
					cards(now)
					live.Show(func() bool { return len(others()) > 0 }, func() { l.heading(l.tx.RemoteDesktopAppSectionOther(), 4) })
				})
				cards(others)
			})
		})
	}, func() { l.empty(kit.FontReading, l.tx.RemoteDesktopAppEmptyRunning()) })
}

// icon is the picture of an app, or its first letter.
func (l rdLibrary) icon(app kongproto.RemoteHostApp, size float32) {
	renderSnugAppIcon(l.sp, app.Name, func() *ui.Bitmap {
		return l.r.remoteDesktopAppIconBitmap(l.st, cmp.Or(app.BundleID, app.Name), app.IconPNG)
	}, size)
}

func (l rdLibrary) quitting(pid int) bool {
	_, ok := l.st.appStage.appQuittingPIDs[pid]
	return ok
}

// windowsOf counts the windows of an app that are worth showing.
func (l rdLibrary) windowsOf(app kongproto.RemoteHostApp) int {
	byName, byPID := 0, 0
	for _, w := range l.st.windows {
		if w.Width < 80 || w.Height < 60 {
			continue
		}
		if app.BundleID != "" && strings.EqualFold(w.BundleID, app.BundleID) {
			byName++
		}
		if app.PID > 0 && w.PID == app.PID {
			byPID++
		}
	}
	return cmp.Or(byName, byPID)
}

// line is an app in a list, with what it is doing.
func (l rdLibrary) line(key string, app kongproto.RemoteHostApp, weight s.Weight, padY float32, press func()) {
	quitting := live.Of(func() bool { return l.quitting(app.PID) })
	about := live.Of(func() string {
		switch {
		case quitting():
			return l.tx.RemoteDesktopAppQuitting()
		case app.Running:
			return rdWindowCountSummary(l.tx, l.windowsOf(app))
		}
		return l.tx.RemoteDesktopAppNotOpen()
	})
	ui.ButtonBase().Key(key).Label(app.Name).Disabled(quitting).Style(s.Width(s.Fill), s.Padding(padY, 13), s.Gap(10), s.Align(s.Center)).OnClick(func() {
		kit.PlayTouchHapticLight()
		press()
	}).Children(func() {
		l.icon(app, 30)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(app.Name).Style(rdWords(kit.FontReading, weight, l.sp.label), s.Ellipsis("…"))
			ui.Text(about).Style(s.FontSize(kit.FontLabel), s.TextColor(l.sp.secondary), s.SingleLine(true))
		})
		if app.Running {
			kit.RenderStatusDot(6, l.sp.green)
		}
	})
}

// found shows the apps and windows that match the search.
func (l rdLibrary) found() {
	lib := &l.st.appLib
	apps, windows := live.Two(func() ([]kongproto.RemoteHostApp, []kongproto.RemoteHostWindow) {
		res := rdSearchAppsAndWindows(lib.appSearch, lib.remoteApps, l.st.windows)
		return res.Apps, res.Windows
	})
	live.Show(func() bool { return len(apps())+len(windows()) > 0 }, func() {
		l.scroll("rd-app-search-scroll", ui.NewScrollState()).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14), s.Padding(2, 0, 16, 0)).Children(func() {
				live.Show(func() bool { return len(apps()) > 0 }, func() {
					l.heading(l.tx.RemoteDesktopAppSectionApps(), 0)
					l.card("rd-search-apps-card").Children(func() {
						rdEachLine(apps, rdAppID, func() { l.rule(52) }, func(app kongproto.RemoteHostApp) {
							l.line("rd-search-app-"+rdAppID(app), app, kit.WeightStrong, 10, func() {
								lib.appSearch = ""
								l.r.remoteDesktopOpenRemoteApp(app)
							})
						})
					})
				})
				live.Show(func() bool { return len(windows()) > 0 }, func() {
					l.heading(l.tx.RemoteDesktopAppSectionWindows(), 0)
					l.card("rd-search-windows-card").Children(func() {
						rdEachLine(windows, func(w kongproto.RemoteHostWindow) uint32 { return w.ID }, func() { l.rule(14) }, l.foundWindow)
					})
				})
			})
		})
	}, func() {
		ui.Box().Style(s.Grow(1), s.Width(s.Fill), rdCenter()).Children(func() {
			ui.Text(l.tx.RemoteDesktopAppSearchNoResults()).Style(s.FontSize(kit.FontReading), s.TextColor(l.sp.secondary))
		})
	})
}

func rdWindowTitle(w kongproto.RemoteHostWindow) string {
	return cmp.Or(strings.TrimSpace(w.Title), w.AppName)
}

func (l rdLibrary) closing(w kongproto.RemoteHostWindow) bool {
	_, ok := l.st.appStage.appClosingWinIDs[w.ID]
	return ok
}

func (l rdLibrary) foundWindow(w kongproto.RemoteHostWindow) {
	title := rdWindowTitle(w)
	ui.ButtonBase().Key(fmt.Sprintf("rd-search-win-%d", w.ID)).Label(title).Disabled(live.Of(func() bool { return l.closing(w) || l.quitting(w.PID) })).
		Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(2), s.Direction(s.Vertical), s.Align(s.Start)).OnClick(func() {
		kit.PlayTouchHapticLight()
		l.st.appLib.appSearch = ""
		l.r.remoteDesktopFocusAppWindow(w)
	}).Children(func() {
		ui.Text(title).Style(s.MaxWidth(s.Fill), rdWords(kit.FontReading, kit.WeightMedium, l.sp.label), s.Ellipsis("…"))
		ui.Text(w.AppName).Style(s.FontSize(kit.FontLabel), s.TextColor(l.sp.secondary), s.SingleLine(true))
	})
}

// rdAppLine is a line of the list of all apps: the choice between its two looks,
// a few apps side by side, or the apps of a letter.
type rdAppLine struct {
	key, letter string
	apps        []kongproto.RemoteHostApp
}

const rdAppLooks = "looks"

func (l rdLibrary) lines() []rdAppLine {
	lines, apps := []rdAppLine{{key: rdAppLooks}}, l.apps()
	if l.st.appStage.appAllAZMode {
		for _, g := range rdGroupAppsByLetter(apps) {
			lines = append(lines, rdAppLine{key: "letter:" + g.Letter, letter: g.Letter, apps: g.Apps})
		}
		return lines
	}
	for i := 0; i < len(apps); i += rdLibraryColumns {
		lines = append(lines, rdAppLine{key: "row:" + strconv.Itoa(i), apps: apps[i:min(len(apps), i+rdLibraryColumns)]})
	}
	return lines
}

// all shows every app of the computer, as icons or from A to Z.
func (l rdLibrary) all(width func() float32) {
	_, at := l.st.appStage.scrolls()
	tile := func() float32 {
		room := max(280, width()-2*rdLibraryEdge)
		return max(64, (room-rdLibraryGap*(rdLibraryColumns-1))/rdLibraryColumns)
	}
	live.Show(func() bool { return len(l.apps()) > 0 }, func() {
		live.List(l.lines, func(line rdAppLine) string { return line.key }, func(line rdAppLine, _ ui.ListRow) {
			switch {
			case line.key == rdAppLooks:
				l.looks()
			case line.letter != "":
				l.letter(line)
			default:
				ui.Row().Style(s.PaddingBottom(12), s.Gap(rdLibraryGap), s.Align(s.Start)).Children(func() {
					for _, app := range line.apps {
						l.tile(app, tile)
					}
				})
			}
		}).EstimatedRowHeight(104).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Label(l.tx.RemoteDesktopAppTabAll()).
			TrackScroll(at).Key("rd-app-all-scroll").FocusRing(false)
	}, func() { l.empty(kit.FontReading, l.tx.RemoteDesktopAppEmptyAll()) })
}

func (l rdLibrary) looks() {
	ui.Row().Key("rd-all-view-toggle").Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(6), s.Padding(2, 0, 12, 0)).Children(func() {
		look := func(key, label string, az bool) {
			on := live.Of(func() bool { return l.st.appStage.appAllAZMode == az })
			l.pill(key, label, 24, 10, l.words(kit.FontCaption, kit.WeightStrong, l.sp.secondary, l.sp.fieldBg, l.sp.sep), func() {
				kit.PlayTouchHapticSelection()
				l.st.appStage.appAllAZMode = az
			}).AccessSelected(on).Style(s.When(on, s.Background(l.sp.tintBg), s.BorderColor(l.sp.tintBorder), s.TextColor(l.sp.tintOnBg)))
		}
		look("rd-all-mode-grid", l.tx.RemoteDesktopAppListGrid(), false)
		look("rd-all-mode-az", l.tx.RemoteDesktopAppListAZ(), true)
	})
}

func (l rdLibrary) letter(line rdAppLine) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.PaddingBottom(12)).Children(func() {
		l.heading(line.letter, 2)
		l.card("rd-az-card-" + line.letter).Children(func() {
			for i, app := range line.apps {
				if i > 0 {
					l.rule(52)
				}
				l.line("rd-az-app-"+rdAppID(app), app, kit.WeightMedium, 9, func() { l.r.remoteDesktopOpenRemoteApp(app) })
			}
		})
	})
}

func (l rdLibrary) tile(app kongproto.RemoteHostApp, width func() float32) {
	size := live.Read(func() float32 { return min(56, max(44, float32(int(width()*.66)))) })
	ui.ButtonBase().Key("rd-all-app-"+rdAppID(app)).Label(app.Name).Disabled(live.Of(func() bool { return l.quitting(app.PID) })).
		Style(s.Width(width), s.Padding(4, 2), s.Radius(12), s.Direction(s.Vertical), s.Align(s.Center), s.Gap(6),
			kit.Hovered(s.Background(l.sp.pillBg)), s.Pressed(s.Background(l.sp.pillBg))).OnClick(func() {
		kit.PlayTouchHapticLight()
		l.r.remoteDesktopOpenRemoteApp(app)
	}).Children(func() {
		l.icon(app, size)
		ui.Text(app.Name).Style(rdWords(kit.FontLabel, kit.WeightMedium, l.sp.label), s.MaxWidth(s.Fill), s.Ellipsis("…"))
		if app.Running {
			kit.RenderStatusDot(6, l.sp.green)
		} else {
			ui.Box().Style(rdSize(5, 5))
		}
	})
}

// sideLine is an app at the left of the wide library.
func (l rdLibrary) sideLine(key string, app kongproto.RemoteHostApp, pad s.Attr, on func() bool, press func(), body func()) {
	on = live.Of(on)
	ui.ButtonBase().Key(key).Label(app.Name).AccessSelected(on).Style(s.Width(s.Fill), pad, s.Radius(10), s.Gap(9), s.Align(s.Center), s.TextColor(l.sp.secondary),
		kit.Hovered(s.Background(l.sp.pillBg)), kit.Holds(on, s.Background(l.sp.tintBg), rdRim(l.sp.tintBorder), s.TextColor(l.sp.tintOnBg))).OnClick(press).Children(func() {
		l.icon(app, 26)
		body()
	})
}

// sideName is the name of an app at the left, in the colour that goes with
// whether it is chosen.
func (l rdLibrary) sideName(name string, weight s.Weight, on func() bool) ui.Element {
	return ui.Text(name).Style(rdWords(kit.FontBody, weight, live.Of(func() s.Color {
		if on() {
			return l.sp.tintOnBg
		}
		return l.sp.label
	})), s.MinWidth(0), s.Ellipsis("…"))
}

// sideAll lists every app: one that runs shows its windows beside the list, and
// any other opens.
func (l rdLibrary) sideAll() {
	_, at := l.st.appStage.scrolls()
	live.Show(func() bool { return len(l.apps()) > 0 }, func() {
		live.List(l.apps, rdAppID, func(app kongproto.RemoteHostApp, _ ui.ListRow) {
			windows, runs := live.Two(func() (int, bool) {
				g, ok := l.groupOf(app)
				return len(g.windows), ok
			})
			on := func() bool {
				g, ok := l.groupOf(app)
				return ok && l.st.appLib.appSelectedKey == g.key
			}
			ui.Box().Style(s.PaddingBottom(3)).Children(func() {
				l.sideLine("rd-side-all-"+rdAppID(app), app, s.Padding(7, 9), on, func() {
					kit.PlayTouchHapticSelection()
					if g, ok := l.groupOf(app); ok {
						l.st.appLib.appSelectedKey = g.key
						l.ask("", "")
						return
					}
					l.r.remoteDesktopOpenRemoteApp(app)
				}, func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						l.sideName(app.Name, kit.WeightMedium, on)
						ui.Show(runs, func() {
							ui.Text(func() string {
								return fmt.Sprintf(l.tx.RemoteDesktopAppRunningSummary(), rdWindowCountSummary(l.tx, windows()))
							}).
								Style(s.FontSize(kit.FontCaption), s.SingleLine(true), s.Ellipsis("…"))
						})
					})
					ui.Show(func() bool { return app.Running || runs() }, func() { kit.RenderStatusDot(6, l.sp.green) })
				})
			})
		}).EstimatedRowHeight(45).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Label(l.tx.RemoteDesktopAppTabAll()).
			TrackScroll(at).Key("rd-app-left-all-scroll").FocusRing(false)
	}, func() { l.empty(kit.FontBody, l.tx.RemoteDesktopAppEmptyAll()) })
}

// groupOf is the running app that app is.
func (l rdLibrary) groupOf(app kongproto.RemoteHostApp) (rdRunningAppGroup, bool) {
	open := l.open()
	i := slices.IndexFunc(open, func(g rdRunningAppGroup) bool {
		return app.BundleID != "" && strings.EqualFold(g.bundleID, app.BundleID)
	})
	if i < 0 {
		return rdRunningAppGroup{}, false
	}
	return open[i], true
}

func (l rdLibrary) sideRunning() {
	at, _ := l.st.appStage.scrolls()
	live.Show(func() bool { return len(l.open()) > 0 }, func() {
		l.scroll("rd-app-left-scroll", at).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				live.Each(l.open, func(g rdRunningAppGroup) string { return g.key }, func(key string, g func() rdRunningAppGroup) {
					on := func() bool {
						now := l.chosen()
						return len(now) > 0 && now[0].key == key
					}
					live.From(func() kongproto.RemoteHostApp { return g().app() }, func(app kongproto.RemoteHostApp) {
						l.sideLine("rd-app-grp-"+key, app, s.Padding(8, 10), on, func() {
							l.st.appLib.appSelectedKey = key
							l.ask("", "")
						}, func() {
							l.sideName(app.Name, kit.WeightStrong, on).Style(s.Grow(1))
							ui.Text(live.Of(func() string { return strconv.Itoa(len(g().windows)) })).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true))
						})
					})
				})
			})
		})
	}, func() { l.empty(kit.FontBody, l.tx.RemoteDesktopAppEmptyRunning()) })
}

// app is the running app itself, without its windows.
func (g rdRunningAppGroup) app() kongproto.RemoteHostApp {
	return kongproto.RemoteHostApp{Name: g.appName, BundleID: cmp.Or(g.bundleID, g.key), Path: g.path, Running: true, PID: g.pid, IconPNG: g.iconPNG}
}

// confirm asks once more before something is closed.
func (l rdLibrary) confirm(key, title, label string, do func()) {
	ui.Row().Key(key+"-confirm").Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Background(l.sp.dangerBg)).Children(func() {
		ui.Text(title).Style(s.Grow(1), s.MinWidth(0), rdWords(kit.FontBody, kit.WeightStrong, l.sp.dangerOnBg), s.Ellipsis("…"))
		l.pill(key+"-cancel", l.tx.RemoteDesktopAppConfirmCancel(), 28, 10, l.words(kit.FontLabel, kit.WeightStrong, l.sp.label, l.sp.cardBg, l.sp.sep), func() { l.ask("", "") })
		l.pill(key+"-ok", label, 28, 12, l.solid(l.sp.danger), func() {
			kit.PlayTouchHapticLight()
			do()
		})
	})
}

func (l rdLibrary) solid(ground s.Color) s.Attr {
	return s.Of(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(l.sp.tintOnSolid), s.Background(ground))
}

// app is the card of a running app: what it can be told to do, and its windows.
func (l rdLibrary) app(group func() rdRunningAppGroup) {
	key := ui.Untrack(group).key
	pid := func() int { return group().pid }
	quitting := func() bool { return l.quitting(pid()) }
	canQuit := func() bool { return rdCanQuitApp(group().bundleID) }
	// waited is how long the app has been quitting.
	waited := func() time.Duration {
		if since, ok := l.st.appStage.appQuittingPIDs[pid()]; ok {
			return time.Since(since)
		}
		return 0
	}
	live.Sync(func() {
		if d := waited(); d > 0 && d < rdForceQuitAfter {
			live.Again(rdForceQuitAfter - d)
		}
	})
	l.card("rd-app-card-" + key).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(11, 13), s.Gap(10)).Children(func() {
			live.From(func() kongproto.RemoteHostApp { return group().app() }, func(app kongproto.RemoteHostApp) {
				l.appName("rd-app-head-"+key, app, func() int { return len(group().windows) }, quitting, func() {
					kit.PlayTouchHapticLight()
					if g := group(); len(g.windows) > 0 {
						l.r.remoteDesktopFocusAppWindow(g.windows[0])
					} else {
						l.r.remoteDesktopOpenRemoteApp(kongproto.RemoteHostApp{Name: g.appName, BundleID: g.bundleID, Path: g.path, Running: true, PID: g.pid})
					}
				})
			})
			live.Show(func() bool { return waited() >= rdForceQuitAfter }, func() {
				l.pill("rd-app-force-quit-"+key, l.tx.RemoteDesktopAppForceQuit(), 26, 10, l.solid(l.sp.danger), func() {
					kit.PlayTouchHapticLight()
					l.r.remoteDesktopRunWindowAction(pid(), 0, "force_quit")
				})
			})
			live.Show(func() bool { return !quitting() }, func() {
				l.pill("rd-app-new-"+key, l.tx.RemoteDesktopAppNewWindow(), 26, 9, l.words(kit.FontLabel, kit.WeightMedium, l.sp.label, l.sp.pillBg, l.sp.sep), func() {
					kit.PlayTouchHapticLight()
					l.r.remoteDesktopNewAppWindow(group())
				})
				live.Show(canQuit, func() {
					l.pill("rd-app-quit-"+key, l.tx.RemoteDesktopAppQuit(), 26, 9, s.Of(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(l.sp.dangerOnBg), s.Background(l.sp.dangerBg)), func() {
						kit.PlayTouchHapticSelection()
						if l.asks("quit", key) {
							l.ask("", "")
						} else {
							l.ask("quit", key)
						}
					})
				})
			})
		})
		live.Show(func() bool { return l.asks("quit", key) && !quitting() && canQuit() }, func() {
			l.confirm("rd-quit-"+key, l.tx.RemoteDesktopAppConfirmQuitTitle(), l.tx.RemoteDesktopAppQuit(), func() { l.r.remoteDesktopRunWindowAction(pid(), 0, "quit") })
		})
		live.Each(func() []kongproto.RemoteHostWindow { return group().windows }, func(w kongproto.RemoteHostWindow) uint32 { return w.ID }, func(_ uint32, w func() kongproto.RemoteHostWindow) {
			l.rule(14)
			live.From(w, func(w kongproto.RemoteHostWindow) { l.window(w, quitting) })
		})
	})
}

// appName is the head of a card. A press shows the app.
func (l rdLibrary) appName(key string, app kongproto.RemoteHostApp, windows func() int, quitting func() bool, press func()) {
	ui.ButtonBase().Key(key).Label(app.Name).Disabled(live.Of(quitting)).Style(s.Grow(1), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).OnClick(press).Children(func() {
		l.icon(app, 30)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(app.Name).Style(rdWords(kit.FontHeading, kit.WeightStrong, l.sp.label), s.Ellipsis("…"))
			ui.Text(live.Of(func() string {
				if quitting() {
					return l.tx.RemoteDesktopAppQuitting()
				}
				return rdWindowCountSummary(l.tx, windows())
			})).Style(s.FontSize(kit.FontCaption), s.TextColor(l.sp.secondary), s.SingleLine(true))
		})
	})
}

// window is a window in the card of its app. The one on the screen has its own
// controls below it.
func (l rdLibrary) window(w kongproto.RemoteHostWindow, quitting func() bool) {
	id, title := strconv.Itoa(int(w.ID)), rdWindowTitle(w)
	onScreen := live.Of(func() bool { return l.st.appLib.activeAppWindow != nil && l.st.appLib.activeAppWindow.ID == w.ID })
	closing := func() bool { return l.closing(w) }
	asking := live.Of(func() bool { return l.asks("close", id) })
	tag := func(text string, look s.Attr) {
		ui.Box().Style(s.Height(18), s.Padding(0, 7), s.Radius(8), rdCenter(), s.NoShrink(true), look).Children(func() {
			ui.Text(text).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.SingleLine(true))
		})
	}
	ui.Column().Key("rd-app-win-"+id).Style(s.Width(s.Fill), s.When(onScreen, s.Background(l.sp.tintBg))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(8, 13), s.Gap(8)).Children(func() {
			ui.ButtonBase().Key("rd-app-win-open-"+id).Label(title).Disabled(live.Of(func() bool { return quitting() || closing() })).
				Style(s.Grow(1), s.MinWidth(0), s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3)).OnClick(func() {
				kit.PlayTouchHapticLight()
				if onScreen() {
					l.r.remoteDesktopReturnToPlaced()
				} else {
					l.r.remoteDesktopFocusAppWindow(w)
				}
			}).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(title).Style(s.Shrink(1), s.MinWidth(0), rdWords(kit.FontReading, kit.WeightMedium, l.sp.label), s.Ellipsis("…"))
					ui.Show(onScreen, func() {
						tag(l.tx.RemoteDesktopAppOnScreenTag(), s.Of(s.Background(l.sp.tint), s.TextColor(l.sp.tintOnSolid)))
					})
					if w.Minimized {
						tag(l.tx.RemoteDesktopAppMinimizedTag(), s.Of(s.Background(l.sp.pillBg), rdRim(l.sp.sep), s.TextColor(l.sp.secondary)))
					}
				})
				ui.Text(fmt.Sprintf("%d × %d", w.Width, w.Height)).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(l.sp.tertiary), s.SingleLine(true))
			})
			live.Show(closing, func() {
				ui.Text(l.tx.RemoteDesktopAppClosing()).Style(s.FontSize(kit.FontCaption), s.TextColor(l.sp.secondary), s.SingleLine(true), s.NoShrink(true))
			}, func() {
				l.round("rd-app-win-close-"+id, l.tx.RemoteDesktopAppCloseWindow(), 28, &kit.CloseIcon, func() {
					kit.PlayTouchHapticSelection()
					if asking() {
						l.ask("", "")
					} else {
						l.ask("close", id)
					}
				}).Disabled(live.Of(quitting)).Style(s.When(asking, s.Background(l.sp.dangerBg), s.TextColor(l.sp.dangerOnBg)))
			})
		})
		ui.Show(func() bool { return onScreen() && !asking() }, func() { l.placedControls(w) })
		ui.Show(asking, func() {
			l.confirm("rd-close-"+id, l.tx.RemoteDesktopAppConfirmCloseTitle(), l.tx.RemoteDesktopAppConfirmCloseBtn(), func() { l.r.remoteDesktopRunWindowAction(w.PID, w.ID, "close") })
		})
	})
}

// placedControls change the size of the text in the window on the screen, for
// the apps that can, and put the window back to where it was.
func (l rdLibrary) placedControls(w kongproto.RemoteHostWindow) {
	stage := &l.st.appStage
	btn := func(key, label, text, action string, look s.Attr) ui.Element {
		return ui.ButtonBase().Key(key).Label(label).Style(s.Height(30), s.Padding(0, 12), s.Radius(8), rdCenter(), s.NoShrink(true), s.Background(l.sp.cardBg), look).OnClick(func() {
			kit.PlayTouchHapticLight()
			l.r.remoteDesktopRunWindowAction(w.PID, w.ID, action)
		}).Children(func() { ui.Text(text).Style(s.SingleLine(true)) })
	}
	size := func(key, label, text, action string, can func() bool) {
		btn(key, label, text, action, s.Of(rdRim(l.sp.sep), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(l.sp.label), s.Disabled(s.TextColor(l.sp.tertiary)))).
			Disabled(live.Of(func() bool { return !can() }))
	}
	ui.Row().Key("rd-snug-placed-controls").Style(s.Width(s.Fill), s.Padding(0, 13, 10, 13), s.Gap(8)).Children(func() {
		live.Show(func() bool { return stage.activeAppZoomable || rdIsZoomableApp(w.BundleID) }, func() {
			size("rd-snug-zoom-out", l.tx.RemoteDesktopAppZoomSmaller(), "A−", "zoom_out", func() bool { return stage.activeAppZoom > -4 })
			ui.Text(live.Of(func() string {
				if stage.activeAppZoom == 0 {
					return l.tx.RemoteDesktopAppZoomDefault()
				}
				return fmt.Sprintf(l.tx.RemoteDesktopAppZoomLevel(), fmt.Sprintf("%+d", stage.activeAppZoom))
			})).Style(rdWords(kit.FontLabel, kit.WeightMedium, l.sp.secondary), s.FontFeatures("tnum"))
			size("rd-snug-zoom-in", l.tx.RemoteDesktopAppZoomLarger(), "A+", "zoom_in", func() bool { return stage.activeAppZoom < 8 })
		})
		ui.Box().Style(s.Grow(1))
		btn("rd-snug-put-back", l.tx.RemoteDesktopAppPutBack(), l.tx.RemoteDesktopAppPutBack(), "put_back",
			s.Of(rdRim(l.sp.tintBorder), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(l.sp.tintOnBg)))
	})
}

// renderSnugNoticeBanner says why a window could not be shown, or that an app
// does not quit.
func (r *Controller) renderSnugNoticeBanner(sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	l, stage := rdLibrary{r: r, st: st, sp: sp, tx: tx}, &st.appStage
	stalled := func() bool { return stage.appNoticeKind == "quit_stalled" }
	put := func() { remoteDesktopClearAppNotice(st) }
	live.Show(func() bool { return stage.appNoticeTitle != "" }, func() {
		ui.Column().Key("rd-snug-notice-banner").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(11, 13), s.Gap(8), s.Radius(13), s.Background(sp.cardBg), rdRim(sp.borderStrong)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(live.Of(func() string { return stage.appNoticeTitle })).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(sp.label))
					live.Show(func() bool { return stage.appNoticeDetail != "" }, func() {
						ui.Text(live.Of(func() string { return stage.appNoticeDetail })).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.35), s.TextColor(sp.secondary))
					})
				})
				live.Show(func() bool { return !stalled() }, func() { l.round("rd-snug-notice-dismiss", tx.RemoteDesktopClose(), 24, &kit.CloseIcon, put) })
			})
			live.Show(func() bool { return stalled() && stage.appNoticePID > 0 }, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
					l.pill("rd-snug-notice-later", tx.RemoteDesktopAppLater(), 28, 12, l.words(kit.FontLabel, kit.WeightStrong, sp.label, sp.pillBg, sp.sep), put)
					l.pill("rd-snug-notice-force-quit", tx.RemoteDesktopAppForceQuit(), 28, 12, l.solid(sp.danger), func() {
						kit.PlayTouchHapticLight()
						r.remoteDesktopRunWindowAction(stage.appNoticePID, 0, "force_quit")
					})
				})
			})
		})
	})
}

// renderRDAppBusyOverlay covers the picture while an app opens or its window
// finds its place.
func (r *Controller) renderRDAppBusyOverlay(p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	sp, stage := rdAppModeColors(p, kit.IsDark()), &st.appStage
	name := func(text func() string, look s.Attr) {
		ui.Text(live.Of(text)).Style(look, s.SingleLine(true), s.MaxWidth(220), s.Ellipsis("…"))
	}
	live.Show(func() bool { return stage.appBusyLabel != "" }, func() {
		ui.Box().Key("rd-app-busy-backdrop").Style(rdCover(), rdCenter(), s.Background(sp.bg.Alpha(.94))).OnClick(func() {}).Children(func() {
			ui.Column().Style(s.MaxWidth(280), s.Padding(24, 28), s.Gap(12), s.Radius(18), s.Align(s.Center), s.Background(sp.cardBg), rdRim(sp.sep), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: sp.shadow})).Children(func() {
				live.From(func() string { return stage.appBusyLabel }, func(label string) {
					renderSnugAppIcon(sp, label, func() *ui.Bitmap {
						return st.appLib.appIconCache[strings.ToLower(strings.TrimSpace(stage.appBusyIconKey))]
					}, 56)
				})
				ui.Column().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
					name(func() string { return stage.appBusyLabel }, s.Of(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(sp.label)))
					live.Show(func() bool { return stage.appBusySubtitle != "" }, func() {
						name(func() string { return stage.appBusySubtitle }, s.Of(s.FontSize(kit.FontBody), s.TextColor(sp.secondary)))
					})
				})
				ui.Row().Style(s.Gap(8), s.MarginTop(4)).Children(func() {
					kit.RenderPixelOrbitSpinner(16, kit.IsDark(), p, kit.MotionContextDisabled())
					ui.Text(live.Of(func() string { return cmp.Or(stage.appBusyStatus, tx.RemoteDesktopAppOpening()) })).Style(s.FontSize(kit.FontBody), s.TextColor(sp.secondary), s.SingleLine(true))
				})
			})
		})
	})
}

// rdAppID tells an app from every other of its computer.
func rdAppID(app kongproto.RemoteHostApp) string {
	if id := cmp.Or(app.Path, strings.ToLower(app.BundleID)); id != "" {
		return id
	}
	return fmt.Sprintf("%s:%d", app.Name, app.PID)
}

// rdEachLine shows items one below the other with rule between two.
func rdEachLine[T any, K comparable](items func() []T, key func(T) K, rule func(), line func(T)) {
	live.Each(items, key, func(k K, item func() T) {
		live.Show(func() bool {
			all := items()
			return len(all) > 0 && key(all[0]) != k
		}, rule)
		live.From(item, line)
	})
}
