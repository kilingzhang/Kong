package devices

import (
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
	case conn.Presence.State == kongproto.NodePresenceRestarting || conn.LinkState == "restarting":
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.RemoteStatusRestarting()
	case conn.LinkState == "update_required":
		dotColor = p.Warning
		statusLabel = tx.RemoteStatusNeedsUpdate()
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
		default:
			statusLabel = kit.LinkQualityText(tx, conn.RTTMs, conn.LinkLossPermille)
			if road := kit.TransportBadgeText(tx, conn.LinkPath); road != "" {
				statusLabel = road + " · " + statusLabel
			}
		}
	case conn.Refused:
		dotColor = p.Danger
		statusLabel = tx.DevicesStatusNotYours()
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
	if !d.host.IsDesktopPlatform() {
		d.renderMobileRemoteHostsHeaderAndActions(c, p, tx, hostCount)
		return
	}
	supportsSSH := d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget())
	hasTargetBackend := d.host.HasControlBackendFor(d.host.EffectiveSettingsTarget())
	kit.SettingsHeadingRow(c, p, tx.DevicesYourDevicesHeading(), func() {
		ui.Box(c).Grow(1)
		if hostCount == 0 {
			return
		}
		if supportsSSH {
			kit.SettingsButton(c, "remote-ssh-import-btn", p, tx.RemoteImportConfig()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				Disabled(!hasTargetBackend).
				OnClick(d.OpenSSHConfigImportModal)
		}
		kit.SettingsButton(c, "devices-join-hdr", p, tx.DevicesJoinWithCode()).
			MinHeight(kit.WorkspaceControlSize(c, 30)).
			OnClick(func() { d.OpenJoin(kongproto.DiscoveredHost{}) })
		kit.SettingsButton(c, "remote-connections-monitor-btn", p, tx.ConnMonitorButton()).
			MinHeight(kit.WorkspaceControlSize(c, 30)).
			Tooltip(tx.ConnMonitorOpenTooltip()).
			OnClick(func() { d.OpenConnectionsMonitorInSettings("") })
	})
}

