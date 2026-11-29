package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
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
	status          kongproto.ServerStatus
	draft           *kongproto.ServerSettings
	lastErr         string
	lastErrScope    string
	clearErr        func()
	pairView        deviceNodePairView
	onApplySettings func(next kongproto.ServerSettings)
	onMarkDirty     func()
	tsView          deviceNodeTailscaleView
}

type deviceNodePairView struct {
	canPair          bool
	onPair           func()
	pairedClients    []kongproto.PairedClientSummary
	selfPairedID     string
	onRevokePaired   func(dev kongproto.PairedClientSummary, devLbl string)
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
	paired := append([]kongproto.PairedClientSummary(nil), a.gw.pairedClients...)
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
		onApplySettings: func(next kongproto.ServerSettings) {
			s.prefsSync.draft = next
			a.applyServerSettings()
		},
		onMarkDirty: func() { s.prefsSync.settingsDirty = true },
		pairView: deviceNodePairView{
			canPair:       a.canPairServer(),
			onPair:        a.createServerPairing,
			pairedClients: paired,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(dev kongproto.PairedClientSummary, devLbl string) {
				apply := func() {
					a.server.lastErrScope = serverErrScopeServer
					a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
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
		onApplySettings: func(next kongproto.ServerSettings) {
			a.applyRemoteServerSettings(sid, next, false)
		},
		onMarkDirty: func() { st.formState.settingsDirty = true },
		pairView: deviceNodePairView{
			canPair:       conn.connected && !st.formState.busy,
			onPair:        func() { a.remoteServerCreatePairing(sid) },
			pairedClients: st.srvConn.pairedClients,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(dev kongproto.PairedClientSummary, devLbl string) {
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

func (a *app) renderDevicesNodeHeaderRow(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, text func(string) string) {
	t := c.Theme()
	ui.Row(c).Padding(12, 0).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Image(c, kit.KubaiIcon("devices")).Size(34, 34).Shrink(0)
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
				kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), m.stopping || m.connecting, a.agentMotionDisabled(c))
				ui.Text(c, subtitle).FontSize(11.5).TextColor(p.Muted)
				if m.isIngress {
					s := &a.server
					b := ui.ButtonBase(c.Key("server-info")).Size(18, 18).Radius(9).Center().Label(text("Information")).Tooltip(text("Information")).OnClick(func() { s.pairModal.infoOpen = !s.pairModal.infoOpen })
					if b.Hovered() || s.pairModal.infoOpen {
						b.Background(t.Text.Alpha(.08))
					}
					b.Children(func() { kit.InfoIcon.StandardView(c, p.Muted) })
					infoRows := [][2]string{
						{text("RunningVersion"), s.status.Version},
						{text("AfterRestart"), kongproto.Version},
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
			kit.SettingsPrimaryButton(c, "server-pair-"+m.serverID, p, tx.ServerPairNewDevice()).
				Disabled(!m.pairView.canPair).
				OnClick(m.pairView.onPair)
			if m.isLocalUnix {
				if m.connected {
					kit.SettingsDangerButton(c, "server-stop", p, text("Stop")).Disabled(m.disabled).OnClick(a.confirmStopServer)
				} else {
					kit.SettingsPrimaryButton(c, "server-start", p, text("Start")).Disabled(m.connecting || m.stopping).OnClick(a.connectServerAsync)
				}
			}
		})
	})
}

func (a *app) renderDevicesNodeTailscaleRows(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, trackColor ui.Color, text func(string) string) {
	if !a.targetSupportsTailscale(m.serverID) {
		return
	}
	n := m.status.Network
	modeIdx := 0
	if !m.draft.TailscaleEnabled || m.draft.TailscaleMode == "off" {
		modeIdx = 1
	}
	kit.SettingsRule(c, p)
	kit.SettingsRow(c, p, "Tailscale", "", func() {
		kit.SettingsSegmented(c, "node-ts-mode-"+m.serverID, kit.MotionMode(a.motion), &modeIdx, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeOff()).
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

	if modeIdx != 0 {
		return
	}
	kit.SettingsRule(c, p)
	enrolling := !n.SignedIn && !m.tsView.tsSigningOut && (m.tsView.tsAuthURL != "" || m.tsView.tsSigningIn || (m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off" && n.State == "starting"))
	serverIdentityRow(c, p, m.tsView.tsStatusTitle, m.tsView.tsStatusDetail, trackColor, func() {
		switch {
		case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
			if len(n.TailscaleAddresses) > 0 {
				ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(220)
			}
		case m.tsView.tsSigningOut:
			kit.SettingsButton(c, "server-signout-"+m.serverID, p, text("SignOut")).Disabled(true)
		case n.SignedIn || n.NeedsMachineAuth:
			kit.SettingsButton(c, "server-signout-"+m.serverID, p, text("SignOut")).Disabled(m.disabled).OnClick(m.tsView.onTSSignOut)
		case enrolling && m.tsView.onTSCancel != nil:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if m.tsView.tsAuthURL != "" && m.tsView.onTSReopen != nil {
					kit.SettingsPrimaryButton(c, "server-signin-reopen", p, tx.ServerTailscaleReopen()).
						Tooltip(tx.ServerTailscaleReopenTooltip()).
						Disabled(!m.connected || m.stopping).
						OnClick(m.tsView.onTSReopen)
				}
				kit.SettingsButton(c, "server-signin-cancel", p, text("Cancel")).
					Tooltip(tx.ServerTailscaleCancelSignInTooltip()).
					Disabled(!m.connected || m.stopping).
					OnClick(m.tsView.onTSCancel)
			})
		default:
			kit.SettingsPrimaryButton(c, "server-signin-"+m.serverID, p, tx.ServerTailscaleSignInAction()).
				Disabled(m.disabled || m.tsView.tsSigningIn).
				OnClick(m.tsView.onTSSignIn)
		}
	})
}

func (a *app) renderDevicesPrimaryNodeCard(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, m deviceNodeView, text func(string) string) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
	n := m.status.Network
	kit.SettingsHeading(c, p, m.heading, true)
	kit.SettingsCard(c, card, func() {
		a.renderDevicesNodeHeaderRow(c, p, tx, m, text)
		if m.lastErr != "" && m.lastErrScope == serverErrScopeServer {
			kit.SettingsRule(c, p)
			serverErrorRow(c, "server-error-server-"+m.serverID, p, a.msg(), m.lastErr, m.clearErr)
		}
		if m.isLocalUnix {
			s := &a.server
			available := m.connected && ((s.status.Version != "" && s.status.Version != kongproto.Version) || s.status.APIRevision < kongproto.APIRevision)
			if s.domainUpd.updatePending {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, text("UpdatePending"), text("UpdatePendingDetail"), func() {
					kit.SettingsPrimaryButton(c, "server-update-pending", p, text("Update")).Disabled(m.disabled).OnClick(a.openServerUpdatePrompt)
				})
			} else if available {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, text("UpdateAvailable"), text("UpdateDetail"), func() {
					kit.SettingsPrimaryButton(c, "server-update", p, text("Update")).Disabled(m.disabled).OnClick(a.confirmRestartServer)
				})
			}
		}
		if m.isIngress && (runtime.GOOS == "darwin" || runtime.GOOS == "ios") {
			kit.SettingsRule(c, p)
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
					kit.SettingsButton(c, "server-icloud-sync", p, tx.ServerICloudSyncNow()).
						Disabled(cloudSyncing).
						OnClick(a.triggerCloudMeshSyncAndPublish)
				}
			})
		}

		a.renderDevicesNodeTailscaleRows(c, p, tx, m, trackColor, text)

		if n.SmallMTUWarning {
			mtuParts := make([]string, 0, len(n.SmallMTUInterfaces))
			for _, iface := range n.SmallMTUInterfaces {
				mtuParts = append(mtuParts, fmt.Sprintf("%s (MTU %s)", iface.Name, strconv.Itoa(iface.MTU)))
			}
			smallMTUText := tx.ServerSmallMTUWarning(strings.Join(mtuParts, ", "), strconv.Itoa(n.SmallMTURequired), strconv.Itoa(n.SmallMTURecommended))
			ui.Row(c.Key("server-mtu-warning-"+m.serverID)).FillWidth().Padding(8, 0, 4, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.Warning)
				ui.Text(c, smallMTUText).FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0).Selectable()
			})
		}
		if m.lastErr != "" && m.lastErrScope == serverErrScopeTailscale {
			kit.SettingsRule(c, p)
			serverErrorRow(c, "server-error-tailscale-"+m.serverID, p, a.msg(), m.lastErr, m.clearErr)
		}
		if netErr := m.status.Network.Error; netErr != "" && netErr != m.lastErr {
			serverErrorRow(c, "server-error-network-"+m.serverID, p, a.msg(), netErr, nil)
		}
	})
}

