package devices

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OpenConfirmModal opens the destructive action confirmation modal without switching windows.
func (d *Controller) OpenConfirmModal(title, detail, confirm string, action func()) {
	d.ConfirmModal.ConfirmTitle = title
	d.ConfirmModal.ConfirmDetail = detail
	d.ConfirmModal.ConfirmLabel = confirm
	d.ConfirmModal.ConfirmAction = action
	d.ConfirmModal.ConfirmOpen = true
	d.host.InvalidateAllWindows()
}

// ConfirmServerAction switches to Devices settings and opens the confirmation modal.
func (d *Controller) ConfirmServerAction(title, detail, confirm string, action func()) {
	d.host.ShowDevicesSettings()
	d.OpenConfirmModal(title, detail, confirm, action)
}

// RenderConfirmation renders the destructive action confirmation modal when open.
func (d *Controller) RenderConfirmation(c *ui.Context, p kit.Palette) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	cm := &d.ConfirmModal
	cancel := func() { cm.ConfirmOpen = false; cm.ConfirmAction = nil }
	ui.DialogBase(c.Key("server-confirmation"), &cm.ConfirmOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 348)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "server-confirmation", Sheet: sheet, Open: &cm.ConfirmOpen, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			c.OnShortcut(0, ui.KeyEnter, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, cm.ConfirmTitle).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, cm.ConfirmDetail).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "server-confirm-cancel", p, locales.Catalog.Format(d.host.EffectiveLocale(c), "serverCancel", nil)).
					Bind(&cm.ConfirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel).OnShortcut(0, ui.KeyEnter, cancel)
				kit.SettingsDangerButton(c, "server-confirm-apply", p, cm.ConfirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					action := cm.ConfirmAction
					cancel()
					if action != nil {
						action()
					}
				})
			})
		})
	})
}

// StopPairCountdownLocked halts the pairing expiration UI refresh ticker if active.
func (d *Controller) StopPairCountdownLocked() {
	if d.PairModal.PairTickStop != nil {
		close(d.PairModal.PairTickStop)
		d.PairModal.PairTickStop = nil
	}
}

// ShowPairingModal displays a newly created pairing QR/PIN bundle and starts the countdown ticker.
func (d *Controller) ShowPairingModal(serverID string, pair kongproto.PairingInfo, bitmap *ui.Bitmap) {
	d.StopPairCountdownLocked()
	d.PairModal.PairTargetServerID = serverID
	d.PairModal.Pairing = pair
	d.PairModal.QR = bitmap
	d.PairModal.PairedConfirmClient = ""
	d.PairModal.PairOpen = true
	d.StartPairCountdownLocked(pair.ExpiresAt)
	d.host.InvalidateAllWindows()
}

// NotePairedClientConnected marks an open pairing modal as paired with clientLabel.
func (d *Controller) NotePairedClientConnected(serverID, clientLabel string) {
	if !d.PairModal.PairOpen {
		return
	}
	clientLabel = kit.FirstDisplayHostLabelOr(d.host.Msg().DevicesPairedUnnamedMobile(), clientLabel)
	if clientLabel == "" {
		return
	}
	target := d.PairModal.PairTargetServerID
	if serverID == localServerID {
		if target != "" && target != localServerID {
			return
		}
	} else if target != serverID {
		return
	}
	d.PairModal.PairedConfirmClient = clientLabel
}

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
					kit.SettingsPrimaryButton(c, "ingress-gateway-switch-online", p, tx.MobileSwitchOnlineGatewayFmt(kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), altOnline.Label, cardLabel, cardHostname))).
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

// CreateServerPairing creates a new pairing bundle for the active ingress server.
func (d *Controller) CreateServerPairing() {
	gen := d.host.LocalServerSnapshot().Gen
	d.PairModal.PairedConfirmClient = ""
	d.host.SetLocalServerErr(kit.ServerErrScopeServer, "")
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		pair, err := client.CreatePairing(ctx)
		if err != nil {
			return err
		}
		code, err := qrcode.New(pair.Code, qrcode.Medium)
		if err != nil {
			return err
		}
		bitmap := ui.NewBitmap(code.Image(448))
		mygo.RunOnMain(func() {
			if d.host.LocalServerSnapshot().Gen != gen || d.host.ActiveKongdClient() != client {
				return
			}
			d.ShowPairingModal(localServerID, pair, bitmap)
		})
		return nil
	})
}

// StartPairCountdownLocked launches a 1s countdown invalidation ticker for an active pairing modal.
func (d *Controller) StartPairCountdownLocked(exp time.Time) {
	if !d.host.RuntimeReady() {
		return
	}
	stopCh := make(chan struct{})
	d.PairModal.PairTickStop = stopCh
	go func(ch chan struct{}, exp time.Time) {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				d.host.RunHubUIUpdate(d.host.InvalidateAllWindows)
				if time.Now().After(exp) {
					return
				}
			}
		}
	}(stopCh, exp)
}

