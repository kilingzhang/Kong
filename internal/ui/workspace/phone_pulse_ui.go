package workspace

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What Pulse shows beside the sessions, which are the sidebar's.

// PulseApprovals are the sessions whose request shows as a card.
func (w *Controller) PulseApprovals() []string {
	items := w.host.MobilePendingApprovalItems(w.host.Tx())
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].SessionID
	}
	return ids
}

func (w *Controller) PulseScreens() int { return len(w.host.MobileResidentRemoteDesktops()) }

func (w *Controller) PulseBots() (bots, attention int) { return w.host.MobileWaitingBots() }

func (w *Controller) RenderPulseBots(p kit.Palette) { w.host.MobileRenderWaitingBots(p) }

// RenderPulseApprovals draws a card for each session with a request, to answer
// it without opening the session.
func (w *Controller) RenderPulseApprovals(p kit.Palette) {
	d := w.pen(kit.Theme(), p, kit.UIMetrics{})
	live.Each(func() []kit.MobileApprovalCardItem { return w.host.MobilePendingApprovalItems(d.tx) }, func(it kit.MobileApprovalCardItem) string {
		return "pulse-approval-" + it.SessionID + "-" + it.RequestID
	}, func(key string, now func() kit.MobileApprovalCardItem) {
		a := &approvalCard{pen: d, key: key, now: now}
		card, edge := kit.PhoneCardSurface(d.t.Dark, p)
		box := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(kit.PhoneCardRadius), s.Padding(12), s.Gap(8), s.Background(card), live.Style(func() s.Attr {
			if now().RiskDanger {
				return s.Of(s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.58)))
			}
			return s.Of(s.BorderWidth(0.5), s.BorderColor(edge))
		}))
		kit.ApplyCollapseTransition(box)
		kit.ApplyPhoneCardElevation(box, d.t.Dark)
		box.Children(func() {
			live.From(func() kit.MobileApprovalCardItem {
				it := now()
				it.QueueLen = 0 // counts by itself
				return it
			}, a.render)
		})
	})
}

// RenderPulseScreens shows the remote desktops that are still open. One put
// away from its floating window keeps running, and this is where the user finds
// it again or ends it.
func (w *Controller) RenderPulseScreens(p kit.Palette) {
	d := w.pen(kit.Theme(), p, kit.UIMetrics{})
	live.Each(w.host.MobileResidentRemoteDesktops, func(rd kit.MobileResidentRDInfo) string {
		return "phone-pulse-screen-" + kit.FirstNonEmptyString(rd.Key, rd.HostID)
	}, d.renderScreenCard)
}

// approvalCard is the card of a request.
type approvalCard struct {
	*pen
	key string
	now func() kit.MobileApprovalCardItem
}

// words draws what an agent wrote on the card, in up to lines lines.
func (d *pen) words(source string, size float32, weight s.Weight, tone s.Color, lines int) ui.Element {
	opts := AgentMarkdownOpts{Source: live.Just(source), Tone: live.Just(tone), FontSize: size, FontWeight: weight, MaxLines: lines}
	if lines == 1 {
		return d.renderAgentTitle(opts)
	}
	if el, ok := d.renderAgentMarkdown(opts); ok {
		return el
	}
	return d.plain(source, tone, lines)
}

func (d *pen) plain(text string, tone s.Color, lines int) ui.Element {
	return ui.Text(text).Style(s.FontSize(kit.FontBody), s.TextColor(tone), s.MaxLines(lines))
}

