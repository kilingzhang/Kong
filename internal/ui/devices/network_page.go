package devices

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
)

// networkPage is the Settings subpage of Devices › Network.
const networkPage = "network"

// renderNetworkPage is Devices › Network (docs/specs/devices.md 3.6): how
// the user's devices connect, Check Network, the accounts that add
// devices, relays, privacy, and this device's own network settings.
func (d *Controller) renderNetworkPage(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	phoneOnly := !d.host.IsDesktopPlatform() && !d.host.HasControlBackendFor(localServerID)
	m := d.buildDeviceNodeView(tx, localServerID)
	d.renderNetworkStatus(c, p, card, tx)
	d.renderNetworkAccounts(c, p, card, tx, m)
	d.renderNetworkRelays(c, p, card, tx, !phoneOnly && m.disabled)
	if !phoneOnly {
		d.renderNetworkPrivacy(c, p, card, tx, m)
	}
	if !d.host.IsDesktopPlatform() {
		d.renderNetworkThisPhone(c, p, card, tx)
	}
	if !phoneOnly {
		d.renderNetworkThisDevice(c, p, card, tx, m)
	}
}

// renderNetworkStatus is the status line, Check Network, and Connection
// Details, with the checklist under them once a check ran.
func (d *Controller) renderNetworkStatus(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	s := d.networkSummary(tx, p)
	dot := p.Success
	switch {
	case s.total == 0 || s.online == 0:
		dot = p.Muted
	case s.relayed > 0 || s.online < s.total:
		dot = p.Warning
	}
	phone := kit.IsPhoneWorkspace(c)
	buttons := func() {
		row := ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0)
		if phone {
			row.Shrink(1).MinWidth(0).Wrap()
		}
		row.Children(func() {
			label := tx.DevicesCheckNetwork()
			switch {
			case d.checking():
				label = tx.NetworkChecking()
			case d.P2PDiag.CheckShown:
				label = tx.NetworkCheckAgain()
			}
			kit.SettingsButton(c, "network-check", p, label).
				Disabled(d.checking()).
				OnClick(d.CheckNetwork)
			kit.SettingsButton(c, "network-connection-details", p, tx.DevicesConnectionDetails()).
				OnClick(func() { d.OpenConnectionsMonitorInSettings("") })
		})
	}
	kit.SettingsCard(c, card, func() {
		ui.Row(c.Key("network-status")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.RenderPixelStateDot(c, 8, dot, dot.Mix(ui.Hex("#ffffff"), 0.28), false, d.host.MotionDisabled(c)).Shrink(0)
			ui.Text(c, networkStatusLine(tx, s)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).Grow(1).MinWidth(0)
			if !phone {
				buttons()
			}
		})
		if phone {
			ui.Row(c).FillWidth().Padding(0, 0, 10, 0).Children(buttons)
		}
		if !d.P2PDiag.CheckShown {
			return
		}
		probe := d.effectiveP2PProbeSnapshot()
		lines := d.networkCheckLines(tx, probe, s, d.P2PDiag.ProxyApp, d.P2PDiag.Internet)
		for i, l := range lines {
			kit.SettingsRule(c, p)
			d.renderNetworkCheckLine(c, p, tx, i, l)
		}
		if d.checking() {
			return
		}
		kit.SettingsRule(c, p)
		ui.Row(c).FillWidth().Padding(10, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			label := tx.NetworkCopyReport()
			if time.Now().Before(d.P2PDiag.ReportCopiedUntil) {
				label = tx.ServerCopied()
			}
			services := c.Services()
			kit.SettingsButton(c, "network-copy-report", p, label).OnClick(func() {
				services.WriteClipboard(d.networkReport(probe, lines))
				d.P2PDiag.ReportCopiedUntil = time.Now().Add(2 * time.Second)
				d.host.InvalidateAllWindows()
			})
		})
	})
}

