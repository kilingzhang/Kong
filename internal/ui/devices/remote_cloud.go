package devices

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SubmitPINPairing exchanges the entered 6-digit PIN for pairing credentials.
func (d *Controller) SubmitPINPairing() {
	st := &d.RemoteHosts
	store := d.host.RemoteHostStore()
	desktop := d.host.IsDesktopPlatform()
	mobileStore := d.host.BootstrapStore()
	if st.PinCloud.PinModalSaving || st.PinCloud.PinModalTarget.LinkCard().DeviceKey() == "" ||
		(desktop && store == nil) || (!desktop && mobileStore == nil) {
		return
	}
	digits := strings.TrimSpace(strings.ReplaceAll(st.PinCloud.PinModalInput, " ", ""))
	if len(digits) != 6 {
		return
	}
	st.PinCloud.PinModalSaving = true
	st.PinCloud.PinModalErr = ""
	d.host.InvalidateAllWindows()
	target := st.PinCloud.PinModalTarget
	card := target.LinkCard()
	source := strings.ToLower(strings.TrimSpace(target.Source))
	registryManaged := source == "lan"
	clientLabel := d.host.RemoteClientLabelLookup()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		proof, err := gateway.PairingDeviceProof(kongproto.PairingProofExchange, digits)
		var out kongproto.HostsPutOutput
		var gwID string
		if err == nil && !desktop {
			var rec kongproto.HostRecord
			rec, err = kongrpc.ExchangePairingPIN(ctx, card, digits, clientLabel(ctx), proof)
			if err == nil {
				gwID, err = saveMobilePairedGateway(mobileStore, rec)
			}
		} else if err == nil {
			out, err = store.PairHost(ctx, kongproto.HostsPairInput{
				Card:            &card,
				PIN:             digits,
				Label:           clientLabel(ctx),
				Device:          proof,
				HostID:          target.HostID,
				Source:          source,
				RegistryManaged: registryManaged,
			})
		}
		d.host.RunHubUIUpdate(func() {
			st.PinCloud.PinModalSaving = false
			if err != nil {
				st.PinCloud.PinModalErr = err.Error()
				d.host.InvalidateAllWindows()
				return
			}
			st.PinCloud.PinModalOpen = false
			st.PinCloud.PinModalInput = ""
			st.PinCloud.PinModalErr = ""
			d.removeDiscoveredHost(target)
			if desktop {
				d.host.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
			} else {
				d.host.SwitchIngressGatewayAsync(gwID)
			}
		})
	}()
}

// SaveDiscoveredHost adds a discovered device to My Devices. It is reached by
// its device key; an iCloud device's credential comes from the registry.
func (d *Controller) SaveDiscoveredHost(item kongproto.DiscoveredHost) {
	store := d.host.RemoteHostStore()
	card := item.LinkCard()
	key := card.DeviceKey()
	if store == nil || key == "" {
		return
	}
	source := strings.ToLower(strings.TrimSpace(item.Source))
	token := item.Token
	if source == "icloud" && token == "" {
		for _, host := range d.host.CloudRegistrySnapshot() {
			if host.HostID != "" && strings.EqualFold(host.HostID, item.HostID) {
				token = host.Token
				break
			}
		}
	}
	rec := kongproto.HostRecord{
		HostID:          item.HostID,
		Label:           kit.FirstDisplayHostLabel(item.Label, card.Label, card.Capabilities.Hostname),
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
		IrohRelayURLs:   slices.Clone(card.Channels.P2P.RelayURLs),
		IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
		Card:            &card,
		Token:           token,
		Source:          source,
		RegistryManaged: true,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, rec)
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.SetDiscoverError(err)
				d.host.InvalidateAllWindows()
				return
			}
			d.removeDiscoveredHost(item)
			d.host.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

