package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const phoneDockTabGap = float32(2)

// phoneDockTabWidths shares the pill among the tabs, whose names need that much
// each: equal widths as long as every name fits one, else a long name takes from
// the others what they have above a finger's width. Without room for that all
// tabs show their icon alone, instead of names cut short.
func phoneDockTabWidths(pillW float32, needs []float32) (widths []float32, named bool) {
	n := float32(len(needs))
	avail := pillW - 8 - (n-1)*phoneDockTabGap
	share := max(0, avail/n)
	widths = make([]float32, len(needs))
	widest, sum := float32(0), float32(0)
	for i, need := range needs {
		widths[i] = share
		widest = max(widest, need)
		sum += max(kit.MinTouchTarget, need)
	}
	if widest <= share {
		return widths, true
	}
	if sum > avail {
		return widths, false
	}
	for i, need := range needs {
		widths[i] = max(kit.MinTouchTarget, need) + (avail-sum)/n
	}
	return widths, true
}

// renderHome draws the page a phone begins with: its four tabs, the dock with
// their names, the round buttons to search and for something new, and the sheet
// of a new task.
func (f *phone) renderHome() {
	ground := kit.PhonePageCanvas(f.t.Dark, f.p)
	below := func() bool { return kit.SheetsUp() > 0.005 }
	ui.Column().Key("phone-home-root").Style(filled, s.Grow(1), s.Background(ground), s.When(below, s.Background(s.Hex("#000000"))), s.Overflow(s.Clip)).Children(func() {
		kit.RenderPhoneLiquidBackdrop(f.t.Dark, f.p)
		kit.StepsBack(ui.Column().Key("phone-home-body").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.ZIndex(1), s.When(below, s.Background(ground)))).Children(func() {
			live.From(func() kit.PhoneRootTab { return f.PhoneShell.Tab }, f.renderTab)
		})
		live.Show(func() bool { _, typing := f.edge(); return !typing }, func() {
			live.From(func() bool { return f.host.Viewport().IsShort() }, f.renderDock)
		})
		f.renderNewTaskSheet()
	})
}

// edge is what the system keeps at the bottom of the screen, and whether that is
// the keyboard.
func (f *phone) edge() (height float32, typing bool) {
	return kit.PhoneBottomInsets(f.host.Viewport())
}

// dockTab is a tab of the home, and how much in it waits for the user.
type dockTab struct {
	key     string
	tab     kit.PhoneRootTab
	label   string
	icon    kit.IconRef
	waiting func() int
}

// dock is the bar at the bottom of the home. On its side a phone has it lower,
// with the names beside the icons, and in the middle instead of across the whole
// screen.
type dock struct {
	*phone
	low  bool
	high float32
	tabs []dockTab
	// needs is the room the tabs' names want, and share what they get.
	needs []float32
	share func() dockShare
}

type dockShare struct {
	widths []float32
	named  bool
}

