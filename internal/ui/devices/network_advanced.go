package devices

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (d *Controller) renderNodeP2PDiagnosticsNote(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView) {
	n := m.status.Network
	p2pWarn := ""
	if n.IrohRelayConnected && !n.IrohHasPublicAddr && len(n.IrohDirectAddrs) > 0 {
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

func (d *Controller) renderNodeIngressAddressSection(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView, text func(string) string) {
	n := m.status.Network
	s := d.host.LocalServerSnapshot()
	address := n.Address
	addrDetail := d.serverRemoteAddressDetail(tx, s)
	if address != "" && (len(n.LANAddresses) == 0 || address != n.LANAddresses[0]) {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
			label, icon := text("Copy"), kit.CopyIcon
			if time.Now().Before(d.PairModal.CopiedUntil) {
				label, icon = text("Copied"), kit.CopiedIcon
			}
			services := c.Services()
			kit.SettingsIconButton(c, "server-copy-remote-address", p, label, icon).Tooltip(label).OnClick(func() {
				services.WriteClipboard(address)
				d.PairModal.CopiedUntil = time.Now().Add(2 * time.Second)
				d.host.InvalidateAllWindows()
			})
		})
	} else if address == "" && len(n.LANAddresses) == 0 {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
			if s.Ops.Connected && n.SignedIn && s.Draft.Serve && (n.MagicDNSDisabled || n.Error != "") {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if n.MagicDNSDisabled && isDefaultTailscaleControlURL(s.Draft.ControlURL) {
						kit.SettingsButton(c, "server-open-dns-settings", p, tx.ServerOpenDNSSettings()).
							OnClick(func() { _ = d.host.OpenServerExternalURL("https://login.tailscale.com/admin/dns") })
					}
					kit.SettingsButton(c, "server-retry-serve", p, tx.ServerRetryServe()).
						Tooltip(tx.ServerRetryServeTooltip()).
						Disabled(m.disabled).
						OnClick(d.RetryTailscaleServe)
				})
			}
		})
	}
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

		if showBuiltInFields && m.isIngress {
			kit.SettingsRule(c, p)
			d.tailscaleMainTagsSection(c, p, tx, trackColor, m.disabled)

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
		lanVal := m.draft.LANEnabled
		lanDetail := tx.ServerLANDirectDetail()
		if len(n.LANAddresses) > 0 {
			lanDetail = tx.ServerLANListening(strings.Join(n.LANAddresses, ", "))
		}
		kit.SettingsRow(c, p, tx.ServerLANDirect(), lanDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if len(n.LANAddresses) > 0 {
					now := c.Now()
					copiedUntil := ui.Local(c.Root(), "server-copy-lan-until-"+m.serverID, func() time.Time { return time.Time{} })
					copyLabel, copyIc := text("Copy"), kit.CopyIcon
					if rem := copiedUntil.Sub(now); rem > 0 {
						copyLabel, copyIc = text("Copied"), kit.CopiedIcon
						c.After(rem)
					}
					services := c.Services()
					kit.SettingsIconButton(c, "server-copy-address-"+m.serverID, p, copyLabel, copyIc).Tooltip(n.LANAddresses[0]).OnClick(func() {
						services.WriteClipboard(n.LANAddresses[0])
						*copiedUntil = c.Now().Add(2 * time.Second)
						d.host.InvalidateAllWindows()
					})
				}
				kit.SettingsSwitchKeyed(c.Key("server-lan-enabled-"+m.serverID), &lanVal).
					Label(tx.ServerLANDirect()).
					Disabled(m.disabled).
					OnChange(func() {
						next := m.draft
						next.LANEnabled = lanVal
						m.onApplySettings(next)
					})
			})
		})

		kit.SettingsRule(c, p)
		p2pVal := m.draft.P2PEnabled
		p2pDetail := tx.ServerP2PDetail()
		if p2pVal && m.connected {
			switch {
			case n.IrohRelayError != "" && !n.IrohRelayConnected:
				p2pDetail = tx.ServerP2PErrorFmt(n.IrohRelayError)
			case n.IrohRelayURL != "":
				p2pDetail = tx.ServerP2PRelayFmt(d.FormatIrohRelayDisplay(n.IrohRelayURL))
			case n.IrohEndpointID != "":
				p2pDetail = tx.ServerP2PReady()
			default:
				p2pDetail = tx.ServerP2PStarting()
			}
		}
		kit.SettingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if p2pVal && m.connected && len(n.P2PAddresses) > 0 {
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
				if p2pVal && m.connected {
					if m.isIngress {
						kit.SettingsButton(c, "server-p2p-diagnose", p, tx.ServerP2PDiagnose()).
							Disabled(m.disabled).
							OnClick(d.OpenP2PDiagnostics)
					}
					probeLbl := tx.ServerP2PRefresh()
					if m.tsView.p2pProbing {
						probeLbl = tx.ServerP2PRefreshing()
					}
					kit.SettingsButton(c, "server-p2p-probe-"+m.serverID, p, probeLbl).
						Disabled(m.disabled || m.tsView.p2pProbing).
						OnClick(m.tsView.onProbeP2P)
				}
				kit.SettingsSwitchKeyed(c.Key("server-p2p-enabled-"+m.serverID), &p2pVal).
					Label(tx.ServerP2PDirect()).
					Disabled(m.disabled).
					OnChange(func() {
						next := m.draft
						next.P2PEnabled = p2pVal
						m.onApplySettings(next)
					})
			})
		})
		if p2pVal && m.connected {
			d.renderNodeP2PDiagnosticsNote(c, p, tx, m)
		}
		if m.isIngress {
			d.renderNodeIngressAddressSection(c, p, tx, m, text)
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
