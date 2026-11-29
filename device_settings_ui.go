package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/locales"
)

func (a *app) mobileDevicesSummaryRow(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	a.ensureDeviceStateLoaded(previewSID, false)
	st := a.ensureDeviceUIState(previewSID)

	hubEnabled := st.state.HostStatus != kongproto.HostStatusDisabled
	summary := tx.ToolsMobileDevicesSummaryOff()
	if hubEnabled {
		summary = tx.ToolsMobileDevicesSummaryOn()
	}
	settingsDrillRow(c, "tools-open-mobile-devices", p, tx.DevSettingsHeading(), "", summary, func() {
		a.settings.navigateSubpage("mobile_devices")
	})
}

func (a *app) mobileDevicesMainSection(c *ui.Context, p uiPalette, card ui.Color, firstArg ...bool) {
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
	settingsHeading(c, p, tx.DevSettingsHeading(), first)
	settingsCard(c, card, func() {
		hubVal := hubEnabled
		settingsRow(c, p, tx.DevHubEnableLabel(), tx.DevSettingsHubDesc(), func() {
			sw := settingsSwitchKeyed(c.Key("dev-set-hub-sw-"+previewSID), &hubVal).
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

		settingsRule(c, p)

		agVal := st.state.AgentAccessEnabled
		settingsRow(c, p, tx.DevAgentAccessLabel(), tx.DevSettingsAgentDesc(), func() {
			sw := settingsSwitchKeyed(c.Key("dev-set-agent-sw-"+previewSID), &agVal).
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
			settingsRule(c, p)
			errMsg := firstNonEmptyString(st.updateErr, st.opErr)
			ui.Box(c).FillWidth().Padding(8, 0).Children(func() {
				ui.Text(c, errMsg).FontSize(11.5).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func (a *app) mobileDeviceSourcesSection(c *ui.Context, p uiPalette, card ui.Color, first bool) {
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

	settingsHeadingRow(c, p, tx.DevSourcesHeading(), func() {
		if !st.sshEditorOpen {
			ui.Box(c).Grow(1)
			addBtn := settingsButton(c, "dev-ssh-add-"+previewSID, p, tx.DevAddSSHHost())
			addBtn.OnClick(func() {
				st.sshEditorOpen = true
				st.sshEditingID = ""
				st.sshDraftLabel = ""
				st.sshDraftTarget = ""
				st.sshDraftIdentity = ""
				st.sshDraftPort = ""
				st.sshDraftErr = ""
				a.invalidateAllWindows()
			})
		}
	}, first)
	settingsCard(c, card, func() {
		localDesc := tx.DevHostLocalDesc()
		if localHost != nil {
			localDesc = formatHostPlatformsSummary(tx, localHost.Platforms)
		}
		settingsRow(c, p, tx.DevHostLocal(), localDesc, func() {
			if st.state.SupportsToolInspection {
				chk := settingsButton(c, "dev-set-check-vers-"+previewSID, p, tx.DevCheckVersions()).
					Disabled(st.pendingOp == "check" || st.pendingOp == "list")
				chk.OnClick(func() {
					a.refreshDeviceListAsync(previewSID, kongproto.ListInput{InspectOnly: true})
				})
			}
		})

		for _, host := range st.state.SSHHosts {
			h := host
			settingsRule(c, p)
			sub := h.Target
			if h.Port > 0 && h.Port != 22 {
				sub = fmt.Sprintf("%s:%d", h.Target, h.Port)
			}
			if res := st.sshTestResults[h.ID]; res != nil {
				sub += " · " + formatHostPlatformsSummary(tx, res.Platforms)
			} else if testErr := st.sshTestErrors[h.ID]; testErr != "" {
				sub += " · " + testErr
			}
			settingsRow(c, p, firstNonEmptyString(h.Label, h.Target), sub, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					testLbl := tx.DevTestConnection()
					if st.sshTestBusyID == h.ID {
						testLbl = tx.DevTesting()
					}
					testBtn := settingsButton(c, "dev-ssh-test-"+h.ID, p, testLbl).Disabled(st.sshTestBusyID != "")
					testBtn.OnClick(func() {
						a.testDeviceSSHHostAsync(previewSID, h)
					})
					editBtn := settingsButton(c, "dev-ssh-edit-"+h.ID, p, tx.DevEdit())
					editBtn.OnClick(func() {
						st.sshEditorOpen = true
						st.sshEditingID = h.ID
						st.sshDraftLabel = h.Label
						st.sshDraftTarget = h.Target
						st.sshDraftIdentity = h.IdentityFile
						if h.Port > 0 {
							st.sshDraftPort = strconv.Itoa(h.Port)
						} else {
							st.sshDraftPort = ""
						}
						st.sshDraftErr = ""
						a.invalidateAllWindows()
					})
					rmBtn := settingsDangerButton(c, "dev-ssh-rm-"+h.ID, p, tx.DevRemove()).Disabled(st.sshSaveBusy)
					rmBtn.OnClick(func() {
						var next []kongproto.SSHHostConfig
						for _, cur := range st.state.SSHHosts {
							if cur.ID != h.ID {
								next = append(next, cur)
							}
						}
						a.saveDeviceSSHHostsAsync(previewSID, next)
					})
				})
			})
		}

		if st.sshEditorOpen {
			a.renderDeviceSSHEditorForm(c, p, tx, previewSID, st)
		}
	})
}

func (a *app) renderDeviceSSHEditorForm(c *ui.Context, p uiPalette, tx locales.Messages, previewSID string, st *serverDeviceClientState) {
	settingsRule(c, p)
	ui.Column(c.Key("dev-ssh-editor-"+previewSID)).FillWidth().Padding(10, 0).Gap(8).Children(func() {
		ui.Text(c, func() string {
			if st.sshEditingID != "" {
				return tx.DevEditSSHHost()
			}
			return tx.DevAddSSHHost()
		}()).FontSize(12.5).FontWeight(600).TextColor(p.Text)

		fieldRow := func(key, lbl, placeholder string, val *string) {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, lbl).FontSize(12).TextColor(p.Muted).Width(100)
				ui.TextInputBase(c.Key("dev-ssh-f-"+key), val).
					Placeholder(placeholder).PlaceholderColor(p.Muted).
					Grow(1).MinWidth(0).Height(28).Padding(0, 8).Radius(6).
					FontSize(12.5).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, p.Border)
			})
		}

		fieldRow("label", tx.DevSSHLabelField(), tx.DevSSHLabelPlaceholder(), &st.sshDraftLabel)
		fieldRow("target", tx.DevSSHTargetField(), tx.DevSSHTargetPlaceholder(), &st.sshDraftTarget)
		fieldRow("identity", tx.DevSSHIdentityField(), tx.DevSSHIdentityPlaceholder(), &st.sshDraftIdentity)
		fieldRow("port", tx.DevSSHPortField(), "22", &st.sshDraftPort)

		if st.sshDraftErr != "" {
			ui.Text(c, st.sshDraftErr).FontSize(11.5).TextColor(p.Danger)
		}

		ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
			cancelBtn := settingsButton(c, "dev-ssh-cancel", p, tx.DevCancel())
			cancelBtn.OnClick(func() {
				st.sshEditorOpen = false
				st.sshEditingID = ""
				st.sshDraftErr = ""
				a.invalidateAllWindows()
			})
			saveBtn := settingsPrimaryButton(c, "dev-ssh-save", p, tx.DevSave()).Disabled(st.sshSaveBusy)
			saveBtn.OnClick(func() {
				target := strings.TrimSpace(st.sshDraftTarget)
				if target == "" {
					st.sshDraftErr = tx.DevSSHTargetRequired()
					a.invalidateAllWindows()
					return
				}
				port := 0
				if pStr := strings.TrimSpace(st.sshDraftPort); pStr != "" {
					parsed, err := strconv.Atoi(pStr)
					if err != nil || parsed < 1 || parsed > 65535 {
						st.sshDraftErr = tx.DevSSHPortInvalid()
						a.invalidateAllWindows()
						return
					}
					port = parsed
				}
				label := strings.TrimSpace(st.sshDraftLabel)
				if label == "" {
					label = target
				}
				id := st.sshEditingID
				if id == "" {
					id = fmt.Sprintf("ssh-%d", time.Now().UnixNano())
				}
				entry := kongproto.SSHHostConfig{
					Kind:         "ssh",
					ID:           id,
					Label:        label,
					Target:       target,
					IdentityFile: strings.TrimSpace(st.sshDraftIdentity),
					Port:         port,
				}
				next := make([]kongproto.SSHHostConfig, 0, len(st.state.SSHHosts)+1)
				replaced := false
				for _, cur := range st.state.SSHHosts {
					if cur.ID == id {
						next = append(next, entry)
						replaced = true
					} else {
						next = append(next, cur)
					}
				}
				if !replaced {
					next = append(next, entry)
				}
				st.sshDraftErr = ""
				a.saveDeviceSSHHostsAsync(previewSID, next)
			})
		})
	})
}

