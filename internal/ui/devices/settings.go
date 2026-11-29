package devices

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/locales"
)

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
	draft           kongproto.ServerSettings
	lastErr         string
	lastErrScope    string
	clearErr        func()
	pairView        deviceNodePairView
	onApplySettings func(next kongproto.ServerSettings)
	onMarkDirty     func(next kongproto.ServerSettings)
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

func (d *Controller) buildDeviceNodeView(c *ui.Context, tx locales.Messages, target string) deviceNodeView {
	sid := kit.NormalizeServerID(target)
	if sid == localServerID {
		return d.buildIngressDeviceNodeView(c, tx)
	}
	return d.buildRemoteDeviceNodeView(tx, sid)
}

func (d *Controller) confirmResetSharedICloud(tx locales.Messages, devLbl string, apply func()) {
	d.ConfirmServerAction(
		tx.DevicesPairedReset()+" — "+devLbl,
		tx.DevicesPairedResetICloudDetail(),
		tx.DevicesPairedReset(),
		apply,
	)
}

func (d *Controller) buildIngressDeviceNodeView(c *ui.Context, tx locales.Messages) deviceNodeView {
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	s := d.host.LocalServerSnapshot()
	hasBackend := d.host.HasControlBackendFor(localServerID)
	isLocalUnix := d.host.CanOpenInLocalHostShell(localServerID)
	remoteLabel := d.host.IngressGatewayDisplayLabel()
	if remoteLabel == "" {
		remoteLabel = d.host.LocalDeviceName()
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
	paired := d.host.IngressPairedClients()
	selfPairedID := ""
	if s.Status.You != nil {
		selfPairedID = strings.TrimSpace(s.Status.You.PairedClientID)
	}
	tsTitle, tsDetail := d.tailscaleStatusPresentation(tx, s)
	if s.Status.Network.ActiveTailscaleMode == "tailscaled" && s.Status.Network.SignedIn {
		tsTitle = tx.ServerTailscaleAutoAdopted()
	}
	return deviceNodeView{
		serverID:     localServerID,
		isIngress:    true,
		isLocalUnix:  isLocalUnix,
		heading:      heading,
		serverTitle:  serverTitle,
		connected:    s.Ops.Connected || hasBackend,
		connecting:   s.Ops.Connecting,
		stopping:     s.Ops.Stopping,
		disabled:     !(s.Ops.Connected || hasBackend) || s.Ops.Busy || s.Ops.Stopping,
		status:       s.Status,
		draft:        s.Draft,
		lastErr:      s.LastErr,
		lastErrScope: s.LastErrScope,
		clearErr:     func() { d.host.ClearLocalServerErr(); d.host.InvalidateAllWindows() },
		onApplySettings: func(next kongproto.ServerSettings) {
			d.host.SetLocalServerDraft(next, false)
			d.host.ApplyServerSettings()
		},
		onMarkDirty: func(next kongproto.ServerSettings) {
			d.host.SetLocalServerDraft(next, true)
		},
		pairView: deviceNodePairView{
			canPair:       d.host.CanPairServer(),
			onPair:        d.CreateServerPairing,
			pairedClients: paired,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(dev kongproto.PairedClientSummary, devLbl string) {
				apply := func() {
					d.host.SetLocalServerErr(kit.ServerErrScopeServer, "")
					d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
						remaining, err := client.RevokePairedClient(ctx, dev.ID)
						if err != nil {
							return err
						}
						mygo.RunOnMain(func() {
							d.host.SetIngressPairedClients(remaining)
							d.host.InvalidateAllWindows()
						})
						return nil
					})
				}
				if dev.IsSharedICloud() {
					d.confirmResetSharedICloud(tx, devLbl, apply)
					return
				}
				d.ConfirmServerAction(text("Revoke")+" — "+devLbl, tx.ServerRevokeConfirmDetail(devLbl), text("Revoke"), apply)
			},
		},
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    d.Tailscale.SigningIn,
			tsSigningOut:   d.Tailscale.SigningOut,
			tsAuthURL:      d.tailscaleActiveAuthURL(s),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     d.OpenTailnetSignInSheet,
			onTSSignOut: func() {
				d.ConfirmServerAction(text("SignOutTitle"), text("SignOutDetail"), text("SignOutConfirm"), d.SignOutTailscale)
			},
			onTSReopen: d.ReopenTailscaleSignIn,
			onTSCancel: d.CancelTailscaleSignIn,
			p2pProbing: d.P2PDiag.P2PProbing,
			p2pProbe:   d.P2PDiag.P2PProbe,
			onProbeP2P: d.ProbeP2PAsync,
		},
	}
}