// renderNetworkCheckLine is one line of Check Network: its dot, what it
// checked, what it found, and the fix.
func (d *Controller) renderNetworkCheckLine(c *ui.Context, p kit.Palette, tx locales.Messages, idx int, l netCheckLine) {
	probing := d.checking()
	dot, textCol := p.Success, p.Muted
	switch l.state {
	case netCheckWarn:
		dot, textCol = p.Warning, p.Text
	case netCheckFail:
		dot, textCol = p.Danger, p.Text
	case netCheckSkipped:
		dot = p.Muted.Alpha(.5)
	}
	if probing {
		dot, textCol = p.Muted, p.Muted
	}
	ui.Row(c.Key(fmt.Sprintf("network-check-%d", idx))).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Size(10, 17).Center().Shrink(0).Children(func() {
			kit.RenderPixelStateDot(c, 7, dot, dot.Mix(ui.Hex("#ffffff"), 0.28), probing, d.host.MotionDisabled(c))
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, l.title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
			if probing {
				ui.Text(c, tx.NetworkChecking()).FontSize(kit.FontLabel).TextColor(textCol)
				return
			}
			ui.Text(c, l.text).FontSize(kit.FontLabel).TextColor(textCol).Selectable()
			if l.fix != "" {
				ui.Text(c, l.fix).FontSize(kit.FontLabel).TextColor(p.Muted)
			}
			if l.copyRules {
				label := tx.NetworkCopyRules()
				if time.Now().Before(d.P2PDiag.RulesCopiedUntil) {
					label = tx.ServerCopied()
				}
				services := c.Services()
				ui.Row(c).Padding(4, 0, 0, 0).Children(func() {
					kit.SettingsButton(c, "network-copy-rules", p, label).OnClick(func() {
						services.WriteClipboard(networkRulesSnippet)
						d.P2PDiag.RulesCopiedUntil = time.Now().Add(2 * time.Second)
						d.host.InvalidateAllWindows()
					})
				})
			}
		})
	})
}

