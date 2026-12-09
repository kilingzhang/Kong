package workspace

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderPhoneNodesTab renders resident remote desktop resume cards, local and
// mesh host cards, and the host pairing action for phones.
func (w *Controller) RenderPhoneNodesTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)

	residents := w.host.MobileResidentRemoteDesktops()
	cards := w.host.MobileHostCards(tx)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	hasRemote := false
	for _, card := range cards {
		if !card.IsLocal {
			hasRemote = true
			break
		}
	}

	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := kit.PhoneTopBarRowHeight
	if w.IsDesktopPlatform() {
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	totalTopH := topInset + rowH
	padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)

	ui.Box(c.Key("phone-nodes-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		scroll := ui.Scroll(c.Key("phone-nodes-scroll")).Absolute().Fill().
			TrackScroll(&w.PhoneShell.NodesScroll).ScrollbarAxes(false, true)
		scroll.Children(func() {
			ui.Column(c.Key("phone-nodes-content")).FillWidth().MinWidth(0).
				Padding(totalTopH+4, 14+vp.SafeRight, padBottom, 14+vp.SafeLeft).Gap(12).Children(func() {
				if len(residents) > 0 {
					ui.Column(c.Key("phone-nodes-rd-section")).FillWidth().MinWidth(0).Gap(8).Children(func() {
						w.renderPhoneNodesSectionTitle(c, p, "phone-nodes-rd-hdr", tx.RemoteDesktopResidentSection(), len(residents), true)
						for _, rd := range residents {
							w.renderPhoneNodesResidentCard(c, t, p, tx, rd, disableMotion)
						}
					})
				}
				ui.Column(c.Key("phone-nodes-hosts-section")).FillWidth().MinWidth(0).Gap(8).Children(func() {
					w.renderPhoneNodesHostsHeader(c, p, tx, len(cards), disableMotion)
					if len(cards) > 0 {
						w.renderPhoneNodesHostGroup(c, t, p, tx, cards, disableMotion)
					}
				})
				if !hasRemote {
					w.renderPhoneNodesEmptyHint(c, t, p, tx)
				}
			})
		})

		if !kbOpen {
			dockFadeH := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "phone-nodes-bottom-edge", kit.PhonePageCanvas(t.Dark, p), dockFadeH, w.IsDesktopPlatform(), w.host.Material() == 0)
		}

		w.renderPhoneNodesTopBar(c, phoneNodesTopBarArgs{
			t: t, p: p, tx: tx, vp: vp, topInset: topInset, rowH: rowH, disableMotion: disableMotion,
		})
	})
}

type phoneNodesTopBarArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	vp            kit.ViewportProfile
	topInset      float32
	rowH          float32
	disableMotion bool
}

