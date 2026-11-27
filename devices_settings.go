package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// deviceNodeView unifies ingress-node and remote-node state + actions so the
// Devices & Network page renders a single consistent layout for every mesh node.
type deviceNodeView struct {
	serverID        string
	isIngress       bool
	isLocalUnix     bool
	heading         string
	serverTitle     string
	connected       bool
	connecting      bool
	stopping        bool
	disabled        bool
	status          kongd.ServerStatus
	draft           *kongd.ServerSettings
	lastErr         string
	lastErrScope    string
	clearErr        func()
	pairView        deviceNodePairView
	onApplySettings func(next kongd.ServerSettings)
	onMarkDirty     func()
	tsView          deviceNodeTailscaleView
}

type deviceNodePairView struct {
	canPair          bool
	onPair           func()
	pairedClients    []kongd.PairedClientSummary
	selfPairedID     string
	onRevokePaired   func(dev kongd.PairedClientSummary, devLbl string)
	onSetDevicePerms func(devID string, view, ctrl bool)
}

type deviceNodeTailscaleView struct {
	tsSigningIn    bool
	tsSigningOut   bool
	tsAuthURL      string
	tsStatusTitle  string
	tsStatusDetail string
	onTSSignIn     func()
	onTSSignOut    func()
	onTSReopen     func()
	onTSCancel     func()
	p2pProbing     bool
	p2pProbe       p2p.ProbeResult
	onProbeP2P     func()
}

func (a *app) buildDeviceNodeView(c *ui.Context, tx locales.Messages, target string) deviceNodeView {
	sid := normalizeServerID(target)
	if sid == localServerID {
		return a.buildIngressDeviceNodeView(c, tx)
	}
	return a.buildRemoteDeviceNodeView(tx, sid)
}

func (a *app) confirmResetSharedICloud(tx locales.Messages, devLbl string, apply func()) {
	a.confirmServerAction(
		tx.DevicesPairedReset()+" — "+devLbl,
		tx.DevicesPairedResetICloudDetail(),
		tx.DevicesPairedReset(),
		apply,
	)
}

func (a *app) buildIngressDeviceNodeView(c *ui.Context, tx locales.Messages) deviceNodeView {
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	s := &a.server
	if !s.prefsSync.clientSyncedKnown {
		s.prefsSync.clientSynced = a.prefs.Server
		s.prefsSync.clientSyncedKnown = true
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
	selfPairedID := ""
	if s.status.You != nil {
		selfPairedID = strings.TrimSpace(s.status.You.PairedClientID)
	}
	tsTitle, tsDetail := tailscaleStatusPresentation(tx, s)
	if s.status.Network.ActiveTailscaleMode == "tailscaled" && s.status.Network.SignedIn {
		tsTitle = tx.ServerTailscaleAutoAdopted()
	}
	return deviceNodeView{
		serverID:     localServerID,
		isIngress:    true,
		isLocalUnix:  isLocalUnix,
		heading:      heading,
		serverTitle:  serverTitle,
		connected:    s.connected || hasBackend,
		connecting:   s.connecting,
		stopping:     s.confirmModal.stopping,
		disabled:     !(s.connected || hasBackend) || s.confirmModal.busy || s.confirmModal.stopping,
		status:       s.status,
		draft:        &s.prefsSync.draft,
		lastErr:      s.lastErr,
		lastErrScope: s.lastErrScope,
		clearErr:     func() { s.lastErr = ""; a.invalidateAllWindows() },
		onApplySettings: func(next kongd.ServerSettings) {
			s.prefsSync.draft = next
			a.applyServerSettings()
		},
		onMarkDirty: func() { s.prefsSync.settingsDirty = true },
		pairView: deviceNodePairView{
			canPair:       a.canPairServer(),
			onPair:        a.createServerPairing,
			pairedClients: paired,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(dev kongd.PairedClientSummary, devLbl string) {
				apply := func() {
					a.server.lastErrScope = serverErrScopeServer
					a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
						remaining, err := client.RevokePairedClient(ctx, dev.ID)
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
				}
				if dev.IsSharedICloud() {
					a.confirmResetSharedICloud(tx, devLbl, apply)
					return
				}
				a.confirmServerAction(text("Revoke")+" — "+devLbl, tx.ServerRevokeConfirmDetail(devLbl), text("Revoke"), apply)
			},
		},
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    s.tsSignIn.signingIn,
			tsSigningOut:   s.tsSignIn.signingOut,
			tsAuthURL:      tailscaleActiveAuthURL(s),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     a.openTailnetSignInSheet,
			onTSSignOut: func() {
				a.confirmServerAction(text("SignOutTitle"), text("SignOutDetail"), text("SignOutConfirm"), a.signOutTailscale)
			},
			onTSReopen: a.reopenTailscaleSignIn,
			onTSCancel: a.cancelTailscaleSignIn,
			p2pProbing: s.p2pDiag.p2pProbing,
			p2pProbe:   s.p2pDiag.p2pProbe,
			onProbeP2P: a.probeP2PAsync,
		},
	}
}