func (a *approvalCard) render(it kit.MobileApprovalCardItem) {
	p := a.p
	a.renderPlace(it)
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
		tone := p.Text
		if it.RiskDanger {
			tone = p.Danger
			kit.StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
		}
		a.words(it.Title, kit.FontHeading, kit.WeightStrong, tone, 1).Style(s.Grow(1))
		live.Show(func() bool { return a.now().QueueLen > 1 }, func() {
			ui.Box().Style(s.Height(18), s.Padding(0, 6), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Warning.Alpha(0.16))).Children(func() {
				kit.ApplyNumericRollTransition(ui.Text(live.Of(func() string { return "+" + strconv.Itoa(a.now().QueueLen-1) })).
					Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(p.Warning), s.SingleLine(true)))
			})
		})
	})
	if summary := strings.TrimSpace(it.Summary); summary != "" {
		if it.Kind == string(agentproto.PendingRequestDynamicToolCall) {
			a.plain(summary, p.Muted, 3)
		} else {
			a.words(summary, 0, 0, p.Muted, 3).Style(s.Width(s.Fill), s.MinWidth(0))
		}
	}
	if cmd := strings.TrimSpace(it.CommandPreview); cmd != "" {
		ground, edge, word := p.SurfaceSubtle, p.Border.Alpha(0.75), p.Text
		if a.t.Dark {
			ground = p.Canvas.Mix(s.Hex("#000000"), 0.20)
		}
		if it.RiskDanger {
			if ground = p.DangerContainer; ground.A == 0 {
				ground = p.Danger.Alpha(0.12)
			}
			edge, word = p.Danger.Alpha(0.45), p.Danger
		}
		ui.Column().Key(a.key+"-cmd").Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(10), s.Padding(8, 10), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge)).Children(func() {
			ui.Text(cmd).Style(s.Font(a.host.MonoFontFamily()), s.FontSize(kit.FontLabel), s.TextColor(word), s.MaxLines(4))
		})
	}
	a.renderAnswers(it)
}

// renderPlace says where the session of a request runs.
func (a *approvalCard) renderPlace(it kit.MobileApprovalCardItem) {
	p := a.p
	word := s.Of(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.MinWidth(0))
	chip := func(tone, ground s.Color, most float32) ui.Element {
		return ui.Row().Style(s.Height(20), s.MaxWidth(most), s.MinWidth(0), s.Padding(0, 6), s.Radius(6), s.Gap(4), s.Background(ground), s.TextColor(tone))
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(6)).Children(func() {
		if host := strings.TrimSpace(it.HostLabel); host != "" {
			chip(p.Muted, p.Text.Alpha(0.06), 132).Children(func() {
				kit.SidebarMachineIcon.DrawView(11.5, s.Color{}, 0, true).Style(s.NoShrink(true))
				ui.Text(kit.DisplayHostLabel(host)).Style(word)
			})
		}
		branch := strings.TrimSpace(it.Branch)
		if it.IsWorktree {
			ground := p.Accent.Alpha(0.12)
			if a.t.Dark {
				ground = p.Accent.Alpha(0.18)
			}
			chip(p.Accent, ground, 164).Children(func() {
				ui.Text("wt").Style(word, s.FontWeight(kit.WeightStrong), s.NoShrink(true))
				if branch != "" {
					ui.Text(branch).Style(word)
				}
			})
		} else if branch != "" {
			chip(p.Muted, p.Text.Alpha(0.06), 164).Children(func() {
				kit.GitIcon.DrawView(11.5, s.Color{}, 0, true).Style(s.NoShrink(true))
				ui.Text(branch).Style(word)
			})
		}
		if engine := strings.TrimSpace(it.Engine); engine != "" {
			ui.Box().Style(s.Height(20), s.Padding(0, 6), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Text.Alpha(0.06))).Tooltip(engine).Children(func() {
				kit.EngineBrandIcon(engine).DrawView(12.5, kit.EngineBrandColor(engine, a.t.Dark, p.Muted, false, false), 0, false).Label(engine)
			})
		}
		if title := strings.TrimSpace(it.SessionTitle); title != "" {
			ui.Row().Style(s.MinHeight(20), s.MinWidth(0), s.Shrink(1)).Children(func() { a.words(title, kit.FontLabel, kit.WeightRegular, p.Muted, 1) })
		}
	})
}

// cardButton is a button of a card on Pulse.
type cardButton struct {
	key, label          string
	word, fill, pressed s.Color
	hovered             s.Color // fill unless set
	weight              s.Weight
	grow                bool
	// high is how high what shows is, 0 for as high as what a finger may hit.
	high  float32
	scale float32
	run   func()
}

