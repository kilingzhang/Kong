package devices

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// networkPage is the Settings subpage of Devices › Network.
const networkPage = "network"

// renderNetworkPage is Devices › Network (docs/specs/devices.md 3.6): how
// the user's devices connect, Check Network, the accounts that add
// devices, relays, privacy, and this device's own network settings.
func (d *Controller) renderNetworkPage(p kit.Palette, card style.Color, tx locales.Messages) {
	phoneOnly := live.Of(func() bool { return !d.host.IsDesktopPlatform() && !d.host.HasControlBackendFor(localServerID) })
	m := d.buildDeviceNodeView(tx, localServerID)
	d.renderNetworkStatus(p, card, tx)
	d.renderNetworkAccounts(p, card, tx, m)
	d.renderNetworkRelays(p, card, tx, live.Of(func() bool { return !phoneOnly() && m.disabled() }))
	live.Show(func() bool { return !phoneOnly() }, func() {
		d.renderNetworkPrivacy(p, card, tx, m)
	})
	if !d.host.IsDesktopPlatform() {
		d.renderNetworkThisPhone(p, card, tx)
	}
	live.Show(func() bool { return !phoneOnly() }, func() {
		d.renderNetworkThisDevice(p, card, tx, m)
	})
}

// renderNetworkStatus is the status line, Check Network, and Connection
// Details, with the checklist under them once a check ran.
func (d *Controller) renderNetworkStatus(p kit.Palette, card style.Color, tx locales.Messages) {
	c := ui.Current()
	s := live.Of(func() networkSummary { return d.networkSummary(tx, p) })
	dot := live.Of(func() style.Color {
		switch {
		case s().total == 0 || s().online == 0:
			return p.Muted
		case s().relayed > 0 || s().online < s().total:
			return p.Warning
		}
		return p.Success
	})
	phone := kit.IsPhoneWorkspace()
	buttons := func() {
		row := ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(!phone))
		if phone {
			row.Style(style.MinWidth(0), style.Wrap(true))
		}
		row.Children(func() {
			label := live.Of(func() string {
				switch {
				case d.checking():
					return tx.NetworkChecking()
				case d.P2PDiag.CheckShown:
					return tx.NetworkCheckAgain()
				}
				return tx.DevicesCheckNetwork()
			})
			live.View(func() {
				kit.SettingsButton("network-check", p, live.Read(label)).
					Disabled(live.Of(func() bool { return d.checking() })).
					OnClick(d.CheckNetwork)
			})
			kit.SettingsButton("network-connection-details", p, tx.DevicesConnectionDetails()).
				OnClick(func() { d.OpenConnectionsMonitorInSettings("") })
		})
	}
	kit.SettingsCard(card, func() {
		ui.Row().Key("network-status").Style(style.Width(style.Fill), style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(10, 0), style.Gap(10), style.Align(style.Center)).Children(func() {
			live.View(func() {
				kit.RenderPixelStateDot(8, live.Read(dot), live.Read(func() style.Color { return dot().Mix(style.Hex("#ffffff"), 0.28) }), false, kit.MotionContextDisabled()).Style(style.NoShrink(true))
			})
			ui.Text(live.Of(func() string { return networkStatusLine(tx, s()) })).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0))
			if !phone {
				buttons()
			}
		})
		if phone {
			ui.Row().Style(style.Width(style.Fill), style.Padding(0, 0, 10, 0)).Children(buttons)
		}
		live.Show(func() bool { return d.P2PDiag.CheckShown }, func() {
			probe := live.Of(func() p2p.ProbeResult { return d.effectiveP2PProbeSnapshot() })
			lines := live.Of(func() []netCheckLine {
				return d.networkCheckLines(tx, probe(), s(), d.P2PDiag.ProxyApp, d.P2PDiag.Internet)
			})
			for i, l := range live.Read(lines) {
				kit.SettingsRule(p)
				d.renderNetworkCheckLine(p, tx, i, l)
			}
			if live.Read(func() bool { return d.checking() }) {
				return
			}
			kit.SettingsRule(p)
			ui.Row().Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(8), style.Align(style.Center)).Children(func() {
				label := live.Of(func() string {
					if time.Now().Before(d.P2PDiag.ReportCopiedUntil) {
						return tx.ServerCopied()
					}
					return tx.NetworkCopyReport()
				})
				services := c
				live.View(func() {
					kit.SettingsButton("network-copy-report", p, live.Read(label)).OnClick(func() {
						services.WriteClipboard(d.networkReport(probe(), lines()))
						d.P2PDiag.ReportCopiedUntil = time.Now().Add(2 * time.Second)
						d.host.InvalidateAllWindows()
					})
				})
			})
		})
	})
}

