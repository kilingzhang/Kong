package main

import (
	"context"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/locales"
)

// deviceNodeView unifies ingress-node and remote-node state + actions so the
// Devices & Network page renders a single consistent layout for every mesh node.
type deviceNodeView struct {
	serverID         string
	isIngress        bool
	isLocalUnix      bool
	heading          string
	serverTitle      string
	connected        bool
	connecting       bool
	stopping         bool
	disabled         bool
	status           kongd.ServerStatus
	draft            *kongd.ServerSettings
	lastErr          string
	lastErrScope     string
	clearErr         func()
	canPair          bool
	onPair           func()
	pairedClients    []kongd.PairedClientSummary
	selfPairedID     string
	onRevokePaired   func(devID, devLbl string)
	onSetDevicePerms func(devID string, view, ctrl bool)
	onApplySettings  func(next kongd.ServerSettings)
	onMarkDirty      func()
	tsSigningIn      bool
	tsSigningOut     bool
	tsAuthURL        string
	tsStatusTitle    string
	tsStatusDetail   string
	onTSSignIn       func()
	onTSSignOut      func()
	onTSReopen       func()
	onTSCancel       func()
	p2pProbing       bool
	p2pProbe         p2p.ProbeResult
	onProbeP2P       func()
}

func (a *app) buildDeviceNodeView(c *ui.Context, tx locales.Messages, target string) deviceNodeView {
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	sid := normalizeServerID(target)
	if sid == localServerID {
		s := &a.server
		if !s.clientSyncedKnown {
			s.clientSynced = a.prefs.Server
			s.clientSyncedKnown = true
		}
		hasBackend := a.hasControlBackendFor(localServerID)
		isLocalUnix := a.canOpenInLocalHostShell(localServerID)
		remoteLabel := a.ingressGatewayDisplayLabel()
		if remoteLabel == "" {
			remoteLabel = a.localDeviceName()
		}
		heading := tx.ServerThisMacHeading()
		if !isLocalUnix {
			heading = remoteLabel
		} else if runtime.GOOS != "darwin" {
			heading = tx.ServerThisDeviceHeading()
		}
		serverTitle := "Kong Server"
		if !isLocalUnix && remoteLabel != "" {
			serverTitle = remoteLabel + " · Kong Server"
		}
		a.gw.mu.RLock()
		paired := append([]kongd.PairedClientSummary(nil), a.gw.pairedClients...)
		a.gw.mu.RUnlock()
		tsTitle, tsDetail := tailscaleStatusPresentation(tx, s)
		if s.status.Network.ActiveTailscaleMode == "tailscaled" && s.status.Network.SignedIn {
			tsTitle = tx.ServerTailscaleAutoAdopted()
		}
		return deviceNodeView{
			serverID:      localServerID,
			isIngress:     true,
			isLocalUnix:   isLocalUnix,
			heading:       heading,
			serverTitle:   serverTitle,
			connected:     s.connected || hasBackend,
			connecting:    s.connecting,
			stopping:      s.stopping,
			disabled:      !(s.connected || hasBackend) || s.busy || s.stopping,
			status:        s.status,
			draft:         &s.draft,
			lastErr:       s.lastErr,
			lastErrScope:  s.lastErrScope,
			clearErr:      func() { s.lastErr = ""; a.invalidateAllWindows() },
			canPair:       a.canPairServer(),
			onPair:        a.createServerPairing,
			pairedClients: paired,
			onRevokePaired: func(devID, devLbl string) {
				a.confirmServerAction(
					text("Revoke")+" — "+devLbl,
					tx.ServerRevokeConfirmDetail(devLbl),
					text("Revoke"),
					func() {
						a.server.lastErrScope = serverErrScopeServer
						a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
							remaining, err := client.RevokePairedClient(ctx, devID)
							if err != nil {
								return err
							}
							mygo.RunOnMain(func() {
								a.gw.mu.Lock()
								a.gw.pairedClients = remaining
								a.gw.mu.Unlock()
								a.invalidateAllWindows()
							})
							return nil
						})
					},
				)
			},
			onApplySettings: func(next kongd.ServerSettings) {
				s.draft = next
				a.applyServerSettings()
			},
			onMarkDirty:    func() { s.settingsDirty = true },
			tsSigningIn:    s.signingIn,
			tsSigningOut:   s.signingOut,
			tsAuthURL:      tailscaleActiveAuthURL(s),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     a.openTailnetSignInSheet,
			onTSSignOut: func() {
				a.confirmServerAction(text("SignOutTitle"), text("SignOutDetail"), text("SignOutConfirm"), a.signOutTailscale)
			},
			onTSReopen: a.reopenTailscaleSignIn,
			onTSCancel: a.cancelTailscaleSignIn,
			p2pProbing: s.p2pProbing,
			p2pProbe:   s.p2pProbe,
			onProbeP2P: a.probeP2PAsync,
		}
	}

	st := a.remoteDeviceSettings(sid)
	conn, _ := a.remoteConnSnapshot(sid)
	if conn.connected {
		a.refreshRemoteDeviceStatusAsync(sid, false)
		a.refreshRemoteDevicePairedClientsAsync(sid, false)
		a.refreshRemoteDeviceHostStatusAsync(sid, false)
	}
	devLabel := a.serverLabel(sid)
	n := st.status.Network
	tsTitle := tx.ServerTailscaleSignInTitle()
	tsDetail := tx.ServerTailscaleSignInSubtitle()
	if n.ActiveTailscaleMode == "tailscaled" && n.SignedIn {
		tsTitle = tx.ServerTailscaleAutoAdopted()
		tsDetail = ""
	} else if n.SignedIn {
		tsTitle = tx.ServerSignedIn()
		id := firstNonEmptyString(n.LoginName, n.DNSName)
		if id != "" {
			tsDetail = tx.ServerSignedInAs() + " " + id
		} else {
			tsDetail = ""
		}
	}
	selfPairedID := ""
	if st.status.You != nil {
		selfPairedID = strings.TrimSpace(st.status.You.PairedClientID)
	}
	return deviceNodeView{
		serverID:      sid,
		isIngress:     false,
		isLocalUnix:   false,
		heading:       devLabel,
		serverTitle:   devLabel + " · Kong Server",
		connected:     conn.connected,
		connecting:    conn.connecting,
		stopping:      false,
		disabled:      !conn.connected || st.busy,
		status:        st.status,
		draft:         &st.draft,
		lastErr:       st.lastErr,
		lastErrScope:  st.lastErrScope,
		clearErr:      func() { st.lastErr = ""; a.invalidateAllWindows() },
		canPair:       conn.connected && !st.busy,
		onPair:        func() { a.remoteServerCreatePairing(sid) },
		pairedClients: st.pairedClients,
		selfPairedID:  selfPairedID,
		onRevokePaired: func(devID, _ string) {
			a.remoteServerRevokePairedClient(sid, devID, false)
		},
		onSetDevicePerms: func(devID string, view, ctrl bool) {
			a.remoteServerSetDevicePermissions(sid, devID, view, ctrl)
		},
		onApplySettings: func(next kongd.ServerSettings) {
			a.applyRemoteServerSettings(sid, next, false)
		},
		onMarkDirty:    func() { st.settingsDirty = true },
		tsSigningIn:    st.signingIn,
		tsSigningOut:   st.signingOut,
		tsAuthURL:      strings.TrimSpace(st.pendingAuthURL),
		tsStatusTitle:  tsTitle,
		tsStatusDetail: tsDetail,
		onTSSignIn:     func() { a.remoteServerLoginTailscale(sid) },
		onTSSignOut:    func() { a.remoteServerLogoutTailscale(sid, false) },
		p2pProbing:     st.p2pProbing,
		p2pProbe:       st.p2pProbe,
		onProbeP2P:     func() { a.remoteServerProbeP2P(sid) },
	}
}

