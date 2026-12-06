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
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SubmitPINPairing exchanges the entered 6-digit PIN for pairing credentials.
func (d *Controller) SubmitPINPairing() {
	st := &d.RemoteHosts
	store := d.host.RemoteHostStore()
	desktop := d.host.IsDesktopPlatform()
	mobileStore := d.host.BootstrapStore()
	if st.PinCloud.PinModalSaving || len(st.PinCloud.PinModalTarget.Endpoints) == 0 ||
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
			rec, err = kongrpc.ExchangePairingPIN(ctx, target.Endpoints[0], target.TLSFingerprint, digits, clientLabel(ctx), proof)
			if err == nil {
				gwID, err = saveMobilePairedGateway(mobileStore, rec)
			}
		} else if err == nil {
			out, err = store.PairHost(ctx, kongproto.HostsPairInput{
				Endpoint:        target.Endpoints[0],
				TLSFingerprint:  target.TLSFingerprint,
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

func cloudImportTransportChoices(target kongproto.DiscoveredHost, selected []string) []string {
	transports := make([]string, 0, len(target.Endpoints)+len(selected))
	for _, endpoint := range target.Endpoints {
		transport := kongproto.TransportForEndpoint(endpoint)
		if !slices.Contains(transports, transport) {
			transports = append(transports, transport)
		}
	}
	for _, transport := range kongproto.NormalizeTransportSelections(selected) {
		if !slices.Contains(transports, transport) {
			transports = append(transports, transport)
		}
	}
	return transports
}

// OpenCloudImportDialog opens transport method selection for importing a discovered cloud host.
func (d *Controller) OpenCloudImportDialog(target kongproto.DiscoveredHost) {
	st := &d.RemoteHosts
	st.PinCloud.CloudImportTarget = target
	st.PinCloud.CloudImportChoices = cloudImportTransportChoices(target, nil)
	st.PinCloud.CloudImportSelections = make(map[string]bool)
	for _, transport := range st.PinCloud.CloudImportChoices {
		st.PinCloud.CloudImportSelections[transport] = true
	}
	st.PinCloud.CloudImportErr = ""
	st.PinCloud.CloudImportSaving = false
	st.PinCloud.CloudImportOpen = true
	d.host.InvalidateAllWindows()
}

// OpenCloudMethodEditor opens transport method selection for an existing cloud-managed host.
func (d *Controller) OpenCloudMethodEditor(rec kongproto.HostRecord) {
	target := kongproto.DiscoveredHost{
		HostID:         rec.HostID,
		Endpoints:      slices.Clone(rec.Endpoints),
		TLSFingerprint: rec.TLSFingerprint,
		IrohRelayURL:   rec.IrohRelayURL,
		Token:          rec.Token,
		RelayURL:       rec.RelayURL,
		Source:         "icloud",
		RecordID:       rec.ID,
	}
	labelValues := hostRecordDisplayValues(rec)
	for _, host := range d.host.CloudRegistrySnapshot() {
		if host.HostID != rec.HostID {
			continue
		}
		labelValues = append(labelValues, host.Label, host.Card.Label, host.Card.Capabilities.Hostname)
		target.Endpoints = d.host.NormalizeCloudEndpoints(append(target.Endpoints, host.Endpoints...))
		if target.TLSFingerprint == "" {
			target.TLSFingerprint = host.TLSFingerprint
		}
		if host.IrohRelayURL != "" {
			target.IrohRelayURL = host.IrohRelayURL
		}
		if target.Token == "" {
			target.Token = host.Token
		}
		if target.RelayURL == "" {
			target.RelayURL = host.RelayURL
		}
		break
	}
	unnamed := d.host.Msg().DevicesPairedUnnamed()
	ingressTitle := d.host.Msg().GatewayIngressTitle()
	for _, sid := range []string{rec.ID, rec.HostID} {
		if srvLbl := strings.TrimSpace(d.host.ServerLabel(sid)); srvLbl != "" &&
			!strings.EqualFold(srvLbl, unnamed) && !strings.EqualFold(srvLbl, ingressTitle) {
			labelValues = append(labelValues, srvLbl)
		}
	}
	target.Label = kit.FirstDisplayHostLabelOr(unnamed, labelValues...)
	d.OpenCloudImportDialog(target)
	d.RemoteHosts.PinCloud.CloudImportSelections = make(map[string]bool)
	selected := kongproto.NormalizeTransportSelections(rec.TransportSelections)
	d.RemoteHosts.PinCloud.CloudImportChoices = cloudImportTransportChoices(target, selected)
	if len(selected) == 0 {
		for _, transport := range d.RemoteHosts.PinCloud.CloudImportChoices {
			d.RemoteHosts.PinCloud.CloudImportSelections[transport] = true
		}
	} else {
		for _, transport := range selected {
			d.RemoteHosts.PinCloud.CloudImportSelections[transport] = true
		}
	}
}

func hostRecordDisplayValues(rec kongproto.HostRecord) []string {
	values := []string{rec.Label}
	if rec.Card != nil {
		values = append(values, rec.Card.Label, rec.Card.Capabilities.Hostname)
	}
	return values
}

// SubmitCloudImport persists selected transports for an imported or existing iCloud host.
func (d *Controller) SubmitCloudImport() {
	st := &d.RemoteHosts
	store := d.host.RemoteHostStore()
	if store == nil || st.PinCloud.CloudImportSaving {
		return
	}
	selected := make([]string, 0, len(st.PinCloud.CloudImportSelections))
	for transport, enabled := range st.PinCloud.CloudImportSelections {
		if enabled {
			selected = append(selected, transport)
		}
	}
	slices.Sort(selected)
	if len(selected) == 0 {
		st.PinCloud.CloudImportErr = d.host.Msg().DiscoverImportNoTransport()
		d.host.InvalidateAllWindows()
		return
	}
	endpoints := kongproto.EndpointsForTransports(st.PinCloud.CloudImportTarget.Endpoints, selected)
	editing := strings.TrimSpace(st.PinCloud.CloudImportTarget.RecordID) != ""
	if len(endpoints) == 0 && !editing {
		st.PinCloud.CloudImportErr = d.host.Msg().DiscoverImportNoTransport()
		d.host.InvalidateAllWindows()
		return
	}
	rec := kongproto.HostRecord{}
	if editing {
		for _, existing := range d.host.RemoteHostsSnapshot() {
			if existing.ID == st.PinCloud.CloudImportTarget.RecordID {
				rec = existing
				break
			}
		}
		if rec.ID == "" {
			st.PinCloud.CloudImportErr = d.host.Msg().RemoteEmptyTitle()
			d.host.InvalidateAllWindows()
			return
		}
	} else {
		rec = kongproto.HostRecord{
			Label:           kit.DisplayHostLabel(st.PinCloud.CloudImportTarget.Label),
			HostID:          st.PinCloud.CloudImportTarget.HostID,
			TLSFingerprint:  st.PinCloud.CloudImportTarget.TLSFingerprint,
			IrohRelayURL:    st.PinCloud.CloudImportTarget.IrohRelayURL,
			Token:           st.PinCloud.CloudImportTarget.Token,
			RelayURL:        st.PinCloud.CloudImportTarget.RelayURL,
			Source:          "icloud",
			RegistryManaged: true,
		}
	}
	rec.Endpoints = kongproto.SortEndpointsByPreference(endpoints)
	rec.TransportSelections = selected
	if rec.Source == "" {
		rec.Source = "icloud"
	}
	st.PinCloud.CloudImportSaving = true
	st.PinCloud.CloudImportErr = ""
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, rec)
		d.host.RunHubUIUpdate(func() {
			st.PinCloud.CloudImportSaving = false
			if err != nil {
				st.PinCloud.CloudImportErr = err.Error()
				d.host.InvalidateAllWindows()
				return
			}
			st.PinCloud.CloudImportOpen = false
			if !editing {
				d.removeDiscoveredHost(st.PinCloud.CloudImportTarget)
			}
			d.host.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

// RenderCloudImportDialog renders the iCloud transport selection dialog when open.
func (d *Controller) RenderCloudImportDialog(c *ui.Context, p kit.Palette) {
	st := &d.RemoteHosts
	if !st.PinCloud.CloudImportOpen {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	closeDialog := func() {
		st.PinCloud.CloudImportOpen = false
		st.PinCloud.CloudImportErr = ""
		d.host.InvalidateAllWindows()
	}
	ui.DialogBase(c.Key("cloud-import-modal"), &st.PinCloud.CloudImportOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 380)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "cloud-import-modal", Sheet: sheet, Open: &st.PinCloud.CloudImportOpen, OnDismiss: closeDialog, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeDialog)
			if st.PinCloud.CloudImportTarget.RecordID != "" {
				ui.Text(c, tx.DiscoverEditMethodsTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DiscoverEditMethodsDetail(kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), st.PinCloud.CloudImportTarget.Label))).FontSize(12).TextColor(p.Muted)
			} else {
				ui.Text(c, tx.DiscoverImportTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DiscoverImportDetail(kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), st.PinCloud.CloudImportTarget.Label))).FontSize(12).TextColor(p.Muted)
			}
			for _, transport := range st.PinCloud.CloudImportChoices {
				selected := st.PinCloud.CloudImportSelections[transport]
				kit.SettingsRow(c, p, kit.TransportBadgeText(tx, transport), "", func() {
					kit.SettingsSwitchKeyed(c.Key("cloud-import-"+transport), &selected).
						Label(kit.TransportBadgeText(tx, transport)).
						OnChange(func() {
							st.PinCloud.CloudImportSelections[transport] = selected
							d.host.InvalidateAllWindows()
						})
				})
			}
			if st.PinCloud.CloudImportErr != "" {
				kit.ServerErrorRow(c, "cloud-import-error", p, tx, st.PinCloud.CloudImportErr, func() {
					st.PinCloud.CloudImportErr = ""
					d.host.InvalidateAllWindows()
				})
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "cloud-import-cancel", p, tx.ServerCancel()).OnClick(closeDialog)
				actionLabel := tx.DiscoverImportAction()
				if st.PinCloud.CloudImportTarget.RecordID != "" {
					actionLabel = tx.DiscoverEditMethodsAction()
				}
				kit.SettingsPrimaryButton(c, "cloud-import-submit", p, actionLabel).
					Disabled(st.PinCloud.CloudImportSaving).
					OnClick(d.SubmitCloudImport)
			})
		})
	})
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
				epText := ""
				if len(cur.Endpoints) > 0 {
					epText = cur.Endpoints[0]
				}
				badgeLabel := discoverySourceBadgeText(tx, cur.Source)
				transports := cloudImportTransportChoices(cur, nil)
				methodLabels := make([]string, 0, len(transports))
				for _, transport := range transports {
					methodLabels = append(methodLabels, kit.TransportBadgeText(tx, transport))
				}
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
						if len(methodLabels) > 0 {
							ui.Text(c, strings.Join(methodLabels, " · ")).
								FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
						if epText != "" {
							ui.Text(c, epText).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
					})
					if cur.RequiresPairing {
						kit.SettingsPrimaryButton(c, "discover-pair-"+keySuffix, p, tx.DiscoverPairWithPIN()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { d.OpenPINPairModal(cur) })
					} else if cur.Source == "icloud" {
						kit.SettingsPrimaryButton(c, "discover-import-"+keySuffix, p, tx.DiscoverImportAction()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { d.OpenCloudImportDialog(cur) })
					} else {
						kit.SettingsPrimaryButton(c, "discover-connect-"+keySuffix, p, tx.DiscoverConnectDirect()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { d.ConnectDiscoveredTailscaleHost(cur) })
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

	epText := ""
	if len(gw.Endpoints) > 0 {
		epText = gw.Endpoints[0]
		if len(gw.Endpoints) > 1 {
			epText = fmt.Sprintf("%s (+%d)", epText, len(gw.Endpoints)-1)
		}
	}
	metaParts := make([]string, 0, 2)
	if statusLabel != "" {
		metaParts = append(metaParts, statusLabel)
	}
	if epText != "" {
		metaParts = append(metaParts, epText)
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
				metaTxt := ui.Text(c, strings.Join(metaParts, " · ")).
					FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
				if epText != "" {
					metaTxt.Tooltip(epText)
				}
				rec := bootstrapGatewayHostRecord(gw)
				conn, _ := d.host.RemoteConnSnapshot(gw.ID)
				d.renderRemoteRoutePolicyButton(c, p, tx, rec, conn, 20, "bootstrap-route-policy")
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
						d.host.StartOrUpdateMobileHostConnector(true)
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
								d.host.StartOrUpdateMobileHostConnector(false)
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

func remoteChannelSkipReasonText(tx locales.Messages, reason string) string {
	switch strings.TrimSpace(reason) {
	case meshconn.SkipDisabledOnPeer:
		return tx.RemoteChannelSkipDisabledOnPeer()
	case meshconn.SkipNoLocalLAN:
		return tx.RemoteChannelSkipNoLocalLAN()
	case meshconn.SkipLANPathCooldown:
		return tx.RemoteChannelSkipLANPathCooldown()
	case meshconn.SkipLocalTailscaleOff:
		return tx.RemoteChannelSkipLocalTailscaleOff()
	case meshconn.SkipMissingRelaySecret:
		return tx.RemoteChannelSkipMissingRelaySecret()
	case meshconn.SkipClientUnsupported:
		return tx.RemoteChannelSkipClientUnsupported()
	case meshconn.SkipNoNetwork:
		return tx.RemoteChannelSkipNoNetwork()
	case meshconn.SkipFixedOtherChannel:
		return tx.RemoteChannelSkipFixedOther()
	default:
		return strings.TrimSpace(reason)
	}
}

func normalizeRouteChannelKey(transport string) string {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "lan", "direct":
		return meshconn.ChannelLAN
	case "tailscale", "tsnet":
		return meshconn.ChannelTailscale
	case "p2p", "iroh":
		return meshconn.ChannelP2P
	case "relay":
		return meshconn.ChannelRelay
	case "ssh":
		return meshconn.ChannelSSH
	default:
		return strings.ToLower(strings.TrimSpace(transport))
	}
}
