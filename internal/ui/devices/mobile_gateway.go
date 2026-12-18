package devices

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (d *Controller) renderActiveIngressGatewaySection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, selectedColor, _, _, popupColor := kit.SettingsSurfacesFor(t)
	_, label, route, rttMs, connected := d.host.ActiveGatewaySummary()
	_, switching, switchErr := d.host.IngressSwitchState()
	ingressPres := d.host.IngressPresence()
	localSnap := d.host.LocalServerSnapshot()

	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	detail := tx.GatewayIngressDisconnected()
	switch {
	case switching:
		dotColor = p.Warning
		pulsing = true
		detail = tx.GatewayIngressSwitching()
	case connected && (route == "" || route == "local"):
		dotColor = p.Success
		detail = tx.GatewayIngressConnectedLocal()
	case connected:
		dotColor = p.Success
		detail = kit.FirstNonEmptyString(kit.LinkSummaryText(tx, route, rttMs, d.host.ActiveGatewayLossPermille()), route)
	case ingressPres.State == kongproto.NodePresenceRestarting || localSnap.Ops.Connecting:
		dotColor = p.Warning
		pulsing = true
		if ingressPres.State == kongproto.NodePresenceRestarting {
			detail = tx.RemoteStatusRestarting()
		} else {
			detail = tx.SidebarConnecting()
		}
	case switchErr != "":
		dotColor = p.Danger
		detail = tx.GatewayIngressDisconnected()
	case d.host.HasIngressGatewayTarget():
		detail = remoteOfflineStatusLabel(tx, time.Now(), ingressPres)
	}

	opts := d.host.IngressGatewayCandidates(tx)
	kit.SettingsHeading(c, p, tx.GatewayIngressTitle(), first)
	kit.SettingsCard(c, card, func() {
		renderSummary := func() {
			info := ui.Row(c.Key("active-ingress-gateway-info")).MinWidth(0).Gap(10).AlignItems(ui.Center)
			if d.host.IsDesktopPlatform() {
				info.Grow(1)
			} else {
				info.FillWidth()
			}
			info.Children(func() {
				kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), pulsing, d.host.MotionDisabled(c)).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					title := label
					if title == "" {
						title = tx.GatewayIngressTitle()
					}
					ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			})
		}
		renderActions := func() {
			if !connected && !switching && d.host.HasIngressGatewayTarget() {
				if altOnline, hasAltOnline := d.host.FindAlternativeOnlineMobileGateway(); hasAltOnline {
					var cardLabel, cardHostname string
					if altOnline.Card != nil {
						cardLabel = altOnline.Card.Label
						cardHostname = altOnline.Card.Capabilities.Hostname
					}
					kit.SettingsPrimaryButton(c, "ingress-gateway-switch-online", p, tx.MobileSwitchOnlineGatewayFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), altOnline.Label, cardLabel, cardHostname))).
						OnClick(func() {
							d.host.TouchHapticSelection(c)
							d.host.SwitchIngressGatewayAsync(altOnline.ID)
						})
				}
				if !localSnap.Ops.Connecting && ingressPres.State != kongproto.NodePresenceRestarting {
					kit.SettingsButton(c, "ingress-gateway-retry", p, tx.RemoteRetry()).
						OnClick(func() {
							d.host.TouchHapticSelection(c)
							d.host.StartMobileIngress(true)
						})
				}
			}
			d.renderIngressSwitchControl(c, ingressSwitchControlArgs{
				P:             p,
				Tx:            tx,
				T:             t,
				SelectedColor: selectedColor,
				PopupColor:    popupColor,
				Switching:     switching,
				Opts:          opts,
			})
		}

		hasRecoveryActions := !connected && !switching && d.host.HasIngressGatewayTarget()
		if d.host.IsDesktopPlatform() || !hasRecoveryActions {
			ui.Row(c.Key("active-ingress-gateway-row")).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				renderSummary()
				ui.Row(c.Key("active-ingress-gateway-actions")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(renderActions)
			})
		} else {
			ui.Column(c.Key("active-ingress-gateway-row")).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Start).Children(func() {
				renderSummary()
				ui.Row(c.Key("active-ingress-gateway-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(renderActions)
			})
		}
		if switchErr != "" {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "ingress-gateway-err", p, tx, switchErr, func() {
				d.host.ClearIngressSwitchErr()
				d.host.InvalidateAllWindows()
			})
		}
	})
}

type ingressSwitchControlArgs struct {
	P             kit.Palette
	Tx            locales.Messages
	T             *ui.Theme
	SelectedColor ui.Color
	PopupColor    ui.Color
	Switching     bool
	Opts          []IngressGatewayOption
}