func (a *app) devicesSettings(c *ui.Context, p uiPalette, card ui.Color) {
	target := a.effectiveSettingsTarget()
	if target == localServerID && !a.isDesktopPlatform() && !a.hasControlBackendFor(localServerID) {
		if a.settings.subpage == "network_advanced" {
			a.mobileNetworkAdvancedSubpage(c, p, card)
			ui.Box(c).Height(8)
			return
		}
		tx := a.tx(c)
		a.renderActiveIngressGatewaySection(c, p, card, true)
		a.mobileDeviceStatusSection(c, p, card)
		a.discoveredHostsSection(c, p, card)
		a.remoteHostsSettings(c, p, card)
		a.settingsAdvancedSubpageRow(c, p, card, "devices", "network_advanced", tx.ServerBackgroundKeepAlive())
		ui.Box(c).Height(8)
		return
	}

	tx := a.tx(c)
	m := a.buildDeviceNodeView(c, tx, target)

	switch a.settings.subpage {
	case "shared_desktop":
		if m.isIngress {
			a.remoteHostSettingsSection(c, p, card, true)
		} else {
			a.renderRemoteNodeSharedDesktopSubpage(c, p, card, m.serverID)
		}
		ui.Box(c).Height(8)
		return
	case "paired_devices":
		a.nodePairedDevicesSubpage(c, p, card, m)
		ui.Box(c).Height(8)
		return
	case "network_advanced":
		a.nodeNetworkAdvancedSubpage(c, p, card, m)
		if !a.isDesktopPlatform() {
			settingsCardGap(c)
			a.mobileKeepAliveCard(c, p, card)
		}
		ui.Box(c).Height(8)
		return
	}

	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	n := m.status.Network

	modeIdx := 0 // Auto (system Tailscale or built-in node)
	if !m.draft.TailscaleEnabled || m.draft.TailscaleMode == "off" {
		modeIdx = 1
	}

	settingsHeading(c, p, m.heading, true)
	settingsCard(c, card, func() {
		ui.Row(c).Padding(12, 0).Gap(12).AlignItems(ui.Center).Children(func() {
			settingsCategoryIcon(c, settingsCategories[settingsCategoryIndex("devices")], 34)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, m.serverTitle).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					dotColor := p.Muted.Alpha(.6)
					subtitle := tx.RemoteStatusOffline()
					if m.isIngress {
						subtitle = text("Stopped")
						if m.status.Running && !m.connected {
							subtitle = text("Disconnected")
							dotColor = p.Warning
						}
					}
					if m.stopping {
						subtitle = text("Stopping")
						dotColor = p.Warning
					} else if m.connected {
						dotColor = p.Success
						if !m.status.StartedAt.IsZero() {
							subtitle = fmt.Sprintf("%s %s", text("RunningFor"), serverUptime(m.status.StartedAt))
						} else if m.isIngress {
							subtitle = text("Running")
						} else {
							subtitle = tx.SettingsTargetOnlineBadge()
						}
					} else if m.connecting {
						if m.isLocalUnix {
							subtitle = text("Starting")
						} else {
							subtitle = tx.SidebarConnecting()
						}
						dotColor = p.Warning
					}
					if !m.isIngress && m.status.Version != "" {
						subtitle += " · v" + m.status.Version
					}
					renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), m.stopping || m.connecting, a.agentMotionDisabled(c))
					ui.Text(c, subtitle).FontSize(11.5).TextColor(p.Muted)
					if m.isIngress {
						s := &a.server
						b := ui.ButtonBase(c.Key("server-info")).Size(18, 18).Radius(9).Center().Label(text("Information")).Tooltip(text("Information")).OnClick(func() { s.infoOpen = !s.infoOpen })
						if b.Hovered() || s.infoOpen {
							b.Background(t.Text.Alpha(.08))
						}
						b.Children(func() { infoIcon.standardView(c, p.Muted) })
						infoRows := [][2]string{
							{text("RunningVersion"), s.status.Version},
							{text("AfterRestart"), kongd.Version},
							{text("APIRevision"), fmt.Sprint(s.status.APIRevision)},
						}
						popoverH := float32(81)
						if s.status.HostID != "" {
							infoRows = append(infoRows, [2]string{text("HostID"), s.status.HostID})
							popoverH = 104
						}
						panel := ui.Popover(c, b, &s.infoOpen, func() {
							for _, row := range infoRows {
								ui.Row(c).Height(15).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(c, row[0]).Width(90).Shrink(0).SingleLine().TextAlign(ui.End).FontSize(12).TextColor(p.Text)
									ui.Text(c, row[1]).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12).TextColor(p.Text)
								})
							}
						})
						panel.Label(text("Information")).Width(318).Height(popoverH).Padding(10, 15).Gap(8).
							AttachTo(b, ui.AnchorTop, ui.AnchorBottom).AttachEdgeMargin(0).Margin(0, 0, 8, 0)
					}
				})
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				settingsPrimaryButton(c, "server-pair-"+m.serverID, p, tx.ServerPairNewDevice()).
					Disabled(!m.canPair).
					OnClick(m.onPair)
				if m.isLocalUnix {
					if m.connected {
						settingsDangerButton(c, "server-stop", p, text("Stop")).Disabled(m.disabled).OnClick(a.confirmStopServer)
					} else {
						settingsPrimaryButton(c, "server-start", p, text("Start")).Disabled(m.connecting || m.stopping).OnClick(a.connectServerAsync)
					}
				}
			})
		})
		if m.lastErr != "" && m.lastErrScope == serverErrScopeServer {
			settingsRule(c, p)
			serverErrorRow(c, "server-error-server-"+m.serverID, p, a.msg(), m.lastErr, m.clearErr)
		}
		if m.isLocalUnix {
			s := &a.server
			available := m.connected && ((s.status.Version != "" && s.status.Version != kongd.Version) || s.status.APIRevision < kongd.APIRevision)
			if s.updatePending {
				settingsRule(c, p)
				settingsRow(c, p, text("UpdatePending"), text("UpdatePendingDetail"), func() {
					settingsPrimaryButton(c, "server-update-pending", p, text("Update")).Disabled(m.disabled).OnClick(a.openServerUpdatePrompt)
				})
			} else if available {
				settingsRule(c, p)
				settingsRow(c, p, text("UpdateAvailable"), text("UpdateDetail"), func() {
					settingsPrimaryButton(c, "server-update", p, text("Update")).Disabled(m.disabled).OnClick(a.confirmRestartServer)
				})
			}
		}

		// iCloud Auto-Mesh status row (Apple ingress host)
		if m.isIngress && (runtime.GOOS == "darwin" || runtime.GOOS == "ios") {
			settingsRule(c, p)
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
			settingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
				if cloudSt.State == "available" || cloudSt.State == "temporarily_unavailable" {
					settingsButton(c, "server-icloud-sync", p, tx.ServerICloudSyncNow()).
						Disabled(cloudSyncing).
						OnClick(a.triggerCloudMeshSyncAndPublish)
				}
			})
		}

		if a.targetSupportsTailscale(m.serverID) {
			settingsRule(c, p)
			settingsRow(c, p, "Tailscale", "", func() {
				a.keyedSegmented(c, "node-ts-mode-"+m.serverID, &modeIdx, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeOff()).
					Label(tx.ServerTailscaleModeLabel()).
					MinWidth(152).Shrink(0).
					Disabled(m.disabled).
					OnChange(func() {
						next := *m.draft
						if modeIdx == 0 {
							next.TailscaleEnabled = true
							next.TailscaleMode = "auto"
						} else {
							next.TailscaleEnabled = false
							next.TailscaleMode = "off"
						}
						m.onApplySettings(next)
					})
			})

			if modeIdx == 0 {
				settingsRule(c, p)
				enrolling := !n.SignedIn && !m.tsSigningOut && (m.tsAuthURL != "" || m.tsSigningIn || (m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off" && n.State == "starting"))
				serverIdentityRow(c, p, m.tsStatusTitle, m.tsStatusDetail, trackColor, func() {
					switch {
					case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
						if len(n.TailscaleAddresses) > 0 {
							ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(220)
						}
					case m.tsSigningOut:
						settingsButton(c, "server-signout-"+m.serverID, p, text("SignOut")).Disabled(true)
					case n.SignedIn || n.NeedsMachineAuth:
						settingsButton(c, "server-signout-"+m.serverID, p, text("SignOut")).Disabled(m.disabled).OnClick(m.onTSSignOut)
					case enrolling && m.onTSCancel != nil:
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if m.tsAuthURL != "" && m.onTSReopen != nil {
								settingsPrimaryButton(c, "server-signin-reopen", p, tx.ServerTailscaleReopen()).
									Tooltip(tx.ServerTailscaleReopenTooltip()).
									Disabled(!m.connected || m.stopping).
									OnClick(m.onTSReopen)
							}
							settingsButton(c, "server-signin-cancel", p, text("Cancel")).
								Tooltip(tx.ServerTailscaleCancelSignInTooltip()).
								Disabled(!m.connected || m.stopping).
								OnClick(m.onTSCancel)
						})
					default:
						settingsPrimaryButton(c, "server-signin-"+m.serverID, p, tx.ServerTailscaleSignInAction()).
							Disabled(m.disabled || m.tsSigningIn).
							OnClick(m.onTSSignIn)
					}
				})
			}
		}

		if n.SmallMTUWarning {
			mtuParts := make([]string, 0, len(n.SmallMTUInterfaces))
			for _, iface := range n.SmallMTUInterfaces {
				mtuParts = append(mtuParts, fmt.Sprintf("%s (MTU %s)", iface.Name, strconv.Itoa(iface.MTU)))
			}
			smallMTUText := tx.ServerSmallMTUWarning(strings.Join(mtuParts, ", "), strconv.Itoa(n.SmallMTURequired), strconv.Itoa(n.SmallMTURecommended))
			ui.Row(c.Key("server-mtu-warning-"+m.serverID)).FillWidth().Padding(8, 0, 4, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				statusErrorIcon.standardView(c, p.Warning)
				ui.Text(c, smallMTUText).FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0).Selectable()
			})
		}
		if m.lastErr != "" && m.lastErrScope == serverErrScopeTailscale {
			settingsRule(c, p)
			serverErrorRow(c, "server-error-tailscale-"+m.serverID, p, a.msg(), m.lastErr, m.clearErr)
		}
		if netErr := m.status.Network.Error; netErr != "" && netErr != m.lastErr {
			serverErrorRow(c, "server-error-network-"+m.serverID, p, a.msg(), netErr, nil)
		}
	})
	if !m.isLocalUnix {
		settingsFootnote(c, p, tx.SettingsRemoteServerLifecycleHint(m.heading))
	}

	if m.isIngress {
		a.discoveredHostsSection(c, p, card)
		a.remoteHostsSettings(c, p, card)
	} else if !a.isDesktopPlatform() {
		a.discoveredHostsSection(c, p, card)
		a.remoteHostsSettings(c, p, card)
	}

	settingsHeading(c, p, tx.DevicesMoreHeading())
	settingsCard(c, card, func() {
		if a.targetSupportsRemoteDesktop(m.serverID) {
			settingsDrillRow(c, "devices-open-shared-desktop-"+m.serverID, p, tx.RemoteDesktopTitle(), tx.DevicesSharedDesktopDesc(), "", func() {
				a.settings.navigateSubpage("shared_desktop")
			})
			settingsRule(c, p)
		}
		settingsDrillRow(c, "devices-open-paired-"+m.serverID, p, text("PairedDevices"), "", tx.DevicesPairedCountFmt(len(m.pairedClients)), func() {
			a.settings.navigateSubpage("paired_devices")
		})
		settingsRule(c, p)
		advHint := tx.DevicesNetworkAdvancedHint()
		if !a.targetSupportsTailscale(m.serverID) {
			advHint = strings.TrimSuffix(advHint, " · Tailscale")
		}
		settingsDrillRow(c, "devices-open-network-advanced-"+m.serverID, p, tx.SettingsAdvancedOptions(), advHint, "", func() {
			a.settings.navigateSubpage("network_advanced")
		})
	})
	if !a.isDesktopPlatform() {
		a.renderActiveIngressGatewaySection(c, p, card, false)
	}
	ui.Box(c).Height(8)
}

