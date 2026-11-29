package main

import (
	"kong/internal/agentproto"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) agentsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	if !a.isDesktopPlatform() && previewSID == localServerID && !a.hasControlBackendFor(localServerID) {
		kit.SettingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx.SettingsTargetNoRemoteConnected()).FontSize(13).TextColor(p.Muted)
				kit.SettingsPrimaryButton(c, "agents-goto-devices", p, tx.CatDevices()).
					OnClick(func() {
						a.settings.navigate(settingsCategoryIndex("devices"))
						a.invalidateAllWindows()
					})
			})
		})
		return
	}
	if previewSID != localServerID {
		a.refreshRemoteDeviceIntegrationsAsync(previewSID, false)
	}
	switch a.settings.subpage {
	case "agent_codex":
		a.cliRuntimeSingleSubpage(c, p, card, agentproto.EngineCodex)
		return
	case "agent_claude":
		a.cliRuntimeSingleSubpage(c, p, card, agentproto.EngineClaude)
		a.claudeAccountMainSection(c, p, card)
		a.claudeAccountAdvancedSection(c, p, card)
		return
	case "agent_antigravity":
		a.cliRuntimeSingleSubpage(c, p, card, agentproto.EngineAntigravity)
		a.antigravityAccountSettingsSection(c, p, card)
		return
	case "agent_profiles":
		a.executionProfilesSettingsSection(c, p, card, true)
		return
	}

	a.cliRuntimesMainSection(c, p, card)

	kit.SettingsHeading(c, p, tx.AgentsOrchestrationHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "agents-open-profiles", p, tx.SchedProfilesBuiltInHeading(), "", tx.AgentsRoleSlotsCountFmt(4), func() {
			a.settings.navigateSubpage("agent_profiles")
		})
		kit.SettingsRule(c, p)
		a.cliRuntimesUpdatePolicyRow(c, p)
	})
}

func (a *app) sessionsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	switch a.settings.subpage {
	case "archive":
		a.archiveSettingsSubpage(c, p, card)
		return
	case "import_history":
		a.historyImportSection(c, p, card, true)
		return
	case "worktrees":
		a.worktreesAdvancedSection(c, p, card)
		return
	case "sessions_advanced":
		a.sessionsBehaviorAdvancedSection(c, p, card, true)
		return
	}
	a.followUpBehaviorCard(c, p, card)

	// Archive policy + Archived sessions & Import History drill-downs
	archivedCount := len(a.archiveSettingsSessions())
	kit.SettingsHeading(c, p, tx.CatArchive())
	kit.SettingsCard(c, card, func() {
		a.archiveAutoSettledRow(c, p, tx)
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "sessions-open-archive", p, tx.SessionsArchiveManageTitle(), "", tx.SessionsArchiveCountFmt(archivedCount), func() {
			a.settings.navigateSubpage("archive")
		})
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "sessions-open-import", p, tx.HistoryImportHeading(), tx.SessionsImportHistoryDesc(), "", func() {
			a.settings.navigateSubpage("import_history")
		})
	})

	// Workspace & Behavior drill-down card
	kit.SettingsHeading(c, p, tx.SessionsWorkspaceAdvancedHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "sessions-open-worktrees", p, tx.CatWorktrees(), "", "", func() {
			a.settings.navigateSubpage("worktrees")
		})
		if a.targetSupportsResourceProtection(a.effectiveSettingsTarget()) {
			kit.SettingsRule(c, p)
			kit.SettingsDrillRow(c, "resource-protection-settings", p, tx.ResourceProtectionSettingsTitle(), "", "", func() {
				a.settings.navigateSubpage(resourceProtectionSettingsPage)
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "sessions-open-advanced", p, tx.SessionsBehaviorAdvancedHeading(), tx.SessionsBehaviorHint(), "", func() {
			a.settings.navigateSubpage("sessions_advanced")
		})
	})
}