func (f *phone) renderDock(low bool) {
	d := &dock{phone: f, low: low, high: kit.PhoneDockHeightFor(f.host.Viewport())}
	// The tabs count what waits for the user: the Bots theirs, the sessions
	// everything else. The one the home opens on is the nearest to a right
	// thumb of the two in the middle.
	d.tabs = []dockTab{
		{key: "phone-dock-tab-bots", tab: kit.PhoneTabBots, label: f.tx.MobileTabBots(), icon: kit.MobileBotsIcon, waiting: func() int { _, n := f.host.MobileWaitingBots(); return n }},
		{key: "phone-dock-tab-tasks", tab: kit.PhoneTabTasks, label: f.tx.IssuesTitle(), icon: kit.TaskIcon, waiting: live.Just(0)},
		{key: "phone-dock-tab-sessions", tab: kit.PhoneTabSessions, label: f.tx.MobileTabSessions(), icon: kit.MobileSessionsIcon, waiting: f.host.MobileWaitingCount},
		{key: "phone-dock-tab-usage", tab: kit.PhoneTabUsage, label: f.tx.MobileTabUsage(), icon: kit.MobileUsageIcon, waiting: live.Just(0)},
	}
	for _, it := range d.tabs {
		need := ui.ShapeText(it.label, s.Of(s.FontSize(d.labelSize()), s.FontWeight(kit.WeightStrong)), 0).Width + 4
		if low {
			need += 22 + 5 + 6 // the icon beside the label
		}
		d.needs = append(d.needs, need)
	}
	bar := ui.Row().Key("phone-home-dock").Style(s.Position(s.Absolute), s.Height(d.high), s.Gap(8), s.ZIndex(12), live.Style(func() s.Attr {
		vp := f.host.Viewport()
		edge, _ := f.edge()
		return s.Of(s.Left(14+vp.SafeLeft), s.Right(14+vp.SafeRight), s.Bottom(kit.PhoneDockBottomOffset(vp, edge)))
	})).PassThrough(true)
	if low {
		bar.Style(s.Justify(s.Center))
	}
	bar.Children(func() {
		d.renderPill()
		d.renderSearch()
		d.renderOrb()
	})
}

func (d *dock) labelSize() float32 {
	if d.low {
		return kit.FontLabel
	}
	return kit.FontMicro
}

// tabHigh is the height of a tab.
func (d *dock) tabHigh() float32 {
	if d.low {
		return kit.PhoneDockCompactHeight - 8
	}
	return 44
}

func (d *dock) at() int {
	for i, it := range d.tabs {
		if it.tab == d.PhoneShell.Tab {
			return i
		}
	}
	return 0
}

func (d *dock) renderPill() {
	pill := ui.Row().Key("phone-home-dock-pill").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(d.high), s.Radius(d.high/2), s.Padding(4), s.Gap(phoneDockTabGap))
	if d.low {
		pill.Style(s.MaxWidth(kit.PhoneDockCompactMaxWidth))
	}
	kit.ApplyMobileFloatingPillGlass(pill, d.p, d.high/2, ui.Element{})
	pill.Children(func() {
		space := kit.Space()
		d.share = live.Memo(func() (to dockShare) {
			width := space().Width
			if width <= 0 {
				vp := d.host.Viewport()
				if width = vp.WindowW - 28 - vp.SafeLeft - vp.SafeRight - 2*(8+d.high); d.low {
					width = min(width, kit.PhoneDockCompactMaxWidth)
				}
			}
			to.widths, to.named = phoneDockTabWidths(width, d.needs)
			return to
		})
		d.renderMark()
		for i, it := range d.tabs {
			d.renderDockTab(i, it)
		}
	})
}

// renderMark draws the light ground under the tab that shows, which glides to the
// next.
func (d *dock) renderMark() {
	fill, edge, shadow := s.RGBA(255, 255, 255, 0.72).Mix(d.p.Accent, 0.07), s.RGBA(255, 255, 255, 0.90), s.RGBA(0, 0, 0, 0.07)
	if d.t.Dark {
		fill, edge, shadow = s.RGBA(255, 255, 255, 0.16).Mix(d.p.Accent, 0.14), s.RGBA(255, 255, 255, 0.24), s.RGBA(0, 0, 0, 0.28)
	}
	glide := kit.MotionSelectionGlideAnim(kit.MotionContextMode())
	x := kit.Moving(func() float32 {
		x := float32(0)
		for _, w := range d.share().widths[:d.at()] {
			x += w + phoneDockTabGap
		}
		return x
	}, glide, d.still)
	w := kit.Moving(func() float32 { return d.share().widths[d.at()] }, glide, d.still)
	ui.Box().Key("phone-dock-active-indicator").Style(s.Position(s.Absolute), s.Top(4), s.Bottom(4), s.Left(4), s.Dynamic(func() s.Attr { return s.Of(s.X(x.Get()), s.Width(max(0, w.Get()))) }),
		s.Radius(d.tabHigh()/2), s.Background(fill), s.BorderWidth(0.5), s.BorderColor(edge), s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: shadow})).IgnoreInput(true).AccessHidden(true)
}

