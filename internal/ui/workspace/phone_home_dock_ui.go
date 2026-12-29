package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// phoneDockTabLayout is how every dock tab lays out at the current width.
type phoneDockTabLayout struct {
	width    float32
	compact  bool
	iconOnly bool
}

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

type phoneDockTabSpec struct {
	key   string
	tab   kit.PhoneRootTab
	label string
	icon  kit.IconRef
	badge string
}

// RenderPhoneHomePage renders the four-tab phone root home page with its bottom
// Liquid Glass dock, the round buttons to search and for something new, and the
// modal task sheet.
func (w *Controller) RenderPhoneHomePage(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) ui.Element {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)

	bg := kit.PhonePageCanvas(t.Dark, p)

	headerH := kit.PhoneTopBarRowHeight
	if w.IsDesktopPlatform() {
		headerH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	bleedTop, bleedRight, bleedBottom, bleedLeft := kit.PhoneShellBleedInsets(vp)

	root := ui.Column(c.Key("phone-home-root")).Absolute().
		Top(-bleedTop).Right(-bleedRight).Bottom(-bleedBottom).Left(-bleedLeft).
		Background(bg).Clip()
	root.Children(func() {
		kit.RenderPhoneLiquidBackdrop(c, "phone-home-liquid-backdrop", t.Dark, p, w.host.Material() == 0)
		kit.ResetPhoneModalUnderlayProgress(c)
		body := ui.Column(c.Key("phone-home-body")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).ZIndex(1)
		if !kit.MotionDisabled(w.host.Motion(), c) && !c.Instant() {
			prevTab := ui.Local(c.Root(), "phone-home-prev-tab", func() kit.PhoneRootTab {
				return w.PhoneShell.Tab
			})
			if *prevTab != w.PhoneShell.Tab {
				*prevTab = w.PhoneShell.Tab
				body.Jump("phone-tab-fade", 0)
			}
			tp := body.AnimateTo("phone-tab-fade", 1, kit.MotionMicroAnim(kit.MotionContextMode(c)))
			if tp < 0.995 {
				body.Opacity(0.25+0.75*tp).Translate(0, (1-tp)*5)
			}
		}
		body.Children(func() {
			switch w.PhoneShell.Tab {
			case kit.PhoneTabUsage:
				w.host.MobileRenderUsageTab(c, t, p, m, headerH)
			case kit.PhoneTabBots:
				w.RenderPhoneBotsTab(c, t, p, headerH)
			case kit.PhoneTabTasks:
				w.renderPhoneTasksTab(c, t, p, headerH)
			default:
				w.Sidebar(c, t, p, m, headerH)
			}
		})

		if !kbOpen {
			w.renderPhoneHomeDock(c, t, p, tx, vp, hwBottom)
		}
		w.RenderPhoneNewTaskSheet(c, t, p, m)
		if underlayProg := kit.MaxPhoneModalUnderlayProgress(c); underlayProg > 0.005 {
			root.Background(ui.Hex("#000000"))
			body.Background(bg)
			kit.ApplyCupertinoUnderlayTransform(c, body, underlayProg)
		}
	})
	return root
}

