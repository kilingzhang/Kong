package workspace

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderPhonePulseTab renders the cross-device Pulse feed showing pending
// confirmations, unread results, running live sessions, and top controls.
func (w *Controller) RenderPhonePulseTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32, pendingTotal int) {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)

	approvals := w.host.MobilePendingApprovalItems(tx)
	pulseSkip := make(map[string]struct{}, len(approvals))
	for _, item := range approvals {
		pulseSkip[item.SessionID] = struct{}{}
	}
	running := w.phonePulseRunningSessions(pulseSkip)
	bots := w.phonePulseBotCards()
	unread := w.phonePulseUnreadSessions(pulseSkip)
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
	padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)
	emptyMinH := max(float32(240), vp.WindowH-totalTopH-padBottom-20)

	ui.Box(c.Key("phone-pulse-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		// Start the viewport under the top bar so the system refresh indicator
		// lands below the safe area instead of over the status bar.
		scroll := ui.Scroll(c.Key("phone-pulse-scroll")).Absolute().Top(totalTopH).Right(0).Bottom(0).Left(0).
			TrackScroll(&w.PhoneShell.PulseScroll).ScrollbarAxes(false, true)
		if w.UseTouchUI(c) {
			if rc := w.host.MobileRefreshControl(); rc != nil {
				// The indicator is pinned to the viewport, so release it once
				// the feed scrolls under it; the fetch continues in the background.
				if rc.Refreshing && w.PhoneShell.PulseScroll.Y > 1 {
					rc.Refreshing = false
				}
				if scroll.PullToRefresh(rc) {
					w.host.MobileTriggerRefresh()
				}
			}
		}
		scrollViewH := scroll.LayoutBounds().H
		if scrollViewH <= 0 {
			scrollViewH = max(float32(200), vp.WindowH-totalTopH-padBottom)
		}
		lastRunTopY := ui.Local(c.Root(), "phone-pulse-run-top-y", func() float32 { return 0 })
		lastUnreadTopY := ui.Local(c.Root(), "phone-pulse-unread-top-y", func() float32 { return 0 })
		scroll.Children(func() {
			ui.Column(c.Key("phone-pulse-content")).FillWidth().MinWidth(0).
				Padding(4, 14+vp.SafeRight, padBottom, 14+vp.SafeLeft).Gap(12).Children(func() {
				if len(approvals) == 0 && len(bots) == 0 && len(unread) == 0 && len(running) == 0 {
					w.renderPhonePulseEmpty(c, t, p, tx, emptyMinH)
					return
				}
				if len(approvals) > 0 {
					w.renderPhonePulseSectionHeader(c, p, "phone-pulse-pending-hdr", tx.MobilePulseHeading(), len(approvals), true)
					for _, item := range approvals {
						w.renderPhonePulseApprovalCard(c, t, p, tx, item, disableMotion)
					}
				}
				w.renderPhonePulseBots(c, t, p, tx, bots, disableMotion)
				if len(unread) > 0 {
					statusColors := kit.SidebarSessionStatusColors(t.Dark)
					hdrRow := w.renderPhonePulseSectionHeaderTone(
						c, p, "phone-pulse-unread-hdr", tx.MobilePulseUnreadHeading(), len(unread),
						phonePulseUnreadTone(unread, statusColors),
					)
					rowsTopY := *lastUnreadTopY
					if sb, hb := scroll.LayoutBounds(), hdrRow.LayoutBounds(); hb.H > 0 && sb.H > 0 {
						rowsTopY = hb.Y - sb.Y + w.PhoneShell.PulseScroll.Y + hb.H + 12
						*lastUnreadTopY = rowsTopY
					} else if len(approvals) == 0 {
						rowsTopY = 4 + 24 + 12
					}
					if len(unread) > 12 && rowsTopY > 0 {
						overscan := max(float32(140), scrollViewH*0.25)
						first, last, topH, botH, virtual := kit.VirtualRowRange(w.PhoneShell.PulseScroll.Y, scrollViewH, rowsTopY, 56, 12, len(unread), overscan)
						if virtual {
							if topH > 0 {
								ui.Box(c.Key("phone-pulse-unread-vpad-top")).FillWidth().Height(topH).Shrink(0)
							}
							for i := first; i < last; i++ {
								w.renderPhonePulseUnreadRow(c, t, p, m, tx, unread[i], disableMotion)
							}
							if botH > 0 {
								ui.Box(c.Key("phone-pulse-unread-vpad-bot")).FillWidth().Height(botH).Shrink(0)
							}
						} else {
							for _, sess := range unread {
								w.renderPhonePulseUnreadRow(c, t, p, m, tx, sess, disableMotion)
							}
						}
					} else {
						for _, sess := range unread {
							w.renderPhonePulseUnreadRow(c, t, p, m, tx, sess, disableMotion)
						}
					}
				}
				if len(running) > 0 {
					hdrRow := w.renderPhonePulseSectionHeader(c, p, "phone-pulse-running-hdr", tx.MobilePulseRunningHeading(), len(running), false)
					rowsTopY := *lastRunTopY
					if sb, hb := scroll.LayoutBounds(), hdrRow.LayoutBounds(); hb.H > 0 && sb.H > 0 {
						rowsTopY = hb.Y - sb.Y + w.PhoneShell.PulseScroll.Y + hb.H + 12
						*lastRunTopY = rowsTopY
					} else if len(approvals) == 0 && len(unread) == 0 {
						rowsTopY = 4 + 24 + 12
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

		if w.PhoneShell.PulseScroll.Y > 0.5 {
			edgeAlpha := min(float32(1), w.PhoneShell.PulseScroll.Y/18)
			kit.RenderMobileTopScrollEdgeOpacity(c, "phone-pulse-top-edge", kit.PhonePageCanvas(t.Dark, p), 24, edgeAlpha, w.IsDesktopPlatform(), w.host.Material() == 0)
		}
		if !kbOpen {
			dockFadeH := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "phone-pulse-bottom-edge", kit.PhonePageCanvas(t.Dark, p), dockFadeH, w.IsDesktopPlatform(), w.host.Material() == 0)
		}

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

// phonePulseBotCards lists live bots with reports the user has not read,
// the ones that need the user first. Bot chats never show as unread
// sessions; the Bots section stands for them.
func (w *Controller) phonePulseBotCards() []kit.MobileBotCardItem {
	cards, _ := w.host.MobileBotCards()
	var out []kit.MobileBotCardItem
	for _, card := range cards {
		if card.Offline || !card.Enabled || (card.AttentionCount == 0 && card.UnreadCount == 0) {
			continue
		}
		out = append(out, card)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AttentionCount > 0 && out[j].AttentionCount == 0 })
	return out
}

// renderPhonePulseBots shows those bots with the Bots tab card, so a report
// reads the same in both places and opens the bot chat.
func (w *Controller) renderPhonePulseBots(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, bots []kit.MobileBotCardItem, disableMotion bool) {
	if len(bots) == 0 {
		return
	}
	colors := kit.SidebarSessionStatusColors(t.Dark)
	tone := colors.Completed
	if bots[0].AttentionCount > 0 {
		tone = colors.Pending
	}
	w.renderPhonePulseSectionHeaderTone(c, p, "phone-pulse-bots-hdr", tx.MobilePulseBotsHeading(), len(bots), tone)
	now := time.Now()
	for _, card := range bots {
		w.renderPhoneBotCard(c, t, p, tx, card, now, disableMotion)
	}
}

func (w *Controller) phonePulseUnreadSessions(skip map[string]struct{}) []agentproto.Session {
	visible := w.host.MobileVisibleSessions()
	var unread []agentproto.Session
	for _, sess := range visible {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || sess.IsBotChat() {
			continue
		}
		if !sess.HasUnread || sess.HasActiveWork() || sess.Status == "running" {
			continue
		}
		if sess.PendingCount > 0 || sess.PendingApprovalCount > 0 {
			continue
		}
		if _, ok := skip[sess.ID]; ok {
			continue
		}
		unread = append(unread, sess)
	}
	sort.SliceStable(unread, func(i, j int) bool {
		ri, rj := phonePulseUnreadRank(unread[i]), phonePulseUnreadRank(unread[j])
		if ri != rj {
			return ri < rj
		}
		if unread[i].UpdatedAt != unread[j].UpdatedAt {
			return unread[i].UpdatedAt > unread[j].UpdatedAt
		}
		return unread[i].ID < unread[j].ID
	})
	return unread
}

func phonePulseUnreadRank(sess agentproto.Session) int {
	switch {
	case sess.Status == "error":
		return 0
	case kit.SessionHasPlanReady(sess):
		return 1
	default:
		return 2
	}
}

func phonePulseUnreadTone(sessions []agentproto.Session, colors kit.SidebarSessionColors) ui.Color {
	allFailed, allPlanReady := len(sessions) > 0, len(sessions) > 0
	for _, sess := range sessions {
		if sess.Status != "error" {
			allFailed = false
		}
		if !kit.SessionHasPlanReady(sess) {
			allPlanReady = false
		}
	}
	if allFailed {
		return colors.Failed
	}
	if allPlanReady {
		return colors.PlanReady
	}
	return colors.Completed
}

func (w *Controller) phonePulseRunningSessions(skip map[string]struct{}) []agentproto.Session {
	visible := w.host.MobileVisibleSessions()
	var running []agentproto.Session
	for _, sess := range visible {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() {
			continue
		}
		if sess.PendingCount > 0 || sess.PendingApprovalCount > 0 {
			continue
		}
		if _, ok := skip[sess.ID]; ok {
			continue
		}
		if sess.Status == "running" || sess.HasActiveWork() {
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
		topBg := kit.PhonePageCanvas(t.Dark, p)
		kit.ApplyMobileTopBarFrostedGlass(c, bar, topBg, w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	bar.Children(func() {
		kit.PhoneHomeTopBarTitle(c, kit.PhoneHomeTopBarTitleOpts{
			Key:           "phone-pulse-title",
			Title:         tx.MobileTabPulse(),
			Theme:         t,
			Palette:       p,
			Running:       w.host.AnySessionRunning(),
			DisableMotion: disableMotion,
			Height:        w.TouchControlSize(c, 28),
			OnClick: func() {
				if w.PhoneShell.PulseScroll.Y > 1 {
					w.TouchHapticLight(c)
					w.scrollPhoneStateToTop(&w.PhoneShell.PulseScroll, disableMotion)
					c.Invalidate()
				}
			},
		})
		if pendingTotal > 0 {
			badgeCol := p.Danger
			badgeBg := p.DangerContainer
			if badgeBg.A == 0 {
				badgeBg = badgeCol.Alpha(0.14)
			}
			chip := kit.ApplySubtleFadeEnterExit(c, ui.Row(c.Key("phone-pulse-pending-chip")).Height(22).Padding(0, 8).Radius(11).
				Center().Background(badgeBg), 0)
			chip.Children(func() {
				kit.ApplyNumericRollTransition(c, ui.Text(c, kit.MobileBadgeCountText(pendingTotal)).FontSize(12).FontWeight(700).
					FontFeatures("tnum").TextColor(badgeCol).SingleLine(), false)
			})
		}
		ui.Spacer(c)

		ui.Row(c.Key("phone-pulse-top-actions")).Gap(kit.PhoneTopBarActionGap).
			Margin(0, kit.PhoneTopBarActionRightBleed, 0, 0).AlignItems(ui.Center).Children(func() {
			w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-pulse", disableMotion)
		})

		if scrolled {
			kit.PhoneHomeTopBarScrollHairline(c, "phone-pulse-topbar-hairline", p)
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
	return w.renderPhonePulseSectionHeaderTone(c, p, key, title, count, tone)
}

func (w *Controller) renderPhonePulseSectionHeaderTone(
	c *ui.Context,
	p kit.Palette,
	key, title string,
	count int,
	tone ui.Color,
) ui.Element {
	row := ui.Row(c.Key(key)).FillWidth().Padding(2, 2, 0, 2).Gap(6).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Muted).SingleLine().Grow(1).MinWidth(0)
		ui.Box(c).Height(20).Padding(0, 7).Radius(10).Center().
			Background(tone.Alpha(0.12)).Children(func() {
			kit.ApplyNumericRollTransition(c, ui.Text(c, fmt.Sprintf("%d", count)).FontSize(11).FontWeight(600).
				FontFeatures("tnum").TextColor(tone).SingleLine(), false)
		})
	})
	return row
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
				Source: item.Title, Title: true, FontSize: 14.5, FontWeight: 600,
				MaxLines: 1, Tone: titleCol, ToneOverride: true,
			}); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(item.Title)).FontSize(14.5).FontWeight(600).TextColor(titleCol).
					Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			}
			if item.QueueLen > 1 {
				ui.Box(c).Height(18).Padding(0, 6).Radius(9).Center().
					Background(p.Warning.Alpha(0.16)).Children(func() {
					kit.ApplyNumericRollTransition(c, ui.Text(c, fmt.Sprintf("+%d", item.QueueLen-1)).FontSize(10.5).FontWeight(600).
						FontFeatures("tnum").TextColor(p.Warning).SingleLine(), false)
				})
			}
		})

		if summary := strings.TrimSpace(item.Summary); summary != "" {
			if item.Kind == string(agentproto.PendingRequestDynamicToolCall) {
				ui.Text(c, summary).FontSize(12.5).TextColor(p.Muted).
					MaxLines(3).Ellipsis("…")
			} else if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
				Source: summary, Tone: p.Muted, ToneOverride: true, MaxLines: 3,
			}); ok {
				md.FillWidth().MinWidth(0)
			} else {
				ui.Text(c, summary).FontSize(12.5).TextColor(p.Muted).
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
			mono := kit.MonoFontFamily(w.host.MonoFontFamily(), "SF Mono, Menlo, monospace")
			ui.Column(c.Key(cardKey+"-cmd")).FillWidth().MinWidth(0).Radius(10).
				Padding(8, 10).Background(codeBg).Border(0.5, codeBorder).Children(func() {
				ui.Text(c, cmd).Font(mono).FontSize(12).TextColor(codeFg).MaxLines(4).Ellipsis("…")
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
				ui.Text(c, kit.DisplayHostLabel(host)).FontSize(11).FontWeight(500).TextColor(p.Muted).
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
				ui.Text(c, "wt").FontSize(10.5).FontWeight(700).TextColor(p.Accent).SingleLine().Shrink(0)
				if branch := strings.TrimSpace(item.Branch); branch != "" {
					ui.Text(c, branch).FontSize(11).FontWeight(500).TextColor(p.Accent).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
		} else if branch := strings.TrimSpace(item.Branch); branch != "" {
			ui.Row(c).Height(20).MaxWidth(164).MinWidth(0).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.06)).Children(func() {
				kit.GitIcon.DrawView(c, 11.5, p.Muted, 0, true).Shrink(0)
				ui.Text(c, branch).FontSize(11).FontWeight(500).TextColor(p.Muted).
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
					Source: title, Title: true, FontSize: 11.5, FontWeight: 400,
					MaxLines: 1, Tone: p.Muted, ToneOverride: true,
				}); ok {
					md.Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(title)).FontSize(11.5).TextColor(p.Muted).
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
	ui.Row(c).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		appBg := p.Accent
		if item.RiskDanger {
			appBg = p.Danger
		}
		appFg := p.AccentOnSolid
		if appFg.A == 0 {
			appFg = ui.Hex("#ffffff")
		}
		approveBtn := ui.ButtonBase(c.Key(cardKey + "-approve")).Grow(1).MinHeight(38).
			Radius(10).Center().Label(tx.MobilePulseApprove())
		approveBtn.Children(func() {
			fill := appBg
			if approveBtn.Pressed() {
				fill = appBg.Mix(ui.Hex("#000000"), 0.14)
			}
			vis := ui.Box(c).FillWidth().MinHeight(38).Padding(0, 10).Radius(10).Center().Background(fill)
			kit.ApplyTouchPressScaleTarget(c, approveBtn, vis, 0.94, disableMotion)
			vis.Children(func() {
				ui.Text(c, tx.MobilePulseApprove()).FontSize(13).FontWeight(600).TextColor(appFg).SingleLine()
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

		rejBg := p.DangerContainer
		if rejBg.A == 0 {
			rejBg = p.Danger.Alpha(0.11)
		}
		rejectBtn := ui.ButtonBase(c.Key(cardKey + "-reject")).MinHeight(38).
			Radius(10).Center().Label(tx.MobilePulseReject())
		rejectBtn.Children(func() {
			bg := rejBg
			if rejectBtn.Pressed() {
				bg = p.Danger.Alpha(0.22)
			}
			vis := ui.Box(c).MinHeight(38).Padding(0, 12).Radius(10).Center().Background(bg)
			kit.ApplyTouchPressScaleTarget(c, rejectBtn, vis, 0.94, disableMotion)
			vis.Children(func() {
				ui.Text(c, tx.MobilePulseReject()).FontSize(13).FontWeight(600).TextColor(p.Danger).SingleLine()
			})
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

		openBtn := ui.ButtonBase(c.Key(cardKey + "-open")).MinHeight(38).
			Radius(10).Center().Label(tx.MobilePulseOpenThread())
		openBtn.Children(func() {
			openBg := p.Text.Alpha(0.06)
			if openBtn.Pressed() {
				openBg = p.Pressed
			} else if kit.TouchHover(c, openBtn) {
				openBg = p.Hover
			}
			vis := ui.Box(c).MinHeight(38).Padding(0, 12).Radius(10).Center().Background(openBg)
			kit.ApplyTouchPressScaleTarget(c, openBtn, vis, 0.94, disableMotion)
			vis.Children(func() {
				ui.Text(c, tx.MobilePulseOpenThread()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
			})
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
	stalled := (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) || kit.SessionHasActiveTurnStall(sess)
	statusColor := statusColors.Running
	if stalled {
		statusColor = statusColors.Pending
	}
	startMs := max(sess.UpdatedAt, sess.CreatedAt)
	if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		startMs = *sess.TurnStartedAt
	}
	var elapsed time.Duration
	if startMs > 0 {
		elapsed = max(0, c.Now().Sub(time.UnixMilli(startMs)))
	}
	stalledLabel := ""
	trailing := kit.FormatSidebarDuration(tx, elapsed)
	if stalled {
		stalledLabel = tx.SidebarStalled()
		trailing = stalledLabel + " · " + trailing
	}
	w.renderPhonePulseSessionRow(c, phonePulseSessionRowArgs{
		t: t, p: p, m: m, tx: tx, sess: sess,
		keyPrefix:     "pulse-running-",
		statusColor:   statusColor,
		statusLabel:   stalledLabel,
		trailing:      trailing,
		disableMotion: disableMotion,
		leading: func() {
			if stalled {
				kit.RenderPixelPendingBeacon(c, 13, t.Dark, kit.SidebarStatusSpritePalette(statusColor))
			} else {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, kit.SidebarStatusSpritePalette(statusColor), disableMotion)
			}
		},
	})
}

type phonePulseSessionRowArgs struct {
	t             *ui.Theme
	p             kit.Palette
	m             kit.UIMetrics
	tx            locales.Messages
	sess          agentproto.Session
	keyPrefix     string
	statusColor   ui.Color
	statusLabel   string
	trailing      string
	disableMotion bool
	leading       func()
}

func (w *Controller) renderPhonePulseSessionRow(c *ui.Context, args phonePulseSessionRowArgs) {
	t, p, m, tx, sess := args.t, args.p, args.m, args.tx, args.sess
	title := citation.PromptDisplayText(sess.Title)
	if title == "" {
		title = tx.AgentNewSession()
	}
	cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
	label := cleanAgentLabel(title)
	if args.statusLabel != "" {
		label += " · " + args.statusLabel
	}
	btn := ui.ButtonBase(c.Key(args.keyPrefix + sess.ID)).FillWidth().MinHeight(56).
		Radius(kit.PhoneCardRadius).AlignItems(ui.Stretch).Label(label)

	projName, devices := w.phonePulseSessionMeta(tx, sess)
	checkout := w.phonePulseSessionCheckout(sess)
	effEngine := sess.EffectiveEngine()
	titleSize := max(14.5, m.FontSize+1)

	btn.Children(func() {
		vis := ui.Row(c).FillWidth().MinHeight(56).Radius(kit.PhoneCardRadius).
			Padding(10, 12).Gap(10).AlignItems(ui.Center).Border(0.5, cardBorder)
		if btn.Pressed() {
			vis.Background(kit.PhoneCardPressedSurface(t.Dark, p))
		} else {
			vis.Background(cardBg)
			kit.ApplyPhoneCardElevation(vis, t.Dark)
		}
		kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.98, args.disableMotion)
		vis.Children(func() {
			ui.Box(c).Size(20, 20).Center().Shrink(0).Children(args.leading)
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
						Source: title, Title: true, FontSize: titleSize,
						FontWeight: 600, MaxLines: 1, Tone: p.Text, ToneOverride: true,
					}); ok {
						md.Grow(1).Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, cleanAgentLabel(title)).FontSize(titleSize).FontWeight(600).
							TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
					}
					ui.Row(c).Shrink(0).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, args.trailing).FontSize(12).FontWeight(500).
							FontFeatures("tnum").TextColor(args.statusColor).SingleLine()
						kit.RenderDisclosureChevron(c, 12, 0.72, 0, p.Muted.Alpha(0.7))
					})
				})
				w.renderPhonePulseSessionMetaRow(c, phonePulseMetaRowArgs{
					t: t, p: p, tx: tx,
					projName: projName, checkout: checkout, devices: devices, effEngine: effEngine,
				})
			})
		})
	})

	btn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.PhoneShell.EnteredFromPulse = true
		w.host.MobileOpenSessionInThread(sess.ID)
	})
}

