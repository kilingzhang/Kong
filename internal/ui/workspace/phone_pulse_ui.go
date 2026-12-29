package workspace

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// What Pulse shows beside the sessions, which are the sidebar's.

// PulseApprovals are the sessions whose request shows as a card.
func (w *Controller) PulseApprovals(c *ui.Context) []string {
	items := w.host.MobilePendingApprovalItems(w.host.Tx(c))
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].SessionID
	}
	return ids
}

func (w *Controller) PulseScreens() int { return len(w.host.MobileResidentRemoteDesktops()) }

func (w *Controller) PulseBots() (bots, attention int) { return w.host.MobileWaitingBots() }

func (w *Controller) RenderPulseBots(c *ui.Context, p kit.Palette) {
	w.host.MobileRenderWaitingBots(c, p)
}

// RenderPulseApprovals draws a card for each session with a request, to answer
// it without opening the session.
func (w *Controller) RenderPulseApprovals(c *ui.Context, t *ui.Theme, p kit.Palette) {
	tx, still := w.host.Tx(c), kit.MotionDisabled(w.host.Motion(), c)
	for _, item := range w.host.MobilePendingApprovalItems(tx) {
		w.renderPhonePulseApprovalCard(c, t, p, tx, item, still)
	}
}

// RenderPulseScreens shows the remote desktops that are still open. One put
// away from its floating window keeps running, and this is where the user finds
// it again or ends it.
func (w *Controller) RenderPulseScreens(c *ui.Context, t *ui.Theme, p kit.Palette) {
	tx, still := w.host.Tx(c), kit.MotionDisabled(w.host.Motion(), c)
	for _, screen := range w.host.MobileResidentRemoteDesktops() {
		w.renderPhonePulseScreenCard(c, t, p, tx, screen, still)
	}
}

func (w *Controller) renderPhonePulseApprovalCard(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	item kit.MobileApprovalCardItem,
	disableMotion bool,
) {
	cardBg, borderCol := kit.PhoneCardSurface(t.Dark, p)
	borderW := float32(0.5)
	if item.RiskDanger {
		borderCol = p.Danger.Alpha(0.58)
		borderW = 1
	}
	cardKey := fmt.Sprintf("pulse-approval-%s-%s", item.SessionID, item.RequestID)
	card := kit.ApplyCollapseTransition(c, ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).Padding(12).Gap(8).
		Background(cardBg).Border(borderW, borderCol))
	kit.ApplyPhoneCardElevation(card, t.Dark)

	card.Children(func() {
		w.renderPhonePulseApprovalMeta(c, t, p, item)

		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if item.RiskDanger {
				kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			}
			titleCol := p.Text
			if item.RiskDanger {
				titleCol = p.Danger
			}
			if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
				Source: item.Title, Title: true, FontSize: kit.FontHeading, FontWeight: kit.WeightStrong,
				MaxLines: 1, Tone: titleCol, ToneOverride: true,
			}); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(item.Title)).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(titleCol).
					Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			}
			if item.QueueLen > 1 {
				ui.Box(c).Height(18).Padding(0, 6).Radius(9).Center().
					Background(p.Warning.Alpha(0.16)).Children(func() {
					kit.ApplyNumericRollTransition(c, ui.Text(c, fmt.Sprintf("+%d", item.QueueLen-1)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
						FontFeatures("tnum").TextColor(p.Warning).SingleLine(), false)
				})
			}
		})

		if summary := strings.TrimSpace(item.Summary); summary != "" {
			if item.Kind == string(agentproto.PendingRequestDynamicToolCall) {
				ui.Text(c, summary).FontSize(kit.FontBody).TextColor(p.Muted).
					MaxLines(3).Ellipsis("…")
			} else if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
				Source: summary, Tone: p.Muted, ToneOverride: true, MaxLines: 3,
			}); ok {
				md.FillWidth().MinWidth(0)
			} else {
				ui.Text(c, summary).FontSize(kit.FontBody).TextColor(p.Muted).
					MaxLines(3).Ellipsis("…")
			}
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
			ui.Column(c.Key(cardKey+"-cmd")).FillWidth().MinWidth(0).Radius(10).
				Padding(8, 10).Background(codeBg).Border(0.5, codeBorder).Children(func() {
				ui.Text(c, cmd).Font(w.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(codeFg).MaxLines(4).Ellipsis("…")
			})
		}

		w.renderPhonePulseApprovalActions(c, p, tx, cardKey, item, disableMotion)
	})
}