func (d *Controller) renderMobileRemoteHostsHeaderAndActions(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	hostCount int,
) {
	st := &d.RemoteHosts
	supportsSSH := d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget())
	hasTargetBackend := d.host.HasControlBackendFor(d.host.EffectiveSettingsTarget())
	addMenuOpen := ui.Local(c.Root(), "remote-mobile-add-menu-open", func() bool { return false })
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(c.Theme())
	services := c.Services()
	kit.SettingsHeadingRow(c, p, tx.DevicesYourDevicesHeading(), func() {
		ui.Box(c).Grow(1)
		if hostCount == 0 {
			return
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			connBtn := ui.ButtonBase(c.Key("remote-connections-monitor-btn")).Size(34, 34).Radius(9).Center().Shrink(0).
				Label(tx.ConnMonitorButton()).Tooltip(tx.ConnMonitorOpenTooltip())
			connFg := p.Muted
			if connBtn.Pressed() {
				connBtn.Background(p.Pressed)
				connFg = p.Text
			} else if kit.TouchHover(c, connBtn) {
				connBtn.Background(p.Hover)
				connFg = p.Text
			}
			kit.ApplyTouchPressScale(c, connBtn, 0.92, d.host.MotionDisabled(c))
			connBtn.Children(func() { kit.NetworkLinksIcon.StandardView(c, connFg) })
			connBtn.OnClick(func() {
				d.host.TouchHapticSelection(c)
				d.OpenConnectionsMonitorInSettings("")
			})

			addBtn := ui.ButtonBase(c.Key("remote-add-host-btn")).MinHeight(32).Padding(0, 8).Radius(8).
				Gap(4).Center().Shrink(0).Label(tx.DevicesAddDevice())
			if addBtn.Pressed() {
				addBtn.Background(p.Accent.Alpha(0.14))
			} else if kit.TouchHover(c, addBtn) {
				addBtn.Background(p.Accent.Alpha(0.08))
			}
			kit.ApplyTouchPressScale(c, addBtn, 0.94, d.host.MotionDisabled(c))
			addBtn.Children(func() {
				kit.AddIcon.DrawView(c, 13.5, p.Accent, 0, true)
				ui.Text(c, tx.DevicesAddDevice()).FontSize(13).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			addBtn.OnClick(func() {
				d.host.TouchHapticSelection(c)
				*addMenuOpen = !*addMenuOpen
			})

			kit.PhonePopoverOrSheet(c, addBtn, kit.PhonePopoverSheetOpts{
				Key:              "remote-mobile-add-sheet",
				Open:             addMenuOpen,
				Title:            tx.DevicesAddDevice(),
				SheetBg:          popupColor,
				BorderCol:        p.Border,
				DragHeaderHeight: 52,
			}, func(panel ui.Element, sheet bool) {
				if !sheet {
					panel.Width(240).Padding(8).Radius(10).Background(popupColor).Border(1, c.Theme().Text.Alpha(0.12))
				}
				ui.Column(c).FillWidth().Padding(2, 4, 8, 4).Gap(2).Children(func() {
					ui.Text(c, tx.DevicesAddDevice()).FontSize(15).FontWeight(600).TextColor(p.Text).Padding(2, 8, 8, 8).SingleLine()
					renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
						key: "remote-sheet-scan-qr", p: p, icon: kit.RDCameraIcon, label: tx.RemoteScanQR(),
						onClick: func() {
							*addMenuOpen = false
							d.host.OpenMobileQRScanner()
						},
					})
					renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
						key: "remote-sheet-enter-code", p: p, icon: kit.WSEditIcon, label: tx.DevicesJoinEnterCode(),
						onClick: func() {
							*addMenuOpen = false
							d.OpenJoin(kongproto.DiscoveredHost{})
						},
					})
					renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
						key: "remote-sheet-paste-link", p: p, icon: kit.RDClipboardIcon, label: tx.DevicesJoinPasteLink(),
						onClick: func() {
							*addMenuOpen = false
							d.JoinWithLink(services.ReadClipboard())
						},
					})
					if supportsSSH {
						renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
							key: "remote-sheet-add-manual", p: p, icon: kit.AddIcon, label: tx.DevicesAddDeviceSSH(),
							disabled: d.host.RemoteHostStore() == nil,
							onClick: func() {
								*addMenuOpen = false
								d.OpenAddRemoteHostModal()
							},
						})
						renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
							key: "remote-sheet-import-ssh", p: p, icon: kit.FolderIcon, label: tx.RemoteImportConfig(),
							disabled: !hasTargetBackend,
							onClick: func() {
								*addMenuOpen = false
								d.OpenSSHConfigImportModal()
							},
						})
					}
					if !d.HasVisibleDiscoveredHostsSection() {
						scanLabel := tx.DiscoverRefresh()
						if st.Disc.DiscoverLoading {
							scanLabel = tx.DiscoverScanning()
						}
						renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
							key: "remote-sheet-discover", p: p, icon: kit.NetworkLinksIcon, label: scanLabel,
							disabled: st.Disc.DiscoverLoading || d.host.RemoteHostStore() == nil,
							onClick: func() {
								*addMenuOpen = false
								d.DiscoverRemoteHostsAsync()
							},
						})
					}
				})
			})
		})
	})
}

type mobileCompactActionOpts struct {
	key      string
	p        kit.Palette
	label    string
	accent   bool
	danger   bool
	softFill bool
	disabled bool
	onClick  func()
}

func renderMobileCompactGhostAction(c *ui.Context, o mobileCompactActionOpts) ui.Element {
	fg := o.p.Text
	bg := ui.Color{}
	pressBg := o.p.Pressed
	hoverBg := o.p.Hover
	switch {
	case o.danger:
		fg = o.p.Danger
		if o.softFill {
			bg = o.p.Danger.Alpha(0.10)
		}
		pressBg = o.p.Danger.Alpha(0.18)
		hoverBg = o.p.Danger.Alpha(0.12)
	case o.accent:
		fg = o.p.Accent
		if o.softFill {
			bg = o.p.Accent.Alpha(0.12)
		}
		pressBg = o.p.Accent.Alpha(0.20)
		hoverBg = o.p.Accent.Alpha(0.12)
	default:
		fg = o.p.Muted
		if o.softFill {
			bg = o.p.Text.Alpha(0.06)
			fg = o.p.Text
		}
	}
	padX := float32(8)
	radius := float32(8)
	if o.softFill {
		padX = 11
		radius = 16
	}
	btn := ui.ButtonBase(c.Key(o.key)).Height(32).Padding(0, padX).Radius(radius).Center().Shrink(0).
		Label(o.label).Disabled(o.disabled)
	if btn.Pressed() {
		btn.Background(pressBg)
	} else if kit.TouchHover(c, btn) {
		btn.Background(hoverBg)
	} else if bg.A > 0 {
		btn.Background(bg)
	}
	if o.disabled {
		btn.Opacity(0.5)
	}
	kit.ApplyTouchPressScale(c, btn, 0.94, c.Preferences().ReduceMotion)
	btn.Children(func() {
		ui.Text(c, o.label).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	if o.onClick != nil {
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			o.onClick()
		})
	}
	return btn
}