type phonePulseMetaRowArgs struct {
	t         *ui.Theme
	p         kit.Palette
	tx        locales.Messages
	projName  string
	checkout  kit.SessionCheckoutDisplay
	devices   kit.SessionDevices
	effEngine string
}

func (w *Controller) renderPhonePulseSessionMetaRow(c *ui.Context, args phonePulseMetaRowArgs) {
	const (
		pulseMetaLineH    float32 = 18
		pulseMetaFontSize float32 = 12
	)
	t, p, tx := args.t, args.p, args.tx
	projName, checkout, devices, effEngine := args.projName, args.checkout, args.devices, args.effEngine
	hasCheckout := checkout.Label != "" || checkout.IsWorktree
	needSep := false
	addSep := func() {
		if !needSep {
			needSep = true
			return
		}
		ui.Text(c, "·").FontSize(pulseMetaFontSize).TextColor(p.Muted.Alpha(0.65)).
			SingleLine().Shrink(0).Translate(0, -0.75)
	}
	ui.Row(c).FillWidth().Height(pulseMetaLineH).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
		if devices.Sent() {
			addSep()
			kit.RenderSessionDevices(c, tx, kit.SessionDevicesOpts{
				Devices: devices, Dark: t.Dark, FontSize: pulseMetaFontSize - 0.5, Color: p.Muted, NameMaxWidth: 80, TextOffsetY: -0.5,
			}).Shrink(0)
		} else {
			ui.Box(c).Size(13, pulseMetaLineH).Center().Shrink(0).Children(func() {
				kit.EngineBrandIcon(effEngine).DrawView(
					c, kit.EngineBrandOpticalSize(effEngine, 10.5), kit.EngineBrandColor(effEngine, t.Dark, p.Muted, false, false), 0, false,
				).Translate(0, 0.75)
			})
			if devices.Files != "" {
				addSep()
				ui.Text(c, devices.Files).FontSize(pulseMetaFontSize).TextColor(p.Muted).
					SingleLine().Ellipsis("…").MaxWidth(96).Shrink(0).MinWidth(0).Translate(0, -0.75)
			}
		}
		if projName != "" {
			addSep()
			projTxt := ui.Text(c, projName).FontSize(pulseMetaFontSize).TextColor(p.Muted).
				SingleLine().Ellipsis("…").MinWidth(0).Translate(0, -0.75)
			if hasCheckout {
				// Keep short project names intact while letting long branch names truncate first.
				projTxt.MaxWidth(116).Shrink(0)
				if devices.Sent() {
					projTxt.Shrink(1) // Both computers leave less room.
				}
			} else {
				projTxt.Shrink(1)
			}
		}
		if checkout.IsWorktree {
			addSep()
			wtTxt := ui.Text(c, "wt").FontSize(pulseMetaFontSize).FontWeight(500).TextColor(p.Accent).
				SingleLine().Shrink(0).Translate(0, -0.75)
			if tip := kit.SessionCheckoutTooltip(tx, checkout); tip != "" {
				wtTxt.Tooltip(tip)
			}
		}
		if checkout.Label != "" {
			addSep()
			brTxt := ui.Text(c, checkout.Label).FontSize(pulseMetaFontSize).TextColor(p.Muted).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Translate(0, -0.75)
			if devices.Sent() {
				brTxt.MinWidth(32).Shrink(8)
			}
			if tip := kit.SessionCheckoutTooltip(tx, checkout); tip != "" {
				brTxt.Tooltip(tip)
			}
		}
	})
}

