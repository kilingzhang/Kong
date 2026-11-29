package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

func (a *app) submitPINPairing() {
	st := &a.subsystems.remoteHostsUI
	store := a.remoteHostStore()
	if store == nil || st.pinCloud.pinModalSaving || len(st.pinCloud.pinModalTarget.Endpoints) == 0 {
		return
	}
	digits := strings.TrimSpace(strings.ReplaceAll(st.pinCloud.pinModalInput, " ", ""))
	if len(digits) != 6 {
		return
	}
	st.pinCloud.pinModalSaving = true
	st.pinCloud.pinModalErr = ""
	a.invalidateAllWindows()
	target := st.pinCloud.pinModalTarget
	label := a.remoteClientLabel()
	source := strings.ToLower(strings.TrimSpace(target.Source))
	registryManaged := source == "lan"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PairHost(ctx, kongproto.HostsPairInput{
			Endpoint:            target.Endpoints[0],
			TLSFingerprint:      target.TLSFingerprint,
			PIN:                 digits,
			Label:               label,
			HostID:              target.HostID,
			Source:              source,
			TransportSelections: nil, // Auto mode: adopt all advertised routes (LAN + P2P + Tailscale)
			RegistryManaged:     registryManaged,
		})
		a.runHubUIUpdate(func() {
			st.pinCloud.pinModalSaving = false
			if err != nil {
				st.pinCloud.pinModalErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.pinCloud.pinModalOpen = false
			st.pinCloud.pinModalInput = ""
			st.pinCloud.pinModalErr = ""
			a.removeDiscoveredHost(target)
			a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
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

func (a *app) openCloudImportDialog(target kongproto.DiscoveredHost) {
	st := &a.subsystems.remoteHostsUI
	st.pinCloud.cloudImportTarget = target
	st.pinCloud.cloudImportChoices = cloudImportTransportChoices(target, nil)
	st.pinCloud.cloudImportSelections = make(map[string]bool)
	for _, transport := range st.pinCloud.cloudImportChoices {
		st.pinCloud.cloudImportSelections[transport] = true
	}
	st.pinCloud.cloudImportErr = ""
	st.pinCloud.cloudImportSaving = false
	st.pinCloud.cloudImportOpen = true
	a.invalidateAllWindows()
}

func (a *app) openCloudMethodEditor(rec kongproto.HostRecord) {
	target := kongproto.DiscoveredHost{
		HostID:         rec.HostID,
		Label:          rec.Label,
		Endpoints:      slices.Clone(rec.Endpoints),
		TLSFingerprint: rec.TLSFingerprint,
		IrohRelayURL:   rec.IrohRelayURL,
		Token:          rec.Token,
		RelayURL:       rec.RelayURL,
		Source:         "icloud",
		RecordID:       rec.ID,
	}
	for _, host := range a.cloudRegistrySnapshot() {
		if host.HostID != rec.HostID {
			continue
		}
		target.Endpoints = normalizeCloudEndpoints(append(target.Endpoints, host.Endpoints...))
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
	a.openCloudImportDialog(target)
	a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections = make(map[string]bool)
	selected := kongproto.NormalizeTransportSelections(rec.TransportSelections)
	a.subsystems.remoteHostsUI.pinCloud.cloudImportChoices = cloudImportTransportChoices(target, selected)
	if len(selected) == 0 {
		for _, transport := range a.subsystems.remoteHostsUI.pinCloud.cloudImportChoices {
			a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections[transport] = true
		}
	} else {
		for _, transport := range selected {
			a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections[transport] = true
		}
	}
}

func (a *app) submitCloudImport() {
	st := &a.subsystems.remoteHostsUI
	store := a.remoteHostStore()
	if store == nil || st.pinCloud.cloudImportSaving {
		return
	}
	selected := make([]string, 0, len(st.pinCloud.cloudImportSelections))
	for transport, enabled := range st.pinCloud.cloudImportSelections {
		if enabled {
			selected = append(selected, transport)
		}
	}
	slices.Sort(selected)
	if len(selected) == 0 {
		st.pinCloud.cloudImportErr = a.msg().DiscoverImportNoTransport()
		a.invalidateAllWindows()
		return
	}
	endpoints := kongproto.EndpointsForTransports(st.pinCloud.cloudImportTarget.Endpoints, selected)
	editing := strings.TrimSpace(st.pinCloud.cloudImportTarget.RecordID) != ""
	if len(endpoints) == 0 && !editing {
		st.pinCloud.cloudImportErr = a.msg().DiscoverImportNoTransport()
		a.invalidateAllWindows()
		return
	}
	rec := kongproto.HostRecord{}
	if editing {
		for _, existing := range a.remoteHostsSnapshot() {
			if existing.ID == st.pinCloud.cloudImportTarget.RecordID {
				rec = existing
				break
			}
		}
		if rec.ID == "" {
			st.pinCloud.cloudImportErr = a.msg().RemoteEmptyTitle()
			a.invalidateAllWindows()
			return
		}
	} else {
		rec = kongproto.HostRecord{
			Label:           st.pinCloud.cloudImportTarget.Label,
			HostID:          st.pinCloud.cloudImportTarget.HostID,
			TLSFingerprint:  st.pinCloud.cloudImportTarget.TLSFingerprint,
			IrohRelayURL:    st.pinCloud.cloudImportTarget.IrohRelayURL,
			Token:           st.pinCloud.cloudImportTarget.Token,
			RelayURL:        st.pinCloud.cloudImportTarget.RelayURL,
			Source:          "icloud",
			RegistryManaged: true,
		}
	}
	rec.Endpoints = kongproto.SortEndpointsByPreference(endpoints)
	rec.TransportSelections = selected
	if rec.Source == "" {
		rec.Source = "icloud"
	}
	st.pinCloud.cloudImportSaving = true
	st.pinCloud.cloudImportErr = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, rec)
		a.runHubUIUpdate(func() {
			st.pinCloud.cloudImportSaving = false
			if err != nil {
				st.pinCloud.cloudImportErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.pinCloud.cloudImportOpen = false
			if !editing {
				a.removeDiscoveredHost(st.pinCloud.cloudImportTarget)
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) cloudImportDialog(c *ui.Context, p kit.Palette) {
	st := &a.subsystems.remoteHostsUI
	if !st.pinCloud.cloudImportOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	closeDialog := func() {
		st.pinCloud.cloudImportOpen = false
		st.pinCloud.cloudImportErr = ""
		a.invalidateAllWindows()
	}
	ui.DialogBase(c.Key("cloud-import-modal"), &st.pinCloud.cloudImportOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 380)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 14, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "cloud-import-modal", sheet: sheet, open: &st.pinCloud.cloudImportOpen, onDismiss: closeDialog, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeDialog)
			if st.pinCloud.cloudImportTarget.RecordID != "" {
				ui.Text(c, tx.DiscoverEditMethodsTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DiscoverEditMethodsDetail(displayHostLabel(st.pinCloud.cloudImportTarget.Label))).FontSize(12).TextColor(p.Muted)
			} else {
				ui.Text(c, tx.DiscoverImportTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DiscoverImportDetail(displayHostLabel(st.pinCloud.cloudImportTarget.Label))).FontSize(12).TextColor(p.Muted)
			}
			for _, transport := range st.pinCloud.cloudImportChoices {
				selected := st.pinCloud.cloudImportSelections[transport]
				kit.SettingsRow(c, p, transportBadgeText(tx, transport), "", func() {
					kit.SettingsSwitchKeyed(c.Key("cloud-import-"+transport), &selected).
						Label(transportBadgeText(tx, transport)).
						OnChange(func() {
							st.pinCloud.cloudImportSelections[transport] = selected
							a.invalidateAllWindows()
						})
				})
			}
			if st.pinCloud.cloudImportErr != "" {
				serverErrorRow(c, "cloud-import-error", p, tx, st.pinCloud.cloudImportErr, func() {
					st.pinCloud.cloudImportErr = ""
					a.invalidateAllWindows()
				})
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "cloud-import-cancel", p, tx.ServerCancel()).OnClick(closeDialog)
				actionLabel := tx.DiscoverImportAction()
				if st.pinCloud.cloudImportTarget.RecordID != "" {
					actionLabel = tx.DiscoverEditMethodsAction()
				}
				kit.SettingsPrimaryButton(c, "cloud-import-submit", p, actionLabel).
					Disabled(st.pinCloud.cloudImportSaving).
					OnClick(a.submitCloudImport)
			})
		})
	})
}

func (a *app) moveHostEndpoint(rec kongproto.HostRecord, idx, delta int) {
	store := a.remoteHostStore()
	target := idx + delta
	if store == nil || rec.Source == "declarative" || idx < 0 || idx >= len(rec.Endpoints) || target < 0 || target >= len(rec.Endpoints) {
		return
	}
	updated := rec
	updated.Endpoints = slices.Clone(rec.Endpoints)
	updated.Endpoints[idx], updated.Endpoints[target] = updated.Endpoints[target], updated.Endpoints[idx]
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, updated)
		a.runHubUIUpdate(func() {
			if err != nil {
				a.subsystems.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) pinPairingDialog(c *ui.Context, p kit.Palette) {
	st := &a.subsystems.remoteHostsUI
	if !st.pinCloud.pinModalOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	closePIN := func() {
		st.pinCloud.pinModalOpen = false
		st.pinCloud.pinModalErr = ""
		st.pinCloud.pinModalInput = ""
		a.invalidateAllWindows()
	}
	ui.DialogBase(c.Key("pin-pairing-modal"), &st.pinCloud.pinModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 14, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "pin-pairing-modal", sheet: sheet, open: &st.pinCloud.pinModalOpen, onDismiss: closePIN, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePIN)
			hostLabel := displayHostLabel(st.pinCloud.pinModalTarget.Label)
			if hostLabel == "" && len(st.pinCloud.pinModalTarget.Endpoints) > 0 {
				hostLabel = st.pinCloud.pinModalTarget.Endpoints[0]
			}
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PinModalTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PinModalPrompt(hostLabel)).FontSize(12).TextColor(p.Muted)
			})
			kit.SettingsTextField(c, "pin-pairing-input", &st.pinCloud.pinModalInput, tx.PinModalTitle(), tx.PinModalPlaceholder(), 0).
				FillWidth().AutoFocus().FontSize(20).FontWeight(600).Font(a.monoFontFamily()).
				OnSubmit(a.submitPINPairing)
			if st.pinCloud.pinModalErr != "" {
				serverErrorRow(c, "pin-modal-err", p, tx, st.pinCloud.pinModalErr, func() {
					st.pinCloud.pinModalErr = ""
					a.invalidateAllWindows()
				})
			}
			cleanLen := len(strings.TrimSpace(strings.ReplaceAll(st.pinCloud.pinModalInput, " ", "")))
			pinBtnH := a.touchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "pin-modal-cancel", p, tx.ServerCancel()).Height(pinBtnH).OnClick(closePIN)
				kit.SettingsPrimaryButton(c, "pin-modal-submit", p, tx.PinModalSubmit()).
					Height(pinBtnH).
					Disabled(st.pinCloud.pinModalSaving || cleanLen != 6).
					OnClick(a.submitPINPairing)
			})
		})
	})
}

