package devices

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type deviceNodeView struct {
	serverID    string
	isIngress   bool
	isLocalUnix func() bool
	heading     func() string
	serverTitle func() string
	connected   func() bool
	connecting  func() bool
	stopping    func() bool
	disabled    func() bool
	// linkState and linkText are where the link to another computer
	// stands: a state shown instead of its path, and its path, delay and
	// loss while up.
	linkState       func() string
	linkText        func() string
	status          kongproto.ServerStatus
	draft           func() kongproto.ServerSettings
	lastErr         func() string
	lastErrScope    func() string
	clearErr        func()
	onApplySettings func(next kongproto.ServerSettings)
	onMarkDirty     func(next kongproto.ServerSettings)
	tsView          deviceNodeTailscaleView
}

type deviceNodeTailscaleView struct {
	tsSigningIn    func() bool
	tsSigningOut   func() bool
	tsAuthURL      func() string
	tsStatusTitle  func() string
	tsStatusDetail func() string
	onTSSignIn     func()
	onTSSignOut    func()
	onTSReopen     func()
	onTSCancel     func()
}

func (d *Controller) buildDeviceNodeView(tx locales.Messages, target string) deviceNodeView {
	sid := kit.NormalizeServerID(target)
	if sid == localServerID {
		return d.buildIngressDeviceNodeView(tx)
	}
	return d.buildRemoteDeviceNodeView(tx, sid)
}

func (d *Controller) buildIngressDeviceNodeView(tx locales.Messages) deviceNodeView {
	s := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
	hasBackend := live.Of(func() bool { return d.host.HasControlBackendFor(localServerID) })
	isLocalUnix := live.Of(func() bool { return d.host.CanOpenInLocalHostShell(localServerID) })
	remoteLabel := live.Of(func() string {
		remoteLabel := d.host.IngressGatewayDisplayLabel()
		if remoteLabel == "" {
			if d.host.IsDesktopPlatform() {
				remoteLabel = d.host.LocalDeviceName()
			} else {
				remoteLabel = tx.GatewayIngressTitle()
			}
		}
		return remoteLabel
	})
	heading := live.Of(func() string {
		switch {
		case !isLocalUnix():
			return remoteLabel()
		case runtime.GOOS != "darwin":
			return tx.ServerThisDeviceHeading()
		}
		return tx.ServerThisMacHeading()
	})
	serverTitle := remoteLabel
	tsTitle, tsDetail := live.Pair(func() (string, string) { return d.tailscaleStatusPresentation(tx, s()) })
	if live.Read(func() bool {
		return s().Status.Network.ActiveTailscaleMode == "tailscaled" && s().Status.Network.SignedIn
	}) {
		tsTitle = tx.ServerTailscaleAutoAdopted()
	}
	return deviceNodeView{
		linkState:    live.Just(""),
		linkText:     live.Just(""),
		serverID:     localServerID,
		isIngress:    true,
		isLocalUnix:  isLocalUnix,
		heading:      heading,
		serverTitle:  serverTitle,
		connected:    live.Of(func() bool { return s().Ops.Connected || hasBackend() }),
		connecting:   live.Of(func() bool { return s().Ops.Connecting }),
		stopping:     live.Of(func() bool { return s().Ops.Stopping }),
		disabled:     live.Of(func() bool { return !(s().Ops.Connected || hasBackend()) || s().Ops.Busy || s().Ops.Stopping }),
		status:       live.Read(func() kongproto.ServerStatus { return s().Status }),
		draft:        live.Of(func() kongproto.ServerSettings { return s().Draft }),
		lastErr:      live.Of(func() string { return s().LastErr }),
		lastErrScope: live.Of(func() string { return s().LastErrScope }),
		clearErr:     func() { d.host.ClearLocalServerErr(); d.host.InvalidateAllWindows() },
		onApplySettings: func(next kongproto.ServerSettings) {
			d.host.SetLocalServerDraft(next, false)
			d.host.ApplyServerSettings()
		},
		onMarkDirty: func(next kongproto.ServerSettings) {
			d.host.SetLocalServerDraft(next, true)
		},
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    live.Of(func() bool { return d.Tailscale.SigningIn }),
			tsSigningOut:   live.Of(func() bool { return d.Tailscale.SigningOut }),
			tsAuthURL:      live.Of(func() string { return d.tailscaleActiveAuthURL(s()) }),
			tsStatusTitle:  live.Of(func() string { return tsTitle }),
			tsStatusDetail: live.Of(func() string { return tsDetail }),
			onTSSignIn:     d.OpenTailnetSignInSheet,
			onTSSignOut: func() {
				d.ConfirmServerAction(tx.ServerSignOutTitle(), tx.ServerSignOutDetail(), tx.ServerSignOutConfirm(), d.SignOutTailscale)
			},
			onTSReopen: d.ReopenTailscaleSignIn,
			onTSCancel: d.CancelTailscaleSignIn,
		},
	}
}