func (w *Controller) phonePulseSessionCheckout(sess agentproto.Session) kit.SessionCheckoutDisplay {
	projBranch := ""
	if strings.TrimSpace(sess.WorktreePath) == "" && strings.TrimSpace(sess.Branch) == "" {
		if proj, ok := w.host.FindProject(sess.ProjectID); ok && strings.TrimSpace(proj.RootPath) != "" {
			projBranch, _ = w.host.MobileProjectBranch(proj)
		}
	}
	return kit.ResolveSessionCheckoutDisplay(sess, projBranch)
}

func (w *Controller) phonePulseSessionMeta(tx locales.Messages, sess agentproto.Session) (projName string, devices kit.SessionDevices) {
	devices = w.host.SessionDevices(tx, sess)
	if proj, ok := w.host.FindProject(sess.ProjectID); ok {
		projName = kit.ProjectDisplayName(tx, proj)
	}
	return projName, devices
}

func (w *Controller) renderPhonePulseUnreadRow(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
	tx locales.Messages,
	sess agentproto.Session,
	disableMotion bool,
) {
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	statusColor := statusColors.Completed
	statusLabel := ""
	switch {
	case sess.Status == "error":
		statusColor = statusColors.Failed
		statusLabel = tx.MobileLiveActivityTurnFailed()
	case kit.SessionHasPlanReady(sess):
		statusColor = statusColors.PlanReady
		statusLabel = tx.SidebarStatusPlanReady()
	}
	updatedMs := sess.UpdatedAt
	if updatedMs <= 0 {
		updatedMs = sess.CreatedAt
	}
	var elapsed time.Duration
	if updatedMs > 0 {
		elapsed = max(0, c.Now().Sub(time.UnixMilli(updatedMs)))
	}
	trailing := kit.FormatSidebarDuration(tx, elapsed)
	if statusLabel != "" {
		trailing = statusLabel + " · " + trailing
	}
	w.renderPhonePulseSessionRow(c, phonePulseSessionRowArgs{
		t: t, p: p, m: m, tx: tx, sess: sess,
		keyPrefix:     "pulse-unread-",
		statusColor:   statusColor,
		statusLabel:   statusLabel,
		trailing:      trailing,
		disableMotion: disableMotion,
		leading: func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(statusColor)
		},
	})
}