func (a *app) nodePairedDevicesSubpage(c *ui.Context, p uiPalette, card ui.Color, m deviceNodeView) {
	tx := a.tx(c)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	rhText := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil) }

	settingsCard(c, card, func() {
		if len(m.pairedClients) == 0 {
			ui.Row(c).FillWidth().Padding(14, 0).Children(func() {
				ui.Text(c, tx.DevicesPairedCountFmt(0)).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}
		for i, dev := range m.pairedClients {
			device := dev
			if i > 0 {
				settingsRule(c, p)
			}
			lbl := device.Label
			if strings.EqualFold(strings.TrimSpace(lbl), "iCloud Mesh") {
				lbl = tx.RemoteHostICloudDevices()
			}
			if strings.TrimSpace(lbl) == "" {
				lbl = device.ID
			}
			if m.selfPairedID != "" && device.ID == m.selfPairedID {
				lbl = lbl + " · " + tx.SettingsRemoteThisDeviceBadge()
			}
			sub := ""
			if !device.CreatedAt.IsZero() {
				sub = device.CreatedAt.Local().Format("2006-01-02 15:04")
			}
			settingsRow(c, p, lbl, sub, func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					if a.targetSupportsRemoteDesktop(m.serverID) {
						if m.onSetDevicePerms == nil {
							a.remoteHostDeviceControls(c, p, device)
						} else {
							viewVal := device.HostScreenView
							ctrlVal := device.HostDesktopControl
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rhText("AllowView")).FontSize(11.5).TextColor(p.Muted)
								settingsSwitchKeyed(c.Key("node-paired-view-"+m.serverID+"-"+device.ID), &viewVal).
									Disabled(m.disabled).
									OnChange(func() {
										m.onSetDevicePerms(device.ID, viewVal, ctrlVal && viewVal)
									})
							})
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rhText("AllowControl")).FontSize(11.5).TextColor(p.Muted)
								settingsSwitchKeyed(c.Key("node-paired-ctrl-"+m.serverID+"-"+device.ID), &ctrlVal).
									Disabled(m.disabled).
									OnChange(func() {
										m.onSetDevicePerms(device.ID, viewVal || ctrlVal, ctrlVal)
									})
							})
						}
					}
					settingsDangerButton(c, "server-revoke-paired-"+m.serverID+"-"+device.ID, p, text("Revoke")).
						Disabled(m.disabled).
						OnClick(func() {
							m.onRevokePaired(device.ID, lbl)
						})
				})
			})
		}
	})
}