// renderNetworkCheckLine is one line of Check Network: its dot, what it
// checked, what it found, and the fix.
func (d *Controller) renderNetworkCheckLine(p kit.Palette, tx locales.Messages, idx int, l netCheckLine) {
	c := ui.Current()
	probing := live.Of(func() bool { return d.checking() })
	dot, textCol := live.Two(func() (style.Color, style.Color) {
		dot, textCol := p.Success, p.Muted
		switch l.state {
		case netCheckWarn:
			dot, textCol = p.Warning, p.Text
		case netCheckFail:
			dot, textCol = p.Danger, p.Text
		case netCheckSkipped:
			dot = p.Muted.Alpha(.5)
		}
		if probing() {
			dot, textCol = p.Muted, p.Muted
		}
		return dot, textCol
	})
	ui.Row().Key(fmt.Sprintf("network-check-%d", idx)).Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(10), style.Align(style.Start)).Children(func() {
		ui.Box().Style(style.Width(10), style.Height(17), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			live.View(func() {
				kit.RenderPixelStateDot(7, live.Read(dot), live.Read(func() style.Color { return dot().Mix(style.Hex("#ffffff"), 0.28) }), live.Read(probing), kit.MotionContextDisabled())
			})
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(l.title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
			live.Show(probing, func() {
				ui.Text(tx.NetworkChecking()).Style(style.FontSize(kit.FontLabel), style.TextColor(textCol))
			}, func() {
				ui.Text(l.text).Style(style.FontSize(kit.FontLabel), style.TextColor(textCol)).Selectable()
				if l.fix != "" {
					ui.Text(l.fix).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
				}
				if l.copyRules {
					label := live.Of(func() string {
						if time.Now().Before(d.P2PDiag.RulesCopiedUntil) {
							return tx.ServerCopied()
						}
						return tx.NetworkCopyRules()
					})
					services := c
					ui.Row().Style(style.Padding(4, 0, 0, 0)).Children(func() {
						live.View(func() {
							kit.SettingsButton("network-copy-rules", p, live.Read(label)).OnClick(func() {
								services.WriteClipboard(networkRulesSnippet)
								d.P2PDiag.RulesCopiedUntil = time.Now().Add(2 * time.Second)
								d.host.InvalidateAllWindows()
							})
						})
					})
				}
			})
		})
	})
}