func (d *dock) renderDockTab(i int, it dockTab) {
	p, high := d.p, d.tabHigh()
	active := live.Of(func() bool { return d.PhoneShell.Tab == it.tab })
	btn := ui.ButtonBase().Key(it.key).Style(s.Width(func() float32 { return d.share().widths[i] }), s.NoShrink(true), s.Height(high), s.Radius(high/2), s.ZIndex(1),
		s.TextColor(p.Text.Mix(p.Muted, 0.42)), kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed.Alpha(0.55)), s.TextColor(p.Text)),
		kit.Holds(active, s.Background(s.Transparent), s.TextColor(p.Accent))).Role(ui.RoleTab).AccessSelected(active).Label(it.label)
	kit.ApplyHoverColorTransition(btn)
	btn.Children(func() {
		stack := ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(2))
		if d.low {
			stack.Style(s.Direction(s.Horizontal), s.Gap(5))
		}
		kit.ApplyTouchPressScaleTarget(btn, stack, 0.90, d.still)
		named := live.Of(func() bool { return d.share().named })
		stack.Children(func() {
			ui.Box().Style(s.Width(22), s.Height(18), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				it.icon.StandardView(s.Color{})
				live.Show(func() bool { return it.waiting() > 0 }, func() { d.renderWaiting(it, named) })
			})
			live.Show(named, func() {
				ui.Text(it.label).Style(s.FontSize(d.labelSize()), s.FontWeight(kit.WeightStrong), s.SingleLine(true))
			})
		})
	})
	kit.BindTouchClick(btn, func() { d.turnTo(it.tab) })
}

// renderWaiting counts what waits for the user in a tab.
func (d *dock) renderWaiting(it dockTab, named func() bool) {
	ground := d.p.Danger
	if ground.A == 0 {
		ground = s.Hex("#ef4444")
	}
	badge := ui.Box().Key(it.key+"-badge").Style(s.Position(s.Absolute), s.Top(-3), s.MinWidth(16), s.Height(15), s.Padding(0, 4), s.Radius(7.5), s.Align(s.Center), s.Justify(s.Center), s.Background(ground),
		s.Right(func() float32 {
			if d.low && named() {
				return 14 // the label is at the icon's other side
			}
			return -10
		})).IgnoreInput(true)
	kit.ApplySmoothWidthTransition(badge)
	badge.Children(func() {
		kit.ApplyNumericRollTransition(ui.Text(live.Of(func() string { return kit.MobileBadgeCountText(it.waiting()) })).
			Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(s.Hex("#ffffff")), s.SingleLine(true)))
	})
}

// turnTo shows a tab, or the top of the one that shows already.
func (d *dock) turnTo(tab kit.PhoneRootTab) {
	was := d.PhoneShell.Tab
	if tab != was {
		kit.PlayTouchHapticSelection()
		if d.PhoneShell.Tab = tab; tab == kit.PhoneTabUsage {
			d.host.MobileActivateUsageTab()
		} else if was == kit.PhoneTabUsage {
			d.host.MobileDeactivateUsageTab()
		}
		return
	}
	kit.PlayTouchHapticLight()
	switch tab {
	case kit.PhoneTabSessions:
		d.host.ScrollSidebarListToTop()
	case kit.PhoneTabBots:
		toTop(&d.PhoneShell.BotsScroll)
	case kit.PhoneTabTasks:
		toTop(d.phoneTasksScroll())
	case kit.PhoneTabUsage:
		d.host.MobileScrollUsageTabToTop()
	}
}

// toTop scrolls a page to its top, and reports whether it was elsewhere.
func toTop(page *ui.ScrollState) bool {
	if page.Y() <= 1 {
		return false
	}
	kit.GlideToTop(page)
	return true
}

