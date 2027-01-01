package simdevices

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// RenderSummaryRow renders the Mobile Devices status/navigation row inside Tools settings.
func (ctrl *Controller) RenderSummaryRow(p kit.Palette) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	tx := ctrl.host.Tx()
	previewSID := live.Of(func() string { return ctrl.host.SettingsPreviewServerID() })
	live.Sync(func() {
		ctrl.EnsureStateLoaded(previewSID(), false)
	})
	st := live.Of(func() *ServerClientState { return ctrl.ensureServerState(previewSID()) })

	hubEnabled := live.Of(func() bool { return st().state.HostStatus != kongproto.HostStatusDisabled })
	summary := live.Of(func() string {
		if hubEnabled() {
			return tx.ToolsMobileDevicesSummaryOn()
		}
		return tx.ToolsMobileDevicesSummaryOff()
	})
	live.View(func() {
		kit.SettingsDrillRow("tools-open-mobile-devices", p, tx.DevSettingsHeading(), "", live.Read(summary), func() {
			ctrl.host.NavigateSettingsSubpage("mobile_devices")
		})
	})
}

// RenderMainSection renders the Mobile Devices configuration card in Settings.
func (ctrl *Controller) RenderMainSection(p kit.Palette, card s.Color, firstArg ...bool) {
	live.View(func() {
		if ctrl == nil || ctrl.host == nil {
			return
		}
		tx := ctrl.host.Tx()
		previewSID := live.Of(func() string { return ctrl.host.SettingsPreviewServerID() })
		live.Sync(func() {
			ctrl.EnsureStateLoaded(previewSID(), false)
		})
		st := live.Read(func() *ServerClientState { return ctrl.ensureServerState(previewSID()) })

		hubEnabled := live.Of(func() bool { return st.state.HostStatus != kongproto.HostStatusDisabled })
		localHost := live.Of(func() *kongproto.HostSummary {
			var localHost *kongproto.HostSummary
			for i := range st.state.Hosts {
				if st.state.Hosts[i].ID == kongproto.LocalHostID {
					localHost = &st.state.Hosts[i]
					break
				}
			}
			return localHost
		})

		first := false
		if len(firstArg) > 0 {
			first = firstArg[0]
		}
		kit.SettingsHeading(p, tx.DevSettingsHeading(), first)
		kit.SettingsCard(card, func() {
			hubVal := live.Copy(hubEnabled)
			kit.SettingsRow(p, tx.DevHubEnableLabel(), tx.DevSettingsHubDesc(), func() {
				live.View(func() {
					sw := kit.SettingsSwitch(hubVal).Key("dev-set-hub-sw-" + previewSID()).
						Label(tx.DevHubEnableLabel()).Disabled(live.Of(func() bool { return st.pendingOp == "hub" }))
					sw.OnChange(func() {
						v := hubVal.Get()
						ctrl.configureAsync(previewSID(), "hub", kongproto.ConfigureInput{Enabled: &v}, nil)
					})
				})
			})

			live.Show(func() bool { return hubEnabled() || (localHost() != nil && localHost().Tools != nil) }, func() {
				live.View(func() {
					ctrl.renderToolVersionSubrow(toolVerSubrowOpts{
						p: p, tx: tx, serverID: live.Read(previewSID), toolKey: "hub", pkgName: "expo-device-hub",
						tv: func() *kongproto.ToolVersion {
							if localHost() != nil && localHost().Tools != nil {
								tv := localHost().Tools.Hub
								return &tv
							}
							return nil
						}(), st: live.Of(func() *ServerClientState { return st }),
					})
				})
			})

			kit.SettingsRule(p)

			agVal := live.Copy(func() bool { return st.state.AgentAccessEnabled })
			kit.SettingsRow(p, tx.DevAgentAccessLabel(), tx.DevSettingsAgentDesc(), func() {
				live.View(func() {
					sw := kit.SettingsSwitch(agVal).Key("dev-set-agent-sw-" + previewSID()).
						Label(tx.DevAgentAccessLabel()).Disabled(live.Of(func() bool { return st.pendingOp == "agent" || !hubEnabled() }))
					sw.OnChange(func() {
						v := agVal.Get()
						ctrl.configureAsync(previewSID(), "agent", kongproto.ConfigureInput{AgentAccessEnabled: &v}, nil)
					})
				})
			})

			live.Show(func() bool { return st.state.AgentAccessEnabled || (localHost() != nil && localHost().Tools != nil) }, func() {
				live.View(func() {
					ctrl.renderToolVersionSubrow(toolVerSubrowOpts{
						p: p, tx: tx, serverID: live.Read(previewSID), toolKey: "agent", pkgName: "agent-device",
						tv: func() *kongproto.ToolVersion {
							if localHost() != nil && localHost().Tools != nil {
								tv := localHost().Tools.Agent
								return &tv
							}
							return nil
						}(), st: live.Of(func() *ServerClientState { return st }),
					})
				})
			})

			live.Show(func() bool { return st.opErr != "" || st.updateErr != "" }, func() {
				kit.SettingsRule(p)
				errMsg := live.Of(func() string { return firstNonEmpty(st.updateErr, st.opErr) })
				ui.Box().Style(s.Width(s.Fill), s.Padding(8, 0)).Children(func() {
					ui.Text(errMsg).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger)).Selectable()
				})
			})
		})
	})
}