// renderNetworkAccounts is Add devices by account: iCloud on Apple devices
// and Tailscale where it runs.
func (d *Controller) renderNetworkAccounts(p kit.Palette, card style.Color, tx locales.Messages, m deviceNodeView) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(), "server"+key, nil) }
	n := m.status.Network
	apple := m.isIngress && (runtime.GOOS == "darwin" || runtime.GOOS == "ios")
	tailscale := live.Of(func() bool { return d.host.TargetSupportsTailscale(m.serverID) })
	netErr := live.Of(func() string {
		netErr := n.Error
		if netErr == m.lastErr() {
			netErr = ""
		}
		return netErr
	})
	tsErr := live.Of(func() bool { return m.lastErr() != "" && m.lastErrScope() == kit.ServerErrScopeTailscale })
	live.Show(func() bool { return apple || tailscale() || n.SmallMTUWarning || tsErr() || netErr() != "" }, func() {
		kit.SettingsHeading(p, tx.NetworkAccountsHeading())
		kit.SettingsCard(card, func() {
			live.View(func() {
				if apple {
					snap := live.Of(func() AppleCloudSnapshot { return d.host.AppleCloudStatusSnapshot() })
					kit.SettingsRow(p, tx.ServerICloudMesh(), live.Of(func() string { return iCloudStatusDetail(tx, snap()) }), func() {
						live.Show(func() bool {
							return snap().Status.State == "available" || snap().Status.State == "temporarily_unavailable"
						}, func() {
							sync := d.host.TriggerCloudMeshSyncAndPublish
							if !d.host.IsDesktopPlatform() {
								sync = d.host.TriggerCloudMeshSync
							}
							kit.SettingsButton("network-icloud-sync", p, tx.ServerICloudSyncNow()).
								Disabled(live.Of(func() bool { return snap().Syncing })).
								OnClick(sync)
						})
					})
				}
				live.Show(tailscale, func() {
					d.renderDevicesNodeTailscaleRows(p, tx, m, trackColor, text, apple)
					on := live.Of(func() bool { return m.draft().TailscaleEnabled && m.draft().TailscaleMode != "off" })
					live.Show(func() bool {
						return on() && (n.SignedIn || n.ActiveTailscaleMode == "tsnet" || m.draft().TailscaleMode == "tsnet" || !m.isIngress)
					}, func() {
						d.renderTailscaleExtraRows(p, tx, m, trackColor)
					})
				})
				if n.SmallMTUWarning {
					mtuParts := make([]string, 0, len(n.SmallMTUInterfaces))
					for _, iface := range n.SmallMTUInterfaces {
						mtuParts = append(mtuParts, fmt.Sprintf("%s (MTU %s)", iface.Name, strconv.Itoa(iface.MTU)))
					}
					smallMTUText := tx.ServerSmallMTUWarning(strings.Join(mtuParts, ", "), strconv.Itoa(n.SmallMTURequired), strconv.Itoa(n.SmallMTURecommended))
					ui.Row().Key("server-mtu-warning-"+m.serverID).Style(style.Width(style.Fill), style.Padding(8, 0, 4, 0), style.Gap(6), style.Align(style.Center)).Children(func() {
						kit.StatusErrorIcon.StandardView(p.Warning)
						ui.Text(smallMTUText).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Warning), style.Grow(1), style.MinWidth(0)).Selectable()
					})
				}
				live.Show(tsErr, func() {
					kit.SettingsRule(p)
					live.View(func() {
						kit.ServerErrorRow("server-error-tailscale-"+m.serverID, p, d.host.Tx(), live.Read(m.lastErr), m.clearErr)
					})
				})
				live.Show(func() bool { return netErr() != "" }, func() {
					live.View(func() {
						kit.ServerErrorRow("server-error-network-"+m.serverID, p, d.host.Tx(), live.Read(netErr), nil)
					})
				})
			})
		})
	})
}

// hostnameField is the field for a device's name on Tailscale.
type hostnameField struct {
	typed, saved string
	apply        func()
	// sure has what was typed apply too as the page goes.
	sure bool
}

func (h *hostnameField) Close() error {
	if h.sure && h.typed != h.saved {
		h.apply()
	}
	return nil
}