// RenderPINPairingDialog renders the 6-digit PIN entry modal for LAN peer pairing.
func (d *Controller) RenderPINPairingDialog(c *ui.Context, p kit.Palette) {
	st := &d.RemoteHosts
	if !st.PinCloud.PinModalOpen {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	closePIN := func() {
		st.PinCloud.PinModalOpen = false
		st.PinCloud.PinModalErr = ""
		st.PinCloud.PinModalInput = ""
		d.host.InvalidateAllWindows()
	}
	ui.DialogBase(c.Key("pin-pairing-modal"), &st.PinCloud.PinModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "pin-pairing-modal", Sheet: sheet, Open: &st.PinCloud.PinModalOpen, OnDismiss: closePIN, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePIN)
			hostLabel := kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), st.PinCloud.PinModalTarget.Label)
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PinModalTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PinModalPrompt(hostLabel)).FontSize(12).TextColor(p.Muted)
			})
			kit.SettingsTextField(c, "pin-pairing-input", &st.PinCloud.PinModalInput, tx.PinModalTitle(), tx.PinModalPlaceholder(), 0).
				FillWidth().AutoFocus().FontSize(20).FontWeight(600).Font(d.host.MonoFontFamily()).
				OnSubmit(d.SubmitPINPairing)
			if st.PinCloud.PinModalErr != "" {
				kit.ServerErrorRow(c, "pin-modal-err", p, tx, st.PinCloud.PinModalErr, func() {
					st.PinCloud.PinModalErr = ""
					d.host.InvalidateAllWindows()
				})
			}
			cleanLen := len(strings.TrimSpace(strings.ReplaceAll(st.PinCloud.PinModalInput, " ", "")))
			pinBtnH := d.host.TouchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "pin-modal-cancel", p, tx.ServerCancel()).Height(pinBtnH).OnClick(closePIN)
				kit.SettingsPrimaryButton(c, "pin-modal-submit", p, tx.PinModalSubmit()).
					Height(pinBtnH).
					Disabled(st.PinCloud.PinModalSaving || cleanLen != 6).
					OnClick(d.SubmitPINPairing)
			})
		})
	})
}

// HasVisibleDiscoveredHostsSection reports whether discovery results or errors should be shown.
func (d *Controller) HasVisibleDiscoveredHostsSection() bool {
	st := &d.RemoteHosts
	return len(st.Disc.Discovered) > 0 || st.Disc.DiscoverLoading || st.Disc.DiscoverErr != "" || st.Disc.DiscoverTimedOut
}

func (d *Controller) discoveredHostsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	if !d.HasVisibleDiscoveredHostsSection() {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &d.RemoteHosts

	kit.SettingsHeadingRow(c, p, tx.DiscoverHeading(), func() {
		ui.Box(c).Grow(1)
		scanLabel := tx.DiscoverRefresh()
		if st.Disc.DiscoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		kit.SettingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(kit.WorkspaceControlSize(c, 28)).
			Disabled(st.Disc.DiscoverLoading || d.host.RemoteHostStore() == nil).
			OnClick(d.DiscoverRemoteHostsAsync)
	}, false)

	kit.SettingsCard(c, card, func() {
		if len(st.Disc.Discovered) == 0 {
			msg := tx.DiscoverEmpty()
			if st.Disc.DiscoverLoading {
				msg = tx.DiscoverScanning()
			}
			ui.Row(c).FillWidth().Padding(10, 0).Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(p.Muted)
			})
		} else {
			for i, item := range st.Disc.Discovered {
				cur := item
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				badgeLabel := discoverySourceBadgeText(tx, cur.Source)
				keySuffix := cur.HostID
				if keySuffix == "" {
					keySuffix = fmt.Sprint(i)
				}
				ui.Row(c.Key("discovered-row-"+keySuffix)).FillWidth().Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), cur.Label)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
							ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
								ui.Text(c, badgeLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
							})
						})
					})
					if cur.RequiresPairing {
						kit.SettingsPrimaryButton(c, "discover-pair-"+keySuffix, p, tx.DiscoverPairWithPIN()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { d.OpenPINPairModal(cur) })
					} else if cur.Source == "icloud" {
						kit.SettingsPrimaryButton(c, "discover-import-"+keySuffix, p, tx.DiscoverImportAction()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							Disabled(cur.LinkCard().DeviceKey() == "").
							OnClick(func() { d.SaveDiscoveredHost(cur) })
					} else {
						kit.SettingsPrimaryButton(c, "discover-connect-"+keySuffix, p, tx.DiscoverConnectDirect()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							Disabled(cur.LinkCard().DeviceKey() == "").
							OnClick(func() { d.SaveDiscoveredHost(cur) })
					}
				})
			}
		}
		if errMsg := func() string {
			if st.Disc.DiscoverTimedOut {
				return tx.DiscoverTimedOut()
			}
			return st.Disc.DiscoverErr
		}(); errMsg != "" {
			kit.ServerErrorRow(c, "discover-err-row", p, tx, errMsg, func() {
				st.Disc.DiscoverErr = ""
				st.Disc.DiscoverTimedOut = false
				d.host.InvalidateAllWindows()
			})
		}
	})
}

