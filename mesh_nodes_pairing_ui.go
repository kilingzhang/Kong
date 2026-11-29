package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/locales"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
)

// serverErrorRow keeps a failure inside the card whose control caused it, next
// to the action instead of after the whole page, with a dismiss control so an
// old error does not linger over later attempts.
func serverErrorRow(c *ui.Context, key string, p kit.Palette, tx locales.Messages, message string, onDismiss func()) {
	message = strings.TrimSpace(pathfmt.ShortenHomeInText(message))
	if message == "" {
		return
	}
	ui.Row(c.Key(key)).FillWidth().Padding(8, 0, 2, 0).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, message).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
		if onDismiss == nil {
			return
		}
		dismiss := ui.ButtonBase(c.Key(key+"-dismiss")).Size(18, 18).Radius(4).Center().Shrink(0).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismiss.Hovered() {
			dismiss.Background(p.Hover)
		}
		dismiss.Children(func() {
			kit.CloseIcon.StandardView(c, p.Danger)
		})
		dismiss.OnClick(onDismiss)
	})
}

func serverUptime(start time.Time) string {
	return serverUptimeAt(start, time.Now())
}

func serverUptimeAt(start, now time.Time) string {
	if start.IsZero() {
		return "0s"
	}
	elapsed := now.Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	days := int(elapsed.Hours()) / 24
	hours := int(elapsed.Hours()) % 24
	minutes := int(elapsed.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%ds", int(elapsed.Seconds()))
}

func (a *app) confirmServerAction(title, detail, confirm string, action func()) {
	a.showDevicesSettings()
	a.server.confirmModal.confirmTitle = title
	a.server.confirmModal.confirmDetail = detail
	a.server.confirmModal.confirmLabel = confirm
	a.server.confirmModal.confirmAction = action
	a.server.confirmModal.confirmOpen = true
	a.invalidateAllWindows()
}

func (a *app) serverConfirmation(c *ui.Context, p kit.Palette) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	s := &a.server
	cancel := func() { s.confirmModal.confirmOpen = false; s.confirmModal.confirmAction = nil }
	ui.DialogBase(c.Key("server-confirmation"), &s.confirmModal.confirmOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 348)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "server-confirmation", sheet: sheet, open: &s.confirmModal.confirmOpen, onDismiss: cancel, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			c.OnShortcut(0, ui.KeyEnter, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, s.confirmModal.confirmTitle).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, s.confirmModal.confirmDetail).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "server-confirm-cancel", p, locales.Catalog.Format(a.effectiveLocale(c), "serverCancel", nil)).
					Bind(&s.confirmModal.confirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel).OnShortcut(0, ui.KeyEnter, cancel)
				kit.SettingsDangerButton(c, "server-confirm-apply", p, s.confirmModal.confirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					action := s.confirmModal.confirmAction
					cancel()
					if action != nil {
						action()
					}
				})
			})
		})
	})
}

func (a *app) stopPairCountdownLocked() {
	if a.server.pairModal.pairTickStop != nil {
		close(a.server.pairModal.pairTickStop)
		a.server.pairModal.pairTickStop = nil
	}
}