// renderTailscaleExtraRows are the Tailscale settings that apply once it
// is on: Serve, and with Kong's own Tailscale its name, tags, and control
// server.
func (d *Controller) renderTailscaleExtraRows(p kit.Palette, tx locales.Messages, m deviceNodeView, trackColor style.Color) {
	live.View(func() {
		text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(), "server"+key, nil) }
		n := m.status.Network
		kit.SettingsRule(p)
		serveVal := live.Copy(func() bool { return n.SignedIn && m.draft().Serve })
		kit.SettingsRow(p, text("Serve"), text("ServeDetail"), func() {
			kit.SettingsSwitch(serveVal).Key("server-serve-" + m.serverID).
				Label(text("Serve")).
				Disabled(live.Of(func() bool { return m.disabled() || !n.SignedIn })).
				OnChange(func() {
					next := m.draft()
					next.Serve = serveVal.Get()
					if serveVal.Get() {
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
		kit.SettingsRule(p)
		host := live.Keep("server-hostname-"+m.serverID, func() hostnameField {
			return hostnameField{typed: m.draft().Hostname, saved: m.draft().Hostname}
		})
		live.Sync(func() {
			if now := m.draft().Hostname; host.saved != now && host.typed == host.saved {
				host.typed, host.saved = now, now
			}
		})
		hostnameDetail := live.Of(func() string {
			hostnameDetail := text("HostnameDetail")
			if n.SignedIn && n.DNSName != "" {
				assignedShort := strings.Split(n.DNSName, ".")[0]
				if assignedShort != "" && !strings.EqualFold(assignedShort, strings.TrimSpace(m.draft().Hostname)) {
					hostnameDetail = tx.ServerHostnameAssignedFmt(n.DNSName)
				}
			}
			return hostnameDetail
		})
		kit.SettingsRow(p, text("Hostname"), hostnameDetail, func() {
			host.apply = func() {
				next := m.draft()
				next.Hostname = host.typed
				host.saved = host.typed
				m.onApplySettings(next)
			}
			host.sure = m.isIngress
			kit.SettingsTextField("server-hostname-"+m.serverID, live.Field(func() *string { return &host.typed }), text("Hostname"), "", 240).
				OnSubmit(host.apply).
				OnChange(func() {
					next := m.draft()
					next.Hostname = host.typed
					m.onMarkDirty(next)
				}).
				Disabled(m.disabled).
				OnFocusLeave(host.apply)
		})

		kit.SettingsRule(p)
		d.tailscaleNodeTagsSection(p, tx, trackColor, m)

		kit.SettingsRule(p)
		controlDetail := tx.ServerControlDetailSignedOut()
		if n.SignedIn {
			controlDetail = tx.ServerControlDetailSignedIn()
		}
		controlDisplay, controlTooltip := live.Two(func() (string, string) {
			controlDisplay, controlTooltip := "Tailscale", "https://controlplane.tailscale.com"
			if !isDefaultTailscaleControlURL(m.draft().ControlURL) {
				controlDisplay = strings.TrimSpace(m.draft().ControlURL)
				controlTooltip = controlDisplay
			}
			return controlDisplay, controlTooltip
		})
		kit.SettingsRow(p, text("ControlServer"), controlDetail, func() {
			ui.Text(controlDisplay).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(260)).Tooltip(controlTooltip)
		})
	})
}

// renderNetworkRelays is Relays: Kong's public relays and the user's own.
func (d *Controller) renderNetworkRelays(p kit.Palette, card style.Color, tx locales.Messages, disabled func() bool) {
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	relays, disableDef := live.Two(func() ([]kongproto.CustomIrohRelay, bool) { return d.PersonalIrohRelaysSnapshot() })
	connected := live.Of(func() map[string]bool { return connectedRelayHosts(d.effectiveP2PProbeSnapshot().Relays) })
	kit.SettingsHeading(p, tx.NetworkRelays())
	kit.SettingsCard(card, func() {
		live.View(func() {
			public := live.Copy(func() bool { return !disableDef() })
			detail := live.Of(func() string {
				if len(relays()) > 0 {
					return tx.NetworkPublicRelaysDetail()
				}
				return tx.NetworkPublicRelaysNeedOwn()
			})
			kit.SettingsRow(p, tx.NetworkPublicRelays(), detail, func() {
				kit.SettingsSwitch(public).Key("network-public-relays").
					Label(tx.NetworkPublicRelays()).
					// Without relays of their own, turning these off would
					// leave none.
					Disabled(live.Of(func() bool { return disabled() || (len(relays()) == 0 && public.Get()) })).
					OnChange(func() { d.SetPersonalIrohMergeGlobal(public.Get()) })
			})
			kit.SettingsRule(p)
			syncNote := live.Of(func() string {
				if d.host.AppleCloudStatusSnapshot().Status.State == "available" {
					return tx.ServerIrohRelaySyncICloud()
				}
				return tx.ServerIrohRelaySyncLocal()
			})
			kit.SettingsRow(p, tx.NetworkOwnRelays(), syncNote, func() {
				kit.SettingsButton("network-relay-add", p, tx.NetworkAddRelay()).
					Disabled(live.Of(func() bool { return disabled() || d.P2PDiag.P2PRelayEditorOpen })).
					OnClick(d.OpenAddPersonalIrohRelay)
			})
			live.Show(func() bool { return len(relays()) > 0 }, func() {
				ui.Column().Key("network-relay-list").Style(style.Width(style.Fill), style.Padding(0, 0, 10, 0), style.Gap(8)).Children(func() {
					live.View(func() {
						for idx, relay := range live.Read(relays) {
							live.View(func() {
								d.renderPersonalIrohRelayRow(p, personalIrohRelayRowOpts{
									KeyPrefix: "network",
									Connected: live.Of(func() bool { return connected()[strings.ToLower(meshconn.FormatIrohRelayHost(relay.URL))] }),
									Relay:     relay,
									Disabled:  live.Read(disabled),
									ShowSep:   idx > 0,
								})
							})
						}
					})
				})
			})
			live.Show(func() bool { return d.P2PDiag.P2PRelayEditorOpen }, func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(0, 0, 10, 0)).Children(func() {
					d.renderPersonalIrohRelayEditor(p, trackColor, "network", disabled)
				})
			})
		})
	})
	kit.SettingsFootnote(p, tx.NetworkRelaysFootnote())
}