func (d *Controller) buildRemoteDeviceNodeView(tx locales.Messages, sid string) deviceNodeView {
	st, _ := d.host.RemoteDeviceSnapshot(sid)
	conn, _ := d.host.RemoteConnSnapshot(sid)
	if conn.Connected {
		d.host.RefreshRemoteDeviceStatusAsync(sid, false)
		d.host.RefreshRemoteDevicePairedClientsAsync(sid, false)
		d.host.RefreshRemoteDeviceHostStatusAsync(sid, false)
	}
	devLabel := d.host.ServerLabel(sid)
	n := st.Status.Network
	tsTitle := tx.ServerTailscaleSignInTitle()
	tsDetail := tx.ServerTailscaleSignInSubtitle()
	if n.ActiveTailscaleMode == "tailscaled" && n.SignedIn {
		tsTitle = tx.ServerTailscaleAutoAdopted()
		tsDetail = ""
	} else if n.SignedIn {
		tsTitle = tx.ServerSignedIn()
		id := kit.FirstNonEmptyString(n.LoginName, n.DNSName)
		if id != "" {
			tsDetail = tx.ServerSignedInAs() + " " + id
		} else {
			tsDetail = ""
		}
	}
	selfPairedID := ""
	if st.Status.You != nil {
		selfPairedID = strings.TrimSpace(st.Status.You.PairedClientID)
	}
	return deviceNodeView{
		serverID:     sid,
		isIngress:    false,
		isLocalUnix:  false,
		heading:      devLabel,
		serverTitle:  devLabel + " · Kong Server",
		connected:    conn.Connected,
		connecting:   conn.Connecting,
		stopping:     false,
		disabled:     !conn.Connected || st.Busy,
		status:       st.Status,
		draft:        st.Draft,
		lastErr:      st.LastErr,
		lastErrScope: st.LastErrScope,
		clearErr:     func() { d.host.ClearRemoteDeviceErr(sid); d.host.InvalidateAllWindows() },
		onApplySettings: func(next kongproto.ServerSettings) {
			d.host.ApplyRemoteServerSettings(sid, next, false)
		},
		onMarkDirty: func(next kongproto.ServerSettings) {
			d.host.MarkRemoteDeviceSettingsDirty(sid, next)
		},
		pairView: deviceNodePairView{
			canPair:       conn.Connected && !st.Busy,
			onPair:        func() { d.host.RemoteServerCreatePairing(sid) },
			pairedClients: st.PairedClients,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(dev kongproto.PairedClientSummary, devLbl string) {
				if dev.IsSharedICloud() {
					d.confirmResetSharedICloud(tx, devLbl, func() {
						d.host.RemoteServerRevokePairedClient(sid, dev.ID, true)
					})
					return
				}
				d.host.RemoteServerRevokePairedClient(sid, dev.ID, false)
			},
			onSetDevicePerms: func(devID string, view, ctrl bool) {
				d.host.RemoteServerSetDevicePermissions(sid, devID, view, ctrl)
			},
		},
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    st.SigningIn,
			tsSigningOut:   st.SigningOut,
			tsAuthURL:      strings.TrimSpace(st.PendingAuthURL),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     func() { d.OpenTailnetSignInSheetFor(sid) },
			onTSSignOut:    func() { d.host.RemoteServerLogoutTailscale(sid, false) },
			onTSReopen: func() {
				if u := strings.TrimSpace(st.PendingAuthURL); u != "" {
					_ = d.host.OpenServerExternalURL(u)
				}
			},
			onTSCancel: func() { d.host.RemoteServerCancelTailscaleLogin(sid) },
			p2pProbing:     st.P2PProbing,
			p2pProbe:       st.P2PProbe,
			onProbeP2P:     func() { d.host.RemoteServerProbeP2P(sid) },
		},
	}
}

func (d *Controller) renderDevicesNodeHeaderRow(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, text func(string) string) {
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
						subtitle = fmt.Sprintf("%s %s", text("RunningFor"), kit.FormatUptime(m.status.StartedAt))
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
				kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), m.stopping || m.connecting, d.host.MotionDisabled(c))
				ui.Text(c, subtitle).FontSize(11.5).TextColor(p.Muted)
				if m.isIngress {
					s := d.host.LocalServerSnapshot()
					b := ui.ButtonBase(c.Key("server-info")).Size(18, 18).Radius(9).Center().Label(text("Information")).Tooltip(text("Information")).OnClick(func() { d.PairModal.InfoOpen = !d.PairModal.InfoOpen })
					if b.Hovered() || d.PairModal.InfoOpen {
						b.Background(t.Text.Alpha(.08))
					}
					b.Children(func() { kit.InfoIcon.StandardView(c, p.Muted) })
					infoRows := [][2]string{
						{text("RunningVersion"), s.Status.Version},
						{text("AfterRestart"), kongproto.Version},
						{text("APIRevision"), fmt.Sprint(s.Status.APIRevision)},
					}
					popoverH := float32(81)
					if s.Status.HostID != "" {
						infoRows = append(infoRows, [2]string{text("HostID"), s.Status.HostID})
						popoverH = 104
					}
					panel := ui.Popover(c, b, &d.PairModal.InfoOpen, func() {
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
					kit.SettingsDangerButton(c, "server-stop", p, text("Stop")).Disabled(m.disabled).OnClick(d.host.ConfirmStopServer)
				} else {
					kit.SettingsPrimaryButton(c, "server-start", p, text("Start")).Disabled(m.connecting || m.stopping).OnClick(d.host.ConnectServerAsync)
				}
			}
		})
	})
}

