package devices

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/locales"
)

type deviceNodeView struct {
	serverID    string
	isIngress   bool
	isLocalUnix bool
	heading     string
	serverTitle string
	connected   bool
	connecting  bool
	stopping    bool
	disabled    bool
	// linkState and linkText are where the link to another computer
	// stands: a state shown instead of its path, and its path, delay and
	// loss while up.
	linkState       string
	linkText        string
	status          kongproto.ServerStatus
	draft           kongproto.ServerSettings
	lastErr         string
	lastErrScope    string
	clearErr        func()
	onApplySettings func(next kongproto.ServerSettings)
	onMarkDirty     func(next kongproto.ServerSettings)
	tsView          deviceNodeTailscaleView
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

func (d *Controller) buildDeviceNodeView(tx locales.Messages, target string) deviceNodeView {
	sid := kit.NormalizeServerID(target)
	if sid == localServerID {
		return d.buildIngressDeviceNodeView(tx)
	}
	return d.buildRemoteDeviceNodeView(tx, sid)
}

func (d *Controller) buildIngressDeviceNodeView(tx locales.Messages) deviceNodeView {
	s := d.host.LocalServerSnapshot()
	hasBackend := d.host.HasControlBackendFor(localServerID)
	isLocalUnix := d.host.CanOpenInLocalHostShell(localServerID)
	remoteLabel := d.host.IngressGatewayDisplayLabel()
	if remoteLabel == "" {
		if d.host.IsDesktopPlatform() {
			remoteLabel = d.host.LocalDeviceName()
		} else {
			remoteLabel = tx.GatewayIngressTitle()
		}
	}
	heading := tx.ServerThisMacHeading()
	if !isLocalUnix {
		heading = remoteLabel
	} else if runtime.GOOS != "darwin" {
		heading = tx.ServerThisDeviceHeading()
	}
	serverTitle := remoteLabel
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
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    d.Tailscale.SigningIn,
			tsSigningOut:   d.Tailscale.SigningOut,
			tsAuthURL:      d.tailscaleActiveAuthURL(s),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     d.OpenTailnetSignInSheet,
			onTSSignOut: func() {
				d.ConfirmServerAction(tx.ServerSignOutTitle(), tx.ServerSignOutDetail(), tx.ServerSignOutConfirm(), d.SignOutTailscale)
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
	return deviceNodeView{
		serverID:     sid,
		isIngress:    false,
		isLocalUnix:  false,
		heading:      devLabel,
		serverTitle:  devLabel,
		connected:    conn.Connected,
		connecting:   conn.Connecting,
		stopping:     false,
		disabled:     !conn.Connected || st.Busy,
		linkState:    kit.LinkStateText(tx, conn.LinkState),
		linkText:     kit.LinkSummaryText(tx, conn.LinkPath, conn.RTTMs, conn.LinkLossPermille),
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
			p2pProbing: st.P2PProbing,
			p2pProbe:   st.P2PProbe,
			onProbeP2P: func() { d.host.RemoteServerProbeP2P(sid) },
		},
	}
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
	renderTSModeSeg := func(minW float32) {
		kit.SettingsSegmented(c, "node-ts-mode-"+m.serverID, d.host.MotionMode(), &modeIdx, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeOff()).
			Label(tx.ServerTailscaleModeLabel()).
			MinWidth(minW).Shrink(0).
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
	}
	if !d.host.IsDesktopPlatform() {
		ui.Row(c).FillWidth().Padding(10, 0).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Tailscale").FontSize(13.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
			renderTSModeSeg(132)
		})
	} else {
		kit.SettingsRow(c, p, "Tailscale", "", func() { renderTSModeSeg(152) })
	}

	if modeIdx != 0 {
		return
	}
	kit.SettingsRule(c, p)
	enrolling := !n.SignedIn && !m.tsView.tsSigningOut && (m.tsView.tsAuthURL != "" || m.tsView.tsSigningIn || (m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off" && n.State == "starting"))
	if !d.host.IsDesktopPlatform() {
		t := c.Theme()
		ui.Row(c).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(28, 28).Radius(8).Background(trackColor).Border(0.5, t.Text.Alpha(.08)).Center().Shrink(0).Children(func() {
				kit.TailnetIcon.StandardView(c, p.Muted)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, m.tsView.tsStatusTitle).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				if m.tsView.tsStatusDetail != "" {
					ui.Text(c, m.tsView.tsStatusDetail).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				}
			})
			switch {
			case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
				if len(n.TailscaleAddresses) > 0 {
					ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(140)
				}
			case m.tsView.tsSigningOut:
				renderMobileCompactGhostAction(c, mobileCompactActionOpts{key: "server-signout-" + m.serverID, p: p, label: text("SignOut"), disabled: true})
			case n.SignedIn || n.NeedsMachineAuth:
				renderMobileCompactGhostAction(c, mobileCompactActionOpts{
					key: "server-signout-" + m.serverID, p: p, label: text("SignOut"),
					danger: true, softFill: true, disabled: m.disabled, onClick: m.tsView.onTSSignOut,
				})
			case enrolling && m.tsView.onTSCancel != nil:
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if m.tsView.tsAuthURL != "" && m.tsView.onTSReopen != nil {
						renderMobileCompactGhostAction(c, mobileCompactActionOpts{
							key: "server-signin-reopen", p: p, label: tx.ServerTailscaleReopen(),
							accent: true, softFill: true, disabled: !m.connected || m.stopping, onClick: m.tsView.onTSReopen,
						})
					}
					renderMobileCompactGhostAction(c, mobileCompactActionOpts{
						key: "server-signin-cancel", p: p, label: text("Cancel"),
						disabled: !m.connected || m.stopping, onClick: m.tsView.onTSCancel,
					})
				})
			default:
				renderMobileCompactGhostAction(c, mobileCompactActionOpts{
					key: "server-signin-" + m.serverID, p: p, label: tx.ServerTailscaleSignInAction(),
					accent: true, softFill: true, disabled: m.disabled || m.tsView.tsSigningIn, onClick: m.tsView.onTSSignIn,
				})
			}
		})
		return
	}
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