// renderSearch draws the round button that finds anything: sessions, tasks,
// projects and commands.
func (d *dock) renderSearch() {
	label := d.tx.PaletteTitle()
	btn := d.roundButton("phone-dock-search", func(btn, vis ui.Element) {
		kit.ApplyMobileFloatingPillGlass(vis, d.p, d.high/2, btn)
		vis.Children(func() { kit.SearchIcon.DrawView(18, d.p.Text.Mix(d.p.Muted, 0.25), 0, true) })
	}).Label(label).Tooltip(label)
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		d.host.OpenQuickPalette(false)
	})
}

// makes is what the round button at the end makes. Every tab has it, so the dock
// stays as it is from tab to tab: on Bots it makes a Bot, on Tasks a task or a run
// of a Workflow, elsewhere a session.
func (d *dock) makes() (label string, run func()) {
	switch tab := d.PhoneShell.Tab; {
	case tab == kit.PhoneTabBots:
		return d.tx.BotsNewBot(), d.host.MobileMeetBot
	case tab == kit.PhoneTabTasks && d.PhoneShell.WorkflowsPage:
		return d.tx.FlowListStart(), d.host.MobileStartWorkflow
	case tab == kit.PhoneTabTasks:
		return d.tx.IssuesNew(), d.host.MobileNewTask
	}
	return d.tx.MobileNewTaskOrb(), d.openPhoneNewTask
}

func (d *dock) renderOrb() {
	accent, white, black := d.p.Accent, s.Hex("#ffffff"), s.Hex("#000000")
	icon := d.p.AccentOnSolid
	if icon.A == 0 {
		icon = white
	}
	label := live.Of(func() string { label, _ := d.makes(); return label })
	btn := d.roundButton("phone-dock-orb", func(btn, vis ui.Element) {
		if !kit.ApplyMobileTintedOrbGlass(vis, btn, accent, d.high/2) {
			fill := func(top, foot s.Color) s.Attr {
				return ui.GradientFill(ui.LinearGradient{Angle: 180, From: top, To: foot})
			}
			vis.Style(fill(accent.Mix(white, 0.16), accent), s.BorderWidth(1), s.BorderColor(accent.Mix(white, 0.30)), s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: accent.Alpha(0.38)}))
			if !kit.HasTouchPointer() {
				vis.Style(s.GroupHover(fill(accent.Mix(white, 0.22), accent.Mix(white, 0.05))))
			}
			vis.Style(s.GroupPressed(fill(accent, accent.Mix(black, 0.14))))
		}
		vis.Children(func() { kit.NewTabIcon.DrawView(20, icon, 0, true) })
	}).Label(label).Tooltip(label)
	kit.BindTouchClick(btn, func() {
		d.BlurFocusedInputs()
		kit.PlayTouchHapticSelection()
		_, run := d.makes()
		run()
	})
}

// roundButton is a button beside the tabs, as high as they are.
func (d *dock) roundButton(key string, draw func(btn, vis ui.Element)) ui.Element {
	btn := ui.ButtonBase().Key(key).Group().Style(s.Width(d.high), s.Height(d.high), s.NoShrink(true), s.Radius(d.high/2))
	return btn.Children(func() {
		vis := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(d.high/2), s.Align(s.Center), s.Justify(s.Center))
		kit.ApplyTouchPressScaleTarget(btn, vis, 0.90, d.still)
		draw(btn, vis)
	})
}

func (w *Controller) openPhoneNewTask() {
	w.PhoneShell.NewTaskProjectExpanded = false
	w.PhoneShell.NewTaskBranches.Expanded = false
	w.PhoneShell.NewTaskBranches.FilterActive = false
	w.PhoneShell.NewTaskBranches.Loaded = false
	w.PhoneShell.ActiveModal = kit.PhoneModalNewTask
	if w.PhoneShell.NewTask.ProjectID != "" {
		w.host.MobileEnsureEnginesForProject(w.PhoneShell.NewTask.ProjectID)
	}
}
