package workspace

import (
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderPhoneNodesTab renders resident remote desktop resume cards, the device
// summary, local and mesh host cards, and the host pairing action for phones.
func (w *Controller) RenderPhoneNodesTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)

	residents := w.host.MobileResidentRemoteDesktops()
	cards := w.host.MobileHostCards(tx)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	hasRemote := false
	onlineCount, runningTotal := 0, 0
	for _, card := range cards {
		if !card.IsLocal {
			hasRemote = true
		}
		if card.Online || card.Connecting {
			onlineCount++
		}
		runningTotal += card.RunningCount
	}

	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := kit.PhoneTopBarRowHeight
	if w.IsDesktopPlatform() {
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	totalTopH := topInset + rowH
	padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)
	emptyMinH := max(float32(320), vp.WindowH-totalTopH-padBottom-28)

	ui.Box(c.Key("phone-nodes-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		// Start the viewport under the top bar so the system refresh indicator
		// lands below the safe area instead of over the status bar.
		scroll := ui.Scroll(c.Key("phone-nodes-scroll")).Absolute().Top(totalTopH).Right(0).Bottom(0).Left(0).
			TrackScroll(&w.PhoneShell.NodesScroll).ScrollbarAxes(false, true)
		if w.UseTouchUI(c) {
			if rc := w.host.MobileRefreshControl(); rc != nil {
				// The indicator is pinned to the viewport, so release it once
				// the feed scrolls under it; the fetch continues in the background.
				if rc.Refreshing && w.PhoneShell.NodesScroll.Y > 1 {
					rc.Refreshing = false
				}
				if scroll.PullToRefresh(rc) {
					w.host.MobileTriggerRefresh()
				}
			}
		}
		scroll.Children(func() {
			ui.Column(c.Key("phone-nodes-content")).FillWidth().MinWidth(0).
				Padding(4, 14+vp.SafeRight, padBottom, 14+vp.SafeLeft).Gap(10).Children(func() {
				if len(residents) > 0 {
					ui.Column(c.Key("phone-nodes-rd-section")).FillWidth().MinWidth(0).Gap(8).Children(func() {
						w.renderPhoneNodesSectionTitle(c, p, "phone-nodes-rd-hdr", tx.RemoteDesktopResidentSection(), len(residents), true)
						for _, rd := range residents {
							w.renderPhoneNodesResidentCard(c, t, p, tx, rd, disableMotion)
						}
					})
				}

				if len(cards) == 0 {
					w.renderPhoneNodesEmpty(c, t, p, tx, emptyMinH, disableMotion)
					return
				}

				w.renderPhoneNodesSummary(c, p, tx, onlineCount, len(cards), runningTotal, disableMotion)
				ui.Column(c.Key("phone-nodes-host-cards")).FillWidth().MinWidth(0).Gap(10).Children(func() {
					for _, card := range cards {
						w.renderPhoneNodesHostCard(c, t, p, tx, card, disableMotion)
					}
				})
				if !hasRemote {
					w.renderPhoneNodesPairHint(c, t, p, tx)
				}
			})
		})

		if !kbOpen {
			dockFadeH := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "phone-nodes-bottom-edge", kit.PhonePageCanvas(t.Dark, p), dockFadeH, w.IsDesktopPlatform(), w.host.Material() == 0)
		}

		w.renderPhoneNodesTopBar(c, phoneTabTopBarArgs{
			t: t, p: p, tx: tx, vp: vp, topInset: topInset, rowH: rowH, disableMotion: disableMotion,
		})
	})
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
}

func (w *Controller) renderPhoneNodesTopBar(c *ui.Context, args phoneTabTopBarArgs) {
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
			w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-nodes", disableMotion, kit.PhoneTopBarUtilityItem{
				Key:   "phone-nodes-network-btn",
				Label: tx.DevicesNetworkTitle(),
				Icon:  kit.NetworkLinksIcon,
				OnClick: func() {
					w.TouchHapticSelection(c)
					w.host.MobileOpenNetworkPage()
				},
			})
		})

		if scrolled {
			kit.PhoneHomeTopBarScrollHairline(c, "phone-nodes-topbar-hairline", p)
		}
	})
}