func (a *app) devicesSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	target := a.effectiveSettingsTarget()
	if target == localServerID && !a.isDesktopPlatform() && !a.hasControlBackendFor(localServerID) {
		if a.settings.Nav.Subpage == "network_advanced" {
			a.mobileNetworkAdvancedSubpage(c, p, card)
			ui.Box(c).Height(8)
			return
		}
		tx := a.tx(c)
		a.renderActiveIngressGatewaySection(c, p, card, true)
		a.mobileDeviceStatusSection(c, p, card)
		a.discoveredHostsSection(c, p, card)
		a.remoteHostsSettings(c, p, card)
		a.settings.RenderAdvancedSubpageRow(c, p, card, "devices", "network_advanced", tx.ServerBackgroundKeepAlive())
		ui.Box(c).Height(8)
		return
	}

	tx := a.tx(c)
	m := a.buildDeviceNodeView(c, tx, target)

	switch a.settings.Nav.Subpage {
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
			kit.SettingsCardGap(c)
			a.mobileKeepAliveCard(c, p, card)
		}
		ui.Box(c).Height(8)
		return
	}

	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	a.renderDevicesPrimaryNodeCard(c, p, card, tx, m, text)
	if !m.isLocalUnix {
		kit.SettingsFootnote(c, p, tx.SettingsRemoteServerLifecycleHint(m.heading))
	}

	if m.isIngress || !a.isDesktopPlatform() {
		a.discoveredHostsSection(c, p, card)
		a.remoteHostsSettings(c, p, card)
	}

	kit.SettingsHeading(c, p, tx.DevicesMoreHeading())
	kit.SettingsCard(c, card, func() {
		if a.targetSupportsRemoteDesktop(m.serverID) {
			kit.SettingsDrillRow(c, "devices-open-shared-desktop-"+m.serverID, p, tx.RemoteDesktopTitle(), tx.DevicesSharedDesktopDesc(), "", func() {
				a.settings.NavigateSubpage("shared_desktop")
			})
			kit.SettingsRule(c, p)
		}
		kit.SettingsDrillRow(c, "devices-open-paired-"+m.serverID, p, text("PairedDevices"), "", tx.DevicesPairedCountFmt(len(m.pairView.pairedClients)), func() {
			a.settings.NavigateSubpage("paired_devices")
		})
		kit.SettingsRule(c, p)
		advHint := tx.DevicesNetworkAdvancedHint()
		if !a.targetSupportsTailscale(m.serverID) {
			advHint = strings.TrimSuffix(advHint, " · Tailscale")
		}
		kit.SettingsDrillRow(c, "devices-open-network-advanced-"+m.serverID, p, tx.SettingsAdvancedOptions(), advHint, "", func() {
			a.settings.NavigateSubpage("network_advanced")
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

func (a *app) pairedClientDisplayLabel(tx locales.Messages, device kongproto.PairedClientSummary) string {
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

func pairedClientSubtitle(tx locales.Messages, device kongproto.PairedClientSummary) string {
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

func (a *app) nodePairedDevicesSubpage(c *ui.Context, p kit.Palette, card ui.Color, m deviceNodeView) {
	tx := a.tx(c)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	rhText := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil) }

	kit.SettingsCard(c, card, func() {
		if len(m.pairView.pairedClients) == 0 {
			ui.Row(c).FillWidth().Padding(14, 0).Children(func() {
				ui.Text(c, tx.DevicesPairedCountFmt(0)).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}
		for i, dev := range m.pairView.pairedClients {
			device := dev
			if i > 0 {
				kit.SettingsRule(c, p)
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
			kit.SettingsRow(c, p, lbl, sub, func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					if a.targetSupportsRemoteDesktop(m.serverID) {
						if m.pairView.onSetDevicePerms == nil {
							a.remoteHostDeviceControls(c, p, device)
						} else {
							viewVal := device.HostScreenView
							ctrlVal := device.HostDesktopControl
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rhText("AllowView")).FontSize(11.5).TextColor(p.Muted)
								kit.SettingsSwitchKeyed(c.Key("node-paired-view-"+m.serverID+"-"+device.ID), &viewVal).
									Disabled(m.disabled).
									OnChange(func() {
										m.pairView.onSetDevicePerms(device.ID, viewVal, ctrlVal && viewVal)
									})
							})
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, rhText("AllowControl")).FontSize(11.5).TextColor(p.Muted)
								kit.SettingsSwitchKeyed(c.Key("node-paired-ctrl-"+m.serverID+"-"+device.ID), &ctrlVal).
									Disabled(m.disabled).
									OnChange(func() {
										m.pairView.onSetDevicePerms(device.ID, viewVal || ctrlVal, ctrlVal)
									})
							})
						}
					}
					kit.SettingsDangerButton(c, "server-revoke-paired-"+m.serverID+"-"+device.ID, p, actionLabel).
						Disabled(m.disabled).
						OnClick(func() {
							m.pairView.onRevokePaired(device, lbl)
						})
				})
			})
		}
	})
	kit.SettingsFootnote(c, p, tx.DevicesPairedFootnote())
}
