package devices

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type remoteHostRowStatusMeta struct {
	dotColor    ui.Color
	pulsing     bool
	statusLabel string
	dotTip      string
	dotClick    func()
}

func (d *Controller) resolveRemoteHostRowStatus(
	tx locales.Messages,
	p kit.Palette,
	hostRec kongproto.HostRecord,
	conn RemoteConnInfo,
) remoteHostRowStatusMeta {
	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	statusLabel := remoteOfflineStatusLabel(tx, time.Now(), conn.Presence)
	switch {
	case hostRec.RegistryManaged && len(hostRec.Endpoints) == 0:
		dotColor = p.Warning
		statusLabel = tx.RemoteStatusNoRoute()
	case hostRec.Disabled:
		dotColor = p.Muted.Alpha(.55)
		statusLabel = tx.RemoteStatusDisabled()
	case conn.Installing:
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.RemoteStatusInstalling()
	case conn.Presence.State == kongproto.NodePresenceRestarting:
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.RemoteStatusRestarting()
	case conn.Connecting:
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.SidebarConnecting()
	case conn.Connected:
		dotColor = p.Success
		switch {
		case conn.PingErr != "":
			dotColor = p.Danger
			statusLabel = tx.RemotePingFailed()
		case conn.RTTMs > 0:
			statusLabel = fmt.Sprintf("%d ms", conn.RTTMs)
		default:
			statusLabel = ""
		}
	case hostRec.AuthFailed || conn.AuthFailed:
		dotColor = p.Danger
		statusLabel = kit.FirstNonEmptyString(hostRec.AuthError, conn.AuthErr, tx.RemoteStatusAuthFailed())
	case hostRec.Source == "icloud" && strings.TrimSpace(hostRec.Token) == "":
		dotColor = p.Warning
		statusLabel = tx.RemoteStatusWaitingKeychain()
	}
	if conn.Pinging {
		pulsing = true
	}

	dotTip := tx.RemotePingLatency()
	dotClick := func() { d.host.PingRemoteHost(hostRec.ID) }
	switch {
	case hostRec.RegistryManaged && len(hostRec.Endpoints) == 0:
		dotTip = tx.RemoteStatusNoRoute()
		dotClick = nil
	case hostRec.Disabled:
		dotTip = tx.RemoteConnect()
		dotClick = func() { d.host.ToggleRemoteHostDisabled(hostRec, false) }
	case conn.Installing:
		dotTip = tx.RemoteStatusInstalling()
		dotClick = nil
	case !conn.Connected:
		dotTip = tx.RemoteRetry()
		dotClick = func() { d.host.RetryRemoteHostAsync(hostRec.ID) }
	}
	return remoteHostRowStatusMeta{
		dotColor: dotColor, pulsing: pulsing, statusLabel: statusLabel,
		dotTip: dotTip, dotClick: dotClick,
	}
}