func (d *pen) renderCardButton(b cardButton, draw func()) ui.Element {
	if b.high == 0 {
		b.high = kit.MinTouchTarget
	}
	btn := ui.ButtonBase().Key(b.key).Group().Style(s.MinHeight(kit.MinTouchTarget), s.Radius(10)).Label(b.label).OnClick(b.run)
	if b.grow {
		btn.Style(s.Grow(1))
	}
	return btn.Children(func() {
		vis := ui.Row().Style(s.MinHeight(b.high), s.Padding(0, 12), s.Radius(10), s.Gap(6), s.Justify(s.Center), s.Background(b.fill), s.TextColor(b.word), s.FontSize(kit.FontBody), s.FontWeight(b.weight))
		if b.grow {
			vis.Style(s.Grow(1), s.MinWidth(0))
		}
		if b.hovered != (s.Color{}) && !kit.HasTouchPointer() {
			vis.Style(s.GroupHover(s.Background(b.hovered)))
		}
		vis.Style(s.GroupPressed(s.Background(b.pressed)))
		kit.ApplyTouchPressScaleTarget(btn, vis, b.scale, d.still)
		vis.Children(draw)
	})
}

func (a *approvalCard) renderAnswers(it kit.MobileApprovalCardItem) {
	p, tx, black := a.p, a.tx, s.Hex("#000000")
	answer := func(d agentproto.RequestDecision) {
		d.HandlerAttribution = "user"
		a.host.MobileRespondApproval(it.SessionID, it.RequestID, d)
	}
	button := func(b cardButton) ui.Element {
		b.scale = 0.94
		return a.renderCardButton(b, func() { ui.Text(b.label).Style(s.SingleLine(true)) })
	}
	onFill := p.AccentOnSolid
	if onFill.A == 0 {
		onFill = s.Hex("#ffffff")
	}
	ui.Row().Style(s.Width(s.Fill), s.PaddingTop(2), s.Gap(8), s.Wrap(true)).Children(func() {
		if !it.Asks { // a question has no yes or no: it is answered in its chat
			fill := p.Accent
			if it.RiskDanger {
				fill = p.Danger
			}
			button(cardButton{key: a.key + "-approve", label: tx.MobilePulseApprove(), word: onFill, fill: fill, pressed: fill.Mix(black, 0.14), weight: kit.WeightStrong, grow: true, run: func() {
				d := agentproto.RequestDecision{Action: "accept"}
				if it.Kind == string(agentproto.PendingRequestPermissions) {
					d.GrantScope = "turn"
				}
				kit.PlayTouchHapticSuccess()
				answer(d)
			}}).Style(s.MinWidth(96))
		}
		refuse := p.DangerContainer
		if refuse.A == 0 {
			refuse = p.Danger.Alpha(0.11)
		}
		button(cardButton{key: a.key + "-reject", label: tx.MobilePulseReject(), word: p.Danger, fill: refuse, pressed: p.Danger.Alpha(0.22), weight: kit.WeightStrong, run: func() {
			d := agentproto.RequestDecision{Action: "decline"}
			if it.Asks {
				d.Action = "cancel"
			}
			kit.PlayTouchHapticWarning()
			answer(d)
		}})
		open := cardButton{key: a.key + "-open", label: tx.MobilePulseOpenThread(), word: p.Text, fill: p.Text.Alpha(0.06), hovered: p.Hover, pressed: p.Pressed, weight: kit.WeightMedium, run: func() {
			kit.PlayTouchHapticSelection()
			a.host.MobileOpenSessionInThread(it.SessionID)
		}}
		if it.Asks {
			open.word, open.fill, open.hovered, open.pressed, open.grow = onFill, p.Accent, s.Color{}, p.Accent.Mix(black, 0.14), true
		}
		button(open)
	})
}

// screenState says how a remote desktop is.
func (d *pen) screenState(rd kit.MobileResidentRDInfo) (string, s.Color) {
	p, tx := d.p, d.tx
	switch {
	case rd.Phase == "reconnecting" && rd.ReconnectAttempt > 0:
		return tx.RemoteDesktopStatusReconnecting() + " #" + strconv.Itoa(rd.ReconnectAttempt), p.Warning
	case rd.Phase == "reconnecting":
		return tx.RemoteDesktopStatusReconnecting(), p.Warning
	case rd.Phase == "connecting":
		return tx.RemoteDesktopConnecting(), p.Warning
	case rd.PiP:
		return tx.RemoteDesktopStatusPiP(), p.Accent
	case rd.Tier == "background":
		return tx.RemoteDesktopStatusBackground(), p.Muted
	}
	return tx.RemoteDesktopStatusLive(), p.Success
}

