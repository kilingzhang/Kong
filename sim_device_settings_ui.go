package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) mobileDevicesSummaryRow(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	a.ensureDeviceStateLoaded(previewSID, false)
	st := a.ensureDeviceUIState(previewSID)

	hubEnabled := st.state.HostStatus != kongproto.HostStatusDisabled
	summary := tx.ToolsMobileDevicesSummaryOff()
	if hubEnabled {
		summary = tx.ToolsMobileDevicesSummaryOn()
	}
	kit.SettingsDrillRow(c, "tools-open-mobile-devices", p, tx.DevSettingsHeading(), "", summary, func() {
		a.settings.navigateSubpage("mobile_devices")
	})
}

func (a *app) mobileDevicesMainSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	a.ensureDeviceStateLoaded(previewSID, false)
	st := a.ensureDeviceUIState(previewSID)

	hubEnabled := st.state.HostStatus != kongproto.HostStatusDisabled
	var localHost *kongproto.HostSummary
	for i := range st.state.Hosts {
		if st.state.Hosts[i].ID == kongproto.LocalHostID {
			localHost = &st.state.Hosts[i]
			break
		}
	}

	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	kit.SettingsHeading(c, p, tx.DevSettingsHeading(), first)
	kit.SettingsCard(c, card, func() {
		hubVal := hubEnabled
		kit.SettingsRow(c, p, tx.DevHubEnableLabel(), tx.DevSettingsHubDesc(), func() {
			sw := kit.SettingsSwitchKeyed(c.Key("dev-set-hub-sw-"+previewSID), &hubVal).
				Label(tx.DevHubEnableLabel()).Disabled(st.pendingOp == "hub")
			sw.OnChange(func() {
				v := hubVal
				a.configureDeviceAsync(previewSID, "hub", kongproto.ConfigureInput{Enabled: &v}, nil)
			})
		})

		if hubEnabled || (localHost != nil && localHost.Tools != nil) {
			a.renderDeviceToolVersionSubrow(c, deviceToolVerSubrowOpts{
				p: p, tx: tx, serverID: previewSID, toolKey: "hub", pkgName: "expo-device-hub",
				tv: func() *kongproto.ToolVersion {
					if localHost != nil && localHost.Tools != nil {
						tv := localHost.Tools.Hub
						return &tv
					}
					return nil
				}(), st: st,
			})
		}

		kit.SettingsRule(c, p)

		agVal := st.state.AgentAccessEnabled
		kit.SettingsRow(c, p, tx.DevAgentAccessLabel(), tx.DevSettingsAgentDesc(), func() {
			sw := kit.SettingsSwitchKeyed(c.Key("dev-set-agent-sw-"+previewSID), &agVal).
				Label(tx.DevAgentAccessLabel()).Disabled(st.pendingOp == "agent" || !hubEnabled)
			sw.OnChange(func() {
				v := agVal
				a.configureDeviceAsync(previewSID, "agent", kongproto.ConfigureInput{AgentAccessEnabled: &v}, nil)
			})
		})

		if st.state.AgentAccessEnabled || (localHost != nil && localHost.Tools != nil) {
			a.renderDeviceToolVersionSubrow(c, deviceToolVerSubrowOpts{
				p: p, tx: tx, serverID: previewSID, toolKey: "agent", pkgName: "agent-device",
				tv: func() *kongproto.ToolVersion {
					if localHost != nil && localHost.Tools != nil {
						tv := localHost.Tools.Agent
						return &tv
					}
					return nil
				}(), st: st,
			})
		}

		if st.opErr != "" || st.updateErr != "" {
			kit.SettingsRule(c, p)
			errMsg := firstNonEmptyString(st.updateErr, st.opErr)
			ui.Box(c).FillWidth().Padding(8, 0).Children(func() {
				ui.Text(c, errMsg).FontSize(11.5).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func (a *app) mobileDeviceSourcesSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	a.ensureDeviceStateLoaded(previewSID, false)
	st := a.ensureDeviceUIState(previewSID)

	var localHost *kongproto.HostSummary
	for i := range st.state.Hosts {
		if st.state.Hosts[i].ID == kongproto.LocalHostID {
			localHost = &st.state.Hosts[i]
			break
		}
	}

	kit.SettingsHeadingRow(c, p, tx.DevSourcesHeading(), func() {
		ui.Box(c).Grow(1)
		manageBtn := kit.SettingsButton(c, "dev-manage-remote-"+previewSID, p, tx.DevManageRemoteHosts())
		manageBtn.OnClick(func() {
			a.openSettingsCategory("devices")
		})
	}, first)
	kit.SettingsCard(c, card, func() {
		localDesc := tx.DevHostLocalDesc()
		if localHost != nil {
			localDesc = formatHostPlatformsSummary(tx, localHost.Platforms)
		}
		kit.SettingsRow(c, p, tx.DevHostLocal(), localDesc, func() {
			if st.state.SupportsToolInspection {
				chk := kit.SettingsButton(c, "dev-set-check-vers-"+previewSID, p, tx.DevCheckVersions()).
					Disabled(st.pendingOp == "check" || st.pendingOp == "list")
				chk.OnClick(func() {
					a.refreshDeviceListAsync(previewSID, kongproto.ListInput{InspectOnly: true})
				})
			}
		})

		for _, tgt := range a.settingsDeviceTargets(tx) {
			if normalizeServerID(tgt.ID) == previewSID {
				continue
			}
			item := tgt
			kit.SettingsRule(c, p)
			kit.SettingsDrillRow(c, "dev-src-node-"+item.ID, p, item.Label, item.Subtitle, "", func() {
				a.selectSettingsTargetDevice(item.ID)
			})
		}
	})
}

type deviceToolVerSubrowOpts struct {
	p        kit.Palette
	tx       locales.Messages
	serverID string
	toolKey  string
	pkgName  string
	tv       *kongproto.ToolVersion
	st       *serverDeviceClientState
}

func (a *app) renderDeviceToolVersionSubrow(c *ui.Context, o deviceToolVerSubrowOpts) {
	p, tx, serverID, toolKey, pkgName, tv, st :=
		o.p, o.tx, o.serverID, o.toolKey, o.pkgName, o.tv, o.st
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
	updating := st.pendingOp == "update-"+toolKey

	ui.Row(c.Key("dev-ver-"+toolKey+"-"+serverID)).FillWidth().Padding(0, 0, 8, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, summary).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if st.state.SupportsToolUpdate && needsUpdate {
			lbl := tx.DevUpdateTool()
			if updating {
				lbl = tx.DevUpdating()
			}
			updBtn := kit.SettingsButton(c, "dev-upd-"+toolKey+"-"+serverID, p, lbl).Disabled(updating)
			updBtn.OnClick(func() {
				a.refreshDeviceListAsync(serverID, kongproto.ListInput{UpdateTool: toolKey})
			})
		}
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
