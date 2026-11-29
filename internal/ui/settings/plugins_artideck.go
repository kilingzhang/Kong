package settings

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

const (
	translationPluginID        = "translation"
	extensionCheckUpdateAction = "check_update"
	extensionForceUpdateAction = "force_update"
)

func (s *Controller) extensionBundlesSummaryRows(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	snap := s.host.ExtensionCatalogSnapshot()
	findInstalled := func(id string) (kongrpc.ExtensionStatusInfo, bool) {
		for _, ext := range snap.Installed {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongrpc.ExtensionStatusInfo{}, false
	}

	for idx, entry := range snap.Catalog {
		if idx > 0 {
			kit.SettingsRule(c, p)
		}
		if entry.ID == translationPluginID {
			s.host.RenderTranslationSummaryRow(c, p)
			continue
		}
		installed, isInstalled := findInstalled(entry.ID)
		busy := snap.BusyID == entry.ID
		isOfficialArtideck := entry.ID == "artideck" && installed.Record.Source == "official_catalog"
		forceUpdateAction := busy && snap.BusyAction == extensionForceUpdateAction
		manualUpdateCheck := busy && (snap.BusyAction == extensionCheckUpdateAction || forceUpdateAction)

		ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(8).Justify(ui.Center).Children(func() {
			ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(13).TextColor(p.Text).SingleLine()
						version := entry.RecommendedVersion
						if isInstalled && installed.Record.CurrentVersion != "" {
							version = installed.Record.CurrentVersion
							if isOfficialArtideck {
								version, _, _ = strings.Cut(version, "+artifacts.")
							}
						}
						if version != "" {
							kit.SettingsTagBadge(c, p, "v"+version, s.host.MonoFontFamily())
						}
					})
					ui.Text(c, tx.ExtArtideckSummary()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if busy && !manualUpdateCheck {
						ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, s.host.MotionDisabled(c))
							ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
						})
					} else if !isInstalled {
						instBtn := kit.SettingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
						instBtn.OnClick(func() {
							id := entry.ID
							s.host.RunTargetExtensionAction(id, "install", 120*time.Second, "plugin.install", kongrpc.PluginInstallInput{
								ID:        id,
								Source:    id,
								AutoGrant: true,
							})
						})
					} else {
						enabledVal := installed.Record.Enabled
						sw := kit.SettingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
						sw.OnChange(func() {
							id := entry.ID
							method := "plugin.disable"
							if enabledVal {
								method = "plugin.enable"
							}
							s.host.RunTargetExtensionAction(id, method, 20*time.Second, method, map[string]string{"id": id})
						})
						manageBtn := kit.SettingsButton(c, "ext-manage-btn-"+entry.ID, p, tx.AgentsManageAction())
						manageBtn.OnClick(func() {
							s.NavigateSubpage("plugin_" + entry.ID)
						})
					}
				})
			})

			if snap.ErrPluginID == entry.ID && snap.ErrText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, snap.ErrText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
	}
}