func (a *app) renderActiveIngressGatewaySection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, selectedColor, _, _, popupColor := kit.SettingsSurfacesFor(t)
	_, label, route, rttMs, connected := a.activeGatewaySummary()
	a.gw.mu.RLock()
	switching := a.gw.switching
	switchErr := a.gw.switchErr
	ingressPres := a.gw.ingressPresence
	a.gw.mu.RUnlock()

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
		routeLabel := transportBadgeText(tx, route)
		if routeLabel == "" {
			routeLabel = route
		}
		if rttMs > 0 {
			detail = tx.GatewayIngressDetailFmt(routeLabel, strconv.FormatInt(rttMs, 10))
		} else {
			detail = routeLabel
		}
	case ingressPres.state == kongproto.NodePresenceRestarting || a.server.connecting:
		dotColor = p.Warning
		pulsing = true
		if ingressPres.state == kongproto.NodePresenceRestarting {
			detail = tx.RemoteStatusRestarting()
		} else {
			detail = tx.SidebarConnecting()
		}
	case switchErr != "":
		dotColor = p.Danger
		detail = tx.GatewayIngressDisconnected()
	case a.hasIngressGatewayTarget():
		detail = remoteOfflineStatusLabel(tx, time.Now(), ingressPres)
	}

	opts := a.ingressGatewayCandidates(tx)
	kit.SettingsHeading(c, p, tx.GatewayIngressTitle(), first)
	kit.SettingsCard(c, card, func() {
		renderSummary := func() {
			info := ui.Row(c.Key("active-ingress-gateway-info")).MinWidth(0).Gap(10).AlignItems(ui.Center)
			if a.isDesktopPlatform() {
				info.Grow(1)
			} else {
				info.FillWidth()
			}
			info.Children(func() {
				kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), pulsing, a.agentMotionDisabled(c)).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					title := label
					if title == "" && !connected && !switching {
						title = tx.GatewayIngressTitle()
					}
					ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			})
		}
		renderActions := func() {
			if !connected && !switching && a.hasIngressGatewayTarget() {
				if altOnline, hasAltOnline := a.findAlternativeOnlineMobileGateway(); hasAltOnline {
					kit.SettingsPrimaryButton(c, "ingress-gateway-switch-online", p, tx.MobileSwitchOnlineGatewayFmt(displayHostLabel(altOnline.Label))).
						OnClick(func() {
							a.touchHapticSelection(c)
							a.switchIngressGatewayAsync(altOnline.ID)
						})
				}
				if !a.server.connecting && ingressPres.state != kongproto.NodePresenceRestarting {
					kit.SettingsButton(c, "ingress-gateway-retry", p, tx.RemoteRetry()).
						OnClick(func() {
							a.touchHapticSelection(c)
							a.startOrUpdateMobileHostConnector(true)
						})
				}
			}
			if len(opts) > 1 {
				btnLabel := tx.GatewayIngressSwitch()
				if switching {
					btnLabel = tx.GatewayIngressSwitching()
				}
				btn := kit.SettingsButton(c, "ingress-gateway-switch", p, btnLabel).Disabled(switching)
				btn.OnClick(func() {
					a.touchHapticSelection(c)
					a.gw.mu.Lock()
					a.gw.switchMenuOpen = !a.gw.switchMenuOpen
					a.gw.mu.Unlock()
					a.invalidateAllWindows()
				})
				a.gw.mu.RLock()
				menuOpen := a.gw.switchMenuOpen
				a.gw.mu.RUnlock()
				if menuOpen {
					pop := ui.Popover(c, btn, &a.gw.switchMenuOpen, func() {
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							for _, opt := range opts {
								item := opt
								key := "ingress-opt-" + item.ID
								row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(a.touchControlSize(c, 34)).
									Padding(6, 8).Radius(7).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
									Label(item.Label).AccessSelected(item.Active)
								if item.Active {
									row.Background(selectedColor)
								} else if row.Pressed() {
									row.Background(p.Pressed)
								} else if kit.TouchHover(c, row) {
									row.Background(p.Hover)
								}
								row.Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
										lbl := ui.Text(c, item.Label).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
										if item.Active {
											lbl.FontWeight(600)
										}
										if item.Subtitle != "" {
											ui.Text(c, item.Subtitle).FontSize(10.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
										}
									})
									if item.Active {
										kit.CopiedIcon.StandardView(c, p.Accent).Shrink(0)
									}
								})
								row.OnClick(func() {
									a.touchHapticSelection(c)
									a.switchIngressGatewayAsync(item.ID)
								})
							}
						})
					})
					pop.Label(tx.GatewayIngressSwitchTitle()).Width(250).Padding(6).Radius(10).
						Background(popupColor).Border(1, t.Text.Alpha(.12)).
						Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
						AttachTo(btn, ui.AnchorBottomEnd, ui.AnchorTopEnd).AttachEdgeMargin(6)
				}
			}
		}

		if a.isDesktopPlatform() {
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
			serverErrorRow(c, "ingress-gateway-err", p, tx, switchErr, func() {
				a.gw.mu.Lock()
				a.gw.switchErr = ""
				a.gw.mu.Unlock()
				a.invalidateAllWindows()
			})
		}
	})
}

func (a *app) mobileKeepAliveCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	kit.SettingsCard(c, card, func() {
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := a.mobileKeepAliveSnapshot(); st.LastError != "" && a.prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		kit.SettingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("mobile-background-keepalive"), &a.prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(a.preferencesChanged)
		})
	})
}

func (a *app) mobileDeviceStatusSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	kit.SettingsHeading(c, p, tx.ServerThisDeviceHeading(), true)
	kit.SettingsCard(c, card, func() {
		// iCloud Auto-Mesh status
		cloudSt, cloudSyncing, _, cloudErr := a.appleCloudStatusSnapshot()
		cloudDetail := tx.ServerICloudUnsupported()
		switch cloudSt.State {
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
		if cloudErr != "" {
			cloudDetail = cloudErr
		}
		kit.SettingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
			if cloudSt.State == "available" || cloudSt.State == "temporarily_unavailable" {
				kit.SettingsButton(c, "mobile-icloud-sync", p, tx.ServerICloudSyncNow()).
					Disabled(cloudSyncing).
					OnClick(a.triggerCloudMeshSync)
			}
		})

		// Cross-Network P2P (Iroh) readiness
		kit.SettingsRule(c, p)
		p2pDetail := tx.ServerP2PDeviceReady()
		if info, active := meshconn.SharedIrohClientStatus(); active && info.RelayURL != "" {
			p2pDetail = tx.ServerP2PRelayFmt(a.formatIrohRelayDisplay(info.RelayURL))
		}
		kit.SettingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			kit.SettingsButton(c, "mobile-p2p-diagnose", p, tx.ServerP2PDiagnose()).
				OnClick(a.openP2PDiagnostics)
		})
	})
}

func (a *app) mobileNetworkAdvancedSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	kit.SettingsHeading(c, p, tx.DevicesNetworkAdvancedHeading(), true)
	kit.SettingsCard(c, card, func() {
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := a.mobileKeepAliveSnapshot(); st.LastError != "" && a.prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		kit.SettingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("mobile-background-keepalive"), &a.prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(a.preferencesChanged)
		})
		kit.SettingsRule(c, p)
		a.renderPersonalIrohRelaysSection(c, p, "mobile-iroh", false)
	})
}

func (a *app) createServerPairing() {
	gen := a.server.gen
	a.server.pairModal.pairedConfirmClient = ""
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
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
			if a.server.gen != gen || a.activeKongdClient() != client {
				return
			}
			a.stopPairCountdownLocked()
			a.server.pairModal.pairTargetServerID = localServerID
			a.server.pairModal.pairing = pair
			a.server.pairModal.qr = bitmap
			a.server.pairModal.pairedConfirmClient = ""
			a.server.pairModal.pairOpen = true
			a.startPairCountdownLocked(pair.ExpiresAt)
			a.invalidateAllWindows()
		})
		return nil
	})
}

func (a *app) startPairCountdownLocked(exp time.Time) {
	if !a.winLifecycle.runtimeReady {
		return
	}
	stopCh := make(chan struct{})
	a.server.pairModal.pairTickStop = stopCh
	go func(ch chan struct{}, exp time.Time) {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				a.runHubUIUpdate(a.invalidateAllWindows)
				if time.Now().After(exp) {
					return
				}
			}
		}
	}(stopCh, exp)
}

func (a *app) cancelServerPairing() {
	wasConfirmed := a.server.pairModal.pairedConfirmClient != ""
	targetID := a.server.pairModal.pairTargetServerID
	a.stopPairCountdownLocked()
	a.server.pairModal.pairOpen = false
	a.server.pairModal.pairTargetServerID = ""
	a.server.pairModal.qr = nil
	a.server.pairModal.pairedConfirmClient = ""
	if wasConfirmed {
		a.invalidateAllWindows()
		return
	}
	if targetID != "" && targetID != localServerID {
		if !a.hasControlBackendFor(targetID) {
			a.invalidateAllWindows()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _ = a.callServerNode(ctx, targetID, "management.pairing.cancel", nil, nil)
		}()
		a.invalidateAllWindows()
		return
	}
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error { return client.CancelPairing(ctx) })
}

func formatSixDigitPIN(pin string) string {
	p := strings.TrimSpace(pin)
	if len(p) == 6 {
		return p[:3] + " " + p[3:]
	}
	return p
}