func (a *app) nodeNetworkAdvancedSubpage(c *ui.Context, p uiPalette, card ui.Color, m deviceNodeView) {
	t := c.Theme()
	tx := a.tx(c)
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	n := m.status.Network

	tailscaleOn := a.targetSupportsTailscale(m.serverID) && m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off"

	settingsHeading(c, p, tx.DevicesNetworkAdvancedHeading(), true)
	settingsCard(c, card, func() {
		// Local Network (LAN) direct TLS listener toggle + listening addresses copy
		lanVal := m.draft.LANEnabled
		lanDetail := tx.ServerLANDirectDetail()
		if len(n.LANAddresses) > 0 {
			lanDetail = tx.ServerLANListening(strings.Join(n.LANAddresses, ", "))
		}
		settingsRow(c, p, tx.ServerLANDirect(), lanDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if len(n.LANAddresses) > 0 {
					now := c.Now()
					copiedUntil := ui.Local(c.Root(), "server-copy-lan-until-"+m.serverID, func() time.Time { return time.Time{} })
					copyLabel := text("Copy")
					copyIc := copyIcon
					if rem := copiedUntil.Sub(now); rem > 0 {
						copyLabel = text("Copied")
						copyIc = copiedIcon
						c.After(rem)
					}
					services := c.Services()
					settingsIconButton(c, "server-copy-address-"+m.serverID, p, copyLabel, copyIc).Tooltip(n.LANAddresses[0]).OnClick(func() {
						services.WriteClipboard(n.LANAddresses[0])
						*copiedUntil = c.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				}
				settingsSwitchKeyed(c.Key("server-lan-enabled-"+m.serverID), &lanVal).
					Label(tx.ServerLANDirect()).
					Disabled(m.disabled).
					OnChange(func() {
						next := *m.draft
						next.LANEnabled = lanVal
						m.onApplySettings(next)
					})
			})
		})

		// Cross-network hybrid P2P (Iroh)
		settingsRule(c, p)
		p2pVal := m.draft.P2PEnabled
		p2pDetail := tx.ServerP2PDetail()
		if p2pVal && m.connected {
			switch {
			case n.IrohRelayError != "" && !n.IrohRelayConnected:
				p2pDetail = tx.ServerP2PErrorFmt(n.IrohRelayError)
			case n.IrohRelayURL != "":
				p2pDetail = tx.ServerP2PRelayFmt(a.formatIrohRelayDisplay(n.IrohRelayURL))
			case n.IrohEndpointID != "":
				p2pDetail = tx.ServerP2PReady()
			default:
				p2pDetail = tx.ServerP2PStarting()
			}
		}
		settingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if p2pVal && m.connected && len(n.P2PAddresses) > 0 {
					now := c.Now()
					copiedUntil := ui.Local(c.Root(), "server-copy-p2p-until-"+m.serverID, func() time.Time { return time.Time{} })
					copyLabel := text("Copy")
					copyIc := copyIcon
					if rem := copiedUntil.Sub(now); rem > 0 {
						copyLabel = text("Copied")
						copyIc = copiedIcon
						c.After(rem)
					}
					services := c.Services()
					settingsIconButton(c, "server-copy-p2p-address-"+m.serverID, p, copyLabel, copyIc).Tooltip(n.P2PAddresses[0]).OnClick(func() {
						services.WriteClipboard(n.P2PAddresses[0])
						*copiedUntil = c.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				}
				if p2pVal && m.connected {
					if m.isIngress {
						settingsButton(c, "server-p2p-diagnose", p, tx.ServerP2PDiagnose()).
							Disabled(m.disabled).
							OnClick(a.openP2PDiagnostics)
					}
					probeLbl := tx.ServerP2PRefresh()
					if m.p2pProbing {
						probeLbl = tx.ServerP2PRefreshing()
					}
					settingsButton(c, "server-p2p-probe-"+m.serverID, p, probeLbl).
						Disabled(m.disabled || m.p2pProbing).
						OnClick(m.onProbeP2P)
				}
				settingsSwitchKeyed(c.Key("server-p2p-enabled-"+m.serverID), &p2pVal).
					Label(tx.ServerP2PDirect()).
					Disabled(m.disabled).
					OnChange(func() {
						next := *m.draft
						next.P2PEnabled = p2pVal
						m.onApplySettings(next)
					})
			})
		})
		if p2pVal && m.connected {
			p2pWarn := ""
			if n.IrohRelayConnected && !n.IrohHasPublicAddr && len(n.IrohDirectAddrs) > 0 {
				if n.IrohFakeIPTUN {
					p2pWarn = tx.ServerP2PWarningFakeIPTUN()
				} else {
					p2pWarn = tx.ServerP2PWarningNoPublicUDP()
				}
			}
			var probeParts []string
			if len(m.p2pProbe.RelayProbes) > 0 {
				for _, pr := range m.p2pProbe.RelayProbes {
					host := a.formatIrohRelayDisplay(pr.URL)
					if pr.Reachable {
						entry := fmt.Sprintf("%s %dms", host, pr.RTTMs)
						if pr.FakeIP {
							entry += " (" + tx.ServerP2PProbeFakeIPTag() + ")"
						}
						probeParts = append(probeParts, entry)
					} else {
						probeParts = append(probeParts, fmt.Sprintf("%s %s", host, tx.ServerP2PProbeRelayUnreachable()))
					}
				}
			}
			if p2pWarn != "" || len(probeParts) > 0 {
				ui.Column(c.Key("server-p2p-diagnostics-"+m.serverID)).FillWidth().Gap(4).Padding(0, 0, 10, 0).Selectable().Children(func() {
					if p2pWarn != "" {
						ui.Text(c, p2pWarn).FontSize(11.5).TextColor(p.Warning)
					}
					if len(probeParts) > 0 {
						modeSummary := tx.ServerP2PProbeSummaryRelayOnly()
						if m.p2pProbe.HolePunchReady {
							modeSummary = tx.ServerP2PProbeSummaryDirect()
						}
						ui.Text(c, modeSummary+" · "+strings.Join(probeParts, " · ")).
							FontSize(11).Font(a.monoFontFamily()).TextColor(p.Muted)
					}
				})
			}
		}

		if m.isIngress {
			s := &a.server
			address := n.Address
			addrDetail := serverRemoteAddressDetail(tx, s)
			if address != "" && (len(n.LANAddresses) == 0 || address != n.LANAddresses[0]) {
				settingsRule(c, p)
				settingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
					label := text("Copy")
					icon := copyIcon
					if time.Now().Before(s.copiedUntil) {
						label = text("Copied")
						icon = copiedIcon
					}
					services := c.Services()
					settingsIconButton(c, "server-copy-remote-address", p, label, icon).Tooltip(label).OnClick(func() {
						services.WriteClipboard(address)
						s.copiedUntil = time.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				})
			} else if address == "" && len(n.LANAddresses) == 0 {
				settingsRule(c, p)
				settingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
					if s.connected && n.SignedIn && s.draft.Serve && (n.MagicDNSDisabled || n.Error != "") {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if n.MagicDNSDisabled && isDefaultTailscaleControlURL(s.draft.ControlURL) {
								settingsButton(c, "server-open-dns-settings", p, tx.ServerOpenDNSSettings()).
									OnClick(func() { _ = a.openServerExternalURL("https://login.tailscale.com/admin/dns") })
							}
							settingsButton(c, "server-retry-serve", p, tx.ServerRetryServe()).
								Tooltip(tx.ServerRetryServeTooltip()).
								Disabled(m.disabled).
								OnClick(a.retryTailscaleServe)
						})
					}
				})
			}

			// Personal self-hosted Iroh relay nodes
			settingsRule(c, p)
			a.renderPersonalIrohRelaysSection(c, p, "server-iroh", m.disabled)
		}

		settingsRule(c, p)
		privDisc := m.draft.IrohDisablePublicDiscovery
		settingsRow(c, p, tx.ServerIrohPrivateDiscoveryLabel(), tx.ServerIrohPrivateDiscoveryDetail(), func() {
			settingsSwitchKeyed(c.Key("server-iroh-private-discovery-"+m.serverID), &privDisc).
				Label(tx.ServerIrohPrivateDiscoveryLabel()).
				Disabled(m.disabled).
				OnChange(func() {
					next := *m.draft
					next.IrohDisablePublicDiscovery = privDisc
					if m.isIngress {
						m.onMarkDirty()
						a.applyPersonalIrohRelaysToClient()
					}
					m.onApplySettings(next)
				})
		})
	})

	showBuiltInFields := n.ActiveTailscaleMode != "tailscaled"
	if tailscaleOn && (n.SignedIn || n.ActiveTailscaleMode == "tsnet" || m.draft.TailscaleMode == "tsnet" || !m.isIngress) {
		settingsHeading(c, p, tx.DevicesTailscaleAdvancedHeading())
		settingsCard(c, card, func() {
			serveVal := n.SignedIn && m.draft.Serve
			settingsRow(c, p, text("Serve"), text("ServeDetail"), func() {
				settingsSwitchKeyed(c.Key("server-serve-"+m.serverID), &serveVal).
					Label(text("Serve")).
					Disabled(m.disabled || !n.SignedIn).
					OnChange(func() {
						next := *m.draft
						next.Serve = serveVal
						if serveVal {
							next.TailscaleEnabled = true
							if next.TailscaleMode == "" || next.TailscaleMode == "off" {
								next.TailscaleMode = "auto"
							}
						}
						m.onApplySettings(next)
					})
			})

			if showBuiltInFields {
				settingsRule(c, p)
				hostnameDetail := text("HostnameDetail")
				if n.SignedIn && n.DNSName != "" {
					assignedShort := strings.Split(n.DNSName, ".")[0]
					if assignedShort != "" && !strings.EqualFold(assignedShort, strings.TrimSpace(m.draft.Hostname)) {
						hostnameDetail = tx.ServerHostnameAssignedFmt(n.DNSName)
					}
				}
				settingsRow(c, p, text("Hostname"), hostnameDetail, func() {
					field := settingsTextField(c, "server-hostname-"+m.serverID, &m.draft.Hostname, text("Hostname"), "", 240).
						Disabled(m.disabled).
						OnChange(m.onMarkDirty).
						OnSubmit(func() { m.onApplySettings(*m.draft) })
					if m.isIngress {
						field.OnUnmount(func() { m.onApplySettings(*m.draft) })
					}
					if field.FocusLeft() {
						m.onApplySettings(*m.draft)
					}
				})
			}

			settingsRule(c, p)
			tagged := len(n.Tags) > 0 || (!n.SignedIn && strings.TrimSpace(m.draft.AdvertiseTags) != "")
			restrictVal := !tagged && (m.draft.RestrictAccount || !m.draft.AllowTailnetMembers)
			var restrictDetail string
			switch {
			case tagged:
				restrictDetail = text("TaggedAccount")
			case restrictVal && n.SignedIn && n.LoginName != "" && n.LoginName != "tagged-devices":
				restrictDetail = tx.ServerRestrictVerifyLoginFmt(n.LoginName)
			case restrictVal:
				restrictDetail = tx.ServerRestrictVerifyOwner()
			default:
				restrictDetail = tx.ServerRestrictAccountDetail()
			}
			settingsRow(c, p, text("RestrictAccount"), restrictDetail, func() {
				settingsSwitchKeyed(c.Key("server-restrict-"+m.serverID), &restrictVal).
					Label(text("RestrictAccount")).
					Disabled(m.disabled || tagged).
					OnChange(func() {
						next := *m.draft
						next.RestrictAccount = restrictVal
						next.AllowTailnetMembers = !restrictVal
						m.onApplySettings(next)
					})
			})

			if showBuiltInFields && m.isIngress {
				settingsRule(c, p)
				a.tailscaleMainTagsSection(c, p, tx, trackColor, m.disabled)

				settingsRule(c, p)
				controlDetail := tx.ServerControlDetailSignedOut()
				if n.SignedIn {
					controlDetail = tx.ServerControlDetailSignedIn()
				}
				controlDisplay := "Tailscale"
				controlTooltip := "https://controlplane.tailscale.com"
				if !isDefaultTailscaleControlURL(m.draft.ControlURL) {
					controlDisplay = strings.TrimSpace(m.draft.ControlURL)
					controlTooltip = controlDisplay
				}
				settingsRow(c, p, text("ControlServer"), controlDetail, func() {
					ui.Text(c, controlDisplay).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(260).Tooltip(controlTooltip)
				})
			}
		})
	}
}