func (d *Controller) renderDevicesNodeTailscaleRows(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, trackColor ui.Color, text func(string) string) {
	if !d.host.TargetSupportsTailscale(m.serverID) {
		return
	}
	n := m.status.Network
	modeIdx := 0
	if !m.draft.TailscaleEnabled || m.draft.TailscaleMode == "off" {
		modeIdx = 1
	}
	kit.SettingsRule(c, p)
	kit.SettingsRow(c, p, "Tailscale", "", func() {
		kit.SettingsSegmented(c, "node-ts-mode-"+m.serverID, d.host.MotionMode(), &modeIdx, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeOff()).
			Label(tx.ServerTailscaleModeLabel()).
			MinWidth(152).Shrink(0).
			Disabled(m.disabled).
			OnChange(func() {
				next := m.draft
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
	kit.ServerIdentityRow(c, p, m.tsView.tsStatusTitle, m.tsView.tsStatusDetail, trackColor, func() {
		switch {
		case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
			if len(n.TailscaleAddresses) > 0 {
				ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(220)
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

func (d *Controller) renderDevicesPrimaryNodeCard(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, m deviceNodeView, text func(string) string) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
	n := m.status.Network
	kit.SettingsHeading(c, p, m.heading, true)
	kit.SettingsCard(c, card, func() {
		d.renderDevicesNodeHeaderRow(c, p, tx, m, text)
		if m.lastErr != "" && m.lastErrScope == kit.ServerErrScopeServer {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "server-error-server-"+m.serverID, p, d.host.Msg(), m.lastErr, m.clearErr)
		}
		if m.isLocalUnix {
			s := d.host.LocalServerSnapshot()
			available := m.connected && ((s.Status.Version != "" && s.Status.Version != kongproto.Version) || s.Status.APIRevision < kongproto.APIRevision)
			if s.Ops.UpdatePending {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, text("UpdatePending"), text("UpdatePendingDetail"), func() {
					kit.SettingsPrimaryButton(c, "server-update-pending", p, text("Update")).Disabled(m.disabled).OnClick(d.host.OpenServerUpdatePrompt)
				})
			} else if available {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, text("UpdateAvailable"), text("UpdateDetail"), func() {
					kit.SettingsPrimaryButton(c, "server-update", p, text("Update")).Disabled(m.disabled).OnClick(d.host.ConfirmRestartServer)
				})
			}
		}
		if m.isIngress && (runtime.GOOS == "darwin" || runtime.GOOS == "ios") {
			kit.SettingsRule(c, p)
			snap := d.host.AppleCloudStatusSnapshot()
			cloudDetail := tx.ServerICloudUnsupported()
			switch snap.Status.State {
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
			if snap.LastErr != "" {
				cloudDetail = snap.LastErr
			}
			kit.SettingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
				if snap.Status.State == "available" || snap.Status.State == "temporarily_unavailable" {
					kit.SettingsButton(c, "server-icloud-sync", p, tx.ServerICloudSyncNow()).
						Disabled(snap.Syncing).
						OnClick(d.host.TriggerCloudMeshSyncAndPublish)
				}
			})
		}

		d.renderDevicesNodeTailscaleRows(c, p, tx, m, trackColor, text)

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
		if m.lastErr != "" && m.lastErrScope == kit.ServerErrScopeTailscale {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "server-error-tailscale-"+m.serverID, p, d.host.Msg(), m.lastErr, m.clearErr)
		}
		if netErr := m.status.Network.Error; netErr != "" && netErr != m.lastErr {
			kit.ServerErrorRow(c, "server-error-network-"+m.serverID, p, d.host.Msg(), netErr, nil)
		}
	})
}

// RenderDevicesSettings renders the Devices & Network settings category.
func (d *Controller) RenderDevicesSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	target := d.host.EffectiveSettingsTarget()
	if target == localServerID && !d.host.IsDesktopPlatform() && !d.host.HasControlBackendFor(localServerID) {
		if d.host.SettingsSubpage() == "network_advanced" {
			d.mobileNetworkAdvancedSubpage(c, p, card)
			ui.Box(c).Height(8)
			return
		}
		tx := d.host.Tx(c)
		d.renderActiveIngressGatewaySection(c, p, card, true)
		d.mobileDeviceStatusSection(c, p, card)
		d.discoveredHostsSection(c, p, card)
		d.RenderRemoteHostsSettings(c, p, card)
		d.host.RenderAdvancedSubpageRow(c, p, card, "devices", "network_advanced", tx.ServerBackgroundKeepAlive())
		ui.Box(c).Height(8)
		return
	}

	tx := d.host.Tx(c)
	m := d.buildDeviceNodeView(c, tx, target)

	switch d.host.SettingsSubpage() {
	case "shared_desktop":
		if m.isIngress {
			d.RenderRemoteHostSettingsSection(c, p, card, true)
		} else {
			d.host.RenderRemoteNodeSharedDesktopSubpage(c, p, card, m.serverID)
		}
		ui.Box(c).Height(8)
		return
	case "paired_devices":
		d.nodePairedDevicesSubpage(c, p, card, m)
		ui.Box(c).Height(8)
		return
	case "network_advanced":
		d.nodeNetworkAdvancedSubpage(c, p, card, m)
		if !d.host.IsDesktopPlatform() {
			kit.SettingsCardGap(c)
			d.mobileKeepAliveCard(c, p, card)
		}
		ui.Box(c).Height(8)
		return
	}

	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	d.renderDevicesPrimaryNodeCard(c, p, card, tx, m, text)
	if !m.isLocalUnix {
		kit.SettingsFootnote(c, p, tx.SettingsRemoteServerLifecycleHint(m.heading))
	}

	if m.isIngress || !d.host.IsDesktopPlatform() {
		d.discoveredHostsSection(c, p, card)
		d.RenderRemoteHostsSettings(c, p, card)
	}

	kit.SettingsHeading(c, p, tx.DevicesMoreHeading())
	kit.SettingsCard(c, card, func() {
		if d.host.TargetSupportsRemoteDesktop(m.serverID) {
			kit.SettingsDrillRow(c, "devices-open-shared-desktop-"+m.serverID, p, tx.RemoteDesktopTitle(), tx.DevicesSharedDesktopDesc(), "", func() {
				d.host.NavigateSettingsSubpage("shared_desktop")
			})
			kit.SettingsRule(c, p)
		}
		kit.SettingsDrillRow(c, "devices-open-paired-"+m.serverID, p, text("PairedDevices"), "", tx.DevicesPairedCountFmt(len(m.pairView.pairedClients)), func() {
			d.host.NavigateSettingsSubpage("paired_devices")
		})
		kit.SettingsRule(c, p)
		advHint := tx.DevicesNetworkAdvancedHint()
		if !d.host.TargetSupportsTailscale(m.serverID) {
			advHint = strings.TrimSuffix(advHint, " · Tailscale")
		}
		kit.SettingsDrillRow(c, "devices-open-network-advanced-"+m.serverID, p, tx.SettingsAdvancedOptions(), advHint, "", func() {
			d.host.NavigateSettingsSubpage("network_advanced")
		})
	})
	if !d.host.IsDesktopPlatform() {
		d.renderActiveIngressGatewaySection(c, p, card, false)
	}
	ui.Box(c).Height(8)
}

func (d *Controller) resolvePeerLabelByHostID(hostID string) string {
	cleanID := strings.TrimSpace(hostID)
	if cleanID == "" {
		return ""
	}
	for _, n := range d.host.MeshNodesSnapshot() {
		if strings.EqualFold(strings.TrimSpace(n.HostID), cleanID) && strings.TrimSpace(n.Label) != "" {
			return strings.TrimSpace(n.Label)
		}
	}
	for _, h := range d.host.RemoteHostsSnapshot() {
		if strings.EqualFold(strings.TrimSpace(h.HostID), cleanID) && strings.TrimSpace(h.Label) != "" {
			return strings.TrimSpace(h.Label)
		}
	}
	return ""
}

func (d *Controller) pairedClientDisplayLabel(tx locales.Messages, device kongproto.PairedClientSummary) string {
	if device.IsSharedICloud() {
		return tx.RemoteHostICloudDevices()
	}
	raw := strings.TrimSpace(device.Label)
	if strings.HasPrefix(strings.ToLower(raw), "kongd-peer:") {
		hostID := strings.TrimSpace(raw[len("kongd-peer:"):])
		if resolved := d.resolvePeerLabelByHostID(hostID); resolved != "" {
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

func (d *Controller) nodePairedDevicesSubpage(c *ui.Context, p kit.Palette, card ui.Color, m deviceNodeView) {
	tx := d.host.Tx(c)
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	rhText := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "remoteHost"+key, nil) }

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
			lbl := d.pairedClientDisplayLabel(tx, device)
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
					if d.host.TargetSupportsRemoteDesktop(m.serverID) {
						if m.pairView.onSetDevicePerms == nil {
							d.RenderRemoteHostDeviceControls(c, p, device)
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