func (a *app) serverPairingDialog(c *ui.Context, p kit.Palette) {
	s := &a.server
	if !s.pairModal.pairOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	dismiss := func() {
		a.cancelServerPairing()
	}

	ui.DialogBase(c.Key("server-pairing-modal"), &s.pairModal.pairOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 14, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "server-pairing-modal", sheet: sheet, open: &s.pairModal.pairOpen, onDismiss: dismiss, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)

			if s.pairModal.pairedConfirmClient != "" {
				ui.Column(c).FillWidth().Padding(12, 8).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(22).Background(p.Success.Alpha(.16)).Center().Children(func() {
						kit.CopiedIcon.StandardView(c, p.Success)
					})
					ui.Text(c, tx.PairModalSuccessTitle()).FontSize(16).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
					ui.Text(c, tx.PairModalSuccessBody(s.pairModal.pairedConfirmClient)).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsPrimaryButton(c, "pair-modal-done", p, tx.PairModalDone()).FillWidth().Height(34).OnClick(dismiss)
				})
				return
			}

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PairModalTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PairModalSubtitle()).FontSize(12).TextColor(p.Muted)
			})

			rem := time.Until(s.pairModal.pairing.ExpiresAt)
			valid := s.pairModal.qr != nil && rem > 0
			regenerate := func() {
				if targetID := normalizeServerID(s.pairModal.pairTargetServerID); targetID != localServerID {
					a.remoteServerCreatePairing(targetID)
					return
				}
				a.createServerPairing()
			}
			if valid {
				ui.Column(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Padding(10).Radius(12).Background(ui.Hex("#ffffff")).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Image(c, s.pairModal.qr).Size(196, 196).Radius(6)
					})
					if s.pairModal.pairing.PIN != "" {
						ui.Column(c).FillWidth().Padding(10, 14).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.PairModalPINLabel()).FontSize(11).TextColor(p.Muted)
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Text(c, formatSixDigitPIN(s.pairModal.pairing.PIN)).FontSize(26).FontWeight(700).Font(a.monoFontFamily()).TextColor(p.Text)
								services := c.Services()
								pinCopyLbl := tx.PairModalCopyPIN()
								if time.Now().Before(s.pairModal.pairCopyPINUntil) {
									pinCopyLbl = tx.ServerCopied()
								}
								kit.SettingsButton(c, "pair-modal-copy-pin", p, pinCopyLbl).Height(26).OnClick(func() {
									services.WriteClipboard(s.pairModal.pairing.PIN)
									s.pairModal.pairCopyPINUntil = time.Now().Add(2 * time.Second)
									a.invalidateAllWindows()
								})
							})
						})
					}
					if s.pairModal.pairing.Code != "" {
						services := c.Services()
						tokLabel := tx.PairModalCopyToken()
						if time.Now().Before(s.pairModal.pairCopyTokenUntil) {
							tokLabel = tx.ServerCopied()
						}
						kit.SettingsPrimaryButton(c, "pair-modal-copy-token", p, tokLabel).FillWidth().Height(32).OnClick(func() {
							services.WriteClipboard(s.pairModal.pairing.Code)
							s.pairModal.pairCopyTokenUntil = time.Now().Add(2 * time.Second)
							a.invalidateAllWindows()
						})
					}
					remSec := max(0, int(rem.Seconds()))
					countdownText := tx.PairModalCountdown(fmt.Sprintf("%d:%02d", remSec/60, remSec%60))
					ui.Text(c, countdownText).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).TextAlign(ui.Center)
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

func (a *app) restartServerAsync() {
	a.server.confirmModal.restartRequested = true
	a.stopServerAsync()
}

func (a *app) runningSessionCount() int {
	n := 0
	for _, s := range a.agent.index.Sessions {
		if sid, _ := splitServerEntityID(s.ID); sid != localServerID {
			continue
		}
		if agentSessionHasActiveWork(s) {
			n++
		}
	}
	return n
}

// localServerActiveTurns returns the number of active sessions on the local
// device that a local Kong Server stop/restart would interrupt.
func (a *app) localServerActiveTurns() int {
	return max(a.runningSessionCount(), a.server.status.ActiveTurns)
}

// syncLocalServerActiveTurnsFromIndex reconciles the cached ServerStatus
// ActiveTurns snapshot with the live local session index after post-bootstrap
// local session updates, preventing completed turns from staying latched.
func (a *app) syncLocalServerActiveTurnsFromIndex() {
	if !a.agent.indexLoaded {
		return
	}
	a.server.status.ActiveTurns = a.runningSessionCount()
}

// serverStopDetail warns how many live sessions the stop will interrupt.
func (a *app) serverStopDetail() string {
	tx := a.msg()
	if n := a.server.status.ScreenViewers; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.server.status.ControlLeases; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.localServerActiveTurns(); n > 0 {
		return tx.ServerStopDetailActive(n)
	}
	return tx.ServerStopDetail()
}

func (a *app) confirmStopServer() {
	tx := a.msg()
	a.refreshServerStatus()
	a.confirmServerAction(tx.ServerStopTitle(), a.serverStopDetail(), tx.ServerStopConfirm(), a.stopServerAsync)
}

func (a *app) confirmRestartServer() {
	tx := a.msg()
	a.refreshServerStatus()
	a.confirmServerAction(tx.ServerRestartTitle(), a.serverStopDetail(), tx.ServerRestartConfirm(), a.restartServerAsync)
}

func serverIdentityRow(c *ui.Context, p kit.Palette, title, detail string, badgeBg ui.Color, control func()) {
	t := c.Theme()
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(30, 30).Radius(8).Background(badgeBg).Border(1, t.Text.Alpha(.08)).Center().Children(func() { kit.TailnetIcon.StandardView(c, p.Muted) })
		ui.Column(c).Grow(1).Children(func() { kit.SettingsRow(c, p, title, detail, control) })
	})
}

func (a *app) runServerMain(fn func()) {
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) openServerExternalURL(rawURL string) error {
	if a.server.tsSignIn.openExternalURL != nil {
		return a.server.tsSignIn.openExternalURL(rawURL)
	}
	return mygo.Shell.OpenExternal(rawURL)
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
