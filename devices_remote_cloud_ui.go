package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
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
		out, err := store.PairHost(ctx, kongd.HostsPairInput{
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
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func cloudImportTransportChoices(target kongd.DiscoveredHost, selected []string) []string {
	transports := make([]string, 0, len(target.Endpoints)+len(selected))
	for _, endpoint := range target.Endpoints {
		transport := kongd.TransportForEndpoint(endpoint)
		if !slices.Contains(transports, transport) {
			transports = append(transports, transport)
		}
	}
	for _, transport := range kongd.NormalizeTransportSelections(selected) {
		if !slices.Contains(transports, transport) {
			transports = append(transports, transport)
		}
	}
	return transports
}

func (a *app) openCloudImportDialog(target kongd.DiscoveredHost) {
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

func (a *app) openCloudMethodEditor(rec kongd.HostRecord) {
	target := kongd.DiscoveredHost{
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
	selected := kongd.NormalizeTransportSelections(rec.TransportSelections)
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
	endpoints := kongd.EndpointsForTransports(st.pinCloud.cloudImportTarget.Endpoints, selected)
	editing := strings.TrimSpace(st.pinCloud.cloudImportTarget.RecordID) != ""
	if len(endpoints) == 0 && !editing {
		st.pinCloud.cloudImportErr = a.msg().DiscoverImportNoTransport()
		a.invalidateAllWindows()
		return
	}
	rec := kongd.HostRecord{}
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
		rec = kongd.HostRecord{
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
	rec.Endpoints = kongd.SortEndpointsByPreference(endpoints)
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
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) cloudImportDialog(c *ui.Context, p uiPalette) {
	st := &a.subsystems.remoteHostsUI
	if !st.pinCloud.cloudImportOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "cloud-import-modal", sheet, &st.pinCloud.cloudImportOpen, closeDialog, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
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
				settingsRow(c, p, transportBadgeText(tx, transport), "", func() {
					settingsSwitchKeyed(c.Key("cloud-import-"+transport), &selected).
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
				settingsButton(c, "cloud-import-cancel", p, tx.ServerCancel()).OnClick(closeDialog)
				actionLabel := tx.DiscoverImportAction()
				if st.pinCloud.cloudImportTarget.RecordID != "" {
					actionLabel = tx.DiscoverEditMethodsAction()
				}
				settingsPrimaryButton(c, "cloud-import-submit", p, actionLabel).
					Disabled(st.pinCloud.cloudImportSaving).
					OnClick(a.submitCloudImport)
			})
		})
	})
}

func (a *app) moveHostEndpoint(rec kongd.HostRecord, idx, delta int) {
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
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) pinPairingDialog(c *ui.Context, p uiPalette) {
	st := &a.subsystems.remoteHostsUI
	if !st.pinCloud.pinModalOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "pin-pairing-modal", sheet, &st.pinCloud.pinModalOpen, closePIN, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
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
			settingsTextField(c, "pin-pairing-input", &st.pinCloud.pinModalInput, tx.PinModalTitle(), tx.PinModalPlaceholder(), 0).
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
				settingsButton(c, "pin-modal-cancel", p, tx.ServerCancel()).Height(pinBtnH).OnClick(closePIN)
				settingsPrimaryButton(c, "pin-modal-submit", p, tx.PinModalSubmit()).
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

func (a *app) discoveredHostsSection(c *ui.Context, p uiPalette, card ui.Color) {
	if !a.hasVisibleDiscoveredHostsSection() {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := &a.subsystems.remoteHostsUI

	settingsHeadingRow(c, p, tx.DiscoverHeading(), func() {
		ui.Box(c).Grow(1)
		scanLabel := tx.DiscoverRefresh()
		if st.disc.discoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		settingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(workspaceControlSize(c, 28)).
			Disabled(st.disc.discoverLoading || a.remoteHostStore() == nil).
			OnClick(a.discoverRemoteHostsAsync)
	}, false)

	settingsCard(c, card, func() {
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
					settingsRule(c, p)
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
						settingsPrimaryButton(c, "discover-pair-"+keySuffix, p, tx.DiscoverPairWithPIN()).
							MinHeight(workspaceControlSize(c, 28)).
							OnClick(func() { a.openPINPairModal(item) })
					} else if item.Source == "icloud" {
						settingsPrimaryButton(c, "discover-import-"+keySuffix, p, tx.DiscoverImportAction()).
							MinHeight(workspaceControlSize(c, 28)).
							OnClick(func() { a.openCloudImportDialog(item) })
					} else {
						settingsPrimaryButton(c, "discover-connect-"+keySuffix, p, tx.DiscoverConnectDirect()).
							MinHeight(workspaceControlSize(c, 28)).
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

func (a *app) remoteHostsSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := &a.subsystems.remoteHostsUI

	hosts := a.remoteHostsSnapshot()
	a.gw.mu.RLock()
	diags := slices.Clone(a.gw.hostsDiags)
	a.gw.mu.RUnlock()

	renderScanButton := func() {
		if a.hasVisibleDiscoveredHostsSection() {
			return
		}
		scanLabel := tx.DiscoverRefresh()
		if st.disc.discoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		settingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(workspaceControlSize(c, 28)).
			Disabled(st.disc.discoverLoading || a.remoteHostStore() == nil).
			OnClick(a.discoverRemoteHostsAsync)
	}
	supportsSSH := a.targetSupportsSSHOutbound(a.effectiveSettingsTarget())
	hasTargetBackend := a.hasControlBackendFor(a.effectiveSettingsTarget())
	canPairOrAdd := a.remoteHostStore() != nil || !a.isDesktopPlatform()
	renderMyDevicesActions := func() {
		services := c.Services()
		renderScanButton()
		if supportsSSH {
			settingsButton(c, "remote-ssh-import-btn", p, tx.RemoteImportConfig()).
				MinHeight(workspaceControlSize(c, 30)).
				Disabled(!hasTargetBackend).
				OnClick(a.openSSHConfigImportModal)
		}
		settingsButton(c, "remote-paste-pairing-hdr", p, tx.RemotePastePairing()).
			MinHeight(workspaceControlSize(c, 30)).
			Disabled(!canPairOrAdd).
			OnClick(func() {
				a.pairRemoteHostFromInput(services.ReadClipboard())
			})
		if !a.isDesktopPlatform() {
			settingsButton(c, "remote-scan-qr-hdr", p, tx.RemoteScanQR()).
				MinHeight(workspaceControlSize(c, 30)).
				Disabled(!canPairOrAdd).
				OnClick(a.openMobileQRScanner)
		}
		settingsPrimaryButton(c, "remote-add-host-btn", p, tx.RemoteAddHost()).
			MinHeight(workspaceControlSize(c, 30)).
			Disabled(!canPairOrAdd).
			OnClick(a.openAddRemoteHostModal)
	}
	if a.isDesktopPlatform() {
		settingsHeadingRow(c, p, tx.MyDevicesHeading(), func() {
			ui.Box(c).Grow(1)
			if len(hosts) == 0 {
				renderScanButton()
			} else {
				renderMyDevicesActions()
			}
		})
	} else {
		settingsHeadingRow(c, p, tx.MyDevicesHeading(), func() {
			if len(hosts) == 0 {
				ui.Box(c).Grow(1)
				renderScanButton()
			}
		})
		if len(hosts) > 0 {
			ui.Row(c).FillWidth().Wrap().Gap(8).Margin(0, 0, 8, 0).Children(renderMyDevicesActions)
		}
	}

	settingsCard(c, card, func() {
		if len(hosts) == 0 {
			ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx.RemoteEmptyTitle()).FontSize(13).FontWeight(500).TextColor(p.Text)
				if a.isDesktopPlatform() {
					ui.Text(c, tx.RemoteEmptyDetail()).FontSize(12).TextColor(p.Muted)
				}
				services := c.Services()
				if !a.isDesktopPlatform() {
					btnH := a.touchControlSize(c, 40)
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						settingsPrimaryButton(c, "remote-empty-scan", p, tx.RemoteScanQR()).
							FillWidth().MinHeight(btnH).
							Disabled(!canPairOrAdd).OnClick(a.openMobileQRScanner)
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							settingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
								Grow(1).MinWidth(0).MinHeight(btnH).
								Disabled(!canPairOrAdd).OnClick(func() {
								a.pairRemoteHostFromInput(services.ReadClipboard())
							})
							settingsButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
								Grow(1).MinWidth(0).MinHeight(btnH).
								Disabled(!canPairOrAdd).OnClick(a.openAddRemoteHostModal)
						})
						if supportsSSH {
							settingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
								FillWidth().MinHeight(btnH).
								Disabled(!hasTargetBackend).OnClick(a.openSSHConfigImportModal)
						}
					})
				} else {
					ui.Row(c).Wrap().Gap(8).Children(func() {
						settingsPrimaryButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
							MinHeight(workspaceControlSize(c, 30)).
							Disabled(a.remoteHostStore() == nil).OnClick(a.openAddRemoteHostModal)
						settingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
							MinHeight(workspaceControlSize(c, 30)).
							Disabled(a.remoteHostStore() == nil).OnClick(func() {
							a.pairRemoteHostFromInput(services.ReadClipboard())
						})
						if supportsSSH {
							settingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
								Disabled(!hasTargetBackend).OnClick(a.openSSHConfigImportModal)
						}
					})
				}
			})
		} else {
			for i, rec := range hosts {
				hostRec := rec
				if i > 0 {
					settingsRule(c, p)
				}
				conn, _ := a.remoteConnSnapshot(hostRec.ID)
				ui.Column(c.Key("remote-host-row-"+hostRec.ID)).FillWidth().Padding(10, 0).Gap(6).Children(func() {
					var hostRow ui.Element
					if a.isDesktopPlatform() {
						hostRow = ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center)
					} else {
						hostRow = ui.Column(c).FillWidth().Gap(10).AlignItems(ui.Start)
					}
					hostRow.Children(func() {
						dotColor := p.Danger
						pulsing := false
						statusLabel := tx.RemoteStatusOffline()
						switch {
						case hostRec.RegistryManaged && len(hostRec.Endpoints) == 0:
							dotColor = p.Warning
							statusLabel = tx.RemoteStatusNoRoute()
						case hostRec.Disabled:
							dotColor = p.Muted.Alpha(.55)
							statusLabel = tx.RemoteStatusDisabled()
						case conn.installing:
							dotColor = p.Warning
							pulsing = true
							statusLabel = tx.RemoteStatusInstalling()
						case conn.connecting:
							dotColor = p.Warning
							pulsing = true
							statusLabel = tx.SidebarConnecting()
						case conn.connected:
							dotColor = p.Success
							switch {
							case conn.pingErr != "":
								dotColor = p.Danger
								statusLabel = tx.RemotePingFailed()
							case conn.rttMs > 0:
								statusLabel = fmt.Sprintf("%d ms", conn.rttMs)
							default:
								statusLabel = ""
							}
						case hostRec.AuthFailed || conn.authFailed:
							dotColor = p.Danger
							statusLabel = firstNonEmptyString(hostRec.AuthError, conn.authErr, tx.RemoteStatusAuthFailed())
						case hostRec.Source == "icloud" && strings.TrimSpace(hostRec.Token) == "":
							dotColor = p.Warning
							statusLabel = tx.RemoteStatusWaitingKeychain()
						case conn.lastErr != "":
							dotColor = p.Danger
						}
						if conn.pinging {
							pulsing = true
						}

						dotTip := tx.RemotePingLatency()
						dotClick := func() { a.pingRemoteHost(hostRec.ID) }
						switch {
						case hostRec.RegistryManaged && len(hostRec.Endpoints) == 0:
							dotTip = tx.RemoteStatusNoRoute()
							dotClick = nil
						case hostRec.Disabled:
							dotTip = tx.RemoteConnect()
							dotClick = func() { a.toggleRemoteHostDisabled(hostRec, false) }
						case conn.installing:
							dotTip = tx.RemoteStatusInstalling()
							dotClick = nil
						case !conn.connected:
							dotTip = tx.RemoteRetry()
							dotClick = func() { a.retryRemoteHostAsync(hostRec.ID) }
						}
						summary := ui.Column(c).MinWidth(0).Gap(2)
						if a.isDesktopPlatform() {
							summary.Grow(1)
						} else {
							summary.FillWidth()
						}
						summary.Children(func() {
							hostDisplay := displayHostLabel(hostRec.Label)
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, hostDisplay).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
								if a.isCurrentSettingsDevice(hostRec) {
									ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
										ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
									})
								}
								srcLabel := hostSourceBadgeText(tx, hostRec)
								if srcLabel != "" {
									ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
										ui.Text(c, srcLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
									})
								}
								tk := a.hostTransportKind(hostRec, conn)
								if tk != "" && !strings.EqualFold(tk, hostRec.Source) {
									tkBadge := transportBadgeText(tx, tk)
									if tk == "p2p" && conn.connected && conn.irohPathKind == "relay" {
										tkBadge = tx.RemoteTransportP2PRelay()
									}
									if tk == "p2p" {
										btn := ui.ButtonBase(c.Key("remote-p2p-diag-"+hostRec.ID)).
											Height(18).Padding(0, 6).Radius(5).
											Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().
											Label(tkBadge + " · " + tx.ServerP2PDiagnose()).
											Tooltip(tx.ServerP2PDiagTitle()).
											OnClick(a.openP2PDiagnostics)
										if btn.Hovered() {
											btn.Background(t.Text.Alpha(.10))
										}
										btn.Children(func() {
											ui.Text(c, tkBadge).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
										})
									} else {
										ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
											ui.Text(c, tkBadge).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
										})
									}
								}
							})

							epText := conn.activeEndpoint
							if epText == "" && len(hostRec.Endpoints) > 0 {
								epText = hostRec.Endpoints[0]
								if len(hostRec.Endpoints) > 1 {
									epText = fmt.Sprintf("%s (+%d)", epText, len(hostRec.Endpoints)-1)
								}
							}
							metaParts := make([]string, 0, 2)
							if statusLabel != "" {
								metaParts = append(metaParts, statusLabel)
							}
							if epText != "" {
								metaParts = append(metaParts, epText)
							}
							ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
								remoteStatusDot(c, "remote-status-dot-"+hostRec.ID, p, dotColor, 7,
									pulsing, a.agentMotionDisabled(c), displayHostLabel(hostRec.Label)+" · "+dotTip, dotTip, dotClick)
								metaTxt := ui.Text(c, strings.Join(metaParts, " · ")).
									FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
								if epText != "" {
									metaTxt.Tooltip(epText)
								}
							})
						})

						// Action controls
						actions := ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0)
						if !a.isDesktopPlatform() {
							actions.FillWidth().Wrap()
						}
						actions.Children(func() {
							if conn.installing {
								settingsPrimaryButton(c, "remote-install-"+hostRec.ID, p, tx.RemoteInstallServer()).
									Disabled(conn.installing).
									OnClick(func() { a.installRemoteServerOverSSH(hostRec.ID, nil) })
							}
							if conn.connected {
								settingsButton(c, "remote-configure-"+hostRec.ID, p, tx.SettingsRemoteConfigureAction()).
									Tooltip(tx.SettingsRemoteConfigureAction()).
									OnClick(func() {
										a.openDeviceSettingsForHost(hostRec.ID, "devices")
									})
								settingsIconButton(c, "remote-open-folder-"+hostRec.ID, p, tx.RemoteOpenFolder(), folderIcon).
									Tooltip(tx.RemoteOpenFolder()).
									OnClick(func() {
										a.openRemoteFolderPicker(hostRec.ID, func(sid, chosenPath string) {
											a.addRemoteProjectAndOpen(sid, chosenPath)
										})
									})
								if (conn.status.Capabilities == nil && hostRec.Card == nil) || a.targetSupportsRemoteDesktop(hostRec.ID) {
									settingsButton(c, "remote-desktop-"+hostRec.ID, p, tx.RemoteDesktopOpen()).
										Tooltip(tx.RemoteDesktopOpen()).
										OnClick(func() {
											a.openRemoteDesktopHost(hostRec)
										})
								}
							}
							if hostRec.Disabled {
								settingsButton(c, "remote-enable-"+hostRec.ID, p, tx.RemoteConnect()).
									OnClick(func() { a.toggleRemoteHostDisabled(hostRec, false) })
							} else if conn.connected || conn.connecting {
								settingsButton(c, "remote-disconnect-"+hostRec.ID, p, tx.RemoteDisconnect()).
									OnClick(func() { a.toggleRemoteHostDisabled(hostRec, true) })
							} else {
								settingsButton(c, "remote-retry-"+hostRec.ID, p, tx.RemoteRetry()).
									OnClick(func() { a.retryRemoteHostAsync(hostRec.ID) })
							}
							if hostRec.RegistryManaged {
								settingsButton(c, "remote-methods-"+hostRec.ID, p, tx.RemoteConnectionMethods()).
									OnClick(func() { a.openCloudMethodEditor(hostRec) })
							} else {
								settingsButton(c, "remote-edit-"+hostRec.ID, p, tx.RemoteEdit()).
									OnClick(func() { a.openEditRemoteHostModal(hostRec) })
							}
							settingsDangerButton(c, "remote-remove-"+hostRec.ID, p, tx.RemoteRemove()).
								OnClick(func() {
									a.server.confirmModal.confirmTitle = tx.RemoteRemoveConfirmTitle(displayHostLabel(hostRec.Label))
									a.server.confirmModal.confirmDetail = tx.RemoteRemoveConfirmDetail()
									a.server.confirmModal.confirmLabel = tx.RemoteRemove()
									a.server.confirmModal.confirmAction = func() { a.removeRemoteHostAsync(hostRec) }
									a.server.confirmModal.confirmOpen = true
									a.invalidateAllWindows()
								})
						})
					})

					if len(hostRec.Endpoints) > 0 || len(conn.channelStatuses) > 0 {
						a.renderRemoteHostRoutes(c, p, card, hostRec, conn)
					}

					if conn.lastErr != "" && !hostRec.Disabled {
						serverErrorRow(c, "remote-host-err-"+hostRec.ID, p, tx, conn.lastErr, func() {
							a.gw.mu.Lock()
							if cur := a.gw.nodes[hostRec.ID]; cur != nil {
								cur.lastErr = ""
							}
							a.gw.mu.Unlock()
							a.invalidateAllWindows()
						})
					}
				})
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
	case kongd.SkipDisabledOnPeer:
		return tx.RemoteChannelSkipDisabledOnPeer()
	case kongd.SkipNoLocalLAN:
		return tx.RemoteChannelSkipNoLocalLAN()
	case kongd.SkipLANPathCooldown:
		return tx.RemoteChannelSkipLANPathCooldown()
	case kongd.SkipLocalTailscaleOff:
		return tx.RemoteChannelSkipLocalTailscaleOff()
	case kongd.SkipMissingRelaySecret:
		return tx.RemoteChannelSkipMissingRelaySecret()
	case kongd.SkipClientUnsupported:
		return tx.RemoteChannelSkipClientUnsupported()
	case kongd.SkipNoNetwork:
		return tx.RemoteChannelSkipNoNetwork()
	default:
		return strings.TrimSpace(reason)
	}
}

func normalizeRouteChannelKey(transport string) string {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "lan", "direct":
		return kongd.ChannelLAN
	case "tailscale", "tsnet":
		return kongd.ChannelTailscale
	case "p2p", "iroh":
		return kongd.ChannelP2P
	case "relay":
		return kongd.ChannelRelay
	case "ssh":
		return kongd.ChannelSSH
	default:
		return strings.ToLower(strings.TrimSpace(transport))
	}
}