func (d *Controller) renderRemoteHostsHeaderAndActions(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	hostCount int,
) {
	st := &d.RemoteHosts
	renderScanButton := func() {
		if d.HasVisibleDiscoveredHostsSection() {
			return
		}
		scanLabel := tx.DiscoverRefresh()
		if st.Disc.DiscoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		kit.SettingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(kit.WorkspaceControlSize(c, 28)).
			Disabled(st.Disc.DiscoverLoading || d.host.RemoteHostStore() == nil).
			OnClick(d.DiscoverRemoteHostsAsync)
	}
	supportsSSH := d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget())
	hasTargetBackend := d.host.HasControlBackendFor(d.host.EffectiveSettingsTarget())
	canPairOrAdd := d.host.RemoteHostStore() != nil || !d.host.IsDesktopPlatform()
	renderMyDevicesActions := func() {
		services := c.Services()
		renderScanButton()
		if supportsSSH {
			kit.SettingsButton(c, "remote-ssh-import-btn", p, tx.RemoteImportConfig()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(!hasTargetBackend).
				OnClick(d.OpenSSHConfigImportModal)
		}
		kit.SettingsButton(c, "remote-paste-pairing-hdr", p, tx.RemotePastePairing()).
			MinHeight(kit.WorkspaceControlSize(c, 30)).
			Disabled(!canPairOrAdd).
			OnClick(func() {
				d.PairRemoteHostFromInput(services.ReadClipboard())
			})
		if !d.host.IsDesktopPlatform() {
			kit.SettingsButton(c, "remote-scan-qr-hdr", p, tx.RemoteScanQR()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(!canPairOrAdd).
				OnClick(d.host.OpenMobileQRScanner)
		}
		kit.SettingsPrimaryButton(c, "remote-add-host-btn", p, tx.RemoteAddHost()).
			MinHeight(kit.WorkspaceControlSize(c, 30)).
			Disabled(!canPairOrAdd).
			OnClick(d.OpenAddRemoteHostModal)
		if hostCount > 0 {
			kit.SettingsButton(c, "remote-connections-monitor-btn", p, tx.ConnMonitorButton()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Tooltip(tx.ConnMonitorOpenTooltip()).
				OnClick(func() { d.OpenConnectionsMonitorInSettings("") })
		}
	}
	if d.host.IsDesktopPlatform() {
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

func (d *Controller) renderRemoteHostsEmptyCard(c *ui.Context, p kit.Palette, tx locales.Messages) {
	supportsSSH := d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget())
	hasTargetBackend := d.host.HasControlBackendFor(d.host.EffectiveSettingsTarget())
	canPairOrAdd := d.host.RemoteHostStore() != nil || !d.host.IsDesktopPlatform()
	ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tx.RemoteEmptyTitle()).FontSize(13).FontWeight(500).TextColor(p.Text)
		if d.host.IsDesktopPlatform() {
			ui.Text(c, tx.RemoteEmptyDetail()).FontSize(12).TextColor(p.Muted)
		}
		services := c.Services()
		if !d.host.IsDesktopPlatform() {
			btnH := d.host.TouchControlSize(c, 40)
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				kit.SettingsPrimaryButton(c, "remote-empty-scan", p, tx.RemoteScanQR()).
					FillWidth().MinHeight(btnH).
					Disabled(!canPairOrAdd).OnClick(d.host.OpenMobileQRScanner)
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					kit.SettingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
						Grow(1).MinWidth(0).MinHeight(btnH).
						Disabled(!canPairOrAdd).OnClick(func() {
						d.PairRemoteHostFromInput(services.ReadClipboard())
					})
					kit.SettingsButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
						Grow(1).MinWidth(0).MinHeight(btnH).
						Disabled(!canPairOrAdd).OnClick(d.OpenAddRemoteHostModal)
				})
				if supportsSSH {
					kit.SettingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
						FillWidth().MinHeight(btnH).
						Disabled(!hasTargetBackend).OnClick(d.OpenSSHConfigImportModal)
				}
			})
			return
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			kit.SettingsPrimaryButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(d.host.RemoteHostStore() == nil).OnClick(d.OpenAddRemoteHostModal)
			kit.SettingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(d.host.RemoteHostStore() == nil).OnClick(func() {
				d.PairRemoteHostFromInput(services.ReadClipboard())
			})
			if supportsSSH {
				kit.SettingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
					Disabled(!hasTargetBackend).OnClick(d.OpenSSHConfigImportModal)
			}
		})
	})
}

