package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderPhonePulseTab renders the cross-device Pulse feed showing pending
// confirmations, running live sessions, and theme/settings top controls.
func (w *Controller) RenderPhonePulseTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32, pendingTotal int) {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	_, _, safeBottom, _ := c.SafeArea()
	hwBottom := vp.HWBottom
	if !vp.KeyboardOpen && safeBottom > hwBottom {
		hwBottom = safeBottom
	}

	approvals := w.host.MobilePendingApprovalItems(tx)
	running := w.phonePulseRunningSessions()
	if len(approvals) > pendingTotal {
		pendingTotal = len(approvals)
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := kit.PhoneTopBarRowHeight
	if w.IsDesktopPlatform() {
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	totalTopH := topInset + rowH
	padBottom := kit.PhoneDockScrollPadBottom(hwBottom, vp.KeyboardOpen)
	emptyMinH := max(float32(240), vp.WindowH-totalTopH-padBottom-20)

	ui.Box(c.Key("phone-pulse-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		scroll := ui.Scroll(c.Key("phone-pulse-scroll")).Absolute().Fill().
			TrackScroll(&w.PhoneShell.PulseScroll).ScrollbarAxes(false, true)
		scrollViewH := scroll.LayoutBounds().H
		if scrollViewH <= 0 {
			scrollViewH = max(float32(200), vp.WindowH-totalTopH-padBottom)
		}
		lastRunTopY := ui.Local(c.Root(), "phone-pulse-run-top-y", func() float32 { return 0 })
		scroll.Children(func() {
			ui.Column(c.Key("phone-pulse-content")).FillWidth().MinWidth(0).
				Padding(totalTopH+4, 14+vp.SafeRight, padBottom, 14+vp.SafeLeft).Gap(12).Children(func() {
				if len(approvals) == 0 && len(running) == 0 {
					w.renderPhonePulseEmpty(c, t, p, tx, emptyMinH)
					return
				}
				if len(approvals) > 0 {
					w.renderPhonePulseSectionHeader(c, p, "phone-pulse-pending-hdr", tx.MobilePulseHeading(), len(approvals), true)
					for i, item := range approvals {
						w.renderPhonePulseApprovalCard(c, t, p, tx, i, item, disableMotion)
					}
				}
				if len(running) > 0 {
					hdrRow := w.renderPhonePulseSectionHeader(c, p, "phone-pulse-running-hdr", tx.MobilePulseRunningHeading(), len(running), false)
					rowsTopY := *lastRunTopY
					if sb, hb := scroll.LayoutBounds(), hdrRow.LayoutBounds(); hb.H > 0 && sb.H > 0 {
						rowsTopY = hb.Y - sb.Y + w.PhoneShell.PulseScroll.Y + hb.H + 12
						*lastRunTopY = rowsTopY
					} else if len(approvals) == 0 {
						rowsTopY = totalTopH + 4 + 24 + 12
					}
					if len(running) > 12 && rowsTopY > 0 {
						overscan := max(float32(140), scrollViewH*0.25)
						first, last, topH, botH, virtual := kit.VirtualRowRange(w.PhoneShell.PulseScroll.Y, scrollViewH, rowsTopY, 56, 12, len(running), overscan)
						if virtual {
							if topH > 0 {
								ui.Box(c.Key("phone-pulse-run-vpad-top")).FillWidth().Height(topH).Shrink(0)
							}
							for i := first; i < last; i++ {
								w.renderPhonePulseRunningRow(c, t, p, m, tx, running[i], disableMotion)
							}
							if botH > 0 {
								ui.Box(c.Key("phone-pulse-run-vpad-bot")).FillWidth().Height(botH).Shrink(0)
							}
							return
						}
					}
					for _, sess := range running {
						w.renderPhonePulseRunningRow(c, t, p, m, tx, sess, disableMotion)
					}
				}
			})
		})

		w.renderPhonePulseTopBar(c, phonePulseTopBarArgs{
			t: t, p: p, tx: tx, vp: vp, topInset: topInset, rowH: rowH,
			pendingTotal: pendingTotal, disableMotion: disableMotion,
		})
	})
}

type phonePulseTopBarArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	vp            kit.ViewportProfile
	topInset      float32
	rowH          float32
	pendingTotal  int
	disableMotion bool
}

func (w *Controller) phonePulseRunningSessions() []agentproto.Session {
	visible := w.host.MobileVisibleSessions()
	var running []agentproto.Session
	for _, sess := range visible {
		if sess.ArchivedAt == nil && !sess.IsHiddenChild() && sess.Status == "running" {
			running = append(running, sess)
		}
	}
	return running
}

func (w *Controller) renderPhonePulseTopBar(c *ui.Context, args phonePulseTopBarArgs) {
	t, p, tx, vp := args.t, args.p, args.tx, args.vp
	topInset, rowH, pendingTotal, disableMotion := args.topInset, args.rowH, args.pendingTotal, args.disableMotion
	totalTopH := topInset + rowH
	bar := ui.Row(c.Key("phone-pulse-topbar")).Absolute().Top(0).Left(0).Right(0).
		Height(totalTopH).Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
		Gap(8).AlignItems(ui.Center).ZIndex(6)
	scrolled := w.PhoneShell.PulseScroll.Y > 4
	if scrolled {
		topBg := p.Canvas
		topBg.A = 255
		kit.ApplyMobileOverlayPaneGlass(c, bar, topBg, w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	bar.Children(func() {
		ui.Text(c, tx.MobileTabPulse()).FontSize(20).FontWeight(700).TextColor(p.Text).SingleLine()
		if pendingTotal > 0 {
			badgeCol := p.Danger
			badgeBg := p.DangerContainer
			if badgeBg.A == 0 {
				badgeBg = badgeCol.Alpha(0.14)
			}
			ui.Row(c.Key("phone-pulse-pending-chip")).Height(22).Padding(0, 8).Radius(11).
				Center().Background(badgeBg).Border(0.5, badgeCol.Alpha(0.32)).Children(func() {
				ui.Text(c, kit.MobileBadgeCountText(pendingTotal)).FontSize(12).FontWeight(700).
					FontFeatures("tnum").TextColor(badgeCol).SingleLine()
			})
		}
		ui.Spacer(c)

		w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-pulse", disableMotion)

		if scrolled {
			ui.Box(c.Key("phone-pulse-topbar-hairline")).Absolute().Left(0).Right(0).Bottom(0).
				Height(0.5).Background(p.Border.Alpha(0.65)).IgnoreInput(true)
		}
	})
}

func (w *Controller) renderPhoneHomeTopBarUtilities(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	keyPrefix string,
	disableMotion bool,
) {
	btnSize := w.TouchControlSize(c, 44)
	themeBtn := ui.ButtonBase(c.Key(keyPrefix+"-theme-toggle")).Size(btnSize, btnSize).
		Radius(12).Center().Shrink(0).
		Label(tx.SidebarToggleAppearance()).Tooltip(tx.SidebarToggleAppearance())
	themeFg := p.Muted
	if themeBtn.Pressed() {
		themeBtn.Background(p.Pressed)
		themeFg = p.Text
	} else if kit.TouchHover(c, themeBtn) {
		themeBtn.Background(p.Hover)
		themeFg = p.Text
	}
	kit.ApplyTouchPressScale(c, themeBtn, 0.92, disableMotion)
	themeIcon := kit.AgentMoonIcon
	if t.Dark {
		themeIcon = kit.AgentSunIcon
	}
	themeBtn.Children(func() { themeIcon.StandardView(c, themeFg) })
	kit.BindTouchClick(c, themeBtn, func() {
		w.TouchHapticSelection(c)
		w.host.MobileToggleAppearance(c)
	})

	cfgBtn := ui.ButtonBase(c.Key(keyPrefix+"-settings-btn")).Size(btnSize, btnSize).
		Radius(12).Center().Shrink(0).
		Label(tx.SidebarOpenSettings()).Tooltip(tx.SidebarOpenSettings())
	cfgFg := p.Muted
	if cfgBtn.Pressed() {
		cfgBtn.Background(p.Pressed)
		cfgFg = p.Text
	} else if kit.TouchHover(c, cfgBtn) {
		cfgBtn.Background(p.Hover)
		cfgFg = p.Text
	}
	kit.ApplyTouchPressScale(c, cfgBtn, 0.92, disableMotion)
	cfgBtn.Children(func() { kit.SettingsIcon.StandardView(c, cfgFg) })
	kit.BindTouchClick(c, cfgBtn, func() {
		w.TouchHapticSelection(c)
		w.host.OpenSettings()
	})
}

func (w *Controller) renderPhonePulseEmpty(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, minH float32) {
	ui.Column(c.Key("phone-pulse-empty")).FillWidth().MinHeight(max(float32(240), minH)).Center().
		Padding(20, 20).Gap(10).Children(func() {
		kit.RenderPixelPlanetBadge(c, 36, t.Dark, p)
		ui.Text(c, tx.MobilePulseEmptyTitle()).FontSize(16).FontWeight(600).
			TextColor(p.Text).TextAlign(ui.Center)
		ui.Text(c, tx.MobilePulseEmptyDesc()).FontSize(13).TextColor(p.Muted).
			TextAlign(ui.Center).MaxWidth(280)
	})
}

func (w *Controller) renderPhonePulseSectionHeader(
	c *ui.Context,
	p kit.Palette,
	key, title string,
	count int,
	urgent bool,
) ui.Element {
	tone := p.Muted
	if urgent {
		tone = p.Danger
	}
	row := ui.Row(c.Key(key)).FillWidth().Padding(2, 2, 0, 2).Gap(6).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Muted).SingleLine().Grow(1).MinWidth(0)
		ui.Box(c).Height(20).Padding(0, 7).Radius(10).Center().
			Background(tone.Alpha(0.12)).Children(func() {
			ui.Text(c, fmt.Sprintf("%d", count)).FontSize(11).FontWeight(600).
				FontFeatures("tnum").TextColor(tone).SingleLine()
		})
	})
	return row
}