func (w *Controller) renderPhoneNodesTopBar(c *ui.Context, args phoneNodesTopBarArgs) {
	t, p, tx, vp := args.t, args.p, args.tx, args.vp
	topInset, rowH, disableMotion := args.topInset, args.rowH, args.disableMotion
	totalTopH := topInset + rowH
	bar := ui.Row(c.Key("phone-nodes-topbar")).Absolute().Top(0).Left(0).Right(0).
		Height(totalTopH).Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
		Gap(8).AlignItems(ui.Center).ZIndex(6)
	scrolled := w.PhoneShell.NodesScroll.Y > 4
	if scrolled {
		topBg := kit.PhonePageCanvas(t.Dark, p)
		kit.ApplyMobileTopBarFrostedGlass(c, bar, topBg, w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	bar.Children(func() {
		kit.PhoneHomeTopBarTitle(c, kit.PhoneHomeTopBarTitleOpts{
			Key:           "phone-nodes-title",
			Title:         tx.MobileTabNodes(),
			Theme:         t,
			Palette:       p,
			Running:       w.host.AnySessionRunning(),
			DisableMotion: disableMotion,
			Height:        w.TouchControlSize(c, 28),
			OnClick: func() {
				if w.PhoneShell.NodesScroll.Y > 1 {
					w.TouchHapticLight(c)
					w.scrollPhoneStateToTop(&w.PhoneShell.NodesScroll, disableMotion)
					c.Invalidate()
				}
			},
		})
		ui.Spacer(c)

		ui.Row(c.Key("phone-nodes-top-actions")).Gap(kit.PhoneTopBarActionGap).
			Margin(0, kit.PhoneTopBarActionRightBleed, 0, 0).AlignItems(ui.Center).Children(func() {
			kit.PhoneTopBarIconButton(c, kit.PhoneTopBarIconButtonOpts{
				Key:           "phone-nodes-connections-btn",
				Label:         tx.ConnMonitorTitle(),
				Icon:          kit.NetworkLinksIcon,
				Size:          w.TouchControlSize(c, 44),
				Palette:       p,
				DisableMotion: disableMotion,
				OnClick: func() {
					w.TouchHapticSelection(c)
					w.host.MobileOpenConnectionsMonitor()
				},
			})
			w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-nodes", disableMotion)
		})

		if scrolled {
			kit.PhoneHomeTopBarScrollHairline(c, "phone-nodes-topbar-hairline", p)
		}
	})
}

func (w *Controller) renderPhoneNodesHostsHeader(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	hostCount int,
	disableMotion bool,
) {
	pairLabel := tx.MobileNodesPairScan()
	ui.Row(c.Key("phone-nodes-hosts-hdr")).FillWidth().Padding(2, 0, 0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.MobileTabNodes()).FontSize(13).FontWeight(600).TextColor(p.Muted).SingleLine()
			if hostCount > 0 {
				kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(hostCount)).FontSize(12.5).FontWeight(500).
					FontFeatures("tnum").TextColor(p.Muted.Alpha(0.72)).SingleLine(), false)
			}
		})

		pairBtn := ui.ButtonBase(c.Key("phone-nodes-pair-btn")).MinHeight(32).
			Radius(8).Center().Shrink(0).Label(pairLabel)
		pairBtn.Children(func() {
			vis := ui.Row(c).MinHeight(32).Padding(0, 8).Radius(8).Gap(4).Center()
			if pairBtn.Pressed() {
				vis.Background(p.Accent.Alpha(0.14))
			} else if kit.TouchHover(c, pairBtn) {
				vis.Background(p.Accent.Alpha(0.08))
			}
			kit.ApplyTouchPressScaleTarget(c, pairBtn, vis, 0.92, disableMotion)
			vis.Children(func() {
				kit.AddIcon.DrawView(c, 13.5, p.Accent, 0, true)
				ui.Text(c, pairLabel).FontSize(13).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
		})
		kit.BindTouchClick(c, pairBtn, func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenPairHostEntry()
		})
	})
}

func (w *Controller) renderPhoneNodesSectionTitle(c *ui.Context, p kit.Palette, key, title string, count int, accentCount bool) {
	ui.Row(c.Key(key)).FillWidth().Padding(2, 4, 0, 4).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Muted).SingleLine()
		if count > 0 {
			countCol := p.Muted.Alpha(0.72)
			if accentCount {
				countCol = p.Accent
			}
			kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(count)).FontSize(12.5).FontWeight(600).
				FontFeatures("tnum").TextColor(countCol).SingleLine(), false)
		}
	})
}

