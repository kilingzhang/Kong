package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// PhoneTasksArgs describe the Tasks tab of the phone below its top bar.
type PhoneTasksArgs struct {
	// Width is what the tab has, Left and Right the room beside the cards, and
	// Bottom what the dock covers.
	Width, Left, Right, Bottom func() float32
	Scroll                     *ui.ScrollState
	Refresh                    func(scroll ui.Element)
	Back                       s.Color
}

// homeRowH is the height of the top bar of a tab, under what the system has there.
func (f *phone) homeRowH() float32 {
	if f.IsDesktopPlatform() {
		return max(f.barH(), kit.PhoneTopBarRowHeight)
	}
	return kit.PhoneTopBarRowHeight
}

func (f *phone) renderTab(tab kit.PhoneRootTab) {
	switch tab {
	case kit.PhoneTabUsage:
		live.From(f.homeRowH, func(h float32) { f.host.MobileRenderUsageTab(f.t, f.p, f.m, h) })
	case kit.PhoneTabBots:
		f.renderBotsTab()
	case kit.PhoneTabTasks:
		f.renderTasksTab()
	default:
		f.renderSessionsTab()
	}
}

// homeTab is the frame that the tabs share: a top bar, and what the tab shows
// under it.
type homeTab struct {
	key string
	// title draws what the bar begins with, and tools the buttons it ends with.
	title, tools func()
	// scrolled reports whether something lies under the bar, which is of frosted
	// glass then, with a hairline where line is set.
	scrolled func() bool
	line     bool
	// fades has what scrolls dissolve under the dock.
	fades bool
	body  func()
}

func (f *phone) renderHomeTab(h homeTab) {
	ground, vp := kit.PhonePageCanvas(f.t.Dark, f.p), f.host.Viewport
	ui.Box().Key(h.key+"-tab").Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		ui.Column().Style(everywhere, s.Top(live.Of(func() float32 { return f.topInset() + f.homeRowH() }))).Children(h.body)
		if h.fades {
			live.From(func() float32 {
				edge, typing := f.edge()
				if typing {
					return 0
				}
				return kit.PhoneDockBottomOffset(vp(), edge) + kit.PhoneDockHeightFor(vp())*0.65
			}, func(high float32) { kit.RenderMobileBottomScrollEdge(ground, high) })
		}
		bar := ui.Row().Key(h.key+"-topbar").Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Gap(8), s.ZIndex(6), live.Style(func() s.Attr {
			top := f.topInset()
			return s.Of(s.Height(top+f.homeRowH()), s.Padding(top, 14+vp().SafeRight, 0, 14+vp().SafeLeft))
		}))
		if f.IsDesktopPlatform() {
			bar.DragWindow()
		}
		bar.Children(func() {
			live.Show(h.scrolled, func() {
				kit.ApplyMobileTopBarFrostedGlass(ui.Box().Style(everywhere).IgnoreInput(true), ground)
				if h.line {
					kit.PhoneHomeTopBarScrollHairline(f.p).Key(h.key + "-topbar-hairline")
				}
			})
			h.title()
			ui.Spacer()
			ui.Row().Key(h.key+"-top-actions").Style(s.Gap(kit.PhoneTopBarActionGap), s.MarginRight(kit.PhoneTopBarActionRightBleed)).Children(h.tools)
		})
	})
}

// homeTitle is Kong's mark and the name of a tab, which leads back to the top.
func (f *phone) homeTitle(key, title string, up func() bool) kit.PhoneHomeTopBarTitleOpts {
	return kit.PhoneHomeTopBarTitleOpts{
		Key: key, Title: title, Theme: f.t, Palette: f.p, Running: f.host.AnySessionRunning, DisableMotion: f.still, Height: kit.WorkspaceControlSize(28),
		OnClick: func() {
			if up() {
				kit.PlayTouchHapticLight()
			}
		},
	}
}

// homeTools draws the buttons all tabs have, after those of the tab itself.
func (f *phone) homeTools(key string, own ...kit.PhoneTopBarUtilityItem) {
	kit.PhoneHomeTopBarUtilities(kit.PhoneHomeTopBarUtilitiesOpts{
		Theme: f.t, Palette: f.p, Tx: f.tx, KeyPrefix: key, ButtonSize: kit.WorkspaceControlSize(44), DisableMotion: f.still, LeadingItems: own,
		OnToggleTheme: func() {
			kit.PlayTouchHapticSelection()
			f.host.MobileToggleAppearance()
		},
		OnOpenSettings: func() {
			kit.PlayTouchHapticSelection()
			f.host.OpenSettings()
		},
	})
}

// renderSessionsTab draws the list of sessions, which is the sidebar's.
func (f *phone) renderSessionsTab() {
	const key = "phone-sessions"
	f.renderHomeTab(homeTab{
		key: key, scrolled: live.Of(func() bool { return f.host.SidebarListScrollY() > 2 }),
		title: func() {
			kit.PhoneHomeTopBarTitle(f.homeTitle("sidebar-brand-row", f.tx.MobileTabSessions(), func() bool {
				if f.host.SidebarListScrollY() <= 1 {
					return false
				}
				f.host.ScrollSidebarListToTop()
				return true
			}))
			f.host.MobileRenderSessionsScope(f.t, f.p)
		},
		tools: func() { f.homeTools(key, f.host.MobileSessionsFilter(f.t, f.p)) },
		body:  func() { f.host.RenderSidebarBody(f.p, live.Just(float32(0))) },
	})
}

