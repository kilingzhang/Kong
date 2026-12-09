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
					w.renderPhoneNodesSectionTitle(c, p, "phone-nodes-rd-hdr", tx.RemoteDesktopResidentSection(), len(residents))
					for _, rd := range residents {
						w.renderPhoneNodesResidentCard(c, p, tx, rd, disableMotion)
					}
				}
				for i, card := range cards {
					w.renderPhoneNodesHostCard(c, p, tx, i, card, disableMotion)
				}
				if !hasRemote {
					w.renderPhoneNodesEmptyHint(c, p, tx)
				}
			})
		})

		w.renderPhoneNodesTopBar(c, p, tx, vp, topInset, rowH, disableMotion)
	})
}

func (w *Controller) renderPhoneNodesTopBar(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	vp kit.ViewportProfile,
	topInset float32,
	rowH float32,
	disableMotion bool,
) {
	totalTopH := topInset + rowH
	pairLabel := tx.MobileNodesPairScan()
	bar := ui.Row(c.Key("phone-nodes-topbar")).Absolute().Top(0).Left(0).Right(0).
		Height(totalTopH).Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
		Gap(8).AlignItems(ui.Center).ZIndex(6)
	scrolled := w.PhoneShell.NodesScroll.Y > 4
	if scrolled {
		topBg := p.Canvas
		topBg.A = 255
		kit.ApplyMobileOverlayPaneGlass(c, bar, topBg, w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	// The Pair button drops its label when the title would otherwise
	// truncate, as on a 320pt phone.
	winW, _ := c.Size()
	titleW, _ := c.MeasureText(0, ui.Span{Text: tx.MobileNodesTitle(), Size: 20, Weight: 700})
	pairTextW, _ := c.MeasureText(0, ui.Span{Text: pairLabel, Size: 13, Weight: 600})
	barInnerW := winW - 28 - vp.SafeLeft - vp.SafeRight
	pairIconOnly := titleW+8+kit.MinTouchTarget+8+(24+16+6+pairTextW) > barInnerW
	bar.Children(func() {
		ui.Text(c, tx.MobileNodesTitle()).FontSize(20).FontWeight(700).TextColor(p.Text).SingleLine()
		ui.Spacer(c)

		connBtnBg := p.Text.Alpha(0.06)
		connBtn := ui.ButtonBase(c.Key("phone-nodes-connections-btn")).MinHeight(kit.MinTouchTarget).MinWidth(kit.MinTouchTarget).
			Radius(12).Center().Shrink(0).Label(tx.ConnMonitorTitle())
		if connBtn.Pressed() {
			connBtnBg = p.Text.Alpha(0.14)
		}
		connBtn.Background(connBtnBg).Border(0.5, p.Border)
		kit.ApplyTouchPressScale(c, connBtn, 0.94, disableMotion)
		connBtn.Children(func() {
			kit.NetworkLinksIcon.StandardView(c, p.Text)
		})
		kit.BindTouchClick(c, connBtn, func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenConnectionsMonitor()
		})

		pairBg := p.AccentContainer
		if pairBg.A == 0 {
			pairBg = p.Accent.Alpha(0.14)
		}
		pairBtn := ui.ButtonBase(c.Key("phone-nodes-pair-btn")).MinHeight(kit.MinTouchTarget).
			Padding(0, 12).Radius(12).Gap(6).Center().Shrink(0).Label(pairLabel)
		if pairIconOnly {
			pairBtn.MinWidth(kit.MinTouchTarget).Padding(0).Tooltip(pairLabel)
		}
		if pairBtn.Pressed() {
			pairBg = p.Accent.Alpha(0.24)
		}
		pairBtn.Background(pairBg).Border(0.5, p.Accent.Alpha(0.32))
		kit.ApplyTouchPressScale(c, pairBtn, 0.94, disableMotion)
		pairBtn.Children(func() {
			kit.AddIcon.StandardView(c, p.Accent)
			if !pairIconOnly {
				ui.Text(c, pairLabel).FontSize(13).FontWeight(600).TextColor(p.Accent).SingleLine()
			}
		})
		kit.BindTouchClick(c, pairBtn, func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenPairHostEntry()
		})

		if scrolled {
			ui.Box(c.Key("phone-nodes-topbar-hairline")).Absolute().Left(0).Right(0).Bottom(0).
				Height(0.5).Background(p.Border.Alpha(0.65)).IgnoreInput(true)
		}
	})
}