// serverErrorRow keeps a failure inside the card whose control caused it, next
// to the action instead of after the whole page, with a dismiss control so an
// old error does not linger over later attempts.
func serverErrorRow(c *ui.Context, key string, p uiPalette, tx locales.Messages, message string, onDismiss func()) {
	message = strings.TrimSpace(displayHomeText(message))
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
			closeIcon.standardView(c, p.Danger)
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
	a.server.confirmTitle = title
	a.server.confirmDetail = detail
	a.server.confirmLabel = confirm
	a.server.confirmAction = action
	a.server.confirmOpen = true
	a.invalidateAllWindows()
}
func (a *app) serverConfirmation(c *ui.Context, p uiPalette) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	s := &a.server
	cancel := func() { s.confirmOpen = false; s.confirmAction = nil }
	ui.DialogBase(c.Key("server-confirmation"), &s.confirmOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := adaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 348)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "server-confirmation", sheet, &s.confirmOpen, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			c.OnShortcut(0, ui.KeyEnter, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, s.confirmTitle).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, s.confirmDetail).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				settingsButton(c, "server-confirm-cancel", p, locales.Catalog.Format(a.effectiveLocale(c), "serverCancel", nil)).
					Bind(&s.confirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel).OnShortcut(0, ui.KeyEnter, cancel)
				settingsDangerButton(c, "server-confirm-apply", p, s.confirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					action := s.confirmAction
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
	if a.server.pairTickStop != nil {
		close(a.server.pairTickStop)
		a.server.pairTickStop = nil
	}
}

func (a *app) renderActiveIngressGatewaySection(c *ui.Context, p uiPalette, card ui.Color, first bool) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, selectedColor, _, _, popupColor := settingsSurfacesFor(t)
	_, label, route, rttMs, connected := a.activeGatewaySummary()
	a.gw.mu.RLock()
	switching := a.gw.switching
	switchErr := a.gw.switchErr
	a.gw.mu.RUnlock()

	dotColor := p.Danger
	detail := tx.GatewayIngressDisconnected()
	switch {
	case switching:
		dotColor = p.Warning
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
	}

	opts := a.ingressGatewayCandidates(tx)
	settingsHeading(c, p, tx.GatewayIngressTitle(), first)
	settingsCard(c, card, func() {
		ui.Row(c.Key("active-ingress-gateway-row")).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), switching, a.agentMotionDisabled(c))
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				title := label
				if !connected && !switching {
					title = tx.GatewayIngressTitle()
				}
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
			})
			if len(opts) > 1 {
				btnLabel := tx.GatewayIngressSwitch()
				if switching {
					btnLabel = tx.GatewayIngressSwitching()
				}
				btn := settingsButton(c, "ingress-gateway-switch", p, btnLabel).Disabled(switching)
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
								} else if touchHover(c, row) {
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
										copiedIcon.standardView(c, p.Accent).Shrink(0)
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
		})
		if switchErr != "" {
			settingsRule(c, p)
			serverErrorRow(c, "ingress-gateway-err", p, tx, switchErr, func() {
				a.gw.mu.Lock()
				a.gw.switchErr = ""
				a.gw.mu.Unlock()
				a.invalidateAllWindows()
			})
		}
	})
}

func (a *app) mobileKeepAliveCard(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	settingsCard(c, card, func() {
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := a.mobileKeepAliveSnapshot(); st.LastError != "" && a.prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		settingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			settingsSwitchKeyed(c.Key("mobile-background-keepalive"), &a.prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(a.preferencesChanged)
		})
	})
}

func (a *app) mobileDeviceStatusSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	settingsHeading(c, p, tx.ServerThisDeviceHeading(), true)
	settingsCard(c, card, func() {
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
		settingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
			if cloudSt.State == "available" || cloudSt.State == "temporarily_unavailable" {
				settingsButton(c, "mobile-icloud-sync", p, tx.ServerICloudSyncNow()).
					Disabled(cloudSyncing).
					OnClick(a.triggerCloudMeshSync)
			}
		})

		// Cross-Network P2P (Iroh) readiness
		settingsRule(c, p)
		p2pDetail := tx.ServerP2PDeviceReady()
		if info, active := kongd.SharedIrohClientStatus(); active && info.RelayURL != "" {
			p2pDetail = tx.ServerP2PRelayFmt(a.formatIrohRelayDisplay(info.RelayURL))
		}
		settingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			settingsButton(c, "mobile-p2p-diagnose", p, tx.ServerP2PDiagnose()).
				OnClick(a.openP2PDiagnostics)
		})
	})
}

func (a *app) mobileNetworkAdvancedSubpage(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	settingsHeading(c, p, tx.DevicesNetworkAdvancedHeading(), true)
	settingsCard(c, card, func() {
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := a.mobileKeepAliveSnapshot(); st.LastError != "" && a.prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		settingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			settingsSwitchKeyed(c.Key("mobile-background-keepalive"), &a.prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(a.preferencesChanged)
		})
		settingsRule(c, p)
		a.renderPersonalIrohRelaysSection(c, p, "mobile-iroh", false)
	})
}

func (a *app) createServerPairing() {
	gen := a.server.gen
	a.server.pairedConfirmClient = ""
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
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
			a.server.pairTargetServerID = localServerID
			a.server.pairing = pair
			a.server.qr = bitmap
			a.server.pairedConfirmClient = ""
			a.server.pairOpen = true
			a.startPairCountdownLocked(pair.ExpiresAt)
			a.invalidateAllWindows()
		})
		return nil
	})
}

func (a *app) startPairCountdownLocked(exp time.Time) {
	if !a.runtimeReady {
		return
	}
	stopCh := make(chan struct{})
	a.server.pairTickStop = stopCh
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
	wasConfirmed := a.server.pairedConfirmClient != ""
	targetID := a.server.pairTargetServerID
	a.stopPairCountdownLocked()
	a.server.pairOpen = false
	a.server.pairTargetServerID = ""
	a.server.qr = nil
	a.server.pairedConfirmClient = ""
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
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error { return client.CancelPairing(ctx) })
}

func formatSixDigitPIN(pin string) string {
	p := strings.TrimSpace(pin)
	if len(p) == 6 {
		return p[:3] + " " + p[3:]
	}
	return p
}