func (d *Controller) renderRemoteHostRow(
	c *ui.Context,
	p kit.Palette,
	card ui.Color,
	trackColor ui.Color,
	hostRec kongproto.HostRecord,
) {
	t := c.Theme()
	tx := d.host.Tx(c)
	conn, _ := d.host.RemoteConnSnapshot(hostRec.ID)
	meta := d.resolveRemoteHostRowStatus(tx, p, hostRec, conn)

	ui.Column(c.Key("remote-host-row-"+hostRec.ID)).FillWidth().Padding(10, 0).Gap(6).Children(func() {
		var hostRow ui.Element
		if d.host.IsDesktopPlatform() {
			hostRow = ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center)
		} else {
			hostRow = ui.Column(c).FillWidth().Gap(10).AlignItems(ui.Start)
		}
		hostRow.Children(func() {
			summary := ui.Column(c).MinWidth(0).Gap(2)
			if d.host.IsDesktopPlatform() {
				summary.Grow(1)
			} else {
				summary.FillWidth()
			}
			summary.Children(func() {
				hostDisplay := kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(hostRec), tx.DevicesPairedUnnamed())
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, hostDisplay).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
					if d.host.IsCurrentSettingsDevice(hostRec) {
						ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
							ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
						})
					}
					if srcLabel := hostSourceBadgeText(tx, hostRec); srcLabel != "" {
						ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
							ui.Text(c, srcLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
						})
					}
					tk := d.host.HostTransportKind(hostRec, conn)
					subnetRouted := d.host.HostTailnetSubnetRouted(hostRec, conn)
					if tk != "" && (!strings.EqualFold(tk, hostRec.Source) || subnetRouted) {
						tkBadge, isRelay := kit.TransportPathBadgeWithSubnet(
							tx, tk, conn.IrohPathKind, conn.TailscaleRelay, conn.TailscaleDirectAddr,
							conn.Connected, subnetRouted,
						)
						bg, bd, fg := trackColor, t.Text.Alpha(.09), p.Muted
						if conn.Connected {
							if isRelay {
								bg, bd, fg = p.WarningContainer, p.Warning.Alpha(.24), p.WarningOnContainer
							} else {
								bg, bd, fg = p.SuccessContainer, p.Success.Alpha(.24), p.SuccessOnContainer
							}
						}
						btn := ui.ButtonBase(c.Key("remote-host-conn-"+hostRec.ID)).
							Height(18).Padding(0, 6).Radius(5).
							Background(bg).Border(1, bd).Center().
							Label(tkBadge + " · " + tx.ConnMonitorButton()).
							Tooltip(tx.ConnMonitorOpenTooltip()).
							OnClick(func() { d.OpenConnectionsMonitorInSettings(hostRec.ID) })
						if btn.Hovered() {
							btn.Background(t.Text.Alpha(.12))
						}
						btn.Children(func() {
							ui.Text(c, tkBadge).FontSize(10.5).FontWeight(550).TextColor(fg).SingleLine()
						})
					}
				})

				epText := conn.ActiveEndpoint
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
						pulsing: meta.pulsing, disableMotion: d.host.MotionDisabled(c),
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
			if !d.host.IsDesktopPlatform() {
				actions.FillWidth().Wrap()
			}
			actions.Children(func() {
				if conn.Installing {
					kit.SettingsPrimaryButton(c, "remote-install-"+hostRec.ID, p, tx.RemoteInstallServer()).
						Disabled(conn.Installing).
						OnClick(func() { d.host.InstallRemoteServerOverSSH(hostRec.ID, nil) })
				}
				if conn.Connected {
					kit.SettingsButton(c, "remote-configure-"+hostRec.ID, p, tx.SettingsRemoteConfigureAction()).
						Tooltip(tx.SettingsRemoteConfigureAction()).
						OnClick(func() { d.host.OpenDeviceSettingsForHost(hostRec.ID, "devices") })
					kit.SettingsIconButton(c, "remote-open-folder-"+hostRec.ID, p, tx.RemoteOpenFolder(), kit.FolderIcon).
						Tooltip(tx.RemoteOpenFolder()).
						OnClick(func() {
							d.OpenRemoteFolderPicker(hostRec.ID, func(sid, chosenPath string) {
								d.host.AddRemoteProjectAndOpen(sid, chosenPath)
							})
						})
					if (!conn.StatusFlags.HasCapabilities && hostRec.Card == nil) || d.host.TargetSupportsRemoteDesktop(hostRec.ID) {
						kit.SettingsButton(c, "remote-desktop-"+hostRec.ID, p, tx.RemoteDesktopOpen()).
							Tooltip(tx.RemoteDesktopOpen()).
							OnClick(func() { d.host.OpenRemoteDesktopForHost(hostRec) })
					}
				}
				switch {
				case hostRec.Disabled:
					kit.SettingsButton(c, "remote-enable-"+hostRec.ID, p, tx.RemoteConnect()).
						OnClick(func() { d.host.ToggleRemoteHostDisabled(hostRec, false) })
				case conn.Connected || conn.Connecting:
					kit.SettingsButton(c, "remote-disconnect-"+hostRec.ID, p, tx.RemoteDisconnect()).
						OnClick(func() { d.host.ToggleRemoteHostDisabled(hostRec, true) })
				default:
					kit.SettingsButton(c, "remote-retry-"+hostRec.ID, p, tx.RemoteRetry()).
						OnClick(func() { d.host.RetryRemoteHostAsync(hostRec.ID) })
				}
				if hostRec.RegistryManaged {
					kit.SettingsButton(c, "remote-methods-"+hostRec.ID, p, tx.RemoteConnectionMethods()).
						OnClick(func() { d.OpenCloudMethodEditor(hostRec) })
				} else {
					kit.SettingsButton(c, "remote-edit-"+hostRec.ID, p, tx.RemoteEdit()).
						OnClick(func() { d.OpenEditRemoteHostModal(hostRec) })
				}
				kit.SettingsDangerButton(c, "remote-remove-"+hostRec.ID, p, tx.RemoteRemove()).
					OnClick(func() {
						d.ConfirmModal.ConfirmTitle = tx.RemoteRemoveConfirmTitle(kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(hostRec), tx.DevicesPairedUnnamed()))
						d.ConfirmModal.ConfirmDetail = tx.RemoteRemoveConfirmDetail()
						d.ConfirmModal.ConfirmLabel = tx.RemoteRemove()
						d.ConfirmModal.ConfirmAction = func() { d.host.RemoveRemoteHostAsync(hostRec) }
						d.ConfirmModal.ConfirmOpen = true
						d.host.InvalidateAllWindows()
					})
			})
		})

		if len(hostRec.Endpoints) > 0 || len(conn.ChannelStatuses) > 0 {
			d.renderRemoteHostRoutes(c, p, card, hostRec, conn)
		}
		if conn.LastErr != "" && !hostRec.Disabled && (hostRec.AuthFailed || conn.AuthFailed) {
			kit.ServerErrorRow(c, "remote-host-err-"+hostRec.ID, p, tx, conn.LastErr, func() {
				d.host.ClearRemoteNodeErr(hostRec.ID)
				d.host.InvalidateAllWindows()
			})
		}
	})
}