func (w *Controller) renderPhoneHomeDock(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	vp kit.ViewportProfile,
	hwBottom float32,
) {
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	compact := vp.IsShort()
	dockH := kit.PhoneDockHeightFor(vp)
	bottomOffset := kit.PhoneDockBottomOffset(vp, hwBottom)
	dock := ui.Row(c.Key("phone-home-dock")).Absolute().Left(14 + vp.SafeLeft).Right(14 + vp.SafeRight).Bottom(bottomOffset).
		Height(dockH).Gap(8).AlignItems(ui.Center).ZIndex(12).PassThrough()
	if compact {
		// Landscape keeps the pill and orb together in the middle instead
		// of stretching the tabs across the whole phone.
		dock.Justify(ui.Center)
	}
	dock.Children(func() {
		pill := ui.Row(c.Key("phone-home-dock-pill")).Grow(1).MinWidth(0).Height(dockH).
			Radius(dockH / 2).Padding(4).Gap(2).AlignItems(ui.Center)
		if compact {
			pill.MaxWidth(kit.PhoneDockCompactMaxWidth)
		}
		kit.ApplyMobileFloatingPillGlass(c, pill, kit.MobileFloatingPillOpts{
			Palette:       p,
			Radius:        dockH / 2,
			Interactive:   false,
			Desktop:       w.IsDesktopPlatform(),
			GlassMaterial: w.host.Material() == 0,
		})

		// The tabs count what waits for the user: the Bots theirs, the sessions
		// everything else. The one the home opens on is the nearest to a right
		// thumb of the two in the middle.
		_, botsAttention := w.host.MobileWaitingBots()
		tabs := []phoneDockTabSpec{
			{key: "phone-dock-tab-bots", tab: kit.PhoneTabBots, label: tx.MobileTabBots(), icon: kit.MobileBotsIcon, badge: kit.MobileBadgeCountText(botsAttention)},
			{key: "phone-dock-tab-tasks", tab: kit.PhoneTabTasks, label: tx.IssuesTitle(), icon: kit.TaskIcon},
			{key: "phone-dock-tab-sessions", tab: kit.PhoneTabSessions, label: tx.MobileTabSessions(), icon: kit.MobileSessionsIcon, badge: kit.MobileBadgeCountText(w.host.MobileWaitingCount(c))},
			{key: "phone-dock-tab-usage", tab: kit.PhoneTabUsage, label: tx.MobileTabUsage(), icon: kit.MobileUsageIcon},
		}

		pillW := vp.WindowW - 28 - vp.SafeLeft - vp.SafeRight - 2*(8+dockH)
		if compact {
			pillW = min(pillW, kit.PhoneDockCompactMaxWidth)
		}
		labelSize := kit.FontMicro
		if compact {
			labelSize = kit.FontLabel
		}
		needs := make([]float32, len(tabs))
		for i, spec := range tabs {
			lw, _ := c.MeasureText(0, ui.Span{Text: spec.label, Size: labelSize, Weight: kit.WeightStrong})
			if compact {
				lw += 22 + 5 + 6 // icon beside the label
			}
			needs[i] = lw + 4
		}
		widths, named := phoneDockTabWidths(pillW, needs)
		iconOnly := vp.WindowW > 0 && !named

		pill.Children(func() {
			activeIdx := 0
			for i, spec := range tabs {
				if w.PhoneShell.Tab == spec.tab {
					activeIdx = i
					break
				}
			}
			if measured := pill.LayoutBounds().W; measured > 40 {
				widths, _ = phoneDockTabWidths(measured, needs)
			}
			btnH := float32(44)
			if compact {
				btnH = kit.PhoneDockCompactHeight - 8
			}
			if targetW := widths[activeIdx]; targetW > 1 {
				targetX := float32(0)
				for _, tabW := range widths[:activeIdx] {
					targetX += tabW + phoneDockTabGap
				}
				inited := ui.Local(pill, "phone-dock-ind-init", func() bool { return false })
				var indX, indW float32
				if disableMotion || c.Instant() || !*inited {
					*inited = true
					indX = pill.Jump("phone-dock-ind-x", targetX)
					indW = pill.Jump("phone-dock-ind-w", targetW)
				} else {
					anim := kit.MotionSelectionGlideAnim(kit.MotionMode(w.host.Motion()))
					anim.Spring.Precision = 0.2
					indX = pill.AnimateTo("phone-dock-ind-x", targetX, anim)
					indW = pill.AnimateTo("phone-dock-ind-w", targetW, anim)
				}
				selBg := ui.RGBA(255, 255, 255, 0.72).Mix(p.Accent, 0.07)
				selBorder := ui.RGBA(255, 255, 255, 0.90)
				selShadow := ui.RGBA(0, 0, 0, 0.07)
				if t.Dark {
					selBg = ui.RGBA(255, 255, 255, 0.16).Mix(p.Accent, 0.14)
					selBorder = ui.RGBA(255, 255, 255, 0.24)
					selShadow = ui.RGBA(0, 0, 0, 0.28)
				}
				ui.Box(c.Key("phone-dock-active-indicator")).
					Absolute().Top(4).Bottom(4).Left(4+indX).Width(indW).
					Radius(btnH/2).Background(selBg).Border(0.5, selBorder).
					Shadow(0, 2, 8, 0, selShadow).
					ZIndex(0).PassThrough().IgnoreInput(true).AccessHidden(true)
			}
			for i, spec := range tabs {
				w.renderPhoneHomeDockTab(c, t, p, spec, phoneDockTabLayout{width: widths[i], compact: compact, iconOnly: iconOnly}, disableMotion)
			}
		})

		w.renderPhoneDockSearch(c, p, dockH, disableMotion, tx.PaletteTitle())
		// Every tab has the orb, so the dock stays as it is from tab to tab.
		// On Bots it makes a Bot, on Tasks a task or a run of a Workflow, elsewhere
		// a session.
		switch tab := w.PhoneShell.Tab; {
		case tab == kit.PhoneTabBots:
			w.renderPhoneDockOrb(c, p, dockH, disableMotion, tx.BotsNewBot(), w.host.MobileMeetBot)
		case tab == kit.PhoneTabTasks && w.PhoneShell.WorkflowsPage:
			w.renderPhoneDockOrb(c, p, dockH, disableMotion, tx.FlowListStart(), w.host.MobileStartWorkflow)
		case tab == kit.PhoneTabTasks:
			w.renderPhoneDockOrb(c, p, dockH, disableMotion, tx.IssuesNew(), w.host.MobileNewTask)
		default:
			w.renderPhoneDockOrb(c, p, dockH, disableMotion, tx.MobileNewTaskOrb(), w.openPhoneNewTask)
		}
	})
}