func (a *app) serverPairingDialog(c *ui.Context, p uiPalette) {
	s := &a.server
	if !s.pairOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)

	dismiss := func() {
		a.cancelServerPairing()
	}

	ui.DialogBase(c.Key("server-pairing-modal"), &s.pairOpen, func(backdrop, panel ui.Element) {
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "server-pairing-modal", sheet, &s.pairOpen, dismiss, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)

			if s.pairedConfirmClient != "" {
				ui.Column(c).FillWidth().Padding(12, 8).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(22).Background(p.Success.Alpha(.16)).Center().Children(func() {
						copiedIcon.standardView(c, p.Success)
					})
					ui.Text(c, tx.PairModalSuccessTitle()).FontSize(16).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
					ui.Text(c, tx.PairModalSuccessBody(s.pairedConfirmClient)).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
					settingsPrimaryButton(c, "pair-modal-done", p, tx.PairModalDone()).FillWidth().Height(34).OnClick(dismiss)
				})
				return
			}

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PairModalTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PairModalSubtitle()).FontSize(12).TextColor(p.Muted)
			})

			rem := time.Until(s.pairing.ExpiresAt)
			valid := s.qr != nil && rem > 0
			regenerate := func() {
				if targetID := normalizeServerID(s.pairTargetServerID); targetID != localServerID {
					a.remoteServerCreatePairing(targetID)
					return
				}
				a.createServerPairing()
			}
			if valid {
				ui.Column(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Padding(10).Radius(12).Background(ui.Hex("#ffffff")).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Image(c, s.qr).Size(196, 196).Radius(6)
					})
					if s.pairing.PIN != "" {
						ui.Column(c).FillWidth().Padding(10, 14).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.PairModalPINLabel()).FontSize(11).TextColor(p.Muted)
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Text(c, formatSixDigitPIN(s.pairing.PIN)).FontSize(26).FontWeight(700).Font(a.monoFontFamily()).TextColor(p.Text)
								services := c.Services()
								pinCopyLbl := tx.PairModalCopyPIN()
								if time.Now().Before(s.pairCopyPINUntil) {
									pinCopyLbl = tx.ServerCopied()
								}
								settingsButton(c, "pair-modal-copy-pin", p, pinCopyLbl).Height(26).OnClick(func() {
									services.WriteClipboard(s.pairing.PIN)
									s.pairCopyPINUntil = time.Now().Add(2 * time.Second)
									a.invalidateAllWindows()
								})
							})
						})
					}
					if s.pairing.Code != "" {
						services := c.Services()
						tokLabel := tx.PairModalCopyToken()
						if time.Now().Before(s.pairCopyTokenUntil) {
							tokLabel = tx.ServerCopied()
						}
						settingsPrimaryButton(c, "pair-modal-copy-token", p, tokLabel).FillWidth().Height(32).OnClick(func() {
							services.WriteClipboard(s.pairing.Code)
							s.pairCopyTokenUntil = time.Now().Add(2 * time.Second)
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
					settingsPrimaryButton(c, "pair-modal-regen", p, tx.PairModalRegenerate()).Height(32).OnClick(regenerate)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if valid {
					settingsButton(c, "pair-modal-regen", p, tx.PairModalRegenerate()).Height(30).OnClick(regenerate)
				}
				settingsButton(c, "server-pair-cancel", p, tx.ServerCancel()).Height(30).OnClick(dismiss)
			})
		})
	})
}
func (a *app) restartServerAsync() {
	a.server.restartRequested = true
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

// serverStopDetail warns how many live sessions the stop will interrupt.
func (a *app) serverStopDetail() string {
	tx := a.msg()
	if n := a.server.status.ScreenViewers; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.server.status.ControlLeases; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := max(a.runningSessionCount(), a.server.status.ActiveTurns); n > 0 {
		return tx.ServerStopDetailActive(n)
	}
	return tx.ServerStopDetail()
}

func (a *app) confirmStopServer() {
	tx := a.msg()
	a.confirmServerAction(tx.ServerStopTitle(), a.serverStopDetail(), tx.ServerStopConfirm(), a.stopServerAsync)
}
func (a *app) confirmRestartServer() {
	tx := a.msg()
	a.confirmServerAction(tx.ServerRestartTitle(), a.serverStopDetail(), tx.ServerRestartConfirm(), a.restartServerAsync)
}

func serverIdentityRow(c *ui.Context, p uiPalette, title, detail string, badgeBg ui.Color, control func()) {
	t := c.Theme()
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(30, 30).Radius(8).Background(badgeBg).Border(1, t.Text.Alpha(.08)).Center().Children(func() { tailnetIcon.standardView(c, p.Muted) })
		ui.Column(c).Grow(1).Children(func() { settingsRow(c, p, title, detail, control) })
	})
}

func (a *app) runServerMain(fn func()) {
	if a.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) openServerExternalURL(rawURL string) error {
	if a.server.openExternalURL != nil {
		return a.server.openExternalURL(rawURL)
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

func normalizeTailscaleTag(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "tag:") {
		s = "tag:" + s[4:]
	} else {
		s = "tag:" + s
	}
	if len(s) <= 4 {
		return "", false
	}
	name := s[4:]
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return "", false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
			return "", false
		}
	}
	return s, true
}

func appendTailscaleTags(existingRaw, rawInput string, onlyOnDelimiter bool) (nextRaw string, remaining string, changed bool, invalid bool) {
	tags := parseDisplayTags(existingRaw)
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		seen[tag] = struct{}{}
	}
	hasDelim := strings.ContainsAny(rawInput, ",; \t\n")
	if onlyOnDelimiter && !hasDelim {
		return strings.Join(tags, ","), rawInput, false, false
	}
	var toks []string
	var tail string
	if onlyOnDelimiter {
		// Commit every complete token before the last delimiter; keep any partial token typed after it.
		lastDelim := strings.LastIndexAny(rawInput, ",; \t\n")
		head := rawInput[:lastDelim]
		tail = rawInput[lastDelim+1:]
		toks = strings.FieldsFunc(head, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
	} else {
		toks = strings.FieldsFunc(rawInput, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
	}
	for _, tok := range toks {
		norm, ok := normalizeTailscaleTag(tok)
		if !ok {
			return strings.Join(tags, ","), rawInput, changed, true
		}
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			tags = append(tags, norm)
			changed = true
		}
	}
	return strings.Join(tags, ","), tail, changed, false
}

func removeTailscaleTag(existingRaw, target string) string {
	tags := parseDisplayTags(existingRaw)
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag != target {
			out = append(out, tag)
		}
	}
	return strings.Join(out, ",")
}

func tailscaleTagsMatch(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	setA := make(map[string]struct{}, len(a))
	for _, item := range a {
		setA[item] = struct{}{}
	}
	for _, item := range b {
		if _, ok := setA[item]; !ok {
			return false
		}
	}
	return true
}

func (a *app) renderTailscaleTagChips(c *ui.Context, p uiPalette, trackColor ui.Color, tx locales.Messages, keyPrefix string, tags []string, disabled bool, onRemove func(string)) {
	t := c.Theme()
	if len(tags) == 0 {
		return
	}
	ui.Row(c.Key(keyPrefix + "-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		for _, tag := range tags {
			tagVal := tag
			ui.Row(c.Key(keyPrefix+"-chip-"+tagVal)).Height(24).Radius(6).Padding(0, 4, 0, 8).Gap(4).
				Background(trackColor).Border(1, t.Text.Alpha(.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tagVal).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).SingleLine()
				if !disabled && onRemove != nil {
					rm := ui.ButtonBase(c.Key(keyPrefix+"-rm-"+tagVal)).Size(16, 16).Radius(4).Center().
						Label(tx.ServerTagRemoveTooltipFmt(tagVal)).Tooltip(tx.ServerTagRemoveTooltipFmt(tagVal))
					if rm.Hovered() {
						rm.Background(t.Text.Alpha(.10))
					}
					rm.Children(func() { closeIcon.standardView(c, p.Muted) })
					rm.OnClick(func() { onRemove(tagVal) })
				}
			})
		}
	})
}

func (a *app) renderTailscaleTagInputRow(c *ui.Context, p uiPalette, tx locales.Messages, keyPrefix string, input *string, disabled bool, fieldWidth float32, onAutoCommit func(), onSubmit func()) {
	ui.Row(c.Key(keyPrefix + "-input-row")).Gap(6).AlignItems(ui.Center).Children(func() {
		in := settingsTextField(c, keyPrefix+"-input", input, tx.ServerTags(), tx.ServerTagInputPlaceholder(), fieldWidth).
			Font(a.monoFontFamily()).Disabled(disabled).
			OnChange(func() {
				if onAutoCommit != nil {
					onAutoCommit()
				}
			}).
			OnSubmit(func() {
				if onSubmit != nil {
					onSubmit()
				}
			})
		if fieldWidth <= 0 {
			in.Grow(1).MinWidth(0)
		}
		settingsButton(c, keyPrefix+"-add", p, tx.ServerTagAdd()).
			Height(28).
			Disabled(disabled || strings.TrimSpace(*input) == "").
			OnClick(func() {
				if onSubmit != nil {
					onSubmit()
				}
			})
	})
}

func (a *app) commitMainTailscaleTags(onlyOnDelimiter bool) {
	s := &a.server
	nextRaw, remaining, changed, invalid := appendTailscaleTags(s.draft.AdvertiseTags, s.tagsInput, onlyOnDelimiter)
	s.tagsInput = remaining
	if invalid {
		s.tagsInputErr = a.msg().ServerSignInTagsError()
		a.invalidateAllWindows()
		return
	}
	s.tagsInputErr = ""
	if !changed {
		a.invalidateAllWindows()
		return
	}
	s.draft.AdvertiseTags = nextRaw
	if nextRaw != "" {
		s.draft.RestrictAccount = false
		s.draft.AllowTailnetMembers = true
	}
	a.applyServerSettings()
}

