package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

func (a *app) extensionBundlesCatalogState() (
	previewSID string,
	catalog []kongrpc.OfficialCatalogEntry,
	installedList []kongrpc.ExtensionStatusInfo,
	busyID, busyAction, errPluginID, errText, doctorPluginID string,
	doctorChecks []kongrpc.PluginDoctorCheck,
) {
	previewSID = a.settingsPreviewServerID()
	if previewSID == localServerID {
		catalog = a.subsystems.extUI.catalog
		installedList = a.subsystems.extUI.extensions
		busyID = a.subsystems.extUI.busyID
		busyAction = a.subsystems.extUI.busyAction
		errPluginID = a.subsystems.extUI.errPluginID
		errText = a.subsystems.extUI.errText
		doctorPluginID = a.subsystems.extUI.doctorPluginID
		doctorChecks = a.subsystems.extUI.doctorChecks
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		catalog = r.extCatalogState.extCatalog
		installedList = r.extCatalogState.extensions
		busyID = r.extCatalogState.extBusyID
		busyAction = r.extCatalogState.extBusyAction
		errPluginID = r.extCatalogState.extErrID
		errText = r.extCatalogState.extErrText
		doctorPluginID = r.extCatalogState.extDoctorPluginID
		doctorChecks = r.extCatalogState.extDoctorChecks
	}
	if len(catalog) == 0 {
		catalog = kongrpc.BuiltInExtensionCatalog()
	}
	return
}

// extensionBundlesSummaryRows renders compact single-row plugin entries inside
// the Plugins & Tools main card, drilling down into dedicated plugin subpages.
func (a *app) extensionBundlesSummaryRows(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	t := c.Theme()
	_, catalog, installedList, busyID, busyAction, errPluginID, errText, _, _ := a.extensionBundlesCatalogState()
	findInstalled := func(id string) (kongrpc.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongrpc.ExtensionStatusInfo{}, false
	}

	for idx, entry := range catalog {
		if idx > 0 {
			kit.SettingsRule(c, p)
		}
		if entry.ID == translationPluginID {
			a.renderTranslationSummaryRow(c, p)
			continue
		}
		installed, isInstalled := findInstalled(entry.ID)
		busy := busyID == entry.ID
		isOfficialArtideck := entry.ID == "artideck" && installed.Record.Source == "official_catalog"
		forceUpdateAction := busy && busyAction == extensionForceUpdateAction
		manualUpdateCheck := busy && (busyAction == extensionCheckUpdateAction || forceUpdateAction)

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
							kit.SettingsTagBadge(c, p, "v"+version, a.monoFontFamily())
						}
					})
					ui.Text(c, tx.ExtArtideckSummary()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if busy && !manualUpdateCheck {
						ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, a.motion == int(kit.MotionOff) || c.Preferences().ReduceMotion)
							ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
						})
					} else if !isInstalled {
						instBtn := kit.SettingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
						instBtn.OnClick(func() {
							id := entry.ID
							a.runTargetExtensionRPC(id, "install", 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongrpc.PluginInstallOutput
								_, err := cli.Call(ctx, "plugin.install", kongrpc.PluginInstallInput{
									ID:        id,
									Source:    id,
									AutoGrant: true,
								}, &out)
								return nil, err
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
							a.runTargetExtensionRPC(id, method, 20*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongrpc.ExtensionStatusInfo
								_, err := cli.Call(ctx, method, map[string]string{"id": id}, &out)
								return nil, err
							})
						})
						manageBtn := kit.SettingsButton(c, "ext-manage-btn-"+entry.ID, p, tx.AgentsManageAction())
						manageBtn.OnClick(func() {
							a.settings.NavigateSubpage("plugin_" + entry.ID)
						})
					}
				})
			})

			if errPluginID == entry.ID && errText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
	}
}