func (d *Controller) buildRemoteDeviceNodeView(tx locales.Messages, sid string) deviceNodeView {
	st := live.Of(func() RemoteDeviceSnapshot {
		st, _ := d.host.RemoteDeviceSnapshot(sid)
		return st
	})
	conn := live.Of(func() RemoteConnInfo {
		conn, _ := d.host.RemoteConnSnapshot(sid)
		return conn
	})
	live.Ask(func() bool { return conn().Connected }, func(bool) {
		d.host.RefreshRemoteDeviceStatusAsync(sid, false)
		d.host.RefreshRemoteDeviceHostStatusAsync(sid, false)
	})
	devLabel := live.Of(func() string { return d.host.ServerLabel(sid) })
	n := live.Of(func() kongproto.NetworkStatus { return st().Status.Network })
	if live.Read(func() bool { return n().ActiveTailscaleMode == "tailscaled" && n().SignedIn }) {
	} else if live.Read(func() bool { return n().SignedIn }) {
	}
	tsTitle := live.Of(func() string {
		tsTitle := tx.ServerTailscaleSignInTitle()
		if n().ActiveTailscaleMode == "tailscaled" && n().SignedIn {
			tsTitle = tx.ServerTailscaleAutoAdopted()
		} else if n().SignedIn {
			tsTitle = tx.ServerSignedIn()
		}
		return tsTitle
	})
	tsDetail := live.Of(func() string {
		tsDetail := tx.ServerTailscaleSignInSubtitle()
		if n().ActiveTailscaleMode == "tailscaled" && n().SignedIn {
			tsDetail = ""
		} else if n().SignedIn {
			id := live.Of(func() string { return kit.FirstNonEmptyString(n().LoginName, n().DNSName) })
			if id() != "" {
				tsDetail = tx.ServerSignedInAs() + " " + id()
			} else {
				tsDetail = ""
			}
		}
		return tsDetail
	})
	return deviceNodeView{
		serverID:     sid,
		isIngress:    false,
		isLocalUnix:  live.Just(false),
		heading:      devLabel,
		serverTitle:  devLabel,
		connected:    live.Of(func() bool { return conn().Connected }),
		connecting:   live.Of(func() bool { return conn().Connecting }),
		stopping:     live.Just(false),
		disabled:     live.Of(func() bool { return !conn().Connected || st().Busy }),
		linkState:    live.Of(func() string { return kit.LinkStateText(tx, conn().LinkState) }),
		linkText:     live.Of(func() string { return kit.LinkSummaryText(tx, conn().LinkPath, conn().RTTMs, conn().LinkLossPermille) }),
		status:       live.Read(func() kongproto.ServerStatus { return st().Status }),
		draft:        live.Of(func() kongproto.ServerSettings { return st().Draft }),
		lastErr:      live.Of(func() string { return st().LastErr }),
		lastErrScope: live.Of(func() string { return st().LastErrScope }),
		clearErr:     func() { d.host.ClearRemoteDeviceErr(sid); d.host.InvalidateAllWindows() },
		onApplySettings: func(next kongproto.ServerSettings) {
			d.host.ApplyRemoteServerSettings(sid, next, false)
		},
		onMarkDirty: func(next kongproto.ServerSettings) {
			d.host.MarkRemoteDeviceSettingsDirty(sid, next)
		},
		tsView: deviceNodeTailscaleView{
			tsSigningIn:    live.Of(func() bool { return st().SigningIn }),
			tsSigningOut:   live.Of(func() bool { return st().SigningOut }),
			tsAuthURL:      live.Of(func() string { return strings.TrimSpace(st().PendingAuthURL) }),
			tsStatusTitle:  tsTitle,
			tsStatusDetail: tsDetail,
			onTSSignIn:     func() { d.OpenTailnetSignInSheetFor(sid) },
			onTSSignOut:    func() { d.host.RemoteServerLogoutTailscale(sid, false) },
			onTSReopen: func() {
				if u := strings.TrimSpace(st().PendingAuthURL); u != "" {
					_ = d.host.OpenServerExternalURL(u)
				}
			},
			onTSCancel: func() { d.host.RemoteServerCancelTailscaleLogin(sid) },
		},
	}
}