func (d *pen) renderScreenCard(key string, now func() kit.MobileResidentRDInfo) {
	p, tx := d.p, d.tx
	ground, _ := kit.PhoneCardSurface(d.t.Dark, p)
	card := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(kit.PhoneCardRadius), s.Padding(12, 14, 8, 14), s.Gap(6), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28)))
	kit.ApplyCollapseTransition(card)
	kit.ApplyPhoneCardElevation(card, d.t.Dark)
	word, tone := live.Two(func() (string, s.Color) { return d.screenState(now()) })
	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10)).Children(func() {
			ui.Box().Style(s.Width(36), s.Height(36), s.Radius(11), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Accent.Alpha(0.12))).Children(func() {
				kit.WSRemoteDesktopIcon.DrawView(17, p.Accent, 0, true).AccessHidden(true)
				live.From(tone, func(tone s.Color) {
					kit.RenderBadgeDot(8, 1.5, tone, kit.PhoneCardOpaqueSurface(d.t.Dark, p)).Style(s.Position(s.Absolute), s.Right(-2), s.Bottom(-2)).AccessHidden(true)
				})
			})
			ui.Text(live.Of(func() string { return kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), now().Label) })).
				Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			kit.ApplyContentMorphTransition(ui.Text(word).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true), s.NoShrink(true)))
		})
		// The buttons are a finger tall and draw smaller than that.
		ui.Row().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			d.renderCardButton(cardButton{key: key + "-expand", label: tx.MobileRDPiPExpand(), word: p.AccentOnSolid, fill: p.Accent, pressed: p.Accent.Mix(s.Hex("#000000"), 0.14), weight: kit.WeightStrong, grow: true, high: 36, scale: 0.95, run: func() {
				kit.PlayTouchHapticSelection()
				rd := now()
				d.host.MobileOpenRemoteDesktopHost(kit.FirstNonEmptyString(rd.HostID, rd.Key))
			}}, func() {
				kit.RDFullScreenIcon.DrawView(13.5, s.Color{}, 0, true)
				ui.Text(tx.MobileRDPiPExpand()).Style(s.SingleLine(true))
			}).Style(s.MarginRight(3))

			small := func(key, label string, icon kit.IconRef, run func()) (btn, vis ui.Element) {
				btn = ui.ButtonBase().Key(key).Group().Style(s.Width(kit.MinTouchTarget), s.Height(kit.MinTouchTarget), s.Radius(10), s.NoShrink(true)).Label(label).Tooltip(label).OnClick(run)
				btn.Children(func() {
					vis = ui.Box().Style(s.Width(38), s.Height(36), s.Radius(10), s.Align(s.Center), s.Justify(s.Center))
					kit.ApplyTouchPressScaleTarget(btn, vis, 0.90, d.still)
					vis.Children(func() { icon.StandardView(s.Color{}) })
				})
				return btn, vis
			}
			mini := live.Of(func() bool { return now().PiP })
			pip, vis := small(key+"-pip", tx.RemoteDesktopMiniMonitor(), kit.RDPiPIcon, func() {
				kit.PlayTouchHapticSelection()
				d.host.MobileToggleRemoteDesktopPiP(now().Key)
			})
			pip.AccessSelected(mini)
			vis.Style(s.Background(p.Text.Alpha(0.055)), s.TextColor(p.Muted), s.When(mini, s.Background(p.Accent.Alpha(0.14)), s.TextColor(p.Accent)), s.GroupPressed(s.Background(p.Pressed)))
			end, vis := small(key+"-disc", tx.RemoteDesktopDisconnect(), kit.CloseIcon, func() {
				kit.PlayTouchHapticWarning()
				d.host.MobileDisconnectRemoteDesktop(now().Key)
			})
			end.Style(s.MarginRight(-3))
			vis.Style(s.Background(p.Danger.Alpha(0.10)), s.TextColor(p.Danger), s.GroupPressed(s.Background(p.Danger.Alpha(0.20))))
		})
	})
}