func (w *Controller) scrollPhoneStateToTop(st *ui.ScrollState, disableMotion bool) {
	if st == nil || st.Y <= 1 {
		return
	}
	if disableMotion {
		st.Y = 0
		return
	}
	st.ScrollTo(0, 0, kit.ScrollGlideAnim(w.host.Motion()))
}

func (w *Controller) renderPhoneHomeDockTab(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	spec phoneDockTabSpec,
	layout phoneDockTabLayout,
	disableMotion bool,
) {
	compact, iconOnly := layout.compact, layout.iconOnly
	active := w.PhoneShell.Tab == spec.tab
	btnH := float32(44)
	if compact {
		btnH = kit.PhoneDockCompactHeight - 8
	}
	btn := ui.ButtonBase(c.Key(spec.key)).Width(layout.width).Shrink(0).Height(btnH).
		Radius(btnH / 2).Center().ZIndex(1).Role(ui.RoleTab).AccessSelected(active).Label(spec.label)

	fg := p.Text.Mix(p.Muted, 0.42)
	if active {
		fg = p.Accent
	} else if btn.Pressed() {
		btn.Background(p.Pressed.Alpha(0.55))
		fg = p.Text
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
		fg = p.Text
	}
	kit.ApplyHoverColorTransition(c, btn)

	btn.Children(func() {
		stack := ui.Column(c).Center().Gap(2)
		if compact {
			stack = ui.Row(c).Center().Gap(5)
		}
		kit.ApplyTouchPressScaleTarget(c, btn, stack, 0.90, disableMotion)
		stack.Children(func() {
			ui.Box(c).Size(22, 18).Center().Children(func() {
				spec.icon.StandardView(c, fg)
				if spec.badge != "" {
					badgeBg := p.Danger
					if badgeBg.A == 0 {
						badgeBg = ui.Hex("#ef4444")
					}
					// The label stands beside the icon in the short dock, so the
					// badge goes to the icon's other side there.
					badgeAt := ui.Box(c.Key(spec.key + "-badge")).Absolute().Top(-3)
					if compact && !iconOnly {
						badgeAt.Right(14)
					} else {
						badgeAt.Right(-10)
					}
					badgeBox := kit.ApplySmoothWidthTransition(c, badgeAt.
						MinWidth(16).Height(15).Padding(0, 4).Radius(7.5).Center().
						Background(badgeBg).IgnoreInput(true))
					badgeBox.Children(func() {
						kit.ApplyNumericRollTransition(c, ui.Text(c, spec.badge).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).FontFeatures("tnum").
							TextColor(ui.Hex("#ffffff")).SingleLine(), false)
					})
				}
			})
			if iconOnly {
				return
			}
			labelSize := kit.FontMicro
			if compact {
				labelSize = kit.FontLabel
			}
			ui.Text(c, spec.label).FontSize(labelSize).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
		})
	})

	kit.BindTouchClick(c, btn, func() {
		prev := w.PhoneShell.Tab
		if prev == spec.tab {
			w.TouchHapticLight(c)
			switch spec.tab {
			case kit.PhoneTabSessions:
				w.host.ScrollSidebarListToTop(disableMotion)
			case kit.PhoneTabBots:
				w.scrollPhoneStateToTop(&w.PhoneShell.BotsScroll, disableMotion)
			case kit.PhoneTabTasks:
				w.scrollPhoneStateToTop(w.phoneTasksScroll(), disableMotion)
			case kit.PhoneTabUsage:
				w.host.MobileScrollUsageTabToTop(disableMotion)
			}
			c.Invalidate()
			return
		}
		w.TouchHapticSelection(c)
		w.PhoneShell.Tab = spec.tab
		if spec.tab == kit.PhoneTabUsage && prev != kit.PhoneTabUsage {
			w.host.MobileActivateUsageTab()
		} else if prev == kit.PhoneTabUsage && spec.tab != kit.PhoneTabUsage {
			w.host.MobileDeactivateUsageTab()
		}
	})
}

