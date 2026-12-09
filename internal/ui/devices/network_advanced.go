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

func (d *Controller) renderNodeP2PDiagnosticsNote(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView) {
	n := m.status.Network
	p2pWarn := ""
	if kongproto.IrohRelaysConnected(n.IrohRelays) && !n.IrohHasPublicAddr && len(n.IrohDirectAddrs) > 0 {
		if n.IrohFakeIPTUN {
			p2pWarn = tx.ServerP2PWarningFakeIPTUN()
		} else {
			p2pWarn = tx.ServerP2PWarningNoPublicUDP()
		}
	}
	var probeParts []string
	for _, pr := range m.tsView.p2pProbe.RelayProbes {
		host := d.FormatIrohRelayDisplay(pr.URL)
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
	if p2pWarn == "" && len(probeParts) == 0 {
		return
	}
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
				FontSize(11).Font(d.host.MonoFontFamily()).TextColor(p.Muted)
		}
	})
}

func (d *Controller) renderNodeIngressRelaysSection(c *ui.Context, p kit.Palette, m deviceNodeView) {
	kit.SettingsRule(c, p)
	d.renderPersonalIrohRelaysSection(c, p, "server-iroh", m.disabled)
}

func (d *Controller) renderNodeNetworkTailscaleAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color, m deviceNodeView, trackColor ui.Color) {
	tx := d.host.Tx(c)
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	n := m.status.Network
	showBuiltInFields := n.ActiveTailscaleMode != "tailscaled"
	kit.SettingsHeading(c, p, tx.DevicesTailscaleAdvancedHeading())
	kit.SettingsCard(c, card, func() {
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

		if showBuiltInFields {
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
		}

		kit.SettingsRule(c, p)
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
		kit.SettingsRow(c, p, text("RestrictAccount"), restrictDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("server-restrict-"+m.serverID), &restrictVal).
				Label(text("RestrictAccount")).
				Disabled(m.disabled || tagged).
				OnChange(func() {
					next := m.draft
					next.RestrictAccount = restrictVal
					next.AllowTailnetMembers = !restrictVal
					m.onApplySettings(next)
				})
		})

		if showBuiltInFields {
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
				ui.Text(c, controlDisplay).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(260).Tooltip(controlTooltip)
			})
		}
	})
}

func (d *Controller) nodeNetworkAdvancedSubpage(c *ui.Context, p kit.Palette, card ui.Color, m deviceNodeView) {
	t := c.Theme()
	tx := d.host.Tx(c)
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil) }
	n := m.status.Network
	tailscaleOn := d.host.TargetSupportsTailscale(m.serverID) && m.draft.TailscaleEnabled && m.draft.TailscaleMode != "off"

	kit.SettingsHeading(c, p, tx.DevicesNetworkAdvancedHeading(), true)
	kit.SettingsCard(c, card, func() {
		linkDetail := tx.ServerDeviceLinkDetail()
		if m.connected {
			relays, relayErr := d.connectedRelayLabels(n.IrohRelays)
			switch {
			case relays == "" && relayErr != "":
				linkDetail = tx.ServerP2PErrorFmt(relayErr)
			case relays != "":
				linkDetail = tx.ServerP2PRelayFmt(relays)
			case n.IrohEndpointID != "":
				linkDetail = tx.ServerP2PReady()
			default:
				linkDetail = tx.ServerP2PStarting()
			}
		}
		kit.SettingsRow(c, p, tx.ServerDeviceLink(), linkDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if m.connected && len(n.P2PAddresses) > 0 {
					now := c.Now()
					copiedUntil := ui.Local(c.Root(), "server-copy-p2p-until-"+m.serverID, func() time.Time { return time.Time{} })
					copyLabel, copyIc := text("Copy"), kit.CopyIcon
					if rem := copiedUntil.Sub(now); rem > 0 {
						copyLabel, copyIc = text("Copied"), kit.CopiedIcon
						c.After(rem)
					}
					services := c.Services()
					kit.SettingsIconButton(c, "server-copy-p2p-address-"+m.serverID, p, copyLabel, copyIc).Tooltip(n.P2PAddresses[0]).OnClick(func() {
						services.WriteClipboard(n.P2PAddresses[0])
						*copiedUntil = c.Now().Add(2 * time.Second)
						d.host.InvalidateAllWindows()
					})
				}
				if m.connected {
					if m.isIngress {
						kit.SettingsButton(c, "server-p2p-diagnose", p, tx.ServerP2PDiagnose()).
							Disabled(m.disabled).
							OnClick(d.OpenP2PDiagnosticsInSettings)
					}
					probeLbl := tx.ServerP2PRefresh()
					if m.tsView.p2pProbing {
						probeLbl = tx.ServerP2PRefreshing()
					}
					kit.SettingsButton(c, "server-p2p-probe-"+m.serverID, p, probeLbl).
						Disabled(m.disabled || m.tsView.p2pProbing).
						OnClick(m.tsView.onProbeP2P)
				}
			})
		})
		if m.connected {
			d.renderNodeP2PDiagnosticsNote(c, p, tx, m)
		}
		if m.isIngress {
			d.renderNodeIngressRelaysSection(c, p, m)
		}

		kit.SettingsRule(c, p)
		privDisc := m.draft.IrohDisablePublicDiscovery
		kit.SettingsRow(c, p, tx.ServerIrohPrivateDiscoveryLabel(), tx.ServerIrohPrivateDiscoveryDetail(), func() {
			kit.SettingsSwitchKeyed(c.Key("server-iroh-private-discovery-"+m.serverID), &privDisc).
				Label(tx.ServerIrohPrivateDiscoveryLabel()).
				Disabled(m.disabled).
				OnChange(func() {
					next := m.draft
					next.IrohDisablePublicDiscovery = privDisc
					if m.isIngress {
						m.onMarkDirty(next)
						d.ApplyPersonalIrohRelaysToClient()
					}
					m.onApplySettings(next)
				})
		})
	})

	if tailscaleOn && (n.SignedIn || n.ActiveTailscaleMode == "tsnet" || m.draft.TailscaleMode == "tsnet" || !m.isIngress) {
		d.renderNodeNetworkTailscaleAdvancedCard(c, p, card, m, trackColor)
	}
}

// connectedRelayLabels names the relays a device is connected to, home relay
// first, or returns the first error when it is connected to none.
func (d *Controller) connectedRelayLabels(relays []kongproto.IrohRelayStatus) (labels, firstErr string) {
	var names []string
	for _, r := range relays {
		if r.Connected {
			names = append(names, d.FormatIrohRelayDisplay(r.URL))
		} else if firstErr == "" && r.Error != "" {
			firstErr = r.Error
		}
	}
	return strings.Join(names, ", "), firstErr
}
