package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

type remoteHostRowStatusMeta struct {
	dotColor    ui.Color
	pulsing     bool
	statusLabel string
	dotTip      string
	dotClick    func()
}

func (a *app) resolveRemoteHostRowStatus(
	tx locales.Messages,
	p kit.Palette,
	hostRec kongproto.HostRecord,
	conn serverConnState,
) remoteHostRowStatusMeta {
	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	statusLabel := remoteOfflineStatusLabel(tx, time.Now(), conn.presence)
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
	case conn.presence.state == kongproto.NodePresenceRestarting:
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.RemoteStatusRestarting()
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
	return remoteHostRowStatusMeta{
		dotColor: dotColor, pulsing: pulsing, statusLabel: statusLabel,
		dotTip: dotTip, dotClick: dotClick,
	}
}

func (a *app) renderRemoteHostsHeaderAndActions(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	hostCount int,
) {
	st := &a.subsystems.remoteHostsUI
	renderScanButton := func() {
		if a.hasVisibleDiscoveredHostsSection() {
			return
		}
		scanLabel := tx.DiscoverRefresh()
		if st.disc.discoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		kit.SettingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(kit.WorkspaceControlSize(c, 28)).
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
			kit.SettingsButton(c, "remote-ssh-import-btn", p, tx.RemoteImportConfig()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(!hasTargetBackend).
				OnClick(a.openSSHConfigImportModal)
		}
		kit.SettingsButton(c, "remote-paste-pairing-hdr", p, tx.RemotePastePairing()).
			MinHeight(kit.WorkspaceControlSize(c, 30)).
			Disabled(!canPairOrAdd).
			OnClick(func() {
				a.pairRemoteHostFromInput(services.ReadClipboard())
			})
		if !a.isDesktopPlatform() {
			kit.SettingsButton(c, "remote-scan-qr-hdr", p, tx.RemoteScanQR()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(!canPairOrAdd).
				OnClick(a.openMobileQRScanner)
		}
		kit.SettingsPrimaryButton(c, "remote-add-host-btn", p, tx.RemoteAddHost()).
			MinHeight(kit.WorkspaceControlSize(c, 30)).
			Disabled(!canPairOrAdd).
			OnClick(a.openAddRemoteHostModal)
	}
	if a.isDesktopPlatform() {
		kit.SettingsHeadingRow(c, p, tx.MyDevicesHeading(), func() {
			ui.Box(c).Grow(1)
			if hostCount == 0 {
				renderScanButton()
			} else {
				renderMyDevicesActions()
			}
		})
		return
	}
	kit.SettingsHeadingRow(c, p, tx.MyDevicesHeading(), func() {
		if hostCount == 0 {
			ui.Box(c).Grow(1)
			renderScanButton()
		}
	})
	if hostCount > 0 {
		ui.Row(c).FillWidth().Wrap().Gap(8).Margin(0, 0, 8, 0).Children(renderMyDevicesActions)
	}
}

func (a *app) renderRemoteHostsEmptyCard(c *ui.Context, p kit.Palette, tx locales.Messages) {
	supportsSSH := a.targetSupportsSSHOutbound(a.effectiveSettingsTarget())
	hasTargetBackend := a.hasControlBackendFor(a.effectiveSettingsTarget())
	canPairOrAdd := a.remoteHostStore() != nil || !a.isDesktopPlatform()
	ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tx.RemoteEmptyTitle()).FontSize(13).FontWeight(500).TextColor(p.Text)
		if a.isDesktopPlatform() {
			ui.Text(c, tx.RemoteEmptyDetail()).FontSize(12).TextColor(p.Muted)
		}
		services := c.Services()
		if !a.isDesktopPlatform() {
			btnH := a.touchControlSize(c, 40)
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				kit.SettingsPrimaryButton(c, "remote-empty-scan", p, tx.RemoteScanQR()).
					FillWidth().MinHeight(btnH).
					Disabled(!canPairOrAdd).OnClick(a.openMobileQRScanner)
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					kit.SettingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
						Grow(1).MinWidth(0).MinHeight(btnH).
						Disabled(!canPairOrAdd).OnClick(func() {
						a.pairRemoteHostFromInput(services.ReadClipboard())
					})
					kit.SettingsButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
						Grow(1).MinWidth(0).MinHeight(btnH).
						Disabled(!canPairOrAdd).OnClick(a.openAddRemoteHostModal)
				})
				if supportsSSH {
					kit.SettingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
						FillWidth().MinHeight(btnH).
						Disabled(!hasTargetBackend).OnClick(a.openSSHConfigImportModal)
				}
			})
			return
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			kit.SettingsPrimaryButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(a.remoteHostStore() == nil).OnClick(a.openAddRemoteHostModal)
			kit.SettingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(a.remoteHostStore() == nil).OnClick(func() {
				a.pairRemoteHostFromInput(services.ReadClipboard())
			})
			if supportsSSH {
				kit.SettingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
					Disabled(!hasTargetBackend).OnClick(a.openSSHConfigImportModal)
			}
		})
	})
}