// renderPhoneNodesSummary replaces the redundant section title with a live
// status line and keeps the pairing action visible at the page rail.
func (w *Controller) renderPhoneNodesSummary(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	online, total, running int,
	disableMotion bool,
) {
	ui.Row(c.Key("phone-nodes-summary")).FillWidth().MinWidth(0).Padding(2, 2, 0, 2).
		Gap(10).AlignItems(ui.Center).Children(func() {
		dotCol := p.Muted.Alpha(0.45)
		if online > 0 {
			dotCol = p.Success
		}
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
			kit.ApplyNumericRollTransition(c,
				ui.Text(c, tx.MobileNodesOnlineFmt(online, total)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).
					FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0), false)
			if running > 0 {
				ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(p.Muted.Alpha(0.5)).Shrink(0)
				kit.ApplyNumericRollTransition(c,
					ui.Text(c, tx.MobileNodesRunningCountFmt(running)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
						FontFeatures("tnum").TextColor(p.Accent).SingleLine().Shrink(0), false)
			}
		})
		w.renderPhoneNodesPairButton(c, phoneNodesPairButtonOpts{
			p: p, tx: tx, key: "phone-nodes-pair-btn", height: 32, fontSize: kit.FontBody, disableMotion: disableMotion,
		})
	})
}

// phoneNodesPairButtonOpts describes one pair-button variant: filled is the
// prominent empty-state style, plain the header one.
type phoneNodesPairButtonOpts struct {
	p             kit.Palette
	tx            locales.Messages
	key           string
	filled        bool
	height        float32
	fontSize      float32
	disableMotion bool
}

func (w *Controller) renderPhoneNodesPairButton(c *ui.Context, o phoneNodesPairButtonOpts) {
	p, tx, key := o.p, o.tx, o.key
	filled, height, fontSize, disableMotion := o.filled, o.height, o.fontSize, o.disableMotion
	label := tx.MobileNodesPairScan()
	btn := ui.ButtonBase(c.Key(key)).MinHeight(kit.MinTouchTarget).Shrink(0).Center().Label(label)
	btn.Children(func() {
		fg := p.Accent
		bg := p.Accent.Alpha(0.10)
		border := p.Accent.Alpha(0.22)
		if filled {
			fg = phoneNodesOnAccent(p)
			bg = p.Accent
			border = ui.Color{}
		}
		vis := ui.Row(c).Height(height).Radius(height/2).Padding(0, 12).Gap(5).Center().Background(bg)
		if border.A != 0 {
			vis.Border(0.5, border)
		}
		switch {
		case btn.Pressed() && filled:
			vis.Background(p.Accent.Mix(ui.Hex("#000000"), 0.14))
		case btn.Pressed():
			vis.Background(p.Accent.Alpha(0.18))
		case !filled && kit.TouchHover(c, btn):
			vis.Background(p.Accent.Alpha(0.14))
		}
		kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.94, disableMotion)
		vis.Children(func() {
			kit.AddIcon.DrawView(c, fontSize+0.5, fg, 0, true)
			ui.Text(c, label).FontSize(fontSize).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
		})
	})
	kit.BindTouchClick(c, btn, func() {
		w.TouchHapticSelection(c)
		w.host.MobileOpenJoinEntry()
	})
}

func phoneNodesOnAccent(p kit.Palette) ui.Color {
	if p.AccentOnSolid.A != 0 {
		return p.AccentOnSolid
	}
	return ui.Hex("#ffffff")
}

func (w *Controller) renderPhoneNodesHostCard(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	card kit.MobileHostCardItem,
	disableMotion bool,
) {
	cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
	hostLabel := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), card.Label)
	cardKey := "phone-nodes-host-" + card.ID

	renderInfo := func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(11).AlignItems(ui.Center).Children(func() {
			w.renderPhoneNodesDeviceTile(c, t, p, card)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Justify(ui.Center).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, hostLabel).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					if card.IsLocal {
						ui.Box(c).Height(18).Padding(0, 6).Radius(9).Center().
							Background(p.Text.Alpha(0.06)).Shrink(0).Children(func() {
							ui.Text(c, thisComputerBadge(tx)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
								TextColor(p.Muted).SingleLine()
						})
					}
					if card.RunningCount > 0 {
						w.renderPhoneNodesRunningBadge(c, p, tx, card.RunningCount)
					}
				})
				w.renderPhoneNodesMetaLine(c, p, tx, card)
			})
		})
	}

	outer := ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).
		Background(cardBg).Border(0.5, cardBorder).Clip()
	kit.ApplyPhoneCardElevation(outer, t.Dark)
	outer.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
			if card.IsLocal {
				ui.Row(c).FillWidth().MinWidth(0).MinHeight(70).Padding(11, 12, 11, 12).Children(renderInfo)
				return
			}

			openBtn := ui.ButtonBase(c.Key(cardKey+"-open")).Row().Grow(1).MinWidth(0).MinHeight(70).
				Padding(11, 12, 11, 8).Label(tx.MobileNodesSnugControl()).Description(hostLabel)
			if openBtn.Pressed() {
				openBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, openBtn) {
				openBtn.Background(p.Hover)
			}
			openBtn.Children(func() {
				vis := ui.Row(c).FillWidth().MinWidth(0)
				kit.ApplyTouchPressScaleTarget(c, openBtn, vis, 0.99, disableMotion)
				vis.Children(renderInfo)
			})
			openBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileOpenRemoteDesktopHost(card.ID, "app")
			})

			w.renderPhoneNodesMoreButton(c, phoneNodesMoreButtonOpts{
				p: p, tx: tx, card: card, hostLabel: hostLabel, cardKey: cardKey, disableMotion: disableMotion,
			})
		})
	})
}