// renderDevicesServerCard is Advanced's Kong Server card: what runs on the
// device and its Stop, Start, and Restart.
func (d *Controller) renderDevicesServerCard(c *ui.Context, p kit.Palette, card ui.Color, first *bool, m deviceNodeView, text func(string) string) {
	if !m.isLocalUnix {
		return
	}
	kit.SettingsHeading(c, p, "Kong Server", takeFirstHeading(first))
	kit.SettingsCard(c, card, func() {
		detail := text("Stopped")
		switch {
		case m.stopping:
			detail = text("Stopping")
		case m.connected && !m.status.StartedAt.IsZero():
			detail = fmt.Sprintf("%s %s", text("RunningFor"), kit.FormatUptime(m.status.StartedAt))
		case m.connected:
			detail = text("Running")
		case m.connecting:
			detail = text("Starting")
		}
		if v := m.status.Version; v != "" {
			detail += " · v" + v
		}
		kit.SettingsRow(c, p, "Kong Server", detail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if !m.connected {
					kit.SettingsPrimaryButton(c, "server-start", p, text("Start")).Disabled(m.connecting || m.stopping).OnClick(d.host.ConnectServerAsync)
					return
				}
				kit.SettingsButton(c, "server-restart", p, text("Restart")).Disabled(m.disabled).OnClick(d.host.ConfirmRestartServer)
				kit.SettingsDangerButton(c, "server-stop", p, text("Stop")).Disabled(m.disabled).OnClick(d.host.ConfirmStopServer)
			})
		})
	})
}

// renderDevicesICloudCard is Advanced's iCloud card on Apple devices.
func (d *Controller) renderDevicesICloudCard(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, first *bool, m deviceNodeView) {
	if !m.isIngress || (runtime.GOOS != "darwin" && runtime.GOOS != "ios") {
		return
	}
	kit.SettingsHeading(c, p, "iCloud", takeFirstHeading(first))
	kit.SettingsCard(c, card, func() {
		snap := d.host.AppleCloudStatusSnapshot()
		kit.SettingsRow(c, p, tx.ServerICloudMesh(), iCloudStatusDetail(tx, snap), func() {
			if snap.Status.State == "available" || snap.Status.State == "temporarily_unavailable" {
				kit.SettingsButton(c, "server-icloud-sync", p, tx.ServerICloudSyncNow()).
					Disabled(snap.Syncing).
					OnClick(d.host.TriggerCloudMeshSyncAndPublish)
			}
		})
	})
}