// renderPhoneDockOrb draws the round button beside the tabs.
func (w *Controller) renderPhoneDockOrb(c *ui.Context, p kit.Palette, size float32, disableMotion bool, label string, run func()) {
	orb := ui.ButtonBase(c.Key("phone-dock-orb")).Size(size, size).Shrink(0).
		Radius(size / 2).Center().Label(label).Tooltip(label)

	topCol := p.Accent.Mix(ui.Hex("#ffffff"), 0.16)
	botCol := p.Accent
	if orb.Pressed() {
		topCol = p.Accent
		botCol = p.Accent.Mix(ui.Hex("#000000"), 0.14)
	} else if kit.TouchHover(c, orb) {
		topCol = p.Accent.Mix(ui.Hex("#ffffff"), 0.22)
		botCol = p.Accent.Mix(ui.Hex("#ffffff"), 0.05)
	}
	fg := p.AccentOnSolid
	if fg.A == 0 {
		fg = ui.Hex("#ffffff")
	}
	orb.Children(func() {
		vis := ui.Box(c).Fill().Radius(size / 2).Center()
		if !kit.ApplyMobileTintedOrbGlass(c, vis, p.Accent, size/2, orb.Pressed(), w.IsDesktopPlatform(), w.host.Material() == 0) {
			vis.LinearGradient(ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: topCol, At: 0},
					{Color: botCol, At: 1},
				},
			}).Border(1, p.Accent.Mix(ui.Hex("#ffffff"), 0.30)).
				Shadow(0, 6, 18, 0, p.Accent.Alpha(0.38))
		}
		kit.ApplyTouchPressScaleTarget(c, orb, vis, 0.90, disableMotion)
		vis.Children(func() {
			kit.NewTabIcon.DrawView(c, 20, fg, 0, true)
		})
	})
	kit.BindTouchClick(c, orb, func() {
		w.BlurFocusedInputs(c)
		w.TouchHapticSelection(c)
		run()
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

// renderPhoneDockSearch draws the round button that finds anything: sessions,
// tasks, projects and commands.
func (w *Controller) renderPhoneDockSearch(c *ui.Context, p kit.Palette, size float32, still bool, label string) {
	btn := ui.ButtonBase(c.Key("phone-dock-search")).Size(size, size).Shrink(0).Radius(size / 2).Center().Label(label).Tooltip(label)
	btn.Children(func() {
		vis := ui.Box(c).Fill().Radius(size / 2).Center()
		kit.ApplyMobileFloatingPillGlass(c, vis, kit.MobileFloatingPillOpts{
			Palette: p, Radius: size / 2, Interactive: true, Desktop: w.IsDesktopPlatform(), GlassMaterial: w.host.Material() == 0,
		})
		kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.90, still)
		vis.Children(func() { kit.SearchIcon.DrawView(c, 18, p.Text.Mix(p.Muted, 0.25), 0, true) })
	})
	kit.BindTouchClick(c, btn, func() {
		w.TouchHapticSelection(c)
		w.host.OpenQuickPalette(false)
	})
}