func (w *Controller) renderPhoneNodesSectionTitle(c *ui.Context, p kit.Palette, key, title string, count int) {
	ui.Row(c.Key(key)).FillWidth().Padding(2, 2, 0, 2).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Muted).SingleLine().Grow(1).MinWidth(0)
		if count > 0 {
			ui.Box(c).Height(20).Padding(0, 7).Radius(10).Center().
				Background(p.Accent.Alpha(0.12)).Children(func() {
				ui.Text(c, strconv.Itoa(count)).FontSize(11).FontWeight(600).
					FontFeatures("tnum").TextColor(p.Accent).SingleLine()
			})
		}
	})
}

func (w *Controller) renderPhoneNodesResidentCard(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	rd kit.MobileResidentRDInfo,
	disableMotion bool,
) {
	cardBg := p.SurfaceRaised
	if cardBg.A == 0 {
		cardBg = p.SurfaceSubtle
	}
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

	ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(14).Padding(12).Gap(10).
		Background(cardBg).Border(0.75, p.Accent.Alpha(0.32)).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(statusCol).Shrink(0)
			ui.Text(c, label).FontSize(15).FontWeight(600).TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Row(c).Height(22).Padding(0, 8).Radius(11).Center().Shrink(0).
				Background(statusCol.Alpha(0.14)).Children(func() {
				ui.Text(c, badgeText).FontSize(11).FontWeight(600).TextColor(statusCol).SingleLine()
			})
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			targetHost := kit.FirstNonEmptyString(rd.HostID, rd.Key)
			expBtn := ui.ButtonBase(c.Key(cardKey+"-expand")).Grow(1).MinHeight(38).
				Radius(10).Padding(0, 12).Gap(6).Center().Label(tx.MobileRDPiPExpand())
			expBg := p.Accent
			if expBtn.Pressed() {
				expBg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
			}
			expBtn.Background(expBg)
			kit.ApplyTouchPressScale(c, expBtn, 0.96, disableMotion)
			expFg := p.AccentOnSolid
			if expFg.A == 0 {
				expFg = ui.Hex("#ffffff")
			}
			expBtn.Children(func() {
				kit.RDFullScreenIcon.DrawView(c, 13.5, expFg, 0, true)
				ui.Text(c, tx.MobileRDPiPExpand()).FontSize(13).FontWeight(600).TextColor(expFg).SingleLine()
			})
			expBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileOpenRemoteDesktopHost(targetHost, "")
			})

			pipBtn := ui.ButtonBase(c.Key(cardKey+"-pip")).Size(40, 38).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopMiniMonitor()).Tooltip(tx.RemoteDesktopMiniMonitor()).AccessSelected(rd.PiP)
			pipBg := p.SurfaceSubtle
			pipFg := p.Text
			if rd.PiP {
				pipBg = p.AccentContainer
				if pipBg.A == 0 {
					pipBg = p.Accent.Alpha(0.16)
				}
				pipFg = p.Accent
			} else if pipBtn.Pressed() {
				pipBg = p.Pressed
			}
			pipBtn.Background(pipBg).Border(0.5, p.Border.Alpha(0.75))
			kit.ApplyTouchPressScale(c, pipBtn, 0.93, disableMotion)
			pipBtn.Children(func() { kit.RDPiPIcon.StandardView(c, pipFg) })
			pipBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileToggleRemoteDesktopPiP(rd.Key)
			})

			discBtn := ui.ButtonBase(c.Key(cardKey+"-disc")).Size(40, 38).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
			discBg := p.DangerContainer
			if discBg.A == 0 {
				discBg = p.Danger.Alpha(0.12)
			}
			if discBtn.Pressed() {
				discBg = p.Danger.Alpha(0.24)
			}
			discBtn.Background(discBg).Border(0.5, p.Danger.Alpha(0.32))
			kit.ApplyTouchPressScale(c, discBtn, 0.93, disableMotion)
			discBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Danger) })
			discBtn.OnClick(func() {
				w.TouchHapticWarning(c)
				w.host.MobileDisconnectRemoteDesktop(rd.Key)
			})
		})
	})
}