// renderBotsTab draws the list of Bots, which the Bots UI has. New Bot is the
// round button of the dock.
func (f *phone) renderBotsTab() {
	const key = "phone-bots"
	page, vp := &f.PhoneShell.BotsScroll, f.host.Viewport
	f.renderHomeTab(homeTab{
		key: key, line: true, fades: true, scrolled: func() bool { return page.Y() > 4 },
		title: func() {
			kit.PhoneHomeTopBarTitle(f.homeTitle(key+"-title", f.tx.MobileTabBots(), func() bool { return toTop(page) }))
		},
		tools: func() { f.homeTools(key) },
		body: func() {
			list := ui.ScrollView().Key(key+"-scroll").Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).TrackScroll(page).ScrollbarAxes(false, true)
			f.refreshes(list, page)
			list.Children(func() {
				ui.Column().Key(key+"-content").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), live.Style(func() s.Attr {
					return s.Padding(4, 14+vp().SafeRight, f.dockRoom(), 14+vp().SafeLeft)
				})).Children(func() { f.host.MobileRenderBots(f.p) })
			})
		},
	})
}

// renderTasksTab draws the two pages of the Tasks tab, the list of tasks, and the
// runs and Workflows. The bar names both, and the round button of the dock makes a
// new one of what the page shows.
func (f *phone) renderTasksTab() {
	const key = "phone-tasks"
	vp, flows := f.host.Viewport, live.Of(func() bool { return f.PhoneShell.WorkflowsPage })
	page := func(title string, second bool) kit.PhoneHomeTopBarPage {
		return kit.PhoneHomeTopBarPage{Title: title, On: func() bool { return f.PhoneShell.WorkflowsPage == second }, OnClick: func() {
			if f.PhoneShell.WorkflowsPage != second {
				kit.PlayTouchHapticSelection()
				f.PhoneShell.WorkflowsPage = second
			} else if toTop(f.phoneTasksScroll()) {
				kit.PlayTouchHapticLight()
			}
		}}
	}
	f.renderHomeTab(homeTab{
		key: key, line: true, fades: true, scrolled: live.Of(func() bool { return f.phoneTasksScroll().Y() > 4 }),
		title: func() {
			kit.PhoneHomeTopBarPages(f.homeTitle(key+"-title", f.tx.IssuesTitle(), nil), []kit.PhoneHomeTopBarPage{page(f.tx.IssuesTitle(), false), page(f.tx.FlowTitle(), true)})
		},
		tools: func() {
			live.From(flows, func(flows bool) {
				if flows {
					f.homeTools(key)
				} else {
					f.homeTools(key, f.host.MobileTasksFilter(f.t, f.p))
				}
			})
		},
		body: func() {
			ui.DynamicOn(flows, func(flows bool) {
				scroll := f.phoneTasksScroll()
				args := PhoneTasksArgs{
					Width: live.Of(func() float32 { return vp().WindowW }), Left: live.Of(func() float32 { return 14 + vp().SafeLeft }), Right: live.Of(func() float32 { return 14 + vp().SafeRight }),
					Bottom: live.Of(f.dockRoom), Scroll: scroll, Refresh: func(list ui.Element) { f.refreshes(list, scroll) }, Back: kit.PhonePageCanvas(f.t.Dark, f.p),
				}
				if flows {
					f.host.MobileRenderWorkflows(f.t, f.p, args)
				} else {
					f.host.MobileRenderTasks(f.t, f.p, args)
				}
			})
		},
	})
}

// dockRoom is the room a list keeps under its end for the dock.
func (f *phone) dockRoom() float32 {
	edge, typing := f.edge()
	return kit.PhoneDockScrollPadBottom(f.host.Viewport(), edge, typing)
}

// phoneTasksScroll is how far the page of the Tasks tab that shows is
// scrolled.
func (w *Controller) phoneTasksScroll() *ui.ScrollState {
	if w.PhoneShell.WorkflowsPage {
		return &w.PhoneShell.FlowsScroll
	}
	return &w.PhoneShell.TasksScroll
}

// refreshes has a pull on the list of a tab read the devices again.
func (f *phone) refreshes(list ui.Element, scroll *ui.ScrollState) {
	if !kit.HasTouchPointer() {
		return
	}
	refreshing := live.Field(f.host.MobileRefreshing)
	list.PullToRefresh(refreshing, f.host.MobileTriggerRefresh)
	// The sign of it would lie over the rows as the list scrolls under it.
	ui.Watch(func() bool { return scroll.Y() > 1 }, func(away, _ bool) {
		if away {
			refreshing.Set(false)
		}
	})
}