func (a *app) toolsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	previewSID := a.settingsPreviewServerID()
	hasRemoteOrDesktop := a.isDesktopPlatform() || previewSID != localServerID || a.hasControlBackendFor(localServerID)

	if previewSID != localServerID {
		a.refreshRemoteDeviceIntegrationsAsync(previewSID, false)
	}
	a.ensureTranslationSettingsDrafts(target, prefs)

	switch a.settings.subpage {
	case "plugin_artideck":
		if hasRemoteOrDesktop {
			a.artideckPluginSubpage(c, p, card)
			return
		}
	case "plugin_translation":
		kit.SettingsCard(c, card, func() {
			a.renderTranslationSettingsMainCard(c, p, card)
		})
		if prefs.Translation.Enabled {
			kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
			kit.SettingsCard(c, card, func() {
				a.renderTranslationSettingsAdvancedCard(c, p, card)
			})
		}
		return
	case "mobile_devices":
		if hasRemoteOrDesktop {
			a.mobileDevicesMainSection(c, p, card, true)
			a.mobileDeviceSourcesSection(c, p, card, false)
			return
		}
	case "terminal":
		a.terminalMainSection(c, p, card, true)
		a.terminalAdvancedSection(c, p, card, false)
		return
	}

	kit.SettingsHeading(c, p, tx.ExtPluginsHeading(), true)
	kit.SettingsCard(c, card, func() {
		if hasRemoteOrDesktop {
			a.extensionBundlesSummaryRows(c, p)
			kit.SettingsRule(c, p)
			a.mobileDevicesSummaryRow(c, p)
		} else {
			a.renderTranslationSummaryRow(c, p)
		}
	})

	kit.SettingsHeading(c, p, tx.ToolsCLITerminalHeading())
	kit.SettingsCard(c, card, func() {
		if hasRemoteOrDesktop {
			if a.kongCLISettingsRow(c, p) {
				kit.SettingsRule(c, p)
			}
		}
		kit.SettingsDrillRow(c, "tools-open-terminal", p, tx.CatTerminal(), "", a.terminalSummaryText(tx), func() {
			a.settings.navigateSubpage("terminal")
		})
	})
}

func (a *app) sessionsBehaviorAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	f := &prefs.Interface
	onChange := a.preferencesChanged
	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	kit.SettingsHeading(c, p, tx.SessionsBehaviorAdvancedHeading(), first)
	kit.SettingsCard(c, card, func() {
		a.switchSetting(c, p, "integrations-auto-continue-restarted-sessions",
			tx.InterfaceAutoContinueRestartedSessions(), tx.InterfaceAutoContinueRestartedSessionsDesc(),
			&f.AutoContinueRestartedSessions)
		kit.SettingsRule(c, p)
		a.switchSetting(c, p, "integrations-hide-model-service-tier-warnings",
			tx.InterfaceHideModelServiceTierWarnings(), tx.InterfaceHideModelServiceTierWarningsDesc(),
			&f.HideModelServiceTierWarnings)
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ExperimentalPromptSuggestionsTitle(), tx.ExperimentalPromptSuggestionsDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-prompt-suggestions"), &a.prefs.Developer.PromptSuggestions).
				Label(tx.ExperimentalPromptSuggestionsTitle()).
				OnChange(func() {
					a.preferencesChanged()
					a.syncAgentExperimentalSettings()
				})
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ExperimentalMinimalStreamTitle(), tx.ExperimentalMinimalStreamDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-minimal-stream"), &prefs.Developer.MinimalStream).
				Label(tx.ExperimentalMinimalStreamTitle()).
				OnChange(onChange)
		})
	})
	var codexSt agentproto.ProviderBinaryState
	if target == localServerID {
		codexSt = a.currentCodexBinaryState()
	} else if r := a.remoteDeviceSettings(target); r != nil && r.codexAgyBins.codexBinaryLoaded {
		codexSt = r.codexAgyBins.codexBinary
	}
	if codexSt.Installed && strings.TrimSpace(codexSt.InstalledVersion) != "" {
		if sv := agentproto.ParseCodexServerVersion("", codexSt.InstalledVersion); sv.Known && !sv.AtLeast(0, 165, 0) {
			kit.SettingsFootnote(c, p, tx.ExperimentalPromptSuggestionsUnsupportedFmt(codexSt.InstalledVersion))
		}
	}
}