func (w *Controller) renderPhonePulseApprovalMeta(c *ui.Context, t *ui.Theme, p kit.Palette, item kit.MobileApprovalCardItem) {
	ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		if host := strings.TrimSpace(item.HostLabel); host != "" {
			ui.Row(c).Height(20).MaxWidth(132).MinWidth(0).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.06)).Children(func() {
				kit.SidebarMachineIcon.DrawView(c, 11.5, p.Muted, 0, true).Shrink(0)
				ui.Text(c, kit.DisplayHostLabel(host)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).
					SingleLine().Ellipsis("…").MinWidth(0)
			})
		}
		if item.IsWorktree {
			pillBg := p.Accent.Alpha(0.12)
			if t.Dark {
				pillBg = p.Accent.Alpha(0.18)
			}
			ui.Row(c).Height(20).MaxWidth(164).MinWidth(0).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(pillBg).Children(func() {
				ui.Text(c, "wt").FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine().Shrink(0)
				if branch := strings.TrimSpace(item.Branch); branch != "" {
					ui.Text(c, branch).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
		} else if branch := strings.TrimSpace(item.Branch); branch != "" {
			ui.Row(c).Height(20).MaxWidth(164).MinWidth(0).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.06)).Children(func() {
				kit.GitIcon.DrawView(c, 11.5, p.Muted, 0, true).Shrink(0)
				ui.Text(c, branch).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
		if eng := strings.TrimSpace(item.Engine); eng != "" {
			ui.Box(c).Height(20).Padding(0, 6).Radius(6).Center().Shrink(0).
				Background(p.Text.Alpha(0.06)).Tooltip(eng).Children(func() {
				kit.EngineBrandIcon(eng).DrawView(c, 12.5, kit.EngineBrandColor(eng, t.Dark, p.Muted, false, false), 0, false).Label(eng)
			})
		}
		if title := strings.TrimSpace(item.SessionTitle); title != "" {
			ui.Row(c).MinHeight(20).MinWidth(0).Shrink(1).AlignItems(ui.Center).Children(func() {
				if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
					Source: title, Title: true, FontSize: kit.FontLabel, FontWeight: kit.WeightRegular,
					MaxLines: 1, Tone: p.Muted, ToneOverride: true,
				}); ok {
					md.Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(title)).FontSize(kit.FontLabel).TextColor(p.Muted).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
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
	// A question has no yes or no: it is answered in its chat.
	asks := item.Asks
	ui.Row(c).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		appBg := p.Accent
		if item.RiskDanger {
			appBg = p.Danger
		}
		appFg := p.AccentOnSolid
		if appFg.A == 0 {
			appFg = ui.Hex("#ffffff")
		}
		if !asks {
			approveBtn := ui.ButtonBase(c.Key(cardKey + "-approve")).Grow(1).MinHeight(kit.MinTouchTarget).
				Radius(10).Center().Label(tx.MobilePulseApprove())
			approveBtn.Children(func() {
				fill := appBg
				if approveBtn.Pressed() {
					fill = appBg.Mix(ui.Hex("#000000"), 0.14)
				}
				vis := ui.Box(c).FillWidth().MinHeight(kit.MinTouchTarget).Padding(0, 10).Radius(10).Center().Background(fill)
				kit.ApplyTouchPressScaleTarget(c, approveBtn, vis, 0.94, disableMotion)
				vis.Children(func() {
					ui.Text(c, tx.MobilePulseApprove()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(appFg).SingleLine()
				})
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
		}

		rejBg := p.DangerContainer
		if rejBg.A == 0 {
			rejBg = p.Danger.Alpha(0.11)
		}
		rejectBtn := ui.ButtonBase(c.Key(cardKey + "-reject")).MinHeight(kit.MinTouchTarget).
			Radius(10).Center().Label(tx.MobilePulseReject())
		rejectBtn.Children(func() {
			bg := rejBg
			if rejectBtn.Pressed() {
				bg = p.Danger.Alpha(0.22)
			}
			vis := ui.Box(c).MinHeight(kit.MinTouchTarget).Padding(0, 12).Radius(10).Center().Background(bg)
			kit.ApplyTouchPressScaleTarget(c, rejectBtn, vis, 0.94, disableMotion)
			vis.Children(func() {
				ui.Text(c, tx.MobilePulseReject()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Danger).SingleLine()
			})
		})
		rejectBtn.OnClick(func() {
			act := "decline"
			if asks {
				act = "cancel"
			}
			w.TouchHapticWarning(c)
			w.host.MobileRespondApproval(item.SessionID, item.RequestID, agentproto.RequestDecision{
				Action:             act,
				HandlerAttribution: "user",
			})
		})

		openBtn := ui.ButtonBase(c.Key(cardKey + "-open")).MinHeight(kit.MinTouchTarget).
			Radius(10).Center().Label(tx.MobilePulseOpenThread())
		openFg := p.Text
		if asks {
			openBtn.Grow(1)
			openFg = appFg
		}
		openBtn.Children(func() {
			openBg := p.Text.Alpha(0.06)
			if openBtn.Pressed() {
				openBg = p.Pressed
			} else if kit.TouchHover(c, openBtn) {
				openBg = p.Hover
			}
			if asks {
				openBg = p.Accent
				if openBtn.Pressed() {
					openBg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
				}
			}
			vis := ui.Box(c).FillWidth().MinHeight(kit.MinTouchTarget).Padding(0, 12).Radius(10).Center().Background(openBg)
			kit.ApplyTouchPressScaleTarget(c, openBtn, vis, 0.94, disableMotion)
			vis.Children(func() {
				ui.Text(c, tx.MobilePulseOpenThread()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(openFg).SingleLine()
			})
		})
		openBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenSessionInThread(item.SessionID)
		})
	})
}

func (w *Controller) renderPhonePulseScreenCard(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	rd kit.MobileResidentRDInfo,
	disableMotion bool,
) {
	cardBg, _ := kit.PhoneCardSurface(t.Dark, p)
	statusCol := p.Success
	badgeText := tx.RemoteDesktopStatusLive()
	switch {
	case rd.Phase == "reconnecting":
		statusCol = p.Warning
		badgeText = tx.RemoteDesktopStatusReconnecting()
		if rd.ReconnectAttempt > 0 {
			badgeText += " #" + strconv.Itoa(rd.ReconnectAttempt)
		}
	case rd.Phase == "connecting":
		statusCol = p.Warning
		badgeText = tx.RemoteDesktopConnecting()
	case rd.PiP:
		statusCol = p.Accent
		badgeText = tx.RemoteDesktopStatusPiP()
	case rd.Tier == "background":
		statusCol = p.Muted
		badgeText = tx.RemoteDesktopStatusBackground()
	}
	label := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), rd.Label)
	cardKey := "phone-pulse-screen-" + kit.FirstNonEmptyString(rd.Key, rd.HostID)

	resCard := kit.ApplyCollapseTransition(c, ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).Padding(12, 14, 8, 14).Gap(6).
		Background(cardBg).Border(0.5, p.Accent.Alpha(0.28)))
	kit.ApplyPhoneCardElevation(resCard, t.Dark)
	resCard.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
			tileBg := p.Accent.Alpha(0.12)
			tile := ui.Box(c).Size(36, 36).Radius(11).Center().Shrink(0).Background(tileBg)
			tile.Children(func() {
				kit.WSRemoteDesktopIcon.DrawView(c, 17, p.Accent, 0, true).AccessHidden(true)
				ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(9, 9).Radius(4.5).
					Background(statusCol).Border(1.5, kit.PhoneCardOpaqueSurface(t.Dark, p)).AccessHidden(true)
			})
			ui.Text(c, label).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			kit.ApplyContentMorphTransition(c, ui.Text(c, badgeText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(statusCol).SingleLine().Shrink(0))
		})

		// The buttons are a finger tall and draw smaller than that.
		ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
			targetHost := kit.FirstNonEmptyString(rd.HostID, rd.Key)
			expBtn := ui.ButtonBase(c.Key(cardKey+"-expand")).Grow(1).MinHeight(kit.MinTouchTarget).Margin(0, 3, 0, 0).
				Radius(10).Center().Label(tx.MobileRDPiPExpand())
			expFg := p.AccentOnSolid
			expBtn.Children(func() {
				expBg := p.Accent
				if expBtn.Pressed() {
					expBg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
				}
				vis := ui.Row(c).FillWidth().MinHeight(36).Radius(10).Padding(0, 12).Gap(6).Center().Background(expBg)
				kit.ApplyTouchPressScaleTarget(c, expBtn, vis, 0.95, disableMotion)
				vis.Children(func() {
					kit.RDFullScreenIcon.DrawView(c, 13.5, expFg, 0, true)
					ui.Text(c, tx.MobileRDPiPExpand()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(expFg).SingleLine()
				})
			})
			expBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileOpenRemoteDesktopHost(targetHost)
			})

			pipBtn := ui.ButtonBase(c.Key(cardKey+"-pip")).Size(kit.MinTouchTarget, kit.MinTouchTarget).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopMiniMonitor()).Tooltip(tx.RemoteDesktopMiniMonitor()).AccessSelected(rd.PiP)
			pipBg := p.Text.Alpha(0.055)
			pipFg := p.Muted
			if rd.PiP {
				pipBg = p.Accent.Alpha(0.14)
				pipFg = p.Accent
			}
			if pipBtn.Pressed() {
				pipBg = p.Pressed
				if !rd.PiP {
					pipFg = p.Text
				}
			}
			pipBtn.Children(func() {
				vis := ui.Box(c).Size(38, 36).Radius(10).Center().Background(pipBg)
				kit.ApplyTouchPressScaleTarget(c, pipBtn, vis, 0.90, disableMotion)
				vis.Children(func() { kit.RDPiPIcon.StandardView(c, pipFg) })
			})
			pipBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileToggleRemoteDesktopPiP(rd.Key)
			})

			discBtn := ui.ButtonBase(c.Key(cardKey+"-disc")).Size(kit.MinTouchTarget, kit.MinTouchTarget).Margin(0, -3, 0, 0).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
			discBg := p.Danger.Alpha(0.10)
			if discBtn.Pressed() {
				discBg = p.Danger.Alpha(0.20)
			}
			discBtn.Children(func() {
				vis := ui.Box(c).Size(38, 36).Radius(10).Center().Background(discBg)
				kit.ApplyTouchPressScaleTarget(c, discBtn, vis, 0.90, disableMotion)
				vis.Children(func() { kit.CloseIcon.StandardView(c, p.Danger) })
			})
			discBtn.OnClick(func() {
				w.TouchHapticWarning(c)
				w.host.MobileDisconnectRemoteDesktop(rd.Key)
			})
		})
	})
}