func (a *app) removeMainTailscaleTag(tag string) {
	s := &a.server
	s.tagsInputErr = ""
	nextRaw := removeTailscaleTag(s.draft.AdvertiseTags, tag)
	if nextRaw == s.draft.AdvertiseTags && s.status.Network.SignedIn && len(s.status.Network.Tags) > 0 && s.draft.AdvertiseTags == "" {
		// Initialize draft tags from active network tags when editing live node tags for the first time.
		nextRaw = removeTailscaleTag(strings.Join(s.status.Network.Tags, ","), tag)
	}
	s.draft.AdvertiseTags = nextRaw
	if nextRaw != "" {
		s.draft.RestrictAccount = false
		s.draft.AllowTailnetMembers = true
	}
	a.applyServerSettings()
}

func (a *app) tailscaleMainTagsSection(c *ui.Context, p uiPalette, tx locales.Messages, trackColor ui.Color, disabled bool) {
	s := &a.server
	n := s.status.Network
	tagsDetail := tx.ServerTagsDetailSignedOut()
	if n.SignedIn {
		tagsDetail = tx.ServerTagsDetailSignedIn()
	}
	displayTags := parseDisplayTags(s.draft.AdvertiseTags)
	if len(displayTags) == 0 && !s.draftReady && n.SignedIn && len(n.Tags) > 0 {
		displayTags = n.Tags
	}
	ui.Column(c.Key("server-tags-section")).FillWidth().Padding(9, 0).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ServerTags()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tagsDetail).FontSize(11.5).TextColor(p.Muted)
			})
			a.renderTailscaleTagInputRow(c, p, tx, "server-tags", &s.tagsInput, disabled, 180,
				func() { a.commitMainTailscaleTags(true) },
				func() { a.commitMainTailscaleTags(false) },
			)
		})
		if len(displayTags) == 0 {
			ui.Text(c, tx.ServerNone()).FontSize(11.5).TextColor(p.Muted)
		} else {
			a.renderTailscaleTagChips(c, p, trackColor, tx, "server-tags", displayTags, disabled, a.removeMainTailscaleTag)
		}
		if s.tagsInputErr != "" {
			ui.Text(c, s.tagsInputErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
		if n.SignedIn && len(n.Tags) > 0 && !tailscaleTagsMatch(n.Tags, displayTags) {
			ui.Text(c, tx.ServerTagsPendingSyncFmt(strings.Join(n.Tags, ", "))).FontSize(11.5).TextColor(p.Warning).Selectable()
		}
	})
}

func tailscaleActiveAuthURL(s *serverRuntime) string {
	if u := strings.TrimSpace(s.status.Network.AuthURL); u != "" {
		return u
	}
	return strings.TrimSpace(s.pendingAuthURL)
}

func serverRemoteAddressDetail(tx locales.Messages, s *serverRuntime) string {
	n := s.status.Network
	if n.Address != "" {
		return n.Address
	}
	if !s.connected {
		return tx.ServerAddrWaitingServer()
	}
	if !n.SignedIn {
		return tx.ServerAddrSignInFirst()
	}
	if !s.draft.Serve {
		return tx.ServerAddrNotServing()
	}
	if n.NeedsMachineAuth {
		return tx.ServerTailscaleWaitingApprovalDetail()
	}
	if n.MagicDNSDisabled {
		return tx.ServerAddrMagicDNSDisabled()
	}
	if n.Error == "" {
		return tx.ServerAddrWaitingCert()
	}
	return tx.ServerNotAvailable()
}

func tailscaleStatusPresentation(tx locales.Messages, s *serverRuntime) (title, detail string) {
	n := s.status.Network
	if s.signingOut {
		return tx.ServerTailscaleSigningOutTitle(), tx.ServerTailscaleSigningOutDetail()
	}
	if n.NeedsMachineAuth {
		return tx.ServerTailscaleWaitingApprovalTitle(), tx.ServerTailscaleWaitingApprovalDetail()
	}
	if n.SignedIn {
		identity := strings.TrimSpace(n.LoginName)
		if identity == "" || len(n.Tags) > 0 {
			if dns := strings.TrimSpace(n.DNSName); dns != "" {
				identity = dns
			}
		}
		if identity != "" {
			return tx.ServerSignedIn(), tx.ServerSignedInAs() + " " + identity
		}
		return tx.ServerSignedIn(), ""
	}
	if tailscaleActiveAuthURL(s) != "" {
		if s.browserOpenFailed {
			return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleBrowserOpenFailed()
		}
		return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleReadyDetail()
	}
	if s.signingIn || (s.draft.TailscaleEnabled && s.draft.TailscaleMode != "off" && n.State == "starting") {
		return tx.ServerTailscalePreparingTitle(), tx.ServerTailscalePreparingDetail()
	}
	return tx.ServerTailscaleSignInTitle(), tx.ServerTailscaleSignInSubtitle()
}

func validateTailnetSignInFields(hostname, tags, controlURL string) (normHost, normTags, normControl, errKind string) {
	normHost = strings.ToLower(strings.TrimSpace(hostname))
	if len(normHost) == 0 || len(normHost) > 63 || strings.Trim(normHost, "-") != normHost {
		return "", "", "", "hostname"
	}
	for _, r := range normHost {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return "", "", "", "hostname"
		}
	}

	parsedTags := parseDisplayTags(tags)
	normList := make([]string, 0, len(parsedTags))
	for _, tag := range parsedTags {
		norm, ok := normalizeTailscaleTag(tag)
		if !ok {
			return "", "", "", "tags"
		}
		normList = append(normList, norm)
	}
	normTags = strings.Join(normList, ",")

	trimmedControl := strings.TrimRight(strings.TrimSpace(controlURL), "/")
	if trimmedControl == "" {
		normControl = "https://controlplane.tailscale.com"
	} else {
		u, err := url.Parse(trimmedControl)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", "", "", "control"
		}
		normControl = trimmedControl
	}
	return normHost, normTags, normControl, ""
}

func (a *app) openTailnetSignInSheet() {
	s := &a.server
	s.signInOpen = true
	s.signInHostname = strings.TrimSpace(s.draft.Hostname)
	if s.signInHostname == "" {
		s.signInHostname = "kong-mac"
	}
	s.signInTags = strings.Join(parseDisplayTags(s.draft.AdvertiseTags), ",")
	s.signInTagInput = ""
	if isDefaultTailscaleControlURL(s.draft.ControlURL) {
		s.signInControlURL = ""
	} else {
		s.signInControlURL = strings.TrimSpace(s.draft.ControlURL)
	}
	s.signInAuthKeyOpen = false
	s.signInAuthKey = ""
	s.signInErrKind = ""
	a.invalidateAllWindows()
}