func (s *Controller) artideckPluginSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	t := c.Theme()
	snap := s.host.ExtensionCatalogSnapshot()
	findInstalled := func(id string) (kongrpc.ExtensionStatusInfo, bool) {
		for _, ext := range snap.Installed {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongrpc.ExtensionStatusInfo{}, false
	}

	var entry kongrpc.OfficialCatalogEntry
	found := false
	for _, cat := range snap.Catalog {
		if cat.ID == "artideck" {
			entry = cat
			found = true
			break
		}
	}
	if !found {
		return
	}

	installed, isInstalled := findInstalled(entry.ID)
	busy := snap.BusyID == entry.ID
	isOfficialArtideck := installed.Record.Source == "official_catalog"
	forceUpdateAction := busy && snap.BusyAction == extensionForceUpdateAction
	manualUpdateCheck := busy && (snap.BusyAction == extensionCheckUpdateAction || forceUpdateAction)

	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().Padding(12, 0).Gap(10).Children(func() {
			ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
						version := entry.RecommendedVersion
						if isInstalled && installed.Record.CurrentVersion != "" {
							version = installed.Record.CurrentVersion
							if isOfficialArtideck {
								version, _, _ = strings.Cut(version, "+artifacts.")
							}
						}
						if version != "" {
							ui.Box(c).Padding(2, 6).Radius(5).Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
								ui.Text(c, "v"+version).Font(s.host.MonoFontFamily()).FontSize(11).TextColor(p.Muted).SingleLine()
							})
						}
						ui.Text(c, tx.ExtPluginByAuthor(entry.UpstreamAuthor)).FontSize(11.5).TextColor(p.Muted).SingleLine()
					})
					ui.Text(c, tx.ExtArtideckSummary()).FontSize(12).TextColor(p.Muted)
				})

				if busy && !manualUpdateCheck {
					ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, s.host.MotionDisabled(c))
						ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
					})
				} else if !isInstalled {
					instBtn := kit.SettingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
					instBtn.OnClick(func() {
						id := entry.ID
						s.host.RunTargetExtensionAction(id, "install", 120*time.Second, "plugin.install", kongrpc.PluginInstallInput{
							ID:        id,
							Source:    id,
							AutoGrant: true,
						})
					})
				} else {
					enabledVal := installed.Record.Enabled
					sw := kit.SettingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
					sw.OnChange(func() {
						id := entry.ID
						method := "plugin.disable"
						if enabledVal {
							method = "plugin.enable"
						}
						s.host.RunTargetExtensionAction(id, method, 20*time.Second, method, map[string]string{"id": id})
					})
				}
			})

			if snap.ErrPluginID == entry.ID && snap.ErrText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, snap.ErrText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}

			if isInstalled {
				ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))
				if isOfficialArtideck {
					s.artideckUpdateSettingsRow(c, p, installed, snap.BusyID != "", manualUpdateCheck, forceUpdateAction)
				}
				ui.Row(c.Key("ext-main-actions-"+entry.ID)).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					if s.ConfirmExtUninstallID == entry.ID {
						cancelBtn := kit.SettingsButton(c, "ext-uninst-cancel-"+entry.ID, p, tx.ServerCancel())
						cancelBtn.OnClick(func() {
							s.ConfirmExtUninstallID = ""
							c.Services().Invalidate()
						})
						confirmBtn := kit.SettingsDangerButton(c, "ext-uninst-confirm-"+entry.ID, p, tx.ExtConfirmFullUninstall())
						confirmBtn.OnClick(func() {
							if snap.BusyID != "" {
								return
							}
							id := entry.ID
							s.ConfirmExtUninstallID = ""
							s.host.RunTargetExtensionAction(id, "uninstall", 30*time.Second, "plugin.uninstall", kongrpc.PluginUninstallInput{
								ID:    id,
								Purge: true,
							})
						})
					} else {
						unBtn := kit.SettingsDangerButton(c, "ext-uninst-btn-"+entry.ID, p, tx.ExtUninstall())
						unBtn.OnClick(func() {
							s.ConfirmExtUninstallID = entry.ID
							c.Services().Invalidate()
						})
					}
				})
			}
		})
	})

	if !isInstalled {
		return
	}

	kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
	s.artideckPluginAdvancedCard(c, p, card, artideckAdvancedCardState{
		entry:          entry,
		installed:      installed,
		previewSID:     snap.PreviewSID,
		doctorPluginID: snap.DoctorPluginID,
		doctorChecks:   snap.DoctorChecks,
	})
}

type artideckAdvancedCardState struct {
	entry          kongrpc.OfficialCatalogEntry
	installed      kongrpc.ExtensionStatusInfo
	previewSID     string
	doctorPluginID string
	doctorChecks   []kongrpc.PluginDoctorCheck
}

func (s *Controller) artideckPluginAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color, st artideckAdvancedCardState) {
	tx := s.host.Tx(c)
	t := c.Theme()
	entry := st.entry
	installed := st.installed
	previewSID := st.previewSID
	doctorPluginID := st.doctorPluginID
	doctorChecks := st.doctorChecks

	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("ext-adv-card-"+entry.ID)).FillWidth().Padding(10, 0).Gap(10).Children(func() {
			curProfile := installed.Record.EffectiveSetting("", "skills_profile", "full_workflow")
			ui.Row(c.Key("ext-prof-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ExtWorkflowModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtWorkflowModeDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				profSel := curProfile
				sel := kit.SettingsSelect(c.Key("ext-prof-sel-"+entry.ID), &profSel, []kit.SelectOption{
					{Value: "full_workflow", Label: tx.ExtWorkflowFull()},
					{Value: "artifacts_only", Label: tx.ExtWorkflowArtifactsOnly()},
				})
				sel.OnChange(func() {
					s.host.ConfigureTargetExtensionSetting(entry.ID, "skills_profile", profSel)
				})
			})

			curOpenMode := installed.Record.EffectiveSetting("", "open_mode", "timeline_card_only")
			ui.Row(c.Key("ext-open-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ExtOpenModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtOpenModeDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				openSel := curOpenMode
				sel := kit.SettingsSelect(c.Key("ext-open-sel-"+entry.ID), &openSel, []kit.SelectOption{
					{Value: "timeline_card_only", Label: tx.ExtOpenModeCardOnly()},
					{Value: "right_panel", Label: tx.ExtOpenModeRightPanel()},
					{Value: "external_browser", Label: tx.ExtOpenModeExternalBrowser()},
				})
				sel.OnChange(func() {
					s.host.ConfigureTargetExtensionSetting(entry.ID, "open_mode", openSel)
				})
			})

			ui.Row(c.Key("ext-actions-"+entry.ID)).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				srcBtn := kit.SettingsButton(c, "ext-src-btn-"+entry.ID, p, tx.ExtOpenUpstreamRepo())
				srcBtn.OnClick(func() {
					s.host.OpenExternalURL(entry.UpstreamRepo)
				})

				docBtn := kit.SettingsButton(c, "ext-doctor-btn-"+entry.ID, p, tx.ExtRunDiagnostics())
				docBtn.OnClick(func() {
					s.host.RunTargetExtensionDoctor(previewSID, entry.ID)
				})
			})

			if doctorPluginID == entry.ID && len(doctorChecks) > 0 {
				ui.Column(c.Key("ext-doc-results-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.09)).Gap(4).Children(func() {
					for _, chk := range doctorChecks {
						mark := "✓ "
						col := p.Success
						if !chk.OK {
							mark = "✕ "
							col = p.Danger
						}
						ui.Text(c, fmt.Sprintf("%s%s — %s", mark, chk.Name, chk.Detail)).
							Font(s.host.MonoFontFamily()).FontSize(11).TextColor(col)
					}
				})
			}
		})
	})
}