type mobileSheetActionRowOpts struct {
	key      string
	p        kit.Palette
	icon     kit.IconRef
	label    string
	danger   bool
	disabled bool
	onClick  func()
}

func renderMobileSheetActionRow(c *ui.Context, o mobileSheetActionRowOpts) {
	fg := o.p.Text
	iconFg := o.p.Muted
	if o.danger {
		fg = o.p.Danger
		iconFg = o.p.Danger
	}
	btn := ui.ButtonBase(c.Key(o.key)).FillWidth().MinHeight(44).Padding(0, 10).Radius(10).Gap(12).
		AlignItems(ui.Center).Justify(ui.Start).Label(o.label).Disabled(o.disabled)
	if btn.Pressed() {
		if o.danger {
			btn.Background(o.p.Danger.Alpha(0.12))
		} else {
			btn.Background(o.p.Pressed)
		}
	} else if kit.TouchHover(c, btn) {
		btn.Background(o.p.Hover)
	}
	if o.disabled {
		btn.Opacity(0.45)
	}
	btn.Children(func() {
		o.icon.DrawView(c, 16, iconFg, 0, true)
		ui.Text(c, o.label).FontSize(15).FontWeight(500).TextColor(fg).SingleLine().Grow(1).MinWidth(0)
	})
	if o.onClick != nil {
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			o.onClick()
		})
	}
}