func (w *Controller) renderPhoneNodesResidentCard(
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
		badgeText = tx.MobileNodesInPiP()
	}
	label := kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), rd.Label)
	cardKey := "phone-nodes-rd-" + kit.FirstNonEmptyString(rd.Key, rd.HostID)

	resCard := kit.ApplyCollapseTransition(c, ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).Padding(12, 14).Gap(10).
		Background(cardBg).Border(0.5, p.Accent.Alpha(0.28)))
	kit.ApplyPhoneCardElevation(resCard, t.Dark)
	resCard.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(statusCol).Shrink(0)
			ui.Text(c, label).FontSize(15.5).FontWeight(600).TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			kit.ApplyContentMorphTransition(c, ui.Text(c, badgeText).FontSize(12).FontWeight(500).TextColor(statusCol).SingleLine().Shrink(0))
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			targetHost := kit.FirstNonEmptyString(rd.HostID, rd.Key)
			expBtn := ui.ButtonBase(c.Key(cardKey + "-expand")).Grow(1).MinHeight(36).
				Radius(10).Center().Label(tx.MobileRDPiPExpand())
			expFg := p.AccentOnSolid
			if expFg.A == 0 {
				expFg = ui.Hex("#ffffff")
			}
			expBtn.Children(func() {
				expBg := p.Accent
				if expBtn.Pressed() {
					expBg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
				}
				vis := ui.Row(c).FillWidth().MinHeight(36).Radius(10).Padding(0, 12).Gap(6).Center().Background(expBg)
				kit.ApplyTouchPressScaleTarget(c, expBtn, vis, 0.95, disableMotion)
				vis.Children(func() {
					kit.RDFullScreenIcon.DrawView(c, 13.5, expFg, 0, true)
					ui.Text(c, tx.MobileRDPiPExpand()).FontSize(13).FontWeight(600).TextColor(expFg).SingleLine()
				})
			})
			expBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileOpenRemoteDesktopHost(targetHost, "")
			})

			pipBtn := ui.ButtonBase(c.Key(cardKey+"-pip")).Size(38, 36).Radius(10).Center().Shrink(0).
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
				vis := ui.Box(c).Fill().Radius(10).Center().Background(pipBg)
				kit.ApplyTouchPressScaleTarget(c, pipBtn, vis, 0.90, disableMotion)
				vis.Children(func() { kit.RDPiPIcon.StandardView(c, pipFg) })
			})
			pipBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileToggleRemoteDesktopPiP(rd.Key)
			})

			discBtn := ui.ButtonBase(c.Key(cardKey+"-disc")).Size(38, 36).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
			discBg := p.Danger.Alpha(0.10)
			if discBtn.Pressed() {
				discBg = p.Danger.Alpha(0.20)
			}
			discBtn.Children(func() {
				vis := ui.Box(c).Fill().Radius(10).Center().Background(discBg)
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

func phoneNodesHairlineColor(dark bool, p kit.Palette) ui.Color {
	if !dark {
		return p.Text.Alpha(0.065)
	}
	return p.Border.Alpha(0.48)
}

func (w *Controller) renderPhoneNodesHostGroup(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	cards []kit.MobileHostCardItem,
	disableMotion bool,
) {
	cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
	dividerCol := phoneNodesHairlineColor(t.Dark, p)

	hostGrp := ui.Column(c.Key("phone-nodes-host-group")).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).
		Background(cardBg).Border(0.5, cardBorder).Clip()
	kit.ApplyPhoneCardElevation(hostGrp, t.Dark)
	hostGrp.Children(func() {
		for i, card := range cards {
			if i > 0 {
				ui.Box(c.Key("phone-nodes-sep-"+strconv.Itoa(i))).FillWidth().Padding(0, 0, 0, 29).Children(func() {
					ui.Box(c).FillWidth().Height(1).Background(dividerCol)
				})
			}
			w.renderPhoneNodesHostRow(c, p, tx, i, card, dividerCol, disableMotion)
		}
	})
}

func (w *Controller) renderPhoneNodesHostRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	idx int,
	card kit.MobileHostCardItem,
	dividerCol ui.Color,
	disableMotion bool,
) {
	cardKey := "phone-nodes-host-" + strconv.Itoa(idx) + "-" + card.ID
	dotCol := p.Muted.Alpha(0.45)
	switch {
	case card.Online:
		dotCol = p.Success
	case card.Connecting:
		dotCol = p.Warning
	}

	hostLabel := kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), card.Label)
	specLine := formatPhoneNodeSpecLine(card.Platform, card.Chip, card.MemoryLabel)
	transport := strings.TrimSpace(card.TransportLabel)

	renderInfo := func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
			ui.Text(c, hostLabel).FontSize(15.5).FontWeight(600).
				TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if card.RunningCount > 0 {
				ui.Text(c, tx.MobileNodesRunningCountFmt(card.RunningCount)).
					FontSize(12).FontWeight(500).FontFeatures("tnum").
					TextColor(p.Accent).SingleLine().Shrink(0)
			}
		})
		if specLine != "" || transport != "" {
			ui.Row(c).FillWidth().MinWidth(0).Padding(0, 0, 0, 15).Gap(4).AlignItems(ui.Center).Children(func() {
				if specLine != "" {
					ui.Text(c, specLine).FontSize(12).TextColor(p.Muted).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if specLine != "" && transport != "" {
					ui.Text(c, "·").FontSize(12).TextColor(p.Muted.Alpha(0.60)).SingleLine().Shrink(0)
				}
				if transport != "" {
					ui.Text(c, transport).FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
				}
			})
		}
	}

	ui.Row(c.Key(cardKey)).FillWidth().MinWidth(0).MinHeight(64).AlignItems(ui.Center).Children(func() {
		if card.IsLocal {
			ui.Column(c.Key(cardKey+"-info")).Grow(1).MinWidth(0).MinHeight(64).
				Justify(ui.Center).Padding(11, 14, 11, 14).Gap(3).Children(renderInfo)
			return
		}

		rowBtn := ui.ButtonBase(c.Key(cardKey+"-snug")).Column().Grow(1).MinWidth(0).MinHeight(64).
			Justify(ui.Center).Padding(11, 10, 11, 14).
			Label(tx.MobileNodesSnugControl()).Description(hostLabel)
		if rowBtn.Pressed() {
			rowBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, rowBtn) {
			rowBtn.Background(p.Hover)
		}
		rowBtn.Children(func() {
			vis := ui.Column(c).FillWidth().MinWidth(0).Gap(3).Justify(ui.Center)
			kit.ApplyTouchPressScaleTarget(c, rowBtn, vis, 0.985, disableMotion)
			vis.Children(renderInfo)
		})
		rowBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenRemoteDesktopHost(card.ID, "app")
		})

		ui.Box(c).Width(1).Height(22).Background(dividerCol).Shrink(0)

		deskBtn := ui.ButtonBase(c.Key(cardKey+"-desktop")).Size(44, 44).Radius(10).Center().Shrink(0).
			Margin(0, 6, 0, 4).
			Label(tx.MobileNodesDesktopControl()).Tooltip(tx.MobileNodesDesktopControl()).Description(hostLabel)
		deskFg := p.Muted
		if deskBtn.Pressed() || kit.TouchHover(c, deskBtn) {
			deskFg = p.Text
		}
		deskBtn.Children(func() {
			vis := ui.Box(c).Size(36, 36).Radius(10).Center()
			if deskBtn.Pressed() {
				vis.Background(p.Pressed)
			} else if kit.TouchHover(c, deskBtn) {
				vis.Background(p.Hover)
			}
			kit.ApplyTouchPressScaleTarget(c, deskBtn, vis, 0.88, disableMotion)
			vis.Children(func() {
				kit.RDTargetIcon.DrawView(c, 16, deskFg, 0, true)
			})
		})
		deskBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenRemoteDesktopHost(card.ID, "desktop")
		})
	})
}