func iCloudStatusDetail(tx locales.Messages, snap AppleCloudSnapshot) string {
	if snap.LastErr != "" {
		return snap.LastErr
	}
	switch snap.Status.State {
	case "available":
		return tx.ServerICloudSynced()
	case "signed_out":
		return tx.ServerICloudSignedOut()
	case "restricted":
		return tx.ServerICloudRestricted()
	case "not_provisioned":
		return tx.ServerICloudNotProvisioned()
	case "temporarily_unavailable":
		return tx.ServerICloudTemporarilyUnavailable()
	}
	return tx.ServerICloudUnsupported()
}

// renderDevicesTailscaleCard is Advanced's Tailscale card: on or off, sign
// in and out, and what the network check found.
func (d *Controller) renderDevicesTailscaleCard(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, first *bool, m deviceNodeView, text func(string) string) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
	n := m.status.Network
	netErr := n.Error
	if netErr == m.lastErr {
		netErr = ""
	}
	tsErr := m.lastErr != "" && m.lastErrScope == kit.ServerErrScopeTailscale
	if !d.host.TargetSupportsTailscale(m.serverID) && !n.SmallMTUWarning && !tsErr && netErr == "" {
		return
	}
	kit.SettingsHeading(c, p, "Tailscale", takeFirstHeading(first))
	kit.SettingsCard(c, card, func() {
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
		if tsErr {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "server-error-tailscale-"+m.serverID, p, d.host.Msg(), m.lastErr, m.clearErr)
		}
		if netErr != "" {
			kit.ServerErrorRow(c, "server-error-network-"+m.serverID, p, d.host.Msg(), netErr, nil)
		}
	})
}

// takeFirstHeading reports whether the next heading is the first on the
// page, and marks that one taken.
func takeFirstHeading(first *bool) bool {
	f := *first
	*first = false
	return f
}

// RenderDevicesSettings renders Settings › Devices (docs/specs/devices.md
// 3.2): your devices, the nearby ones, and Network; or a device's page.
func (d *Controller) RenderDevicesSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	sub := d.host.SettingsSubpage()
	if id, rest, ok := parseDeviceSubpage(sub); ok {
		d.renderDeviceSubpage(c, p, card, id, rest)
		ui.Box(c).Height(8)
		return
	}
	phoneOnly := !d.host.IsDesktopPlatform() && !d.host.HasControlBackendFor(localServerID)
	if sub == "network_advanced" {
		if phoneOnly {
			d.mobileNetworkAdvancedSubpage(c, p, card)
		} else {
			d.renderNetworkAdvanced(c, p, card, tx)
		}
		ui.Box(c).Height(8)
		return
	}

	d.renderRemovedBanner(c, p, card)
	if !d.host.IsDesktopPlatform() {
		d.renderActiveIngressGatewaySection(c, p, card, true)
		if phoneOnly {
			d.mobileDeviceStatusSection(c, p, card)
		}
	}
	d.RenderRemoteHostsSettings(c, p, card)
	d.discoveredHostsSection(c, p, card)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "devices-open-network", p, tx.DevicesNetworkTitle(), tx.DevicesNetworkDetail(), "", func() {
			d.host.NavigateSettingsSubpage("network_advanced")
		})
	})
	ui.Box(c).Height(8)
}

// renderNetworkAdvanced is the Network page of this device.
func (d *Controller) renderNetworkAdvanced(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	m := d.buildDeviceNodeView(tx, localServerID)
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	// Only the first card's heading sits at the top of the page.
	first := true
	d.renderDevicesServerCard(c, p, card, &first, m, text)
	d.renderDevicesICloudCard(c, p, card, tx, &first, m)
	d.renderDevicesTailscaleCard(c, p, card, tx, &first, m, text)
	d.nodeNetworkAdvancedSubpage(c, p, card, &first, m)
	d.renderDeviceProxyCard(c, p, card, tx, m)
	if d.host.TargetSupportsSSHOutbound(localServerID) && d.host.HasControlBackendFor(localServerID) {
		kit.SettingsCardGap(c)
		kit.SettingsCard(c, card, func() {
			ui.Row(c).FillWidth().Padding(10, 0).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "devices-import-ssh", p, tx.RemoteImportConfig()).OnClick(d.OpenSSHConfigImportModal)
			})
		})
	}
	if !d.host.IsDesktopPlatform() {
		kit.SettingsCardGap(c)
		d.mobileKeepAliveCard(c, p, card)
	}
}