// renderRemoteHostsEmptyCard is Your devices before there are others: how
// devices come in, and the two ways to add one with a code.
func (d *Controller) renderRemoteHostsEmptyCard(c *ui.Context, p kit.Palette, tx locales.Messages) {
	ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tx.DevicesEmptyTitle()).FontSize(13).FontWeight(500).TextColor(p.Text)
		ui.Text(c, tx.DevicesEmptyDetail()).FontSize(12).TextColor(p.Muted)
		services := c.Services()
		joinNoTarget := func() { d.OpenJoin(kongproto.DiscoveredHost{}) }
		if !d.host.IsDesktopPlatform() {
			btnH := d.host.TouchControlSize(c, 40)
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				kit.SettingsPrimaryButton(c, "remote-empty-scan", p, tx.RemoteScanQR()).
					FillWidth().MinHeight(btnH).OnClick(d.host.OpenMobileQRScanner)
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					kit.SettingsButton(c, "remote-empty-code", p, tx.DevicesJoinEnterCode()).
						Grow(1).MinWidth(0).MinHeight(btnH).OnClick(joinNoTarget)
					kit.SettingsButton(c, "remote-empty-paste", p, tx.DevicesJoinPasteLink()).
						Grow(1).MinWidth(0).MinHeight(btnH).OnClick(func() {
						d.JoinWithLink(services.ReadClipboard())
					})
				})
			})
			return
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			if d.host.CanAddDevice() {
				kit.SettingsPrimaryButton(c, "remote-empty-add", p, tx.DevicesAddDevice()).
					MinHeight(kit.WorkspaceControlSize(c, 30)).
					OnClick(func() { d.OpenAddDevice("") })
			}
			kit.SettingsButton(c, "remote-empty-join", p, tx.DevicesJoinWithCode()).
				MinHeight(kit.WorkspaceControlSize(c, 30)).
				OnClick(joinNoTarget)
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
	if !d.host.IsDesktopPlatform() {
		d.renderMobileRemoteHostRow(c, p, hostRec)
		return
	}
	t := c.Theme()
	tx := d.host.Tx(c)
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	conn, _ := d.host.RemoteConnSnapshot(hostRec.ID)
	meta := d.resolveRemoteHostRowStatus(tx, p, hostRec, conn)
	hostDisplay := kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(hostRec), tx.DevicesUnnamed())
	menuOpen := ui.Local(c.Root(), "remote-host-menu-"+hostRec.ID, func() bool { return false })
	statusCol := p.Muted
	if meta.dotColor == p.Danger {
		statusCol = p.Danger
	}

	ui.Column(c.Key("remote-host-row-"+hostRec.ID)).FillWidth().Padding(10, 0).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, hostDisplay).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
					if d.host.IsCurrentSettingsDevice(hostRec) {
						ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
							ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
						})
					}
				})
				epText := ""
				for _, ep := range hostRec.Endpoints {
					if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
						epText = strings.TrimSpace(ep)
						break
					}
				}
				metaParts := make([]string, 0, 2)
				if meta.statusLabel != "" {
					metaParts = append(metaParts, meta.statusLabel)
				}
				if epText != "" && !conn.Connected {
					metaParts = append(metaParts, epText)
				}
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					remoteStatusDot(c, remoteStatusDotOpts{
						key: "remote-status-dot-" + hostRec.ID, p: p, color: meta.dotColor, size: 7,
						pulsing: meta.pulsing, disableMotion: d.host.MotionDisabled(c),
						label: hostDisplay + " · " + meta.dotTip, tooltip: meta.dotTip, onClick: meta.dotClick,
					})
					metaTxt := ui.Text(c, strings.Join(metaParts, " · ")).
						FontSize(11.5).FontFeatures("tnum").TextColor(statusCol).SingleLine().Ellipsis("…")
					if epText != "" {
						metaTxt.Tooltip(epText)
					}
				})
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				switch {
				case conn.Refused:
					if d.host.CanAddDevice() {
						kit.SettingsPrimaryButton(c, "remote-add-back-"+hostRec.ID, p, tx.DevicesAddDevice()).
							OnClick(func() { d.OpenAddDevice(hostDisplay) })
					}
				case conn.Installing:
					kit.SettingsPrimaryButton(c, "remote-install-"+hostRec.ID, p, tx.RemoteInstallServer()).Disabled(true)
				case conn.Connected:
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
					kit.SettingsButton(c, "remote-configure-"+hostRec.ID, p, tx.SettingsRemoteConfigureAction()).
						Tooltip(tx.SettingsRemoteConfigureAction()).
						OnClick(func() { d.host.OpenDeviceSettingsForHost(hostRec.ID, "devices") })
				case hostRec.Disabled:
					kit.SettingsButton(c, "remote-enable-"+hostRec.ID, p, tx.RemoteConnect()).
						OnClick(func() { d.host.ToggleRemoteHostDisabled(hostRec, false) })
				case !conn.Connecting:
					kit.SettingsButton(c, "remote-retry-"+hostRec.ID, p, tx.RemoteRetry()).
						OnClick(func() { d.host.RetryRemoteHostAsync(hostRec.ID) })
				}
				moreBtn := kit.SettingsIconButton(c, "remote-host-more-"+hostRec.ID, p, hostDisplay+" · "+tx.FilePreviewMoreActions(), kit.RDMoreIcon).
					Tooltip(tx.FilePreviewMoreActions()).
					OnClick(func() { *menuOpen = !*menuOpen })
				d.renderRemoteHostActionSheet(c, moreBtn, mobileHostActionSheetArgs{
					p:           p,
					tx:          tx,
					popupColor:  popupColor,
					hostRec:     hostRec,
					conn:        conn,
					meta:        meta,
					hostDisplay: hostDisplay,
					statusCol:   statusCol,
					menuOpen:    menuOpen,
				})
			})
		})
	})
}