func (w *Controller) renderPhoneNodesDeviceTile(c *ui.Context, t *ui.Theme, p kit.Palette, card kit.MobileHostCardItem) {
	tileBg := p.Text.Alpha(0.05)
	if t.Dark {
		tileBg = ui.RGBA(255, 255, 255, 0.07)
	}
	iconCol := p.Text.Alpha(0.78)
	dotCol := p.Muted.Alpha(0.45)
	switch {
	case card.Online:
		dotCol = p.Success
	case card.Connecting:
		dotCol = p.Warning
	}
	if !card.Online && !card.Connecting {
		iconCol = p.Muted.Alpha(0.55)
	}
	ring := kit.PhoneCardOpaqueSurface(t.Dark, p)

	tile := ui.Box(c).Size(40, 40).Radius(12).Center().Shrink(0).Background(tileBg)
	tile.Children(func() {
		kit.PlatformDeviceIcon(card.Platform).DrawView(c, 19, iconCol, 0, true).AccessHidden(true)
		ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(10, 10).Radius(5).
			Background(dotCol).Border(1.75, ring).AccessHidden(true)
	})
}

func (w *Controller) renderPhoneNodesRunningBadge(c *ui.Context, p kit.Palette, tx locales.Messages, count int) {
	badge := ui.Row(c).Height(21).Padding(0, 7).Radius(10.5).Gap(4).Center().
		Background(p.Accent.Alpha(0.12)).Shrink(0)
	badge.Children(func() {
		ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
		kit.ApplyNumericRollTransition(c,
			ui.Text(c, tx.MobileNodesRunningCountFmt(count)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				FontFeatures("tnum").TextColor(p.Accent).SingleLine(), false)
	})
}

func (w *Controller) renderPhoneNodesMetaLine(c *ui.Context, p kit.Palette, tx locales.Messages, card kit.MobileHostCardItem) {
	statusText, statusCol := tx.RemoteStatusOffline(), p.Muted
	switch {
	case card.Connecting:
		statusText, statusCol = tx.SidebarConnecting(), p.Warning
	case card.Online:
		statusText, statusCol = tx.SettingsTargetOnlineBadge(), p.Success
	}
	specLine := formatPhoneNodeSpecLine(card.Platform, card.Chip, card.MemoryLabel)
	transport := strings.TrimSpace(card.TransportLabel)
	if card.IsLocal {
		transport = ""
	}

	ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, statusText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(statusCol).Shrink(0)
			if transport != "" {
				ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(p.Muted.Alpha(0.5)).Shrink(0)
				ui.Text(c, transport).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(1).MinWidth(0)
			}
		})
		if specLine != "" {
			ui.Text(c, specLine).FontSize(kit.FontLabel).TextColor(p.Muted).
				SingleLine().Ellipsis("…")
		}
	})
}

// phoneNodesMoreButtonOpts describes the overflow menu of one host card.
type phoneNodesMoreButtonOpts struct {
	p             kit.Palette
	tx            locales.Messages
	card          kit.MobileHostCardItem
	hostLabel     string
	cardKey       string
	disableMotion bool
}