func (a *app) renderRemoteHostRow(
	c *ui.Context,
	p kit.Palette,
	card ui.Color,
	trackColor ui.Color,
	hostRec kongproto.HostRecord,
) {
	t := c.Theme()
	tx := a.tx(c)
	conn, _ := a.remoteConnSnapshot(hostRec.ID)
	meta := a.resolveRemoteHostRowStatus(tx, p, hostRec, conn)

	ui.Column(c.Key("remote-host-row-"+hostRec.ID)).FillWidth().Padding(10, 0).Gap(6).Children(func() {
		var hostRow ui.Element
		if a.isDesktopPlatform() {
			hostRow = ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center)
		} else {
			hostRow = ui.Column(c).FillWidth().Gap(10).AlignItems(ui.Start)
		}
		hostRow.Children(func() {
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
					if srcLabel := hostSourceBadgeText(tx, hostRec); srcLabel != "" {
						ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
							ui.Text(c, srcLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
						})
					}
					if tk := a.hostTransportKind(hostRec, conn); tk != "" && !strings.EqualFold(tk, hostRec.Source) {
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
				if meta.statusLabel != "" {
					metaParts = append(metaParts, meta.statusLabel)
				}
				if epText != "" {
					metaParts = append(metaParts, epText)
				}
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					remoteStatusDot(c, remoteStatusDotOpts{
						key: "remote-status-dot-" + hostRec.ID, p: p, color: meta.dotColor, size: 7,
						pulsing: meta.pulsing, disableMotion: a.agentMotionDisabled(c),
						label: hostDisplay + " · " + meta.dotTip, tooltip: meta.dotTip, onClick: meta.dotClick,
					})
					metaTxt := ui.Text(c, strings.Join(metaParts, " · ")).
						FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
					if epText != "" {
						metaTxt.Tooltip(epText)
					}
				})
			})

			actions := ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0)
			if !a.isDesktopPlatform() {
				actions.FillWidth().Wrap()
			}
			actions.Children(func() {
				if conn.installing {
					kit.SettingsPrimaryButton(c, "remote-install-"+hostRec.ID, p, tx.RemoteInstallServer()).
						Disabled(conn.installing).
						OnClick(func() { a.installRemoteServerOverSSH(hostRec.ID, nil) })
				}
				if conn.connected {
					kit.SettingsButton(c, "remote-configure-"+hostRec.ID, p, tx.SettingsRemoteConfigureAction()).
						Tooltip(tx.SettingsRemoteConfigureAction()).
						OnClick(func() { a.openDeviceSettingsForHost(hostRec.ID, "devices") })
					kit.SettingsIconButton(c, "remote-open-folder-"+hostRec.ID, p, tx.RemoteOpenFolder(), kit.FolderIcon).
						Tooltip(tx.RemoteOpenFolder()).
						OnClick(func() {
							a.openRemoteFolderPicker(hostRec.ID, func(sid, chosenPath string) {
								a.addRemoteProjectAndOpen(sid, chosenPath)
							})
						})
					if (conn.status.Capabilities == nil && hostRec.Card == nil) || a.targetSupportsRemoteDesktop(hostRec.ID) {
						kit.SettingsButton(c, "remote-desktop-"+hostRec.ID, p, tx.RemoteDesktopOpen()).
							Tooltip(tx.RemoteDesktopOpen()).
							OnClick(func() { a.remoteDesktop().OpenHost(hostRec) })
					}
				}
				switch {
				case hostRec.Disabled:
					kit.SettingsButton(c, "remote-enable-"+hostRec.ID, p, tx.RemoteConnect()).
						OnClick(func() { a.toggleRemoteHostDisabled(hostRec, false) })
				case conn.connected || conn.connecting:
					kit.SettingsButton(c, "remote-disconnect-"+hostRec.ID, p, tx.RemoteDisconnect()).
						OnClick(func() { a.toggleRemoteHostDisabled(hostRec, true) })
				default:
					kit.SettingsButton(c, "remote-retry-"+hostRec.ID, p, tx.RemoteRetry()).
						OnClick(func() { a.retryRemoteHostAsync(hostRec.ID) })
				}
				if hostRec.RegistryManaged {
					kit.SettingsButton(c, "remote-methods-"+hostRec.ID, p, tx.RemoteConnectionMethods()).
						OnClick(func() { a.openCloudMethodEditor(hostRec) })
				} else {
					kit.SettingsButton(c, "remote-edit-"+hostRec.ID, p, tx.RemoteEdit()).
						OnClick(func() { a.openEditRemoteHostModal(hostRec) })
				}
				kit.SettingsDangerButton(c, "remote-remove-"+hostRec.ID, p, tx.RemoteRemove()).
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
		if conn.lastErr != "" && !hostRec.Disabled && (hostRec.AuthFailed || conn.authFailed) {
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