type deviceToolVerSubrowOpts struct {
	p        uiPalette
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
			updBtn := settingsButton(c, "dev-upd-"+toolKey+"-"+serverID, p, lbl).Disabled(updating)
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

func (a *app) testDeviceSSHHostAsync(serverID string, cfg kongproto.SSHHostConfig) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if !a.hasControlBackendFor(sid) {
		return
	}
	st.sshTestBusyID = cfg.ID
	delete(st.sshTestErrors, cfg.ID)
	delete(st.sshTestResults, cfg.ID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		var summary kongproto.HostSummary
		_, err := a.callServerNode(ctx, sid, "device.ssh_hosts.test", cfg, &summary)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			if cur.sshTestBusyID == cfg.ID {
				cur.sshTestBusyID = ""
			}
			if err != nil {
				cur.sshTestErrors[cfg.ID] = err.Error()
			} else {
				cp := summary
				cur.sshTestResults[cfg.ID] = &cp
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) saveDeviceSSHHostsAsync(serverID string, hosts []kongproto.SSHHostConfig) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if !a.hasControlBackendFor(sid) {
		return
	}
	st.sshSaveBusy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var snap kongproto.ServiceState
		_, err := a.callServerNode(ctx, sid, "device.ssh_hosts.save", kongproto.SaveSSHHostsInput{Hosts: hosts}, &snap)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			cur.sshSaveBusy = false
			if err != nil {
				cur.sshDraftErr = err.Error()
			} else {
				cur.sshEditorOpen = false
				cur.sshEditingID = ""
				cur.sshDraftErr = ""
				a.applyDeviceServiceState(sid, snap)
			}
			a.invalidateAllWindows()
		})
	}()
}
