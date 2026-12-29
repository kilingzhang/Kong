package workspace

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// PhoneTasksArgs describe the Tasks tab of the phone below its top bar.
type PhoneTasksArgs struct {
	// Width is what the tab has, Left and Right the room beside the cards, and
	// Bottom what the dock covers.
	Width, Left, Right, Bottom float32
	Scroll                     *ui.ScrollState
	Refresh                    func(scroll ui.Element)
	Back                       ui.Color
}

// renderPhoneTasksTab draws the phone's Tasks tab: the same frame as the other
// tabs around its two pages, the list of tasks and the runs and Workflows.
// The top bar names both, and the orb of the dock makes a new one of what the
// page shows.
func (w *Controller) renderPhoneTasksTab(c *ui.Context, t *ui.Theme, p kit.Palette, barHeight float32) {
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)
	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	back := kit.PhonePageCanvas(t.Dark, p)
	scroll := w.phoneTasksScroll()
	flows := w.PhoneShell.WorkflowsPage
	ui.Box(c.Key("phone-tasks-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		args := PhoneTasksArgs{
			Width: vp.WindowW, Left: 14 + vp.SafeLeft, Right: 14 + vp.SafeRight, Bottom: kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen),
			Scroll: scroll, Refresh: func(list ui.Element) { w.pullToRefresh(c, list, scroll) }, Back: back,
		}
		if flows {
			ui.Box(c.Key("phone-flows")).Absolute().Top(topInset + barHeight).Right(0).Bottom(0).Left(0).Children(func() {
				w.host.MobileRenderWorkflows(c, t, p, args)
			})
		} else {
			ui.Box(c.Key("phone-tasks")).Absolute().Top(topInset + barHeight).Right(0).Bottom(0).Left(0).Children(func() {
				w.host.MobileRenderTasks(c, t, p, args)
			})
		}
		if !kbOpen {
			fade := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "phone-tasks-bottom-edge", back, fade, w.IsDesktopPlatform(), w.host.Material() == 0)
		}
		tx := w.host.Tx(c)
		turn := func(to bool) func() {
			return func() {
				w.TouchHapticSelection(c)
				w.PhoneShell.WorkflowsPage = to
				c.Invalidate()
			}
		}
		var leading []kit.PhoneTopBarUtilityItem
		if !flows {
			leading = append(leading, w.host.MobileTasksFilter(c, t, p))
		}
		w.renderPhoneTabTopBar(c, "phone-tasks", tx.IssuesTitle(), scroll, phoneTabTopBarArgs{
			t: t, p: p, tx: tx, vp: vp, topInset: topInset, rowH: barHeight, disableMotion: kit.MotionDisabled(w.host.Motion(), c),
			pages: []kit.PhoneHomeTopBarPage{
				{Title: tx.IssuesTitle(), On: !flows, OnClick: turn(false)},
				{Title: tx.FlowTitle(), On: flows, OnClick: turn(true)},
			},
			leading: leading,
		})
	})
}

// phoneTasksScroll is how far the page of the Tasks tab that shows is
// scrolled.
func (w *Controller) phoneTasksScroll() *ui.ScrollState {
	if w.PhoneShell.WorkflowsPage {
		return &w.PhoneShell.FlowsScroll
	}
	return &w.PhoneShell.TasksScroll
}

// pullToRefresh has a pull on the list of a tab read the devices again.
func (w *Controller) pullToRefresh(c *ui.Context, list ui.Element, scroll *ui.ScrollState) {
	if !w.UseTouchUI(c) {
		return
	}
	rc := w.host.MobileRefreshControl()
	if rc == nil {
		return
	}
	if rc.Refreshing && scroll.Y > 1 {
		rc.Refreshing = false
	}
	if list.PullToRefresh(rc) {
		w.host.MobileTriggerRefresh()
	}
}

// phoneTabTopBarArgs carries what a phone home tab's top bar needs.
type phoneTabTopBarArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	vp            kit.ViewportProfile
	topInset      float32
	rowH          float32
	disableMotion bool
	// pages are the pages of a tab that has several: their names stand in
	// place of the title.
	pages []kit.PhoneHomeTopBarPage
	// leading are the buttons of the tab itself.
	leading []kit.PhoneTopBarUtilityItem
}

// renderPhoneTabTopBar is the top bar of a tab that has nothing of its own in
// it: the name, which leads back to the top, and the buttons all tabs have.
func (w *Controller) renderPhoneTabTopBar(c *ui.Context, key, title string, scroll *ui.ScrollState, args phoneTabTopBarArgs) {
	t, p, tx, vp := args.t, args.p, args.tx, args.vp
	topInset, rowH, disableMotion := args.topInset, args.rowH, args.disableMotion
	bar := ui.Row(c.Key(key+"-topbar")).Absolute().Top(0).Left(0).Right(0).
		Height(topInset+rowH).Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
		Gap(8).AlignItems(ui.Center).ZIndex(6)
	scrolled := scroll.Y > 4
	if scrolled {
		kit.ApplyMobileTopBarFrostedGlass(c, bar, kit.PhonePageCanvas(t.Dark, p), w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	bar.Children(func() {
		toTop := func() {
			if scroll.Y > 1 {
				w.TouchHapticLight(c)
				w.scrollPhoneStateToTop(scroll, disableMotion)
				c.Invalidate()
			}
		}
		opts := kit.PhoneHomeTopBarTitleOpts{
			Key:           key + "-title",
			Title:         title,
			Theme:         t,
			Palette:       p,
			Running:       w.host.AnySessionRunning(),
			DisableMotion: disableMotion,
			Height:        w.TouchControlSize(c, 28),
			OnClick:       toTop,
		}
		if len(args.pages) > 0 {
			// The name of the page that shows leads back to its top.
			pages := slices.Clone(args.pages)
			for i := range pages {
				if pages[i].On {
					pages[i].OnClick = toTop
				}
			}
			kit.PhoneHomeTopBarPages(c, opts, pages)
		} else {
			kit.PhoneHomeTopBarTitle(c, opts)
		}
		ui.Spacer(c)
		ui.Row(c.Key(key+"-top-actions")).Gap(kit.PhoneTopBarActionGap).
			Margin(0, kit.PhoneTopBarActionRightBleed, 0, 0).AlignItems(ui.Center).Children(func() {
			w.renderPhoneHomeTopBarUtilities(c, t, p, tx, key, disableMotion, args.leading...)
		})
		if scrolled {
			kit.PhoneHomeTopBarScrollHairline(c, key+"-topbar-hairline", p)
		}
	})
}

// renderPhoneHomeTopBarUtilities draws the buttons all tabs have, after those of
// the tab itself.
func (w *Controller) renderPhoneHomeTopBarUtilities(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	keyPrefix string,
	disableMotion bool,
	leading ...kit.PhoneTopBarUtilityItem,
) {
	kit.PhoneHomeTopBarUtilities(c, kit.PhoneHomeTopBarUtilitiesOpts{
		Theme:         t,
		Palette:       p,
		Tx:            tx,
		KeyPrefix:     keyPrefix,
		ButtonSize:    w.TouchControlSize(c, 44),
		DisableMotion: disableMotion,
		LeadingItems:  leading,
		OnToggleTheme: func() {
			w.TouchHapticSelection(c)
			w.host.MobileToggleAppearance(c)
		},
		OnOpenSettings: func() {
			w.TouchHapticSelection(c)
			w.host.OpenSettings()
		},
	})
}