func (w *Controller) renderPhonePulseApprovalCard(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	idx int,
	item kit.MobileApprovalCardItem,
	disableMotion bool,
) {
	cardBg := p.SurfaceRaised
	if cardBg.A == 0 {
		cardBg = p.SurfaceSubtle
	}
	borderCol := p.Border.Alpha(0.85)
	borderW := float32(0.75)
	if item.RiskDanger {
		borderCol = p.Danger.Alpha(0.58)
		borderW = 1
	}
	cardKey := fmt.Sprintf("pulse-approval-%d-%s-%s", idx, item.SessionID, item.RequestID)
	card := ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(14).Padding(12).Gap(8).
		Background(cardBg).Border(borderW, borderCol)

	card.Children(func() {
		w.renderPhonePulseApprovalMeta(c, p, item)

		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if item.RiskDanger {
				kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			}
			titleCol := p.Text
			if item.RiskDanger {
				titleCol = p.Danger
			}
			ui.Text(c, item.Title).FontSize(14.5).FontWeight(600).TextColor(titleCol).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if item.QueueLen > 1 {
				ui.Box(c).Height(18).Padding(0, 6).Radius(9).Center().
					Background(p.Warning.Alpha(0.16)).Children(func() {
					ui.Text(c, fmt.Sprintf("+%d", item.QueueLen-1)).FontSize(10.5).FontWeight(600).
						FontFeatures("tnum").TextColor(p.Warning).SingleLine()
				})
			}
		})

		if strings.TrimSpace(item.Summary) != "" {
			ui.Text(c, strings.TrimSpace(item.Summary)).FontSize(12.5).TextColor(p.Muted).
				MaxLines(3).Ellipsis("…")
		}

		if cmd := strings.TrimSpace(item.CommandPreview); cmd != "" {
			codeBg := p.SurfaceSubtle
			codeBorder := p.Border.Alpha(0.75)
			codeFg := p.Text
			if t.Dark {
				codeBg = p.Canvas.Mix(ui.Hex("#000000"), 0.20)
			}
			if item.RiskDanger {
				codeBg = p.DangerContainer
				if codeBg.A == 0 {
					codeBg = p.Danger.Alpha(0.12)
				}
				codeBorder = p.Danger.Alpha(0.45)
				codeFg = p.Danger
			}
			mono := kit.MonoFontFamily(w.host.MonoFontFamily(), "SF Mono, Menlo, monospace")
			ui.Column(c.Key(cardKey+"-cmd")).FillWidth().MinWidth(0).Radius(10).
				Padding(8, 10).Background(codeBg).Border(0.5, codeBorder).Children(func() {
				ui.Text(c, cmd).Font(mono).FontSize(12).TextColor(codeFg).MaxLines(4).Ellipsis("…")
			})
		}

		w.renderPhonePulseApprovalActions(c, p, tx, cardKey, item, disableMotion)
	})
}