// artideckPluginSubpage renders the dedicated Artideck extension detail subpage
// (status, update channel/controls, workflow & display options, diagnostics, rollback, uninstall).
func (a *app) artideckPluginSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	previewSID, catalog, installedList, busyID, busyAction, errPluginID, errText, doctorPluginID, doctorChecks := a.extensionBundlesCatalogState()
	findInstalled := func(id string) (kongrpc.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongrpc.ExtensionStatusInfo{}, false
	}

	var entry kongrpc.OfficialCatalogEntry
	found := false
	for _, cat := range catalog {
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
	busy := busyID == entry.ID
	isOfficialArtideck := installed.Record.Source == "official_catalog"
	forceUpdateAction := busy && busyAction == extensionForceUpdateAction
	manualUpdateCheck := busy && (busyAction == extensionCheckUpdateAction || forceUpdateAction)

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
								ui.Text(c, "v"+version).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Muted).SingleLine()
							})
						}
						ui.Text(c, tx.ExtPluginByAuthor(entry.UpstreamAuthor)).FontSize(11.5).TextColor(p.Muted).SingleLine()
					})
					ui.Text(c, tx.ExtArtideckSummary()).FontSize(12).TextColor(p.Muted)
				})

				if busy && !manualUpdateCheck {
					ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, a.motion == int(kit.MotionOff) || c.Preferences().ReduceMotion)
						ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
					})
				} else if !isInstalled {
					instBtn := kit.SettingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
					instBtn.OnClick(func() {
						id := entry.ID
						a.runTargetExtensionRPC(id, "install", 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
							var out kongrpc.PluginInstallOutput
							_, err := cli.Call(ctx, "plugin.install", kongrpc.PluginInstallInput{
								ID:        id,
								Source:    id,
								AutoGrant: true,
							}, &out)
							return nil, err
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
						a.runTargetExtensionRPC(id, method, 20*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
							var out kongrpc.ExtensionStatusInfo
							_, err := cli.Call(ctx, method, map[string]string{"id": id}, &out)
							return nil, err
						})
					})
				}
			})

			if errPluginID == entry.ID && errText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}

			if isInstalled {
				ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))
				if isOfficialArtideck {
					a.artideckUpdateSettingsRow(c, p, installed, busyID != "", manualUpdateCheck, forceUpdateAction)
				}
				ui.Row(c.Key("ext-main-actions-"+entry.ID)).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					if a.subsystems.extUI.confirmUninstallID == entry.ID {
						cancelBtn := kit.SettingsButton(c, "ext-uninst-cancel-"+entry.ID, p, tx.ServerCancel())
						cancelBtn.OnClick(func() {
							a.subsystems.extUI.confirmUninstallID = ""
							c.Services().Invalidate()
						})
						confirmBtn := kit.SettingsDangerButton(c, "ext-uninst-confirm-"+entry.ID, p, tx.ExtConfirmFullUninstall())
						confirmBtn.OnClick(func() {
							if busyID != "" {
								return
							}
							id := entry.ID
							a.subsystems.extUI.confirmUninstallID = ""
							a.runTargetExtensionRPC(id, "uninstall", 30*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongrpc.PluginUninstallOutput
								_, err := cli.Call(ctx, "plugin.uninstall", kongrpc.PluginUninstallInput{
									ID:    id,
									Purge: true,
								}, &out)
								return nil, err
							})
						})
					} else {
						unBtn := kit.SettingsDangerButton(c, "ext-uninst-btn-"+entry.ID, p, tx.ExtUninstall())
						unBtn.OnClick(func() {
							a.subsystems.extUI.confirmUninstallID = entry.ID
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
	a.artideckPluginAdvancedCard(c, p, card, artideckAdvancedCardState{
		entry:          entry,
		installed:      installed,
		previewSID:     previewSID,
		doctorPluginID: doctorPluginID,
		doctorChecks:   doctorChecks,
	})
}

type artideckAdvancedCardState struct {
	entry          kongrpc.OfficialCatalogEntry
	installed      kongrpc.ExtensionStatusInfo
	previewSID     string
	doctorPluginID string
	doctorChecks   []kongrpc.PluginDoctorCheck
}

func (a *app) artideckPluginAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color, st artideckAdvancedCardState) {
	tx := a.tx(c)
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
					a.configureTargetExtensionSetting(entry.ID, "skills_profile", profSel)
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
					a.configureTargetExtensionSetting(entry.ID, "open_mode", openSel)
				})
			})

			ui.Row(c.Key("ext-actions-"+entry.ID)).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				srcBtn := kit.SettingsButton(c, "ext-src-btn-"+entry.ID, p, tx.ExtOpenUpstreamRepo())
				srcBtn.OnClick(func() {
					urlStr := entry.UpstreamRepo
					if a.winLifecycle.runtimeReady && urlStr != "" {
						go func() { _ = mygo.Shell.OpenExternal(urlStr) }()
					}
				})

				docBtn := kit.SettingsButton(c, "ext-doctor-btn-"+entry.ID, p, tx.ExtRunDiagnostics())
				docBtn.OnClick(func() {
					id := entry.ID
					targetSID := previewSID
					a.runTargetExtensionRPC(id, "doctor", 10*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
						var out kongrpc.PluginDoctorOutput
						_, err := cli.Call(ctx, "plugin.doctor", kongrpc.PluginDoctorInput{ID: id}, &out)
						if err != nil {
							return nil, err
						}
						return func() {
							if targetSID == localServerID {
								a.subsystems.extUI.doctorPluginID = id
								a.subsystems.extUI.doctorHealthy = out.Healthy
								a.subsystems.extUI.doctorChecks = out.Checks
							} else if r := a.remoteDeviceSettings(targetSID); r != nil {
								r.extCatalogState.extDoctorPluginID = id
								r.extCatalogState.extDoctorHealthy = out.Healthy
								r.extCatalogState.extDoctorChecks = out.Checks
							}
						}, nil
					})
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
							Font(a.monoFontFamily()).FontSize(11).TextColor(col)
					}
				})
			}
		})
	})
}