func (w *Controller) renderPhoneNodesMoreButton(c *ui.Context, o phoneNodesMoreButtonOpts) {
	p, tx, card := o.p, o.tx, o.card
	hostLabel, cardKey, disableMotion := o.hostLabel, o.cardKey, o.disableMotion
	btn := ui.ButtonBase(c.Key(cardKey+"-more")).Size(44, 44).Radius(12).Center().Shrink(0).
		Margin(0, 2, 0, 6).Label(tx.FilePreviewMoreActions()).Description(hostLabel)
	fg := p.Muted
	if btn.Pressed() || kit.TouchHover(c, btn) {
		fg = p.Text
	}
	btn.Children(func() {
		vis := ui.Box(c).Size(34, 34).Radius(10).Center()
		if btn.Pressed() {
			vis.Background(p.Pressed)
		} else if kit.TouchHover(c, btn) {
			vis.Background(p.Hover)
		}
		kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.90, disableMotion)
		vis.Children(func() {
			kit.RDMoreIcon.DrawView(c, 16, fg, 0, true)
		})
	})

	appIcon, deskIcon, pageIcon := kit.WSDeviceIcon, kit.RDTargetIcon, kit.InfoIcon
	w.AttachAdaptiveMenuButton(c, p, btn, "phone-nodes-host-sheet-"+card.ID, hostLabel, []kit.ActionSheetItem{
		{
			Label:    tx.MobileNodesSnugControl(),
			Subtitle: tx.MobileNodesAppModeDesc(),
			Icon:     &appIcon,
			Run: func() {
				w.host.MobileOpenRemoteDesktopHost(card.ID, "app")
			},
		},
		{
			Label:    tx.MobileNodesDesktopControl(),
			Subtitle: tx.MobileNodesDesktopModeDesc(),
			Icon:     &deskIcon,
			Run: func() {
				w.host.MobileOpenRemoteDesktopHost(card.ID, "desktop")
			},
		},
		{Separator: true},
		{
			Label: tx.ChatDevicePage(),
			Icon:  &pageIcon,
			Run: func() {
				w.host.MobileOpenDevicePage(card.ID)
			},
		},
	})
}

// thisComputerBadge marks this computer's own card, shown when the phone
// layout runs on a computer.
func thisComputerBadge(tx locales.Messages) string {
	if runtime.GOOS == "darwin" {
		return tx.DevicesThisBadgeMac()
	}
	return tx.DevicesThisBadgePC()
}

func (w *Controller) renderPhoneNodesSectionTitle(c *ui.Context, p kit.Palette, key, title string, count int, accentCount bool) {
	ui.Row(c.Key(key)).FillWidth().Padding(2, 4, 0, 4).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
		if count > 0 {
			countCol := p.Muted.Alpha(0.72)
			if accentCount {
				countCol = p.Accent
			}
			kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(count)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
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
	label := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), rd.Label)
	cardKey := "phone-nodes-rd-" + kit.FirstNonEmptyString(rd.Key, rd.HostID)

	resCard := kit.ApplyCollapseTransition(c, ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).Padding(12, 14).Gap(10).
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

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			targetHost := kit.FirstNonEmptyString(rd.HostID, rd.Key)
			expBtn := ui.ButtonBase(c.Key(cardKey + "-expand")).Grow(1).MinHeight(36).
				Radius(10).Center().Label(tx.MobileRDPiPExpand())
			expFg := phoneNodesOnAccent(p)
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

func (w *Controller) renderPhoneNodesEmpty(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	minH float32,
	disableMotion bool,
) {
	ui.Column(c.Key("phone-nodes-empty")).FillWidth().MinHeight(max(float32(320), minH)).Center().
		Padding(24, 20).Gap(12).Children(func() {
		tile := ui.Box(c).Size(64, 64).Radius(18).Center().Background(p.Accent.Alpha(0.10))
		tile.Children(func() {
			kit.MobileNodesIcon.DrawView(c, 28, p.Accent, 0, true)
		})
		ui.Text(c, tx.MobileNodesEmptyTitle()).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).
			TextColor(p.Text).TextAlign(ui.Center)
		ui.Text(c, tx.MobileNodesEmptyHint()).FontSize(kit.FontBody).TextColor(p.Muted).
			TextAlign(ui.Center).MaxWidth(286)
		w.renderPhoneNodesPairButton(c, phoneNodesPairButtonOpts{
			p: p, tx: tx, key: "phone-nodes-empty-pair", filled: true, height: 38, fontSize: kit.FontReading, disableMotion: disableMotion,
		})
	})
}

// renderPhoneNodesPairHint keeps the "pair another computer" explanation when
// only this device is paired, without repeating the pairing button.
func (w *Controller) renderPhoneNodesPairHint(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
	hint := ui.Row(c.Key("phone-nodes-empty-hint")).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).
		Padding(13, 14).Gap(11).AlignItems(ui.Center).Background(cardBg).Border(0.5, cardBorder)
	kit.ApplyPhoneCardElevation(hint, t.Dark)
	hint.Children(func() {
		tile := ui.Box(c).Size(32, 32).Radius(10).Center().Shrink(0).Background(p.Accent.Alpha(0.10))
		tile.Children(func() {
			kit.MobileNodesIcon.DrawView(c, 16, p.Accent, 0, true)
		})
		ui.Text(c, tx.MobileNodesEmptyHint()).FontSize(kit.FontBody).TextColor(p.Muted).
			MaxLines(2).Grow(1).MinWidth(0)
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
