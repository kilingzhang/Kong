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
	onRevokePaired   func(devID string)
	onSetDevicePerms func(devID string, view, ctrl bool)
	onSetRemoteExec  func(devID string, allow bool)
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
			onRevokePaired: func(id string) {
				d.host.SetLocalServerErr(kit.ServerErrScopeServer, "")
				d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
					remaining, err := client.RevokePairedClient(ctx, id)
					if err != nil {
						return err
					}
					mygo.RunOnMain(func() {
						d.host.SetIngressPairedClients(remaining)
						d.host.InvalidateAllWindows()
					})
					return nil
				})
			},
			onSetDevicePerms: d.RemoteHostSetDevicePermissions,
			onSetRemoteExec:  d.RemoteHostSetRemoteExec,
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
		pairView: deviceNodePairView{
			canPair:       conn.Connected && !st.Busy,
			onPair:        func() { d.host.RemoteServerCreatePairing(sid) },
			pairedClients: st.PairedClients,
			selfPairedID:  selfPairedID,
			onRevokePaired: func(id string) {
				d.host.RemoteServerRevokePairedClient(sid, id, false)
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
			p2pProbing: st.P2PProbing,
			p2pProbe:   st.P2PProbe,
			onProbeP2P: func() { d.host.RemoteServerProbeP2P(sid) },
		},
	}
}

func (d *Controller) renderDevicesNodeHeaderRow(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, text func(string) string) {
	t := c.Theme()
	isMobile := !d.host.IsDesktopPlatform()
	iconSz := float32(34)
	if isMobile {
		iconSz = 28
	}
	ui.Row(c).Padding(11, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Image(c, kit.KubaiIcon("devices")).Size(iconSz, iconSz).Shrink(0)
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
				} else if m.linkState != "" {
					subtitle = m.linkState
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
				if m.connected && m.linkText != "" {
					subtitle += " · " + m.linkText
				}
				if !m.isIngress && m.status.Version != "" {
					subtitle += " · v" + m.status.Version
				}
				kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), m.stopping || m.connecting, d.host.MotionDisabled(c))
				ui.Text(c, subtitle).FontSize(11.5).TextColor(p.Muted)
				if m.isIngress {
					s := d.host.LocalServerSnapshot()
					_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
					infoSz := d.host.TouchControlSize(c, 22)
					b := ui.ButtonBase(c.Key("server-info")).Size(infoSz, infoSz).Radius(infoSz / 2).Center().Label(text("Information")).Tooltip(text("Information")).OnClick(func() { d.PairModal.InfoOpen = !d.PairModal.InfoOpen })
					if b.Hovered() || d.PairModal.InfoOpen {
						b.Background(t.Text.Alpha(.08))
					}
					b.Children(func() { kit.InfoIcon.StandardView(c, p.Muted) })
					infoRows := [][2]string{
						{text("RunningVersion"), s.Status.Version},
						{text("AfterRestart"), kongproto.Version},
					}
					if s.Status.HostID != "" {
						infoRows = append(infoRows, [2]string{text("HostID"), s.Status.HostID})
					}
					// 15 pt rows, 8 pt apart, inside 10 pt padding.
					popoverH := float32(20 + 15*len(infoRows) + 8*(len(infoRows)-1))
					kit.PhonePopoverOrSheet(c, b, kit.PhonePopoverSheetOpts{
						Key:              "server-info-sheet-" + m.serverID,
						Open:             &d.PairModal.InfoOpen,
						Title:            text("Information"),
						SheetBg:          popupColor,
						BorderCol:        p.Border,
						DragHeaderHeight: 56,
					}, func(panel ui.Element, sheet bool) {
						if !sheet {
							panel.Label(text("Information")).Width(318).Height(popoverH).Padding(10, 15).Gap(8).
								Radius(10).Background(popupColor).Border(1, t.Text.Alpha(.12)).
								Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
								AttachTo(b, ui.AnchorTop, ui.AnchorBottom).AttachEdgeMargin(0).Margin(0, 0, 8, 0)
							for _, row := range infoRows {
								ui.Row(c).Height(15).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(c, row[0]).Width(90).Shrink(0).SingleLine().TextAlign(ui.End).FontSize(12).TextColor(p.Text)
									ui.Text(c, row[1]).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12).TextColor(p.Text)
								})
							}
							return
						}
						ui.Text(c, text("Information")).FontSize(15).FontWeight(600).TextColor(p.Text).Padding(2, 4, 6, 4).SingleLine()
						ui.Column(c).FillWidth().Gap(8).Padding(2, 4, 8, 4).Children(func() {
							for _, row := range infoRows {
								ui.Row(c).FillWidth().MinHeight(28).Gap(10).AlignItems(ui.Center).Children(func() {
									ui.Text(c, row[0]).Width(104).Shrink(0).SingleLine().FontSize(13).TextColor(p.Muted)
									ui.Text(c, row[1]).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(13).FontWeight(500).TextColor(p.Text).Selectable()
								})
							}
						})
					})
				}
			})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if isMobile {
				renderMobileCompactGhostAction(c, mobileCompactActionOpts{
					key:      "server-pair-" + m.serverID,
					p:        p,
					label:    tx.ServerPairNewDevice(),
					accent:   true,
					softFill: true,
					disabled: !m.pairView.canPair,
					onClick:  m.pairView.onPair,
				})
			} else {
				kit.SettingsPrimaryButton(c, "server-pair-"+m.serverID, p, tx.ServerPairNewDevice()).
					Disabled(!m.pairView.canPair).
					OnClick(m.pairView.onPair)
			}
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
			available := m.connected && s.Status.Version != "" && s.Status.Version != kongproto.Version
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
			if !d.host.IsDesktopPlatform() {
				ui.Row(c).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.ServerICloudMesh()).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, cloudDetail).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
					})
					if snap.Status.State == "available" || snap.Status.State == "temporarily_unavailable" {
						renderMobileCompactGhostAction(c, mobileCompactActionOpts{
							key: "server-icloud-sync", p: p, label: tx.ServerICloudSyncNow(),
							accent: true, softFill: true, disabled: snap.Syncing,
							onClick: d.host.TriggerCloudMeshSyncAndPublish,
						})
					}
				})
			} else {
				kit.SettingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
					if snap.Status.State == "available" || snap.Status.State == "temporarily_unavailable" {
						kit.SettingsButton(c, "server-icloud-sync", p, tx.ServerICloudSyncNow()).
							Disabled(snap.Syncing).
							OnClick(d.host.TriggerCloudMeshSyncAndPublish)
					}
				})
			}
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
	m := d.buildDeviceNodeView(tx, target)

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
	d.renderDeviceProxyCard(c, p, card, tx, m)
	d.renderDeviceAttributes(c, p, card, tx, m)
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
		kit.SettingsDrillRow(c, "devices-open-paired-"+m.serverID, p, tx.ServerPairedDevices(), "", tx.DevicesPairedCountFmt(pairedDeviceCount(m.pairView.pairedClients)), func() {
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