func (w *Controller) renderPhonePulseApprovalMeta(c *ui.Context, p kit.Palette, item kit.MobileApprovalCardItem) {
	ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		if host := strings.TrimSpace(item.HostLabel); host != "" {
			ui.Row(c).Height(20).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.06)).Children(func() {
				kit.SidebarMachineIcon.DrawView(c, 11.5, p.Muted, 0, true)
				ui.Text(c, kit.DisplayHostLabel(host)).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			})
		}
		if branch := strings.TrimSpace(item.Branch); branch != "" {
			ui.Row(c).Height(20).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.06)).Children(func() {
				kit.GitIcon.DrawView(c, 11.5, p.Muted, 0, true)
				ui.Text(c, branch).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine().Ellipsis("…")
			})
		}
		if eng := strings.TrimSpace(item.Engine); eng != "" {
			ui.Row(c).Height(20).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.06)).Children(func() {
				kit.EngineBrandIcon(eng).DrawView(c, 12, p.Muted, 0, false)
				ui.Text(c, eng).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			})
		}
		if title := strings.TrimSpace(item.SessionTitle); title != "" {
			ui.Text(c, title).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

func (w *Controller) renderPhonePulseApprovalActions(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	cardKey string,
	item kit.MobileApprovalCardItem,
	disableMotion bool,
) {
	ui.Row(c).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		appBg := p.Accent
		if item.RiskDanger {
			appBg = p.Danger
		}
		appFg := p.AccentOnSolid
		if appFg.A == 0 {
			appFg = ui.Hex("#ffffff")
		}
		approveBtn := ui.ButtonBase(c.Key(cardKey+"-approve")).Grow(1).MinHeight(40).
			Radius(10).Padding(0, 10).Center().Label(tx.MobilePulseApprove())
		fill := appBg
		if approveBtn.Pressed() {
			fill = appBg.Mix(ui.Hex("#000000"), 0.14)
		}
		approveBtn.Background(fill)
		kit.ApplyTouchPressScale(c, approveBtn, 0.96, disableMotion)
		approveBtn.Children(func() {
			ui.Text(c, tx.MobilePulseApprove()).FontSize(13).FontWeight(600).TextColor(appFg).SingleLine()
		})
		approveBtn.OnClick(func() {
			dec := agentproto.RequestDecision{
				Action:             "accept",
				HandlerAttribution: "user",
			}
			if item.Kind == string(agentproto.PendingRequestPermissions) {
				dec.GrantScope = "turn"
			}
			w.TouchHapticSuccess(c)
			w.host.MobileRespondApproval(item.SessionID, item.RequestID, dec)
		})

		rejBg := p.DangerContainer
		if rejBg.A == 0 {
			rejBg = p.Danger.Alpha(0.14)
		}
		rejectBtn := ui.ButtonBase(c.Key(cardKey+"-reject")).MinHeight(40).
			Radius(10).Padding(0, 12).Center().Label(tx.MobilePulseReject())
		if rejectBtn.Pressed() {
			rejBg = p.Danger.Alpha(0.24)
		}
		rejectBtn.Background(rejBg).Border(0.5, p.Danger.Alpha(0.32))
		kit.ApplyTouchPressScale(c, rejectBtn, 0.96, disableMotion)
		rejectBtn.Children(func() {
			ui.Text(c, tx.MobilePulseReject()).FontSize(13).FontWeight(600).TextColor(p.Danger).SingleLine()
		})
		rejectBtn.OnClick(func() {
			act := "decline"
			if item.Kind == string(agentproto.PendingRequestUserInput) {
				act = "cancel"
			}
			w.TouchHapticWarning(c)
			w.host.MobileRespondApproval(item.SessionID, item.RequestID, agentproto.RequestDecision{
				Action:             act,
				HandlerAttribution: "user",
			})
		})

		openBtn := ui.ButtonBase(c.Key(cardKey+"-open")).MinHeight(40).
			Radius(10).Padding(0, 12).Center().Label(tx.MobilePulseOpenThread())
		openBg := p.SurfaceSubtle
		if openBtn.Pressed() {
			openBg = p.Pressed
		} else if kit.TouchHover(c, openBtn) {
			openBg = p.Hover
		}
		openBtn.Background(openBg).Border(0.5, p.Border.Alpha(0.75))
		kit.ApplyTouchPressScale(c, openBtn, 0.96, disableMotion)
		openBtn.Children(func() {
			ui.Text(c, tx.MobilePulseOpenThread()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		openBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.PhoneShell.EnteredFromPulse = true
			w.host.MobileOpenSessionInThread(item.SessionID)
		})
	})
}