// renderNetworkAccounts is Add devices by account: iCloud on Apple devices
// and Tailscale where it runs.
func (d *Controller) renderNetworkAccounts(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, m deviceNodeView) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	n := m.status.Network
	apple := m.isIngress && (runtime.GOOS == "darwin" || runtime.GOOS == "ios")
	tailscale := d.host.TargetSupportsTailscale(m.serverID)
	netErr := n.Error
	if netErr == m.lastErr {
		netErr = ""
	}
	tsErr := m.lastErr != "" && m.lastErrScope == kit.ServerErrScopeTailscale
	if !apple && !tailscale && !n.SmallMTUWarning && !tsErr && netErr == "" {
		return
	}
	kit.SettingsHeading(c, p, tx.NetworkAccountsHeading())
	kit.SettingsCard(c, card, func() {
		if apple {
			snap := d.host.AppleCloudStatusSnapshot()
			kit.SettingsRow(c, p, tx.ServerICloudMesh(), iCloudStatusDetail(tx, snap), func() {
				if snap.Status.State == "available" || snap.Status.State == "temporarily_unavailable" {
					sync := d.host.TriggerCloudMeshSyncAndPublish
					if !d.host.IsDesktopPlatform() {
						sync = d.host.TriggerCloudMeshSync
					}
					kit.SettingsButton(c, "network-icloud-sync", p, tx.ServerICloudSyncNow()).
						Disabled(snap.Syncing).
						OnClick(sync)
				}
			})
		}
		if tailscale {
			d.renderDevicesNodeTailscaleRows(c, p, tx, m, trackColor, text, apple)
			on := m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off"
			if on && (n.SignedIn || n.ActiveTailscaleMode == "tsnet" || m.draft.TailscaleMode == "tsnet" || !m.isIngress) {
				d.renderTailscaleExtraRows(c, p, tx, m, trackColor)
			}
		}
		if n.SmallMTUWarning {
			mtuParts := make([]string, 0, len(n.SmallMTUInterfaces))
			for _, iface := range n.SmallMTUInterfaces {
				mtuParts = append(mtuParts, fmt.Sprintf("%s (MTU %s)", iface.Name, strconv.Itoa(iface.MTU)))
			}
			smallMTUText := tx.ServerSmallMTUWarning(strings.Join(mtuParts, ", "), strconv.Itoa(n.SmallMTURequired), strconv.Itoa(n.SmallMTURecommended))
			ui.Row(c.Key("server-mtu-warning-"+m.serverID)).FillWidth().Padding(8, 0, 4, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.Warning)
				ui.Text(c, smallMTUText).FontSize(kit.FontLabel).TextColor(p.Warning).Grow(1).MinWidth(0).Selectable()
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

// renderTailscaleExtraRows are the Tailscale settings that apply once it
// is on: Serve, and with Kong's own Tailscale its name, tags, and control
// server.
func (d *Controller) renderTailscaleExtraRows(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, trackColor ui.Color) {
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	n := m.status.Network
	kit.SettingsRule(c, p)
	serveVal := n.SignedIn && m.draft.Serve
	kit.SettingsRow(c, p, text("Serve"), text("ServeDetail"), func() {
		kit.SettingsSwitchKeyed(c.Key("server-serve-"+m.serverID), &serveVal).
			Label(text("Serve")).
			Disabled(m.disabled || !n.SignedIn).
			OnChange(func() {
				next := m.draft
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
	if n.ActiveTailscaleMode == "tailscaled" {
		return
	}
	kit.SettingsRule(c, p)
	hostnameDraft := ui.Local(c.Root(), "server-hostname-draft-"+m.serverID, func() string {
		return m.draft.Hostname
	})
	lastSyncedHost := ui.Local(c.Root(), "server-hostname-synced-"+m.serverID, func() string {
		return m.draft.Hostname
	})
	if *lastSyncedHost != m.draft.Hostname && *hostnameDraft == *lastSyncedHost {
		*hostnameDraft = m.draft.Hostname
		*lastSyncedHost = m.draft.Hostname
	}
	hostnameDetail := text("HostnameDetail")
	if n.SignedIn && n.DNSName != "" {
		assignedShort := strings.Split(n.DNSName, ".")[0]
		if assignedShort != "" && !strings.EqualFold(assignedShort, strings.TrimSpace(m.draft.Hostname)) {
			hostnameDetail = tx.ServerHostnameAssignedFmt(n.DNSName)
		}
	}
	kit.SettingsRow(c, p, text("Hostname"), hostnameDetail, func() {
		applyHost := func() {
			next := m.draft
			next.Hostname = *hostnameDraft
			*lastSyncedHost = *hostnameDraft
			m.onApplySettings(next)
		}
		field := kit.SettingsTextField(c, "server-hostname-"+m.serverID, hostnameDraft, text("Hostname"), "", 240).
			Disabled(m.disabled).
			OnChange(func() {
				next := m.draft
				next.Hostname = *hostnameDraft
				m.onMarkDirty(next)
			}).
			OnSubmit(applyHost)
		if m.isIngress {
			field.OnUnmount(applyHost)
		}
		if field.FocusLeft() {
			applyHost()
		}
	})

	kit.SettingsRule(c, p)
	d.tailscaleNodeTagsSection(c, p, tx, trackColor, m)

	kit.SettingsRule(c, p)
	controlDetail := tx.ServerControlDetailSignedOut()
	if n.SignedIn {
		controlDetail = tx.ServerControlDetailSignedIn()
	}
	controlDisplay, controlTooltip := "Tailscale", "https://controlplane.tailscale.com"
	if !isDefaultTailscaleControlURL(m.draft.ControlURL) {
		controlDisplay = strings.TrimSpace(m.draft.ControlURL)
		controlTooltip = controlDisplay
	}
	kit.SettingsRow(c, p, text("ControlServer"), controlDetail, func() {
		ui.Text(c, controlDisplay).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(260).Tooltip(controlTooltip)
	})
}

// renderNetworkRelays is Relays: Kong's public relays and the user's own.
func (d *Controller) renderNetworkRelays(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, disabled bool) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	connected := connectedRelayHosts(d.effectiveP2PProbeSnapshot().Relays)
	kit.SettingsHeading(c, p, tx.NetworkRelays())
	kit.SettingsCard(c, card, func() {
		public := !disableDef
		detail := tx.NetworkPublicRelaysNeedOwn()
		if len(relays) > 0 {
			detail = tx.NetworkPublicRelaysDetail()
		}
		kit.SettingsRow(c, p, tx.NetworkPublicRelays(), detail, func() {
			kit.SettingsSwitchKeyed(c.Key("network-public-relays"), &public).
				Label(tx.NetworkPublicRelays()).
				// Without relays of their own, turning these off would
				// leave none.
				Disabled(disabled || (len(relays) == 0 && public)).
				OnChange(func() { d.SetPersonalIrohMergeGlobal(public) })
		})
		kit.SettingsRule(c, p)
		syncNote := tx.ServerIrohRelaySyncLocal()
		if d.host.AppleCloudStatusSnapshot().Status.State == "available" {
			syncNote = tx.ServerIrohRelaySyncICloud()
		}
		kit.SettingsRow(c, p, tx.NetworkOwnRelays(), syncNote, func() {
			kit.SettingsButton(c, "network-relay-add", p, tx.NetworkAddRelay()).
				Disabled(disabled || d.P2PDiag.P2PRelayEditorOpen).
				OnClick(d.OpenAddPersonalIrohRelay)
		})
		if len(relays) > 0 {
			ui.Column(c.Key("network-relay-list")).FillWidth().Padding(0, 0, 10, 0).Gap(8).Children(func() {
				for idx, relay := range relays {
					d.renderPersonalIrohRelayRow(c, p, personalIrohRelayRowOpts{
						KeyPrefix: "network",
						Connected: connected[strings.ToLower(meshconn.FormatIrohRelayHost(relay.URL))],
						Relay:     relay,
						Disabled:  disabled,
						ShowSep:   idx > 0,
					})
				}
			})
		}
		if d.P2PDiag.P2PRelayEditorOpen {
			ui.Column(c).FillWidth().Padding(0, 0, 10, 0).Children(func() {
				d.renderPersonalIrohRelayEditor(c, p, trackColor, "network", disabled)
			})
		}
	})
	kit.SettingsFootnote(c, p, tx.NetworkRelaysFootnote())
}

// renderNetworkPrivacy is Privacy: Stay off public lookup.
func (d *Controller) renderNetworkPrivacy(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, m deviceNodeView) {
	kit.SettingsHeading(c, p, tx.NetworkPrivacyHeading())
	kit.SettingsCard(c, card, func() {
		private := m.draft.IrohDisablePublicDiscovery
		kit.SettingsRow(c, p, tx.NetworkStayOffLookup(), tx.NetworkStayOffLookupDetail(), func() {
			kit.SettingsSwitchKeyed(c.Key("network-stay-off-lookup"), &private).
				Label(tx.NetworkStayOffLookup()).
				Disabled(m.disabled).
				OnChange(func() {
					next := m.draft
					next.IrohDisablePublicDiscovery = private
					if m.isIngress {
						m.onMarkDirty(next)
						d.ApplyPersonalIrohRelaysToClient()
					}
					m.onApplySettings(next)
				})
		})
	})
}

// renderNetworkThisDevice is This Mac: Kong's server, the proxy, Import SSH
// Hosts, and this device's address. A phone shows the computer it goes
// through here, by its name.
func (d *Controller) renderNetworkThisDevice(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, m deviceNodeView) {
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	heading := m.heading
	if d.host.IsDesktopPlatform() {
		heading = d.thisDeviceBadge(c, tx)
	}
	n := m.status.Network
	kit.SettingsHeading(c, p, heading)
	kit.SettingsCard(c, card, func() {
		first := true
		rule := func() {
			if !first {
				kit.SettingsRule(c, p)
			}
			first = false
		}
		if m.isLocalUnix {
			rule()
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
			kit.SettingsRow(c, p, tx.NetworkServer(), detail, func() {
				if !m.connected {
					kit.SettingsPrimaryButton(c, "server-start", p, text("Start")).Disabled(m.connecting || m.stopping).OnClick(d.host.ConnectServerAsync)
					return
				}
				kit.SettingsButton(c, "server-restart", p, text("Restart")).Disabled(m.disabled).OnClick(d.host.ConfirmRestartServer)
			})
		}
		rule()
		d.renderDeviceProxyRows(c, p, tx, m)
		if d.host.TargetSupportsSSHOutbound(localServerID) && d.host.HasControlBackendFor(localServerID) {
			rule()
			kit.SettingsRow(c, p, tx.NetworkSSHTitle(), tx.NetworkSSHDetail(), func() {
				kit.SettingsButton(c, "devices-import-ssh", p, tx.RemoteImportConfig()).OnClick(d.OpenSSHConfigImportModal)
			})
		}
		if m.connected && len(n.P2PAddresses) > 0 {
			rule()
			addr := n.P2PAddresses[0]
			kit.SettingsRow(c, p, tx.NetworkAddress(), tx.NetworkAddressDetail(), func() {
				copiedUntil := ui.Local(c.Root(), "network-address-copied-"+m.serverID, func() time.Time { return time.Time{} })
				label, icon := text("Copy"), kit.CopyIcon
				if rem := copiedUntil.Sub(c.Now()); rem > 0 {
					label, icon = text("Copied"), kit.CopiedIcon
					c.After(rem)
				}
				services := c.Services()
				kit.SettingsIconButton(c, "network-copy-address-"+m.serverID, p, label, icon).Tooltip(addr).OnClick(func() {
					services.WriteClipboard(addr)
					*copiedUntil = c.Now().Add(2 * time.Second)
					d.host.InvalidateAllWindows()
				})
			})
		}
	})
}