func (a *app) buildRemoteDeviceNodeView(tx locales.Messages, sid string) deviceNodeView {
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
		serverID:     sid,
		isIngress:    false,
		isLocalUnix:  false,
		heading:      devLabel,
		serverTitle:  devLabel + " · Kong Server",
		connected:    conn.connected,
		connecting:   conn.connecting,
		stopping:     false,
		disabled:     !conn.connected || st.formState.busy,
		status:       st.status,
		draft:        &st.formState.draft,
		lastErr:      st.lastErr,
		lastErrScope: st.formState.lastErrScope,
		clearErr:     func() { st.lastErr = ""; a.invalidateAllWindows() },
		onApplySettings: func(next kongd.ServerSettings) {
			a.applyRemoteServerSettings(sid, next, false)
		},
		onMarkDirty: func() { st.formState.settingsDirty = true },
		pairView: deviceNodePairView{
			canPair:       conn.connected && !st.formState.busy,
			onPair:        func() { a.remoteServerCreatePairing(sid) },
			pairedClients: st.srvConn.pairedClients,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(dev kongd.PairedClientSummary, devLbl string) {
				if dev.IsSharedICloud() {
					a.confirmResetSharedICloud(tx, devLbl, func() {
						a.remoteServerRevokePairedClient(sid, dev.ID, true)
					})
					return
				}
				a.remoteServerRevokePairedClient(sid, dev.ID, false)
			},
			onSetDevicePerms: func(devID string, view, ctrl bool) {
				a.remoteServerSetDevicePermissions(sid, devID, view, ctrl)
			},
		},
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    st.formState.signingIn,
			tsSigningOut:   st.formState.signingOut,
			tsAuthURL:      strings.TrimSpace(st.formState.pendingAuthURL),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     func() { a.remoteServerLoginTailscale(sid) },
			onTSSignOut:    func() { a.remoteServerLogoutTailscale(sid, false) },
			p2pProbing:     st.p2pProbing,
			p2pProbe:       st.p2pProbe,
			onProbeP2P:     func() { a.remoteServerProbeP2P(sid) },
		},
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
						b := ui.ButtonBase(c.Key("server-info")).Size(18, 18).Radius(9).Center().Label(text("Information")).Tooltip(text("Information")).OnClick(func() { s.pairModal.infoOpen = !s.pairModal.infoOpen })
						if b.Hovered() || s.pairModal.infoOpen {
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
						panel := ui.Popover(c, b, &s.pairModal.infoOpen, func() {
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
					Disabled(!m.pairView.canPair).
					OnClick(m.pairView.onPair)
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
			if s.domainUpd.updatePending {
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
				enrolling := !n.SignedIn && !m.tsView.tsSigningOut && (m.tsView.tsAuthURL != "" || m.tsView.tsSigningIn || (m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off" && n.State == "starting"))
				serverIdentityRow(c, p, m.tsView.tsStatusTitle, m.tsView.tsStatusDetail, trackColor, func() {
					switch {
					case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
						if len(n.TailscaleAddresses) > 0 {
							ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(220)
						}
					case m.tsView.tsSigningOut:
						settingsButton(c, "server-signout-"+m.serverID, p, text("SignOut")).Disabled(true)
					case n.SignedIn || n.NeedsMachineAuth:
						settingsButton(c, "server-signout-"+m.serverID, p, text("SignOut")).Disabled(m.disabled).OnClick(m.tsView.onTSSignOut)
					case enrolling && m.tsView.onTSCancel != nil:
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if m.tsView.tsAuthURL != "" && m.tsView.onTSReopen != nil {
								settingsPrimaryButton(c, "server-signin-reopen", p, tx.ServerTailscaleReopen()).
									Tooltip(tx.ServerTailscaleReopenTooltip()).
									Disabled(!m.connected || m.stopping).
									OnClick(m.tsView.onTSReopen)
							}
							settingsButton(c, "server-signin-cancel", p, text("Cancel")).
								Tooltip(tx.ServerTailscaleCancelSignInTooltip()).
								Disabled(!m.connected || m.stopping).
								OnClick(m.tsView.onTSCancel)
						})
					default:
						settingsPrimaryButton(c, "server-signin-"+m.serverID, p, tx.ServerTailscaleSignInAction()).
							Disabled(m.disabled || m.tsView.tsSigningIn).
							OnClick(m.tsView.onTSSignIn)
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
		settingsDrillRow(c, "devices-open-paired-"+m.serverID, p, text("PairedDevices"), "", tx.DevicesPairedCountFmt(len(m.pairView.pairedClients)), func() {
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

func (a *app) resolvePeerLabelByHostID(hostID string) string {
	cleanID := strings.TrimSpace(hostID)
	if cleanID == "" {
		return ""
	}
	for _, n := range a.meshNodesSnapshot() {
		if strings.EqualFold(strings.TrimSpace(n.HostID), cleanID) && strings.TrimSpace(n.Label) != "" {
			return strings.TrimSpace(n.Label)
		}
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	for _, h := range a.gw.hosts {
		if strings.EqualFold(strings.TrimSpace(h.HostID), cleanID) && strings.TrimSpace(h.Label) != "" {
			return strings.TrimSpace(h.Label)
		}
	}
	return ""
}

func (a *app) pairedClientDisplayLabel(tx locales.Messages, device kongd.PairedClientSummary) string {
	if device.IsSharedICloud() {
		return tx.RemoteHostICloudDevices()
	}
	raw := strings.TrimSpace(device.Label)
	if strings.HasPrefix(strings.ToLower(raw), "kongd-peer:") {
		hostID := strings.TrimSpace(raw[len("kongd-peer:"):])
		if resolved := a.resolvePeerLabelByHostID(hostID); resolved != "" {
			return resolved
		}
	}
	if raw != "" {
		return raw
	}
	return device.ID
}

func pairedClientSubtitle(tx locales.Messages, device kongd.PairedClientSummary) string {
	source := tx.DevicesPairedSourceManual()
	switch {
	case device.IsSharedICloud():
		source = tx.DevicesPairedSourceICloudShared()
	case strings.TrimSpace(device.ICloudPeerID) != "" || strings.EqualFold(strings.TrimSpace(device.Kind), "icloud"):
		source = tx.DevicesPairedSourceICloudLegacy()
	}
	timePart := ""
	switch {
	case !device.LastSeenAt.IsZero():
		timePart = tx.DevicesPairedLastUsedFmt(device.LastSeenAt.Local().Format("2006-01-02 15:04"))
	case !device.CreatedAt.IsZero():
		timePart = tx.DevicesPairedAddedFmt(device.CreatedAt.Local().Format("2006-01-02 15:04"))
	}
	if timePart == "" {
		return source
	}
	return source + " · " + timePart
}

func (a *app) nodePairedDevicesSubpage(c *ui.Context, p uiPalette, card ui.Color, m deviceNodeView) {
	tx := a.tx(c)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	rhText := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil) }

	settingsCard(c, card, func() {
		if len(m.pairView.pairedClients) == 0 {
			ui.Row(c).FillWidth().Padding(14, 0).Children(func() {
				ui.Text(c, tx.DevicesPairedCountFmt(0)).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}
		for i, dev := range m.pairView.pairedClients {
			device := dev
			if i > 0 {
				settingsRule(c, p)
			}
			lbl := a.pairedClientDisplayLabel(tx, device)
			if m.pairView.selfPairedID != "" && device.ID == m.pairView.selfPairedID {
				lbl = lbl + " · " + tx.SettingsRemoteThisDeviceBadge()
			}
			sub := pairedClientSubtitle(tx, device)
			actionLabel := text("Revoke")
			if device.IsSharedICloud() {
				actionLabel = tx.DevicesPairedReset()
			}
			settingsRow(c, p, lbl, sub, func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					if a.targetSupportsRemoteDesktop(m.serverID) {
						if m.pairView.onSetDevicePerms == nil {
							a.remoteHostDeviceControls(c, p, device)
						} else {
							viewVal := device.HostScreenView
							ctrlVal := device.HostDesktopControl
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rhText("AllowView")).FontSize(11.5).TextColor(p.Muted)
								settingsSwitchKeyed(c.Key("node-paired-view-"+m.serverID+"-"+device.ID), &viewVal).
									Disabled(m.disabled).
									OnChange(func() {
										m.pairView.onSetDevicePerms(device.ID, viewVal, ctrlVal && viewVal)
									})
							})
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rhText("AllowControl")).FontSize(11.5).TextColor(p.Muted)
								settingsSwitchKeyed(c.Key("node-paired-ctrl-"+m.serverID+"-"+device.ID), &ctrlVal).
									Disabled(m.disabled).
									OnChange(func() {
										m.pairView.onSetDevicePerms(device.ID, viewVal || ctrlVal, ctrlVal)
									})
							})
						}
					}
					settingsDangerButton(c, "server-revoke-paired-"+m.serverID+"-"+device.ID, p, actionLabel).
						Disabled(m.disabled).
						OnClick(func() {
							m.pairView.onRevokePaired(device, lbl)
						})
				})
			})
		}
	})
	settingsFootnote(c, p, tx.DevicesPairedFootnote())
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
					if m.tsView.p2pProbing {
						probeLbl = tx.ServerP2PRefreshing()
					}
					settingsButton(c, "server-p2p-probe-"+m.serverID, p, probeLbl).
						Disabled(m.disabled || m.tsView.p2pProbing).
						OnClick(m.tsView.onProbeP2P)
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
			if len(m.tsView.p2pProbe.RelayProbes) > 0 {
				for _, pr := range m.tsView.p2pProbe.RelayProbes {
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
						if m.tsView.p2pProbe.HolePunchReady {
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
					if time.Now().Before(s.pairModal.copiedUntil) {
						label = text("Copied")
						icon = copiedIcon
					}
					services := c.Services()
					settingsIconButton(c, "server-copy-remote-address", p, label, icon).Tooltip(label).OnClick(func() {
						services.WriteClipboard(address)
						s.pairModal.copiedUntil = time.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				})
			} else if address == "" && len(n.LANAddresses) == 0 {
				settingsRule(c, p)
				settingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
					if s.connected && n.SignedIn && s.prefsSync.draft.Serve && (n.MagicDNSDisabled || n.Error != "") {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if n.MagicDNSDisabled && isDefaultTailscaleControlURL(s.prefsSync.draft.ControlURL) {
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