func (a *app) artideckUpdateSettingsRow(c *ui.Context, p kit.Palette, installed kongrpc.ExtensionStatusInfo, busy, manualCheck, forceUpdating bool) {
	tx := a.tx(c)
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
		a.runTargetExtensionRPC(installed.Record.ID, action, 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
			var out kongrpc.ExtensionStatusInfo
			_, err := cli.Call(ctx, "plugin.check_update", kongrpc.PluginCheckUpdateInput{
				ID:    installed.Record.ID,
				Force: force,
			}, &out)
			return nil, err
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
				kit.RenderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, a.agentMotionDisabled(c))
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

// renderAgentExtensionArtifactCard renders a review inline when supported by
// its extension and otherwise offers the existing larger preview.
func (a *app) renderAgentExtensionArtifactCard(c *ui.Context, args extensionArtifactCardArgs) {
	t, p, tones, tx, blockID, item, autoOpen, statusLabel :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.item, args.autoOpen, args.statusLabel
	if item == nil || item.ArtifactCard == nil {
		return
	}
	if isInlineArtideckArtifact(item.ArtifactCard) {
		a.renderInlineArtideckArtifact(c, inlineArtideckRenderOpts{
			theme: t, palette: p, tones: tones, tx: tx,
			blockID: blockID, item: item, autoOpen: autoOpen, statusLabel: statusLabel,
		})
		return
	}
	card := *item.ArtifactCard
	kindBadge := strings.ToUpper(strings.TrimSpace(card.Kind))
	if kindBadge == "" {
		kindBadge = "ARTIFACT"
	}
	pluginLabel := strings.TrimSpace(card.PluginName)
	if pluginLabel == "" || (agentproto.IsArtideckPluginID(card.PluginID) && strings.EqualFold(pluginLabel, "ryugi")) {
		pluginLabel = "Artideck"
	}
	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = card.Slug
	}

	box := ui.ButtonBase(c.Key("ext-art-card-"+agentItemKey(item))).
		FillWidth().Padding(10, 13).Radius(13).
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder).
		Label(title)
	if kit.TouchHover(c, box) {
		box.Background(p.Hover).Border(0.75, p.Accent.Alpha(.38))
	}
	box.OnClick(func() {
		a.openExtensionArtifactPreview(blockID, "", card)
	})

	box.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 7).Radius(6).Background(p.AccentContainer).Shrink(0).Children(func() {
				ui.Text(c, pluginLabel+" · "+kindBadge).FontSize(10.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				if strings.TrimSpace(card.Summary) != "" {
					ui.Text(c, card.Summary).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})
			ui.Box(c).Height(24).Padding(0, 10).Radius(6).Center().Shrink(0).
				Background(p.Canvas).Border(0.5, tones.CardBorder).Children(func() {
				ui.Text(c, tx.ExtArtifactOpenPreview()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
	})
}

// renderAgentExtensionEventCard renders a structured automated review-submission notice card
// preserving chronological order, type badge, artifact jump link, and original line breaks.
func (a *app) renderAgentExtensionEventCard(
	c *ui.Context, _ *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages,
	blockID string, item *agentRenderItem,
) {
	if item == nil || item.ExtensionEvent == nil {
		return
	}
	ev := item.ExtensionEvent
	pluginLabel := strings.TrimSpace(ev.PluginName)
	if pluginLabel == "" || (agentproto.IsArtideckPluginID(ev.PluginID) && strings.EqualFold(pluginLabel, "ryugi")) {
		pluginLabel = "Artideck"
	}

	ui.Column(c.Key("ext-evt-card-"+agentItemKey(item))).
		FillWidth().Padding(10, 13).Radius(13).Gap(6).
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 6).Radius(5).Background(p.Accent.Alpha(.14)).Shrink(0).Children(func() {
				ui.Text(c, pluginLabel).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			ui.Text(c, ev.Title).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if ev.Artifact != nil {
				artCopy := *ev.Artifact
				jumpBtn := ui.ButtonBase(c.Key("ext-evt-jump-"+agentItemKey(item))).
					Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
					Background(p.Canvas).Border(0.5, tones.CardBorder).Label(tx.ExtArtifactOpenPreview())
				if kit.TouchHover(c, jumpBtn) {
					jumpBtn.Background(p.Hover)
				}
				jumpBtn.OnClick(func() {
					if !a.openInlineArtideckArtifact(blockID, "", artCopy) {
						a.openExtensionArtifactPreview(blockID, "", artCopy)
					}
				})
				jumpBtn.Children(func() {
					ui.Text(c, tx.ExtArtifactOpenPreview()).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
			}
		})
		body := strings.TrimSpace(ev.DisplaySummary)
		if body == "" {
			body = sanitizeExtensionEventBody(ev.EventType, ev.Body)
		}
		if body != "" {
			ui.Text(c, body).FontSize(12).TextColor(tones.Secondary)
		}
	})
}