func (d *Controller) renderIngressSwitchControl(c *ui.Context, args ingressSwitchControlArgs) {
	if len(args.Opts) <= 1 {
		return
	}
	btnLabel := args.Tx.GatewayIngressSwitch()
	if args.Switching {
		btnLabel = args.Tx.GatewayIngressSwitching()
	}
	var btn ui.Element
	if !d.host.IsDesktopPlatform() {
		btn = renderMobileCompactGhostAction(c, mobileCompactActionOpts{
			key: "ingress-gateway-switch", p: args.P, label: btnLabel,
			accent: true, softFill: true, disabled: args.Switching,
			onClick: func() {
				d.host.ToggleIngressSwitchMenuOpen()
				d.host.InvalidateAllWindows()
			},
		})
	} else {
		btn = kit.SettingsButton(c, "ingress-gateway-switch", args.P, btnLabel).Disabled(args.Switching)
		btn.OnClick(func() {
			d.host.TouchHapticSelection(c)
			d.host.ToggleIngressSwitchMenuOpen()
			d.host.InvalidateAllWindows()
		})
	}
	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{
		Key:              "ingress-switch-sheet",
		Open:             d.host.IngressSwitchMenuOpenPtr(),
		Title:            args.Tx.GatewayIngressSwitchTitle(),
		SheetBg:          args.PopupColor,
		BorderCol:        args.T.Text.Alpha(.12),
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Label(args.Tx.GatewayIngressSwitchTitle()).Width(250).Padding(6).Radius(10).
				Background(args.PopupColor).Border(1, args.T.Text.Alpha(.12)).
				Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
				AttachTo(btn, ui.AnchorBottomEnd, ui.AnchorTopEnd).AttachEdgeMargin(6)
		} else {
			ui.Text(c, args.Tx.GatewayIngressSwitchTitle()).FontSize(15).FontWeight(600).
				TextColor(args.P.Text).Padding(2, 4, 6, 4).SingleLine()
		}
		rowH := d.host.TouchControlSize(c, 34)
		rowFont := float32(12.5)
		if sheet {
			rowH = max(rowH, 46)
			rowFont = 14
		}
		renderOpts := func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, opt := range args.Opts {
					item := opt
					key := "ingress-opt-" + item.ID
					row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(rowH).
						Padding(6, 10).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
						Label(item.Label).AccessSelected(item.Active)
					if item.Active {
						row.Background(args.SelectedColor)
					} else if row.Pressed() {
						row.Background(args.P.Pressed)
					} else if kit.TouchHover(c, row) {
						row.Background(args.P.Hover)
					}
					row.Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							lbl := ui.Text(c, item.Label).FontSize(rowFont).TextColor(args.P.Text).SingleLine().Ellipsis("…")
							if item.Active {
								lbl.FontWeight(600)
							}
							if item.Subtitle != "" {
								ui.Text(c, item.Subtitle).FontSize(11).TextColor(args.P.Muted).SingleLine().Ellipsis("…")
							}
						})
						if item.Active {
							kit.CopiedIcon.StandardView(c, args.P.Accent).Shrink(0)
						}
					})
					row.OnClick(func() {
						d.host.TouchHapticSelection(c)
						d.host.SwitchIngressGatewayAsync(item.ID)
					})
				}
			})
		}
		if sheet {
			ui.Scroll(c.Key("ingress-switch-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Children(renderOpts)
			})
			return
		}
		renderOpts()
	})
}

func (d *Controller) mobileKeepAliveCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	prefs := d.host.Prefs()
	kit.SettingsCard(c, card, func() {
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := d.host.MobileKeepAliveSnapshot(); st.LastError != "" && prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		kit.SettingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("mobile-background-keepalive"), &prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(d.host.PreferencesChanged)
		})
	})
}

func (d *Controller) mobileDeviceStatusSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	kit.SettingsHeading(c, p, tx.ServerThisDeviceHeading(), true)
	kit.SettingsCard(c, card, func() {
		snap := d.host.AppleCloudStatusSnapshot()
		cloudDetail := tx.ServerICloudUnsupported()
		switch snap.Status.State {
		case "available":
			cloudDetail = tx.ServerICloudSynced()
		case "signed_out":
			cloudDetail = tx.ServerICloudSignedOut()
		case "restricted":
			cloudDetail = tx.ServerICloudRestricted()
		case "not_provisioned":
			cloudDetail = tx.ServerICloudNotProvisioned()
		case "temporarily_unavailable":
			cloudDetail = tx.ServerICloudTemporarilyUnavailable()
		}
		if snap.LastErr != "" {
			cloudDetail = snap.LastErr
		}
		kit.SettingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
			if snap.Status.State == "available" || snap.Status.State == "temporarily_unavailable" {
				kit.SettingsButton(c, "mobile-icloud-sync", p, tx.ServerICloudSyncNow()).
					Disabled(snap.Syncing).
					OnClick(d.host.TriggerCloudMeshSync)
			}
		})

		kit.SettingsRule(c, p)
		p2pDetail := tx.ServerP2PDeviceReady()
		if info, active := meshconn.ClientLinkStatus(); active {
			if relays, _ := d.connectedRelayLabels(meshconn.RelayStatuses(info)); relays != "" {
				p2pDetail = tx.ServerP2PRelayFmt(relays)
			}
		}
		kit.SettingsRow(c, p, tx.ServerDeviceLink(), p2pDetail, func() {
			kit.SettingsButton(c, "mobile-p2p-diagnose", p, tx.ServerP2PDiagnose()).
				OnClick(d.OpenP2PDiagnosticsInSettings)
		})
	})
}

func (d *Controller) mobileNetworkAdvancedSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	prefs := d.host.Prefs()
	kit.SettingsHeading(c, p, tx.DevicesNetworkAdvancedHeading(), true)
	kit.SettingsCard(c, card, func() {
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := d.host.MobileKeepAliveSnapshot(); st.LastError != "" && prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		kit.SettingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("mobile-background-keepalive"), &prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(d.host.PreferencesChanged)
		})
		kit.SettingsRule(c, p)
		d.renderPersonalIrohRelaysSection(c, p, "mobile-iroh", false)
	})
}