func (d *Controller) renderMobileRemoteHostRow(
	c *ui.Context,
	p kit.Palette,
	hostRec kongproto.HostRecord,
) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	conn, _ := d.host.RemoteConnSnapshot(hostRec.ID)
	meta := d.resolveRemoteHostRowStatus(tx, p, hostRec, conn)
	hostDisplay := kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(hostRec), tx.DevicesUnnamed())
	menuOpen := ui.Local(c.Root(), "remote-host-mobile-menu-"+hostRec.ID, func() bool { return false })

	subParts := make([]string, 0, 2)
	for _, ep := range hostRec.Endpoints {
		if trimmed := strings.TrimSpace(ep); strings.HasPrefix(trimmed, "ssh://") {
			subParts = append(subParts, trimmed)
			break
		}
	}
	subLine := strings.Join(subParts, " · ")

	statusCol := p.Muted
	switch {
	case meta.dotColor == p.Danger:
		statusCol = p.Danger
	case meta.dotColor == p.Warning:
		statusCol = p.Warning
	}

	ui.Column(c.Key("remote-host-row-" + hostRec.ID)).FillWidth().Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).MinHeight(58).AlignItems(ui.Center).Gap(6).Children(func() {
			rowBtn := ui.ButtonBase(c.Key("remote-configure-"+hostRec.ID)).Column().Grow(1).MinWidth(0).MinHeight(56).
				AlignItems(ui.Start).Justify(ui.Center).Padding(9, 4, 9, 0).Radius(8).Gap(3).
				Label(hostDisplay).Description(tx.SettingsRemoteConfigureAction())
			if rowBtn.Pressed() {
				rowBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, rowBtn) {
				rowBtn.Background(p.Hover)
			}
			rowBtn.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(meta.dotColor).Shrink(0)
					ui.Text(c, hostDisplay).FontSize(14.5).FontWeight(600).TextColor(p.Text).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if d.host.IsCurrentSettingsDevice(hostRec) {
						ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(11).FontWeight(600).
							TextColor(p.Accent).SingleLine().Shrink(0)
					}
					ui.Spacer(c)
					if meta.statusLabel != "" {
						ui.Text(c, meta.statusLabel).FontSize(12).FontFeatures("tnum").
							TextColor(statusCol).SingleLine().Shrink(0)
					}
				})
				if subLine != "" {
					ui.Text(c, subLine).FillWidth().FontSize(12).TextColor(p.Muted).
						Padding(0, 0, 0, 14).SingleLine().Ellipsis("…")
				}
			})
			rowBtn.OnClick(func() {
				d.host.TouchHapticSelection(c)
				if conn.Connected {
					d.host.OpenDeviceSettingsForHost(hostRec.ID, "devices")
				} else {
					*menuOpen = true
				}
			})

			moreBtn := ui.ButtonBase(c.Key("remote-host-more-"+hostRec.ID)).Size(36, 36).Radius(9).Center().Shrink(0).
				Label(hostDisplay + " · " + tx.FilePreviewMoreActions())
			moreFg := p.Muted
			if moreBtn.Pressed() {
				moreBtn.Background(p.Pressed)
				moreFg = p.Text
			} else if kit.TouchHover(c, moreBtn) {
				moreBtn.Background(p.Hover)
				moreFg = p.Text
			}
			kit.ApplyTouchPressScale(c, moreBtn, 0.92, d.host.MotionDisabled(c))
			moreBtn.Children(func() { kit.RDMoreIcon.DrawView(c, 16, moreFg, 0, true) })
			moreBtn.OnClick(func() {
				d.host.TouchHapticSelection(c)
				*menuOpen = !*menuOpen
			})

			d.renderRemoteHostActionSheet(c, moreBtn, mobileHostActionSheetArgs{
				p:           p,
				tx:          tx,
				popupColor:  popupColor,
				hostRec:     hostRec,
				conn:        conn,
				meta:        meta,
				hostDisplay: hostDisplay,
				statusCol:   statusCol,
				menuOpen:    menuOpen,
			})
		})
	})
}

type mobileHostActionSheetArgs struct {
	p           kit.Palette
	tx          locales.Messages
	popupColor  ui.Color
	hostRec     kongproto.HostRecord
	conn        RemoteConnInfo
	meta        remoteHostRowStatusMeta
	hostDisplay string
	statusCol   ui.Color
	menuOpen    *bool
}