// RenderRemoteHostsSettings renders the My Devices list and diagnostics card.
func (d *Controller) RenderRemoteHostsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &d.RemoteHosts

	hosts := d.host.RemoteHostsSnapshot()
	diags := d.host.RemoteHostDiags()

	var bootGateways []gateway.BootstrapGateway
	var bootStore *gateway.BootstrapGatewayStore
	if !d.host.IsDesktopPlatform() && len(hosts) == 0 && d.host.RemoteHostStore() == nil {
		bootStore = d.host.BootstrapStore()
		if bootStore != nil {
			bootGateways = bootStore.List()
		}
	}
	hostCount := len(hosts)
	if len(bootGateways) > 0 {
		hostCount = len(bootGateways)
	}

	d.renderRemoteHostsHeaderAndActions(c, p, tx, hostCount)
	kit.SettingsCard(c, card, func() {
		switch {
		case len(bootGateways) > 0:
			d.renderMobileBootstrapGatewaysCard(c, p, trackColor, tx, bootStore, bootGateways)
		case len(hosts) == 0:
			d.renderRemoteHostsEmptyCard(c, p, tx)
		default:
			for i, rec := range hosts {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				d.renderRemoteHostRow(c, p, card, trackColor, rec)
			}
		}
		for idx, diag := range diags {
			kit.ServerErrorRow(c, fmt.Sprintf("remote-toml-diag-%d", idx), p, tx, diag, nil)
		}
		if st.PageErr != "" {
			kit.ServerErrorRow(c, "remote-page-err", p, tx, st.PageErr, func() {
				st.PageErr = ""
				d.host.InvalidateAllWindows()
			})
		}
	})
}

func (d *Controller) renderMobileBootstrapGatewaysCard(
	c *ui.Context,
	p kit.Palette,
	trackColor ui.Color,
	tx locales.Messages,
	store *gateway.BootstrapGatewayStore,
	gateways []gateway.BootstrapGateway,
) {
	activeID, _, _, _, _ := d.host.ActiveGatewaySummary()
	selectedID := strings.TrimSpace(store.SelectedGatewayID())
	for i, gw := range gateways {
		if i > 0 {
			kit.SettingsRule(c, p)
		}
		d.renderMobileBootstrapGatewayRow(c, mobileBootstrapGatewayRowOpts{
			p:          p,
			trackColor: trackColor,
			tx:         tx,
			store:      store,
			gw:         gw,
			activeID:   activeID,
			selectedID: selectedID,
		})
	}
}

type mobileBootstrapGatewayRowOpts struct {
	p          kit.Palette
	trackColor ui.Color
	tx         locales.Messages
	store      *gateway.BootstrapGatewayStore
	gw         gateway.BootstrapGateway
	activeID   string
	selectedID string
}

func mobileBootstrapGatewayDisplayName(gw gateway.BootstrapGateway, tx locales.Messages) string {
	var cardLabel, cardHostname string
	if gw.Card != nil {
		cardLabel = gw.Card.Label
		cardHostname = gw.Card.Capabilities.Hostname
	}
	return kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), gw.Label, cardLabel, cardHostname)
}