// renderNetworkPrivacy is Privacy: Stay off public lookup.
func (d *Controller) renderNetworkPrivacy(p kit.Palette, card style.Color, tx locales.Messages, m deviceNodeView) {
	kit.SettingsHeading(p, tx.NetworkPrivacyHeading())
	kit.SettingsCard(card, func() {
		private := live.Copy(func() bool { return m.draft().IrohDisablePublicDiscovery })
		kit.SettingsRow(p, tx.NetworkStayOffLookup(), tx.NetworkStayOffLookupDetail(), func() {
			kit.SettingsSwitch(private).Key("network-stay-off-lookup").
				Label(tx.NetworkStayOffLookup()).
				Disabled(m.disabled).
				OnChange(func() {
					next := m.draft()
					next.IrohDisablePublicDiscovery = private.Get()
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
func (d *Controller) renderNetworkThisDevice(p kit.Palette, card style.Color, tx locales.Messages, m deviceNodeView) {
	c := ui.Current()
	text := func(key string) string { return locales.Catalog.Format(d.host.EffectiveLocale(), "server"+key, nil) }
	heading := live.Of(func() string {
		if d.host.IsDesktopPlatform() {
			return d.thisDeviceBadge(tx)
		}
		return m.heading()
	})
	n := m.status.Network
	live.View(func() {
		kit.SettingsHeading(p, live.Read(heading))
	})
	kit.SettingsCard(card, func() {
		first := true
		rule := func() {
			if !first {
				kit.SettingsRule(p)
			}
			first = false
		}
		live.Show(m.isLocalUnix, func() {
			rule()
			detail := live.Of(func() string {
				detail := text("Stopped")
				switch {
				case m.stopping():
					detail = text("Stopping")
				case m.connected() && !m.status.StartedAt.IsZero():
					detail = fmt.Sprintf("%s %s", text("RunningFor"), kit.FormatUptime(m.status.StartedAt))
				case m.connected():
					detail = text("Running")
				case m.connecting():
					detail = text("Starting")
				}
				if v := m.status.Version; v != "" {
					detail += " · v" + v
				}
				return detail
			})
			kit.SettingsRow(p, tx.NetworkServer(), detail, func() {
				live.Show(func() bool { return !m.connected() }, func() {
					kit.SettingsPrimaryButton("server-start", p, text("Start")).Disabled(live.Of(func() bool { return m.connecting() || m.stopping() })).OnClick(d.host.ConnectServerAsync)
				}, func() {
					kit.SettingsButton("server-restart", p, text("Restart")).Disabled(live.Read(m.disabled)).OnClick(d.host.ConfirmRestartServer)
				})
			})
		})
		rule()
		d.renderDeviceProxyRows(p, tx, m)
		live.Show(func() bool {
			return d.host.TargetSupportsSSHOutbound(localServerID) && d.host.HasControlBackendFor(localServerID)
		}, func() {
			rule()
			kit.SettingsRow(p, tx.NetworkSSHTitle(), tx.NetworkSSHDetail(), func() {
				kit.SettingsButton("devices-import-ssh", p, tx.RemoteImportConfig()).OnClick(d.OpenSSHConfigImportModal)
			})
		})
		live.Show(func() bool { return m.connected() && len(n.P2PAddresses) > 0 }, func() {
			rule()
			addr := n.P2PAddresses[0]
			kit.SettingsRow(p, tx.NetworkAddress(), tx.NetworkAddressDetail(), func() {
				copiedUntil := live.Keep[time.Time]("network-address-copied-" + m.serverID)
				live.Sync(func() {
					if rem := copiedUntil.Sub(c.Now()); rem > 0 {
						live.Again(rem)
					}
				})
				label, icon := live.Two(func() (string, kit.IconRef) {
					label, icon := text("Copy"), kit.CopyIcon
					if rem := copiedUntil.Sub(c.Now()); rem > 0 {
						label, icon = text("Copied"), kit.CopiedIcon
					}
					return label, icon
				})
				services := c
				live.View(func() {
					kit.SettingsIconButton("network-copy-address-"+m.serverID, p, live.Read(label), live.Read(icon)).Tooltip(addr).OnClick(func() {
						services.WriteClipboard(addr)
						*copiedUntil = c.Now().Add(2 * time.Second)
						d.host.InvalidateAllWindows()
					})
				})
			})
		})
	})
}