func (d *Controller) renderRemoteHostActionSheet(c *ui.Context, anchor ui.Element, a mobileHostActionSheetArgs) {
	t := c.Theme()
	p, tx, hostRec, conn, meta := a.p, a.tx, a.hostRec, a.conn, a.meta
	hostDisplay, statusCol, menuOpen := a.hostDisplay, a.statusCol, a.menuOpen
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:              "remote-host-actions-sheet-" + hostRec.ID,
		Open:             menuOpen,
		Title:            hostDisplay,
		SheetBg:          a.popupColor,
		BorderCol:        p.Border,
		DragHeaderHeight: 52,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Width(240).Padding(8).Radius(10).Background(a.popupColor).Border(1, t.Text.Alpha(0.12))
		}
		ui.Column(c).FillWidth().Padding(2, 4, 8, 4).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Padding(2, 8, 8, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(meta.dotColor).Shrink(0)
				ui.Text(c, hostDisplay).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if meta.statusLabel != "" {
					ui.Text(c, meta.statusLabel).FontSize(12).FontFeatures("tnum").TextColor(statusCol).SingleLine().Shrink(0)
				}
			})
			if conn.Refused && d.host.CanAddDevice() {
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-add-device-" + hostRec.ID, p: p, icon: kit.AddIcon,
					label: tx.DevicesAddDevice(),
					onClick: func() {
						*menuOpen = false
						d.OpenAddDevice(hostDisplay)
					},
				})
			}
			if conn.Installing {
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-install-" + hostRec.ID, p: p, icon: kit.SettingsIcon,
					label: tx.RemoteInstallServer(), disabled: true,
				})
			}
			if conn.Connected {
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-configure-" + hostRec.ID, p: p, icon: kit.SettingsIcon,
					label: tx.SettingsRemoteConfigureAction(),
					onClick: func() {
						*menuOpen = false
						d.host.OpenDeviceSettingsForHost(hostRec.ID, "devices")
					},
				})
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-wb-" + hostRec.ID, p: p, icon: kit.WSRemoteDesktopIcon,
					label: tx.WorkbenchOpenHere(),
					onClick: func() {
						*menuOpen = false
						d.host.OpenHostWorkbench(hostRec.ID, "")
					},
				})
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-folder-" + hostRec.ID, p: p, icon: kit.FolderIcon,
					label: tx.RemoteOpenFolder(),
					onClick: func() {
						*menuOpen = false
						d.OpenRemoteFolderPicker(hostRec.ID, func(sid, chosenPath string) {
							d.host.AddRemoteProjectAndOpen(sid, chosenPath)
						})
					},
				})
				if (!conn.StatusFlags.HasCapabilities && hostRec.Card == nil) || d.host.TargetSupportsRemoteDesktop(hostRec.ID) {
					renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
						key: "remote-sheet-desktop-" + hostRec.ID, p: p, icon: kit.WSRemoteDesktopIcon,
						label: tx.RemoteDesktopOpen(),
						onClick: func() {
							*menuOpen = false
							d.host.OpenRemoteDesktopForHost(hostRec)
						},
					})
				}
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-conn-" + hostRec.ID, p: p, icon: kit.NetworkLinksIcon,
					label: tx.ConnMonitorButton(),
					onClick: func() {
						*menuOpen = false
						d.OpenConnectionsMonitorInSettings(hostRec.ID)
					},
				})
			}
			switch {
			case hostRec.Disabled:
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-enable-" + hostRec.ID, p: p, icon: kit.WSPlayOutlineIcon,
					label: tx.RemoteConnect(),
					onClick: func() {
						*menuOpen = false
						d.host.ToggleRemoteHostDisabled(hostRec, false)
					},
				})
			case conn.Connected || conn.Connecting:
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-disconnect-" + hostRec.ID, p: p, icon: kit.CloseIcon,
					label: tx.RemoteDisconnect(),
					onClick: func() {
						*menuOpen = false
						d.host.ToggleRemoteHostDisabled(hostRec, true)
					},
				})
			default:
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-retry-" + hostRec.ID, p: p, icon: kit.NetworkLinksIcon,
					label: tx.RemoteRetry(),
					onClick: func() {
						*menuOpen = false
						d.host.RetryRemoteHostAsync(hostRec.ID)
					},
				})
			}
			if !hostRec.RegistryManaged {
				renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
					key: "remote-sheet-edit-" + hostRec.ID, p: p, icon: kit.WSEditIcon,
					label: tx.RemoteEdit(),
					onClick: func() {
						*menuOpen = false
						d.OpenEditRemoteHostModal(hostRec)
					},
				})
			}
			kit.SettingsRule(c, p)
			removeLabel := tx.DevicesRemoveFromYourDevices()
			if kongproto.NodeCardFromHostRecord(hostRec).DeviceKey() == "" {
				removeLabel = tx.RemoteRemove()
			}
			renderMobileSheetActionRow(c, mobileSheetActionRowOpts{
				key: "remote-sheet-remove-" + hostRec.ID, p: p, icon: kit.WSTrashIcon,
				label: removeLabel, danger: true,
				onClick: func() {
					*menuOpen = false
					d.confirmRemoveRecord(hostRec, hostDisplay)
				},
			})
		})
	})
}