// renderDevicesNodeTailscaleRows are Tailscale's rows: on or off, and its
// sign-in. leadingRule separates them from a row above.
func (d *Controller) renderDevicesNodeTailscaleRows(p kit.Palette, tx locales.Messages, m deviceNodeView, trackColor style.Color, text func(string) string, leadingRule bool) {
	live.Show(func() bool { return d.host.TargetSupportsTailscale(m.serverID) }, func() {
		n := m.status.Network
		off := live.Of(func() bool { return !m.draft().TailscaleEnabled || m.draft().TailscaleMode == "off" })
		mode := live.Copy(func() int {
			if off() {
				return 1
			}
			return 0
		})
		if leadingRule {
			kit.SettingsRule(p)
		}
		renderTSModeSeg := func(minW float32) {
			kit.SettingsSegmented("node-ts-mode-"+m.serverID, mode, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeOff()).
				Label(tx.ServerTailscaleModeLabel()).
				Style(style.MinWidth(minW), style.NoShrink(true)).
				Disabled(m.disabled).
				OnChange(func() {
					next := m.draft()
					if mode.Peek() == 0 {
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
			ui.Row().Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(12), style.Align(style.Center)).Children(func() {
				ui.Text("Tailscale").Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0))
				renderTSModeSeg(132)
			})
		} else {
			kit.SettingsRow(p, "Tailscale", "", func() { renderTSModeSeg(152) })
		}

		if live.Read(off) {
			return
		}
		kit.SettingsRule(p)
		enrolling := live.Of(func() bool {
			return !n.SignedIn && !m.tsView.tsSigningOut() && (m.tsView.tsAuthURL() != "" || m.tsView.tsSigningIn() || (m.draft().TailscaleEnabled && m.draft().TailscaleMode != "off" && n.State == "starting"))
		})
		if !d.host.IsDesktopPlatform() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Width(28), style.Height(28), style.Radius(8), style.Background(trackColor), style.BorderWidth(0.5), style.BorderColor(style.Palette.Text.Alpha(.08)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
					kit.TailnetIcon.StandardView(p.Muted)
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(m.tsView.tsStatusTitle).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"))
					live.Show(func() bool { return m.tsView.tsStatusDetail() != "" }, func() {
						ui.Text(m.tsView.tsStatusDetail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
					})
				})
				live.View(func() {
					switch {
					case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
						if len(n.TailscaleAddresses) > 0 {
							ui.Text(n.TailscaleAddresses[0]).Style(style.FontSize(kit.FontLabel), live.Style(func() style.Attr { return style.Font(d.host.MonoFontFamily()) }), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(140))
						}
					case live.Read(m.tsView.tsSigningOut):
						renderMobileCompactGhostAction(mobileCompactActionOpts{key: "server-signout-" + m.serverID, p: p, label: text("SignOut"), disabled: live.Just(true)})
					case n.SignedIn || n.NeedsMachineAuth:
						live.View(func() {
							renderMobileCompactGhostAction(live.Read(func() mobileCompactActionOpts {
								return mobileCompactActionOpts{
									key: "server-signout-" + m.serverID, p: p, label: text("SignOut"),
									danger: true, softFill: true, disabled: live.Just(m.disabled()), onClick: m.tsView.onTSSignOut,
								}
							}))
						})
					case live.Read(func() bool { return enrolling() && m.tsView.onTSCancel != nil }):
						ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							live.Show(func() bool { return m.tsView.tsAuthURL() != "" && m.tsView.onTSReopen != nil }, func() {
								live.View(func() {
									renderMobileCompactGhostAction(live.Read(func() mobileCompactActionOpts {
										return mobileCompactActionOpts{
											key: "server-signin-reopen", p: p, label: tx.ServerTailscaleReopen(),
											accent: true, softFill: true, disabled: live.Just(!m.connected() || m.stopping()), onClick: m.tsView.onTSReopen,
										}
									}))
								})
							})
							live.View(func() {
								renderMobileCompactGhostAction(live.Read(func() mobileCompactActionOpts {
									return mobileCompactActionOpts{
										key: "server-signin-cancel", p: p, label: text("Cancel"),
										disabled: live.Just(!m.connected() || m.stopping()), onClick: m.tsView.onTSCancel,
									}
								}))
							})
						})
					default:
						live.View(func() {
							renderMobileCompactGhostAction(live.Read(func() mobileCompactActionOpts {
								return mobileCompactActionOpts{
									key: "server-signin-" + m.serverID, p: p, label: tx.ServerTailscaleSignInAction(),
									accent: true, softFill: true, disabled: live.Just(m.disabled() || m.tsView.tsSigningIn()), onClick: m.tsView.onTSSignIn,
								}
							}))
						})
					}
				})
			})
			return
		}
		kit.ServerIdentityRow(p, live.Read(m.tsView.tsStatusTitle), live.Read(m.tsView.tsStatusDetail), trackColor, func() {
			live.View(func() {
				switch {
				case n.ActiveTailscaleMode == "tailscaled" && n.SignedIn:
					if len(n.TailscaleAddresses) > 0 {
						ui.Text(n.TailscaleAddresses[0]).Style(style.FontSize(kit.FontLabel), live.Style(func() style.Attr { return style.Font(d.host.MonoFontFamily()) }), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(220))
					}
				case live.Read(m.tsView.tsSigningOut):
					kit.SettingsButton("server-signout-"+m.serverID, p, text("SignOut")).Disabled(true)
				case n.SignedIn || n.NeedsMachineAuth:
					kit.SettingsButton("server-signout-"+m.serverID, p, text("SignOut")).Disabled(m.disabled).OnClick(m.tsView.onTSSignOut)
				case live.Read(func() bool { return enrolling() && m.tsView.onTSCancel != nil }):
					ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						live.Show(func() bool { return m.tsView.tsAuthURL() != "" && m.tsView.onTSReopen != nil }, func() {
							kit.SettingsPrimaryButton("server-signin-reopen", p, tx.ServerTailscaleReopen()).
								Tooltip(tx.ServerTailscaleReopenTooltip()).
								Disabled(live.Of(func() bool { return !m.connected() || m.stopping() })).
								OnClick(m.tsView.onTSReopen)
						})
						kit.SettingsButton("server-signin-cancel", p, text("Cancel")).
							Tooltip(tx.ServerTailscaleCancelSignInTooltip()).
							Disabled(live.Of(func() bool { return !m.connected() || m.stopping() })).
							OnClick(m.tsView.onTSCancel)
					})
				default:
					kit.SettingsPrimaryButton("server-signin-"+m.serverID, p, tx.ServerTailscaleSignInAction()).
						Disabled(live.Of(func() bool { return m.disabled() || m.tsView.tsSigningIn() })).
						OnClick(m.tsView.onTSSignIn)
				}
			})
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

// RenderDevicesSettings renders a page of Settings › Devices
// (docs/specs/devices.md 3.2): your devices, the nearby ones, and Network; or
// Network, or a device's page.
func (d *Controller) RenderDevicesSettings(p kit.Palette, card style.Color, subpage string) {
	tx := d.host.Tx()
	if id, rest, ok := parseDeviceSubpage(subpage); ok {
		d.renderDeviceSubpage(p, card, id, rest)
	} else if subpage == networkPage {
		live.View(func() { d.renderNetworkPage(p, card, tx) })
	} else {
		d.renderRemovedBanner(p, card)
		d.RenderRemoteHostsSettings(p, card)
		d.discoveredHostsSection(p, card)
		kit.SettingsCardGap()
		kit.SettingsCard(card, func() {
			kit.SettingsDrillRow("devices-open-network", p, tx.DevicesNetworkTitle(), tx.DevicesNetworkDetail(), "", func() {
				d.host.NavigateSettingsSubpage(networkPage)
			})
		})
	}
	ui.Box().Style(style.Height(8))
}