func (w *Controller) renderPhoneNodesHostCard(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	idx int,
	card kit.MobileHostCardItem,
	disableMotion bool,
) {
	cardBg := p.SurfaceRaised
	if cardBg.A == 0 {
		cardBg = p.SurfaceSubtle
	}
	cardKey := "phone-nodes-host-" + strconv.Itoa(idx) + "-" + card.ID
	dotCol := p.Muted
	switch {
	case card.Online:
		dotCol = p.Success
	case card.Connecting:
		dotCol = p.Warning
	}
	hostIcon := kit.MobileNodesIcon
	if card.IsLocal {
		hostIcon = kit.WSDeviceIcon
	}

	var specParts []string
	for _, s := range []string{card.Platform, card.Chip, card.MemoryLabel} {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			specParts = append(specParts, trimmed)
		}
	}
	specLine := strings.Join(specParts, " · ")

	ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(14).Padding(12).Gap(10).
		Background(cardBg).Border(0.75, p.Border.Alpha(0.80)).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(36, 36).Radius(10).Center().Shrink(0).
				Background(p.Text.Alpha(0.06)).Children(func() {
				hostIcon.StandardView(c, p.Text)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
					ui.Text(c, kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), card.Label)).FontSize(15).FontWeight(600).
						TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
				if specLine != "" {
					ui.Text(c, specLine).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…")
				}
			})
			ui.Column(c).Shrink(0).Gap(4).AlignItems(ui.End).Children(func() {
				if tLbl := strings.TrimSpace(card.TransportLabel); tLbl != "" {
					ui.Box(c).Height(20).Padding(0, 7).Radius(10).Center().
						Background(p.Text.Alpha(0.06)).Children(func() {
						ui.Text(c, tLbl).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
					})
				}
				if card.RunningCount > 0 {
					ui.Box(c).Height(20).Padding(0, 7).Radius(10).Center().
						Background(p.Accent.Alpha(0.14)).Children(func() {
						ui.Text(c, tx.MobileNodesRunningCountFmt(card.RunningCount)).
							FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
					})
				}
			})
		})

		if !card.IsLocal {
			w.renderPhoneNodesRemoteActions(c, p, tx, cardKey, card.ID, disableMotion)
		}
	})
}

func (w *Controller) renderPhoneNodesRemoteActions(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	cardKey, hostID string,
	disableMotion bool,
) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		snugBtn := ui.ButtonBase(c.Key(cardKey+"-snug")).Grow(1).MinHeight(40).
			Radius(10).Padding(0, 10).Gap(6).Center().Label(tx.MobileNodesSnugControl())
		snugBg := p.AccentContainer
		if snugBg.A == 0 {
			snugBg = p.Accent.Alpha(0.14)
		}
		if snugBtn.Pressed() {
			snugBg = p.Accent.Alpha(0.24)
		}
		snugBtn.Background(snugBg).Border(0.5, p.Accent.Alpha(0.32))
		kit.ApplyTouchPressScale(c, snugBtn, 0.96, disableMotion)
		snugBtn.Children(func() {
			kit.WSRemoteDesktopIcon.DrawView(c, 14, p.Accent, 0, true)
			ui.Text(c, tx.MobileNodesSnugControl()).FontSize(13).FontWeight(600).TextColor(p.Accent).SingleLine()
		})
		snugBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenRemoteDesktopHost(hostID, "app")
		})

		deskBtn := ui.ButtonBase(c.Key(cardKey+"-desktop")).Grow(1).MinHeight(40).
			Radius(10).Padding(0, 10).Gap(6).Center().Label(tx.MobileNodesDesktopControl())
		deskBg := p.SurfaceSubtle
		if deskBtn.Pressed() {
			deskBg = p.Pressed
		} else if kit.TouchHover(c, deskBtn) {
			deskBg = p.Hover
		}
		deskBtn.Background(deskBg).Border(0.5, p.Border.Alpha(0.75))
		kit.ApplyTouchPressScale(c, deskBtn, 0.96, disableMotion)
		deskBtn.Children(func() {
			kit.RDTargetIcon.DrawView(c, 14, p.Text, 0, true)
			ui.Text(c, tx.MobileNodesDesktopControl()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		deskBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.host.MobileOpenRemoteDesktopHost(hostID, "desktop")
		})
	})
}

func (w *Controller) renderPhoneNodesEmptyHint(c *ui.Context, p kit.Palette, tx locales.Messages) {
	ui.Column(c.Key("phone-nodes-empty-hint")).FillWidth().MinWidth(0).Radius(14).
		Padding(22, 18).Gap(10).Center().Background(p.SurfaceSubtle).Border(0.5, p.Border.Alpha(0.75)).Children(func() {
		kit.MobileNodesIcon.DrawView(c, 22, p.Muted, 0, true)
		ui.Text(c, tx.MobileNodesEmptyHint()).FontSize(13).TextColor(p.Muted).
			TextAlign(ui.Center).MaxWidth(280)
	})
}