func (s *Controller) artideckUpdateSettingsRow(c *ui.Context, p kit.Palette, installed kongrpc.ExtensionStatusInfo, busy, manualCheck, forceUpdating bool) {
	tx := s.host.Tx(c)
	state := installed.UpdateState
	if forceUpdating && state != "applying" {
		state = "applying"
	} else if manualCheck && state != "applying" {
		state = "checking"
	}
	if !installed.Record.Enabled {
		state = ""
	}
	status := tx.ExtArtideckUpdateIdle()
	if !installed.Record.Enabled {
		status = tx.ExtArtideckUpdateDisabled()
	}
	statusColor := p.Muted
	switch state {
	case "checking":
		status = tx.UpdatesStatusChecking()
	case "applying":
		status = tx.ExtArtideckUpdateApplying()
	case "current":
		status = tx.UpdatesStatusUpToDate()
	case "waiting_for_idle":
		status = tx.ExtArtideckUpdateWaiting()
	case "updated":
		status = tx.ExtArtideckUpdateInstalled()
	case "failed":
		status = tx.ExtArtideckUpdateFailed()
		statusColor = p.Danger
	}
	triggerUpdate := func(action string, force bool) {
		s.host.RunTargetExtensionAction(installed.Record.ID, action, 120*time.Second, "plugin.check_update", kongrpc.PluginCheckUpdateInput{
			ID:    installed.Record.ID,
			Force: force,
		})
	}
	inFlight := state == "checking" || state == "applying"
	disabled := !installed.Record.Enabled || busy || inFlight
	row := ui.Row(c.Key("ext-artideck-updates")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center)
	labelMinW := float32(0)
	if kit.IsPhoneWorkspace(c) || state == "failed" {
		row.Wrap().GapX(12).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			if installed.RuntimeVersion != "" {
				ui.Text(c, tx.ExtArtideckRuntimeVersion(installed.RuntimeVersion)).FontSize(12.5).FontWeight(500).TextColor(p.Text)
			}
			ui.Text(c, status).FontSize(11.5).TextColor(statusColor)
			if state == "failed" && installed.UpdateError != "" {
				ui.Text(c, installed.UpdateError).FontSize(11.5).TextColor(statusColor).Selectable()
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			switch state {
			case "checking", "applying":
				kit.RenderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, s.host.MotionDisabled(c))
				kit.SettingsButton(c, "ext-check-update-btn-artideck", p, tx.UpdatesActionCheck()).Disabled(true)
			case "waiting_for_idle":
				kit.SettingsPrimaryButton(c, "ext-force-update-btn-artideck", p, tx.ExtArtideckForceRestartUpdate()).
					Tooltip(tx.ExtArtideckForceRestartUpdateTooltip()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionForceUpdateAction, true) })
			case "failed":
				kit.SettingsButton(c, "ext-check-update-btn-artideck", p, tx.UpdatesActionCheck()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionCheckUpdateAction, false) })
				kit.SettingsButton(c, "ext-force-update-btn-artideck", p, tx.ExtArtideckForceRestartUpdate()).
					Tooltip(tx.ExtArtideckForceRestartUpdateTooltip()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionForceUpdateAction, true) })
			default:
				kit.SettingsButton(c, "ext-check-update-btn-artideck", p, tx.UpdatesActionCheck()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionCheckUpdateAction, false) })
			}
		})
	})
}