// CancelServerPairing closes and revokes the active pairing session if unconfirmed.
func (d *Controller) CancelServerPairing() {
	wasConfirmed := d.PairModal.PairedConfirmClient != ""
	targetID := d.PairModal.PairTargetServerID
	d.StopPairCountdownLocked()
	d.PairModal.PairOpen = false
	d.PairModal.PairTargetServerID = ""
	d.PairModal.QR = nil
	d.PairModal.PairedConfirmClient = ""
	if wasConfirmed {
		d.host.InvalidateAllWindows()
		return
	}
	if targetID != "" && targetID != localServerID {
		if !d.host.HasControlBackendFor(targetID) {
			d.host.InvalidateAllWindows()
			return
		}
		go func() {
			ctx := context.Background()
			_ = d.host.CallServerNode(ctx, targetID, "management.pairing.cancel", nil, nil)
		}()
		d.host.InvalidateAllWindows()
		return
	}
	d.host.SetLocalServerErr(kit.ServerErrScopeServer, "")
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error { return client.CancelPairing(ctx) })
}

func formatSixDigitPIN(pin string) string {
	p := strings.TrimSpace(pin)
	if len(p) == 6 {
		return p[:3] + " " + p[3:]
	}
	return p
}

// RenderPairingDialog renders the QR/PIN device pairing dialog when open.
func (d *Controller) RenderPairingDialog(c *ui.Context, p kit.Palette) {
	pm := &d.PairModal
	if !pm.PairOpen {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	dismiss := func() {
		d.CancelServerPairing()
	}

	ui.DialogBase(c.Key("server-pairing-modal"), &pm.PairOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "server-pairing-modal", Sheet: sheet, Open: &pm.PairOpen, OnDismiss: dismiss, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)

			if pm.PairedConfirmClient != "" {
				ui.Column(c).FillWidth().Padding(12, 8).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(22).Background(p.Success.Alpha(.16)).Center().Children(func() {
						kit.CopiedIcon.StandardView(c, p.Success)
					})
					ui.Text(c, tx.PairModalSuccessTitle()).FontSize(16).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
					ui.Text(c, tx.PairModalSuccessBody(pm.PairedConfirmClient)).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsPrimaryButton(c, "pair-modal-done", p, tx.PairModalDone()).FillWidth().Height(34).OnClick(dismiss)
				})
				return
			}

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PairModalTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PairModalSubtitle()).FontSize(12).TextColor(p.Muted)
			})

			rem := time.Until(pm.Pairing.ExpiresAt)
			valid := pm.QR != nil && rem > 0
			regenerate := func() {
				if targetID := kit.NormalizeServerID(pm.PairTargetServerID); targetID != localServerID {
					d.host.RemoteServerCreatePairing(targetID)
					return
				}
				d.CreateServerPairing()
			}
			if valid {
				ui.Column(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Padding(10).Radius(12).Background(ui.Hex("#ffffff")).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Image(c, pm.QR).Size(196, 196).Radius(6)
					})
					if pm.Pairing.PIN != "" {
						ui.Column(c).FillWidth().Padding(10, 14).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.PairModalPINLabel()).FontSize(11).TextColor(p.Muted)
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Text(c, formatSixDigitPIN(pm.Pairing.PIN)).FontSize(26).FontWeight(700).Font(d.host.MonoFontFamily()).TextColor(p.Text)
								services := c.Services()
								pinCopyLbl := tx.PairModalCopyPIN()
								if time.Now().Before(pm.PairCopyPINUntil) {
									pinCopyLbl = tx.ServerCopied()
								}
								kit.SettingsButton(c, "pair-modal-copy-pin", p, pinCopyLbl).Height(26).OnClick(func() {
									services.WriteClipboard(pm.Pairing.PIN)
									pm.PairCopyPINUntil = time.Now().Add(2 * time.Second)
									d.host.InvalidateAllWindows()
								})
							})
						})
					}
					if pm.Pairing.Code != "" {
						services := c.Services()
						tokLabel := tx.PairModalCopyToken()
						if time.Now().Before(pm.PairCopyTokenUntil) {
							tokLabel = tx.ServerCopied()
						}
						kit.SettingsPrimaryButton(c, "pair-modal-copy-token", p, tokLabel).FillWidth().Height(32).OnClick(func() {
							services.WriteClipboard(pm.Pairing.Code)
							pm.PairCopyTokenUntil = time.Now().Add(2 * time.Second)
							d.host.InvalidateAllWindows()
						})
					}
					remSec := max(0, int(rem.Seconds()))
					countdownText := tx.PairModalCountdown(fmt.Sprintf("%d:%02d", remSec/60, remSec%60))
					ui.Text(c, countdownText).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).TextAlign(ui.Center)
				})
			} else {
				ui.Column(c).FillWidth().Padding(18, 12).Radius(10).Background(trackColor).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.PairModalExpired()).FontSize(13).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsPrimaryButton(c, "pair-modal-regen", p, tx.PairModalRegenerate()).Height(32).OnClick(regenerate)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if valid {
					kit.SettingsButton(c, "pair-modal-regen", p, tx.PairModalRegenerate()).Height(30).OnClick(regenerate)
				}
				kit.SettingsButton(c, "server-pair-cancel", p, tx.ServerCancel()).Height(30).OnClick(dismiss)
			})
		})
	})
}

func isDefaultTailscaleControlURL(raw string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	return trimmed == "" || strings.EqualFold(trimmed, "https://controlplane.tailscale.com")
}

func parseDisplayTags(raw string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' }) {
		if t := strings.TrimSpace(item); t != "" {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				out = append(out, t)
			}
		}
	}
	return out
}