func (a *app) commitSignInTags(onlyOnDelimiter bool) bool {
	s := &a.server
	nextRaw, remaining, _, invalid := appendTailscaleTags(s.signInTags, s.signInTagInput, onlyOnDelimiter)
	s.signInTags = nextRaw
	s.signInTagInput = remaining
	if invalid {
		s.signInErrKind = "tags"
		a.invalidateAllWindows()
		return false
	}
	if s.signInErrKind == "tags" {
		s.signInErrKind = ""
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) submitTailnetSignIn() {
	s := &a.server
	if strings.TrimSpace(s.signInTagInput) != "" {
		if !a.commitSignInTags(false) {
			return
		}
	}
	normHost, normTags, normControl, errKind := validateTailnetSignInFields(s.signInHostname, s.signInTags, s.signInControlURL)
	if errKind != "" {
		s.signInErrKind = errKind
		a.invalidateAllWindows()
		return
	}
	client := s.client
	if !s.connected || client == nil || s.busy {
		return
	}
	authKey := strings.TrimSpace(s.signInAuthKey)
	s.signInOpen = false
	s.signInErrKind = ""
	s.signInAuthKey = ""
	s.lastErr = ""
	s.lastErrScope = serverErrScopeTailscale
	s.signingIn = true
	s.browserOpenFailed = false
	s.pendingAuthURL = ""

	next := s.draft
	next.TailscaleEnabled = true
	next.TailscaleMode = "tsnet"
	next.Serve = true
	next.Hostname = normHost
	next.AdvertiseTags = normTags
	next.ControlURL = normControl
	next.AuthKey = authKey
	if normTags != "" {
		next.RestrictAccount = false
		next.AllowTailnetMembers = true
	} else if !next.AllowTailnetMembers {
		next.RestrictAccount = true
		next.AllowTailnetMembers = false
	}
	persistedDraft := next
	persistedDraft.AuthKey = ""
	s.draft = persistedDraft
	s.settingsDirty = false
	s.settingsQueued = false

	if s.signInCancel != nil {
		s.signInCancel()
	}
	opCtx, opCancel := context.WithTimeout(context.Background(), 30*time.Second)
	s.signInCancel = opCancel
	s.busy = true
	s.statusSeq++
	gen := s.gen
	a.invalidateAllWindows()
	a.syncTrayMenu()

	go func() {
		defer opCancel()
		st, err := client.UpdateSettings(opCtx, next)
		var authURL string
		var browserErr error
		if err == nil {
			if authKey != "" {
				for i := 0; i < 20 && !st.Network.SignedIn && opCtx.Err() == nil; i++ {
					time.Sleep(150 * time.Millisecond)
					if latest, sErr := client.GetStatus(opCtx); sErr == nil {
						st = latest
					}
				}
			} else if !st.Network.SignedIn {
				authURL, err = client.Login(opCtx)
				if err == nil && authURL != "" {
					browserErr = a.openServerExternalURL(authURL)
				}
			}
		}
		a.runServerMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.busy = false
			a.server.signInCancel = nil
			if opCtx.Err() == context.Canceled {
				a.server.signingIn = false
				a.server.pendingAuthURL = ""
				a.server.browserOpenFailed = false
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.server.signingIn = false
				a.server.lastErrScope = serverErrScopeTailscale
				a.server.lastErr = err.Error()
			} else {
				a.acceptServerStatus(st)
				if authURL != "" && !a.server.status.Network.SignedIn {
					a.server.pendingAuthURL = authURL
					a.server.browserOpenFailed = browserErr != nil
				}
			}
			a.flushServerEdits()
			a.refreshServerStatus()
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
}

func (a *app) reopenTailscaleSignIn() {
	s := &a.server
	u := tailscaleActiveAuthURL(s)
	if u == "" {
		return
	}
	err := a.openServerExternalURL(u)
	s.browserOpenFailed = err != nil
	if err != nil {
		s.lastErrScope = serverErrScopeTailscale
		s.lastErr = err.Error()
	} else {
		s.lastErr = ""
	}
	a.invalidateAllWindows()
}

func (a *app) cancelTailscaleSignIn() {
	s := &a.server
	if s.signInCancel != nil {
		s.signInCancel()
		s.signInCancel = nil
	}
	s.signingIn = false
	s.pendingAuthURL = ""
	s.browserOpenFailed = false
	s.lastErr = ""
	s.lastErrScope = serverErrScopeTailscale
	client := s.client
	if client == nil || !s.connected {
		a.invalidateAllWindows()
		return
	}
	gen := s.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := client.Logout(ctx)
		st, stErr := client.GetStatus(ctx)
		a.runServerMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.busy = false
			if err != nil {
				a.server.lastErrScope = serverErrScopeTailscale
				a.server.lastErr = err.Error()
			} else if stErr == nil {
				a.acceptServerStatus(st)
			}
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
	a.invalidateAllWindows()
}

func (a *app) signOutTailscale() {
	a.server.signingOut = true
	a.server.lastErrScope = serverErrScopeTailscale
	gen := a.server.gen
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		err := client.Logout(ctx)
		a.runServerMain(func() {
			if a.server.gen == gen {
				a.server.signingOut = false
			}
		})
		return err
	})
}

func (a *app) retryTailscaleServe() {
	s := &a.server
	s.lastErr = ""
	s.lastErrScope = serverErrScopeServer
	submitted := s.draft
	submitted.TailscaleEnabled = true
	if submitted.TailscaleMode == "" || submitted.TailscaleMode == "off" {
		submitted.TailscaleMode = "tsnet"
	}
	submitted.Serve = true
	s.draft = submitted
	gen := s.gen
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		st, err := client.UpdateSettings(ctx, submitted)
		if err == nil {
			a.runServerMain(func() {
				if a.server.gen == gen {
					a.acceptServerStatus(st)
				}
			})
		}
		return err
	})
}

func (a *app) tailnetSignInErrorText(tx locales.Messages) string {
	switch a.server.signInErrKind {
	case "hostname":
		return tx.ServerSignInHostnameHint()
	case "tags":
		return tx.ServerSignInTagsError()
	case "control":
		return tx.ServerSignInControlError()
	default:
		return ""
	}
}

func (a *app) tailnetSignInDialog(c *ui.Context, p uiPalette) {
	s := &a.server
	if !s.signInOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)

	closeSheet := func() {
		s.signInOpen = false
		s.signInErrKind = ""
		s.signInAuthKey = ""
		s.signInTagInput = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("tailnet-signin-sheet"), &s.signInOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 448)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "tailnet-signin-sheet", sheet, &s.signInOpen, closeSheet, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeSheet)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.ServerTailscaleSignInTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ServerSignInSheetDesc()).FontSize(12).TextColor(p.Muted)
			})

			ui.Scroll(c.Key("tailnet-signin-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					// 1. Hostname
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInHostnameLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						settingsTextField(c, "tailnet-signin-hostname", &s.signInHostname, tx.ServerSignInHostnameLabel(), "kong-mac", 0).
							FillWidth().AutoFocus().
							OnChange(func() {
								if s.signInErrKind == "hostname" {
									s.signInErrKind = ""
								}
							}).
							OnSubmit(a.submitTailnetSignIn)
						ui.Text(c, tx.ServerSignInHostnameHint()).FontSize(11).TextColor(p.Muted)
					})

					// 2. Tags (optional, multi-tag chips)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.ServerTags()).FontSize(12).FontWeight(500).TextColor(p.Text)
						signInTagList := parseDisplayTags(s.signInTags)
						if len(signInTagList) > 0 {
							a.renderTailscaleTagChips(c, p, trackColor, tx, "tailnet-signin-tags", signInTagList, false, func(tag string) {
								s.signInTags = removeTailscaleTag(s.signInTags, tag)
								if s.signInErrKind == "tags" {
									s.signInErrKind = ""
								}
								a.invalidateAllWindows()
							})
						}
						a.renderTailscaleTagInputRow(c, p, tx, "tailnet-signin-tags", &s.signInTagInput, false, 0,
							func() { a.commitSignInTags(true) },
							func() { a.commitSignInTags(false) },
						)
						ui.Text(c, tx.ServerSignInTagsHint()).FontSize(11).TextColor(p.Muted)
					})

					// 3. Control server (optional)
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInControlLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						settingsTextField(c, "tailnet-signin-control", &s.signInControlURL, tx.ServerSignInControlLabel(), "https://controlplane.tailscale.com", 0).
							FillWidth().Font(a.monoFontFamily()).
							OnChange(func() {
								if s.signInErrKind == "control" {
									s.signInErrKind = ""
								}
							}).
							OnSubmit(a.submitTailnetSignIn)
						ui.Text(c, tx.ServerSignInControlHint()).FontSize(11).TextColor(p.Muted)
					})

					// Optional Auth Key disclosure for pre-authenticated / unattended enrollment
					if !s.signInAuthKeyOpen {
						ui.Row(c).FillWidth().Children(func() {
							toggle := ui.ButtonBase(c.Key("tailnet-signin-toggle-authkey")).
								MinHeight(a.touchControlSize(c, 22)).Padding(0, 6).Margin(0, -6).Radius(5).Center().
								Label(tx.ServerSignInUseAuthKey())
							if toggle.Hovered() {
								toggle.Background(p.Hover)
							}
							toggle.Children(func() {
								ui.Text(c, tx.ServerSignInUseAuthKey()).FontSize(11.5).TextColor(p.Muted)
							})
							toggle.OnClick(func() {
								s.signInAuthKeyOpen = true
								a.invalidateAllWindows()
							})
						})
					} else {
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Text(c, tx.ServerAuthKey()).FontSize(12).FontWeight(500).TextColor(p.Text)
							settingsTextField(c, "tailnet-signin-authkey", &s.signInAuthKey, tx.ServerAuthKey(), "tskey-auth-…", 0).
								FillWidth().Password().
								OnSubmit(a.submitTailnetSignIn)
							ui.Text(c, tx.ServerAuthKeyDetail()).FontSize(11).TextColor(p.Muted)
						})
					}

					if errText := a.tailnetSignInErrorText(tx); errText != "" {
						serverErrorRow(c, "tailnet-signin-error", p, tx, errText, func() {
							s.signInErrKind = ""
							a.invalidateAllWindows()
						})
					}
				})
			})

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				settingsButton(c, "tailnet-signin-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeSheet)
				settingsPrimaryButton(c, "tailnet-signin-submit", p, tx.ServerSignIn()).
					MinHeight(btnH).
					Disabled(s.busy || strings.TrimSpace(s.signInHostname) == "").
					OnClick(a.submitTailnetSignIn)
			})
		})
	})
}