func (w *Controller) renderPhonePulseRunningRow(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
	tx locales.Messages,
	sess agentproto.Session,
	disableMotion bool,
) {
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		title = tx.AgentNewSession()
	}
	cardBg := p.SurfaceRaised
	if cardBg.A == 0 {
		cardBg = p.SurfaceSubtle
	}
	btn := ui.ButtonBase(c.Key("pulse-running-"+sess.ID)).FillWidth().MinHeight(56).
		Radius(13).Padding(10, 12).Gap(10).AlignItems(ui.Center).Label(title)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else {
		btn.Background(cardBg)
	}
	btn.Border(0.5, p.Border.Alpha(0.75))
	kit.ApplyTouchPressScale(c, btn, 0.985, disableMotion)

	sid := kit.AgentSessionServerID(sess)
	hostLabel := ""
	if sid != kit.LocalServerID {
		hostLabel = kit.DisplayHostLabel(w.host.MobileServerLabel(sid))
	}
	projName := ""
	if proj, ok := w.host.FindProject(sess.ProjectID); ok {
		projName = kit.ProjectDisplayName(tx, proj)
	}
	effEngine := sess.EffectiveEngine()
	startMs := max(sess.UpdatedAt, sess.CreatedAt)
	if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		startMs = *sess.TurnStartedAt
	}
	var elapsed time.Duration
	if startMs > 0 {
		elapsed = max(0, c.Now().Sub(time.UnixMilli(startMs)))
	}

	btn.Children(func() {
		ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Running), disableMotion)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, title).FontSize(max(14.5, m.FontSize+1)).FontWeight(600).
				TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				if projName != "" {
					ui.Text(c, projName).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if branch := strings.TrimSpace(sess.Branch); branch != "" {
					ui.Text(c, branch).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
				}
				if hostLabel != "" {
					ui.Text(c, hostLabel).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(0)
				}
				kit.EngineBrandIcon(effEngine).DrawView(c, 12.5, p.Muted, 0, false)
			})
		})
		ui.Text(c, kit.FormatSidebarDuration(tx, elapsed)).FontSize(12).FontWeight(500).
			FontFeatures("tnum").TextColor(statusColors.Running).SingleLine().Shrink(0)
		kit.RenderDisclosureChevron(c, 12, 0.72, 0, p.Muted.Alpha(0.7))
	})

	btn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.PhoneShell.EnteredFromPulse = true
		w.host.MobileOpenSessionInThread(sess.ID)
	})
}