func (a *app) hasVisibleDiscoveredHostsSection() bool {
	st := &a.subsystems.remoteHostsUI
	return len(st.disc.discovered) > 0 || st.disc.discoverLoading || st.disc.discoverErr != "" || st.disc.discoverTimedOut
}

func (a *app) discoveredHostsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	if !a.hasVisibleDiscoveredHostsSection() {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &a.subsystems.remoteHostsUI

	kit.SettingsHeadingRow(c, p, tx.DiscoverHeading(), func() {
		ui.Box(c).Grow(1)
		scanLabel := tx.DiscoverRefresh()
		if st.disc.discoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		kit.SettingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(kit.WorkspaceControlSize(c, 28)).
			Disabled(st.disc.discoverLoading || a.remoteHostStore() == nil).
			OnClick(a.discoverRemoteHostsAsync)
	}, false)

	kit.SettingsCard(c, card, func() {
		if len(st.disc.discovered) == 0 {
			msg := tx.DiscoverEmpty()
			if st.disc.discoverLoading {
				msg = tx.DiscoverScanning()
			}
			ui.Row(c).FillWidth().Padding(10, 0).Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(p.Muted)
			})
		} else {
			for i, d := range st.disc.discovered {
				item := d
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				epText := ""
				if len(item.Endpoints) > 0 {
					epText = item.Endpoints[0]
				}
				badgeLabel := discoverySourceBadgeText(tx, item.Source)
				transports := cloudImportTransportChoices(item, nil)
				methodLabels := make([]string, 0, len(transports))
				for _, transport := range transports {
					methodLabels = append(methodLabels, transportBadgeText(tx, transport))
				}
				keySuffix := item.HostID
				if keySuffix == "" {
					keySuffix = fmt.Sprint(i)
				}
				ui.Row(c.Key("discovered-row-"+keySuffix)).FillWidth().Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, displayHostLabel(item.Label)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
							ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
								ui.Text(c, badgeLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
							})
						})
						if len(methodLabels) > 0 {
							ui.Text(c, strings.Join(methodLabels, " · ")).
								FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
						if epText != "" {
							ui.Text(c, epText).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
					})
					if item.RequiresPairing {
						kit.SettingsPrimaryButton(c, "discover-pair-"+keySuffix, p, tx.DiscoverPairWithPIN()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { a.openPINPairModal(item) })
					} else if item.Source == "icloud" {
						kit.SettingsPrimaryButton(c, "discover-import-"+keySuffix, p, tx.DiscoverImportAction()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { a.openCloudImportDialog(item) })
					} else {
						kit.SettingsPrimaryButton(c, "discover-connect-"+keySuffix, p, tx.DiscoverConnectDirect()).
							MinHeight(kit.WorkspaceControlSize(c, 28)).
							OnClick(func() { a.connectDiscoveredTailscaleHost(item) })
					}
				})
			}
		}
		if errMsg := func() string {
			if st.disc.discoverTimedOut {
				return tx.DiscoverTimedOut()
			}
			return st.disc.discoverErr
		}(); errMsg != "" {
			serverErrorRow(c, "discover-err-row", p, tx, errMsg, func() {
				st.disc.discoverErr = ""
				st.disc.discoverTimedOut = false
				a.invalidateAllWindows()
			})
		}
	})
}

func (a *app) remoteHostsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &a.subsystems.remoteHostsUI

	hosts := a.remoteHostsSnapshot()
	a.gw.mu.RLock()
	diags := slices.Clone(a.gw.hostsDiags)
	a.gw.mu.RUnlock()

	a.renderRemoteHostsHeaderAndActions(c, p, tx, len(hosts))
	kit.SettingsCard(c, card, func() {
		if len(hosts) == 0 {
			a.renderRemoteHostsEmptyCard(c, p, tx)
		} else {
			for i, rec := range hosts {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				a.renderRemoteHostRow(c, p, card, trackColor, rec)
			}
		}
		for idx, diag := range diags {
			serverErrorRow(c, fmt.Sprintf("remote-toml-diag-%d", idx), p, tx, diag, nil)
		}
		if st.pageErr != "" {
			serverErrorRow(c, "remote-page-err", p, tx, st.pageErr, func() {
				st.pageErr = ""
				a.invalidateAllWindows()
			})
		}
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