func formatPhoneNodeSpecLine(platform, chip, memory string) string {
	var parts []string
	if p := formatPhoneNodePlatform(platform); p != "" {
		parts = append(parts, p)
	}
	if ch := formatPhoneNodeChip(chip); ch != "" {
		parts = append(parts, ch)
	}
	if mem := strings.TrimSpace(memory); mem != "" {
		parts = append(parts, mem)
	}
	return strings.Join(parts, " · ")
}

func formatPhoneNodePlatform(raw string) string {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "macos", "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "ios":
		return "iOS"
	default:
		return s
	}
}

func formatPhoneNodeChip(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, noise := range []string{"(R)", "(TM)", "(C)", "®", "™"} {
		s = strings.ReplaceAll(s, noise, "")
	}
	if at := strings.Index(s, " @ "); at > 0 {
		s = s[:at]
	}
	fields := strings.Fields(s)
	if len(fields) >= 3 && strings.EqualFold(fields[1], "Gen") && isOrdinalGenToken(fields[0]) {
		fields = fields[2:]
	}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.EqualFold(f, "CPU") || strings.EqualFold(f, "Processor") {
			continue
		}
		out = append(out, f)
	}
	if len(out) >= 2 {
		brand, family := strings.ToLower(out[0]), strings.ToLower(out[1])
		if (brand == "intel" && (family == "core" || family == "xeon" || family == "pentium" || family == "celeron")) ||
			(brand == "amd" && (family == "ryzen" || family == "epyc" || family == "threadripper")) {
			out = out[1:]
		}
	}
	return strings.Join(out, " ")
}

func isOrdinalGenToken(tok string) bool {
	if len(tok) < 3 {
		return false
	}
	suf := strings.ToLower(tok[len(tok)-2:])
	if suf != "st" && suf != "nd" && suf != "rd" && suf != "th" {
		return false
	}
	for _, r := range tok[:len(tok)-2] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (w *Controller) renderPhoneNodesEmptyHint(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
	ui.Column(c.Key("phone-nodes-empty-hint")).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).
		Padding(22, 18).Gap(10).Center().Background(cardBg).Border(0.5, cardBorder).Children(func() {
		kit.MobileNodesIcon.DrawView(c, 22, p.Muted, 0, true)
		ui.Text(c, tx.MobileNodesEmptyHint()).FontSize(13).TextColor(p.Muted).
			TextAlign(ui.Center).MaxWidth(280)
	})
}