func (d *Controller) renderMobileBootstrapGatewayRow(c *ui.Context, o mobileBootstrapGatewayRowOpts) {
	p, trackColor, tx, store, gw := o.p, o.trackColor, o.tx, o.store, o.gw
	t := c.Theme()
	hostDisplay := mobileBootstrapGatewayDisplayName(gw, tx)
	isSelected := false
	for _, want := range []string{strings.TrimSpace(o.activeID), o.selectedID} {
		if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
			isSelected = true
			break
		}
	}

	now := time.Now()
	localSnap := d.host.LocalServerSnapshot()
	_, switching, _ := d.host.IngressSwitchState()
	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	var statusLabel string
	switch {
	case isSelected && localSnap.Ops.Connecting:
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.SidebarConnecting()
	case gw.AuthFailed:
		dotColor = p.Danger
		statusLabel = kit.FirstNonEmptyString(gw.AuthError, tx.RemoteStatusAuthFailed())
	case isSelected:
		statusLabel = remoteOfflineStatusLabel(tx, now, d.host.IngressPresence())
	case gw.Card != nil:
		effState, lastSeenMs, reason := gw.Card.EffectivePresence(now)
		if effState == kongproto.NodePresenceOnline {
			dotColor = p.Success
			statusLabel = tx.SettingsTargetOnlineBadge()
		} else {
			if effState == kongproto.NodePresenceRestarting {
				dotColor = p.Warning
				pulsing = true
			}
			statusLabel = remoteOfflineStatusLabel(tx, now, PresenceView{State: effState, Reason: reason, LastSeenMs: lastSeenMs})
		}
	default:
		statusLabel = kit.RemotePresenceShortStatusLabel(tx, kongproto.NodePresenceUnknown)
	}

	metaParts := make([]string, 0, 2)
	if statusLabel != "" {
		metaParts = append(metaParts, statusLabel)
	}
	if isSelected {
		if conn, ok := d.host.RemoteConnSnapshot(gw.ID); ok && conn.Connected {
			if path := kit.TransportBadgeText(tx, conn.LinkPath); path != "" {
				metaParts = append(metaParts, path)
			}
		}
	}

	ui.Column(c.Key("bootstrap-host-row-"+gw.ID)).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hostDisplay).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
				if isSelected {
					ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
						ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
					})
				}
				if srcLabel := hostSourceBadgeText(tx, kongproto.HostRecord{Source: gw.Source}); srcLabel != "" {
					ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
						ui.Text(c, srcLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
					})
				}
			})
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				remoteStatusDot(c, remoteStatusDotOpts{
					key: "bootstrap-status-dot-" + gw.ID, p: p, color: dotColor, size: 7,
					pulsing: pulsing, disableMotion: d.host.MotionDisabled(c),
				})
				ui.Text(c, strings.Join(metaParts, " · ")).
					FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
			})
		})
		ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if !isSelected {
				kit.SettingsButton(c, "bootstrap-switch-"+gw.ID, p, tx.GatewayIngressSwitch()).
					Disabled(switching).
					OnClick(func() {
						d.host.TouchHapticSelection(c)
						d.host.SwitchIngressGatewayAsync(gw.ID)
					})
			} else if !localSnap.Ops.Connecting && !switching {
				kit.SettingsButton(c, "bootstrap-retry-"+gw.ID, p, tx.RemoteRetry()).
					OnClick(func() {
						d.host.TouchHapticSelection(c)
						d.host.StartMobileIngress(true)
					})
			}
			if !strings.EqualFold(gw.Source, "icloud") {
				kit.SettingsDangerButton(c, "bootstrap-remove-"+gw.ID, p, tx.RemoteRemove()).
					OnClick(func() {
						d.ConfirmModal.ConfirmTitle = tx.RemoteRemoveConfirmTitle(hostDisplay)
						d.ConfirmModal.ConfirmDetail = tx.RemoteRemoveConfirmDetail()
						d.ConfirmModal.ConfirmLabel = tx.RemoteRemove()
						d.ConfirmModal.ConfirmAction = func() {
							_ = store.Remove(gw.ID)
							if isSelected {
								d.host.StartMobileIngress(false)
							}
							d.host.InvalidateAllWindows()
						}
						d.ConfirmModal.ConfirmOpen = true
						d.host.InvalidateAllWindows()
					})
			}
		})
	})
}
