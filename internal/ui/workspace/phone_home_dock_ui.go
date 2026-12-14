package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// phoneDockTabLayout is how every dock tab lays out at the current width.
type phoneDockTabLayout struct {
	minW     float32
	compact  bool
	iconOnly bool
}

type phoneDockTabSpec struct {
	key   string
	tab   kit.PhoneRootTab
	label string
	icon  kit.IconRef
	badge string
}

// RenderPhoneHomePage renders the five-tab phone root home page with its bottom
// Liquid Glass dock, floating New Task orb, and modal task sheet.
func (w *Controller) RenderPhoneHomePage(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) ui.Element {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)

	pending := w.host.MobileTotalPendingCount()
	if !w.PhoneShell.TabAutoSeeded {
		w.PhoneShell.TabAutoSeeded = true
		if w.PhoneShell.Tab == kit.PhoneTabSessions && pending > 0 {
			w.PhoneShell.Tab = kit.PhoneTabPulse
		}
	}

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
			case kit.PhoneTabPulse:
				w.RenderPhonePulseTab(c, t, p, m, headerH, pending)
			case kit.PhoneTabNodes:
				w.RenderPhoneNodesTab(c, t, p, m, headerH)
			case kit.PhoneTabUsage:
				w.host.MobileRenderUsageTab(c, t, p, m, headerH)
			case kit.PhoneTabBots:
				w.RenderPhoneBotsTab(c, t, p, m, headerH)
			default:
				w.Sidebar(c, t, p, m, headerH)
			}
		})

		if !kbOpen {
			w.renderPhoneHomeDock(c, t, p, tx, pending, vp, hwBottom)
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
	pending int,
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

		// The Assistant tab counts reports that need the user, as the
		// sidebar rows do.
		botsAttention := 0
		if cards, _ := w.host.MobileBotCards(); len(cards) > 0 {
			for _, card := range cards {
				if !card.Offline {
					botsAttention += card.AttentionCount
				}
			}
		}
		tabs := []phoneDockTabSpec{
			{
				key:   "phone-dock-tab-pulse",
				tab:   kit.PhoneTabPulse,
				label: tx.MobileTabPulse(),
				icon:  kit.MobilePulseIcon,
				badge: kit.MobileBadgeCountText(pending),
			},
			{
				key:   "phone-dock-tab-sessions",
				tab:   kit.PhoneTabSessions,
				label: tx.MobileTabSessions(),
				icon:  kit.MobileSessionsIcon,
			},
			{
				key:   "phone-dock-tab-bots",
				tab:   kit.PhoneTabBots,
				label: tx.MobileTabBots(),
				icon:  kit.MobileBotsIcon,
				badge: kit.MobileBadgeCountText(botsAttention),
			},
			{
				key:   "phone-dock-tab-nodes",
				tab:   kit.PhoneTabNodes,
				label: tx.MobileTabNodes(),
				icon:  kit.MobileNodesIcon,
			},
			{
				key:   "phone-dock-tab-usage",
				tab:   kit.PhoneTabUsage,
				label: tx.MobileTabUsage(),
				icon:  kit.MobileUsageIcon,
			},
		}

		// Drop every label together when the widest one cannot fit its tab
		// (large text on a small phone) instead of showing truncated "…".
		pillW := vp.WindowW - 28 - vp.SafeLeft - vp.SafeRight - 8 - dockH
		if compact {
			pillW = min(pillW, kit.PhoneDockCompactMaxWidth)
		}
		n := float32(len(tabs))
		gaps := (n - 1) * 2
		tabW := (pillW - 8 - gaps) / n
		labelSize, labelNeed := float32(10.5), float32(0)
		if compact {
			labelSize = 12
		}
		for _, spec := range tabs {
			lw, _ := c.MeasureText(0, ui.Span{Text: spec.label, Size: labelSize, Weight: 600})
			if compact {
				lw += 22 + 5 + 6 // icon beside the label
			}
			labelNeed = max(labelNeed, lw+4)
		}
		iconOnly := vp.WindowW > 0 && tabW < labelNeed
		// At a large interface scale on a small phone five 44pt tabs no
		// longer fit, so they share the pill instead of overflowing it.
		tabMinW := float32(kit.MinTouchTarget)
		if vp.WindowW > 0 && tabW < tabMinW {
			tabMinW = max(float32(28), tabW)
		}

		pill.Children(func() {
			activeIdx := 1
			for i, spec := range tabs {
				if w.PhoneShell.Tab == spec.tab {
					activeIdx = i
					break
				}
			}
			measuredPillW := pill.LayoutBounds().W
			if measuredPillW <= 40 {
				measuredPillW = pillW
			}
			slotW := max(float32(0), (measuredPillW-8-gaps)/n)
			btnH := float32(44)
			if compact {
				btnH = kit.PhoneDockCompactHeight - 8
			}
			if slotW > 1 {
				targetX := float32(activeIdx) * (slotW + 2)
				inited := ui.Local(pill, "phone-dock-ind-init", func() bool { return false })
				var indX float32
				if disableMotion || c.Instant() || !*inited {
					*inited = true
					indX = pill.Jump("phone-dock-ind-x", targetX)
				} else {
					anim := kit.MotionSelectionGlideAnim(kit.MotionMode(w.host.Motion()))
					anim.Spring.Precision = 0.2
					indX = pill.AnimateTo("phone-dock-ind-x", targetX, anim)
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
					Absolute().Top(4).Bottom(4).Left(4+indX).Width(slotW).
					Radius(btnH/2).Background(selBg).Border(0.5, selBorder).
					Shadow(0, 2, 8, 0, selShadow).
					ZIndex(0).PassThrough().IgnoreInput(true).AccessHidden(true)
			}
			for _, spec := range tabs {
				w.renderPhoneHomeDockTab(c, t, p, spec, phoneDockTabLayout{minW: tabMinW, compact: compact, iconOnly: iconOnly}, disableMotion)
			}
		})

		// The Assistant tab's own composer is its entry point, so it has no
		// second New Task button.
		if w.PhoneShell.Tab != kit.PhoneTabBots {
			w.renderPhoneNewTaskOrb(c, p, tx, dockH, disableMotion)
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
	minW, compact, iconOnly := layout.minW, layout.compact, layout.iconOnly
	active := w.PhoneShell.Tab == spec.tab
	btnH := float32(44)
	if compact {
		btnH = kit.PhoneDockCompactHeight - 8
	}
	btn := ui.ButtonBase(c.Key(spec.key)).Grow(1).MinWidth(minW).Height(btnH).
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
					badgeBox := kit.ApplySmoothWidthTransition(c, ui.Box(c.Key(spec.key+"-badge")).Absolute().Top(-3).Right(-10).
						MinWidth(16).Height(15).Padding(0, 4).Radius(7.5).Center().
						Background(badgeBg).IgnoreInput(true))
					badgeBox.Children(func() {
						kit.ApplyNumericRollTransition(c, ui.Text(c, spec.badge).FontSize(9.5).FontWeight(700).FontFeatures("tnum").
							TextColor(ui.Hex("#ffffff")).SingleLine(), false)
					})
				}
			})
			if iconOnly {
				return
			}
			labelSize := float32(10.5)
			if compact {
				labelSize = 12
			}
			ui.Text(c, spec.label).FontSize(labelSize).FontWeight(600).TextColor(fg).SingleLine()
		})
	})

	kit.BindTouchClick(c, btn, func() {
		prev := w.PhoneShell.Tab
		if prev == spec.tab {
			w.TouchHapticLight(c)
			switch spec.tab {
			case kit.PhoneTabPulse:
				w.scrollPhoneStateToTop(&w.PhoneShell.PulseScroll, disableMotion)
			case kit.PhoneTabSessions:
				w.host.ScrollSidebarListToTop(disableMotion)
			case kit.PhoneTabNodes:
				w.scrollPhoneStateToTop(&w.PhoneShell.NodesScroll, disableMotion)
			case kit.PhoneTabBots:
				w.scrollPhoneStateToTop(&w.PhoneShell.BotsScroll, disableMotion)
			case kit.PhoneTabUsage:
				w.host.MobileScrollUsageTabToTop(disableMotion)
			}
			c.Invalidate()
			return
		}
		w.TouchHapticSelection(c)
		w.PhoneShell.Tab = spec.tab
		if spec.tab == kit.PhoneTabBots {
			// The tab opens the assistant's chat at once; going back shows
			// its Activity and the other bots.
			if a, ok := w.phoneAssistantCard(); ok && a.ChatSessionID != "" && !a.Offline {
				w.host.MobileOpenSessionInThread(a.ChatSessionID)
			}
		}
		if spec.tab == kit.PhoneTabUsage && prev != kit.PhoneTabUsage {
			w.host.MobileActivateUsageTab()
		} else if prev == kit.PhoneTabUsage && spec.tab != kit.PhoneTabUsage {
			w.host.MobileDeactivateUsageTab()
		}
	})
}

func (w *Controller) renderPhoneNewTaskOrb(c *ui.Context, p kit.Palette, tx locales.Messages, size float32, disableMotion bool) {
	label := tx.MobileNewTaskOrb()
	orb := ui.ButtonBase(c.Key("phone-dock-new-task-orb")).Size(size, size).Shrink(0).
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
		w.PhoneShell.NewTaskProjectExpanded = false
		w.PhoneShell.NewTaskBranches.Expanded = false
		w.PhoneShell.NewTaskBranches.FilterActive = false
		w.PhoneShell.NewTaskBranches.Loaded = false
		w.PhoneShell.ActiveModal = kit.PhoneModalNewTask
		if w.PhoneShell.NewTask.ProjectID != "" {
			w.host.MobileEnsureEnginesForProject(w.PhoneShell.NewTask.ProjectID)
		}
	})
}