// RenderSourcesSection renders the local/remote device sources card in Settings.
func (ctrl *Controller) RenderSourcesSection(p kit.Palette, card s.Color, first bool) {
	live.View(func() {
		if ctrl == nil || ctrl.host == nil {
			return
		}
		tx := ctrl.host.Tx()
		previewSID := live.Of(func() string { return ctrl.host.SettingsPreviewServerID() })
		live.Sync(func() {
			ctrl.EnsureStateLoaded(previewSID(), false)
		})
		st := live.Read(func() *ServerClientState { return ctrl.ensureServerState(previewSID()) })

		localHost := live.Of(func() *kongproto.HostSummary {
			var localHost *kongproto.HostSummary
			for i := range st.state.Hosts {
				if st.state.Hosts[i].ID == kongproto.LocalHostID {
					localHost = &st.state.Hosts[i]
					break
				}
			}
			return localHost
		})

		kit.SettingsHeadingRow(p, tx.DevSourcesHeading(), func() {
			live.View(func() {
				ui.Box().Style(s.Grow(1))
				manageBtn := kit.SettingsButton(live.Read(func() string { return "dev-manage-remote-" + previewSID() }), p, tx.DevManageRemoteHosts())
				manageBtn.OnClick(func() {
					ctrl.host.OpenSettingsCategory("devices")
				})
			})
		}, first)
		kit.SettingsCard(card, func() {
			live.View(func() {
				localDesc := live.Of(func() string {
					if localHost() != nil {
						return formatHostPlatformsSummary(tx, localHost().Platforms)
					}
					return tx.DevHostLocalDesc()
				})
				kit.SettingsRow(p, tx.DevHostLocal(), localDesc, func() {
					live.Show(func() bool { return st.state.SupportsToolInspection }, func() {
						chk := kit.SettingsButton(live.Read(func() string { return "dev-set-check-vers-" + previewSID() }), p, tx.DevCheckVersions()).
							Disabled(live.Of(func() bool { return st.pendingOp == "check" || st.pendingOp == "list" }))
						chk.OnClick(func() {
							ctrl.refreshListAsync(previewSID(), kongproto.ListInput{InspectOnly: true})
						})
					})
				})

				live.View(func() {
					for _, tgt := range live.Read(func() []SettingsDeviceTarget { return ctrl.host.SettingsDeviceTargets(tx) }) {
						if live.Read(func() bool { return kit.NormalizeServerID(tgt.ID) == previewSID() }) {
							return
						}
						item := tgt
						kit.SettingsRule(p)
						kit.SettingsDrillRow("dev-src-node-"+item.ID, p, item.Label, item.Subtitle, "", func() {
							ctrl.host.OpenMobileDevicesOn(item.ID)
						})
					}
				})
			})
		})
	})
}

type toolVerSubrowOpts struct {
	p        kit.Palette
	tx       locales.Messages
	serverID string
	toolKey  string
	pkgName  string
	tv       *kongproto.ToolVersion
	st       func() *ServerClientState
}

func (ctrl *Controller) renderToolVersionSubrow(o toolVerSubrowOpts) {
	p := o.p
	tx := o.tx
	serverID := o.serverID
	toolKey := o.toolKey
	pkgName := o.pkgName
	tv := o.tv
	st := live.Of(o.st)
	if tv == nil {
		return
	}
	installed := "—"
	if len(tv.InstalledVersions) > 0 {
		installed = strings.Join(tv.InstalledVersions, ", ")
	}
	summary := fmt.Sprintf("%s · %s %s · %s %s", pkgName, tx.DevVersionRequired(), tv.RequiredVersion, tx.DevVersionInstalled(), installed)
	if tv.RunningVersion != "" {
		summary += fmt.Sprintf(" · %s %s", tx.DevVersionRunning(), tv.RunningVersion)
	}
	needsUpdate := true
	for _, v := range tv.InstalledVersions {
		if v == tv.RequiredVersion {
			needsUpdate = false
			break
		}
	}
	updating := live.Of(func() bool { return st().pendingOp == "update-"+toolKey })

	ui.Row().Key("dev-ver-"+toolKey+"-"+serverID).Style(s.Width(s.Fill), s.Padding(0, 0, 8, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(summary).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		live.Show(func() bool { return st().state.SupportsToolUpdate && needsUpdate }, func() {
			lbl := live.Of(func() string {
				if updating() {
					return tx.DevUpdating()
				}
				return tx.DevUpdateTool()
			})
			updBtn := kit.SettingsButton("dev-upd-"+toolKey+"-"+serverID, p, live.Read(lbl)).Disabled(updating)
			updBtn.OnClick(func() {
				ctrl.refreshListAsync(serverID, kongproto.ListInput{UpdateTool: toolKey})
			})
		})
	})
}

func formatHostPlatformsSummary(tx locales.Messages, platforms []kongproto.PlatformAvailability) string {
	if len(platforms) == 0 {
		return tx.DevHostLocalDesc()
	}
	var parts []string
	for _, pa := range platforms {
		name := "iOS"
		if pa.Platform == kongproto.PlatformAndroid {
			name = "Android"
		}
		if pa.Available {
			parts = append(parts, name+": "+tx.DevPlatformReady())
		} else {
			parts = append(parts, name+": "+tx.DevPlatformUnavailable())
		}
	}
	return strings.Join(parts, " · ")
}
