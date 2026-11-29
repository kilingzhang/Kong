package main

import (
	"kong/internal/agentproto"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type integrationPreferences struct {
	AutoUpdateEngines         bool    `json:"autoUpdateEngines"`
	RuntimeUpdatePolicy       string  `json:"runtimeUpdatePolicy,omitempty"`
	RuntimeCheckIntervalHours float64 `json:"runtimeCheckIntervalHours,omitempty"`
	AgentMode                 string  `json:"codexMode,omitempty"`
	CodexBinaryPath           string  `json:"codexBinaryPath,omitempty"`
	AgentChannel              string  `json:"codexChannel,omitempty"`
	AntigravityMode           string  `json:"antigravityMode,omitempty"`
	AntigravityBinaryPath     string  `json:"antigravityBinaryPath,omitempty"`
	AntigravityChannel        string  `json:"antigravityChannel,omitempty"`
	ClaudeBinaryPath          string  `json:"claudeBinaryPath,omitempty"`
	CursorBinaryPath          string  `json:"cursorBinaryPath,omitempty"`
	OpenCodeBinaryPath        string  `json:"openCodeBinaryPath,omitempty"`
	GrokBinaryPath            string  `json:"grokBinaryPath,omitempty"`
	PiBinaryPath              string  `json:"piBinaryPath,omitempty"`
	KimiBinaryPath            string  `json:"kimiBinaryPath,omitempty"`
}

func defaultIntegrationPreferences() integrationPreferences {
	return integrationPreferences{
		AutoUpdateEngines:         false,
		RuntimeUpdatePolicy:       "check",
		RuntimeCheckIntervalHours: 1,
		AgentMode:                 "auto",
		AgentChannel:              "stable",
		AntigravityMode:           "auto",
		AntigravityChannel:        "stable",
	}
}

func (p *integrationPreferences) normalize() {
	switch strings.ToLower(strings.TrimSpace(p.RuntimeUpdatePolicy)) {
	case "auto":
		p.RuntimeUpdatePolicy = "auto"
		p.AutoUpdateEngines = true
	case "manual", "off":
		p.RuntimeUpdatePolicy = "manual"
		p.AutoUpdateEngines = false
	case "check", "notify":
		p.RuntimeUpdatePolicy = "check"
		p.AutoUpdateEngines = false
	default:
		if p.AutoUpdateEngines {
			p.RuntimeUpdatePolicy = "auto"
		} else {
			p.RuntimeUpdatePolicy = "check"
		}
	}
	if p.RuntimeCheckIntervalHours <= 0 {
		p.RuntimeCheckIntervalHours = 1
	}
	p.RuntimeCheckIntervalHours = max(1, min(24, math.Round(p.RuntimeCheckIntervalHours)))

	switch strings.ToLower(strings.TrimSpace(p.AgentMode)) {
	case "managed":
		p.AgentMode = "managed"
	case "custom":
		p.AgentMode = "custom"
	default:
		p.AgentMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.AgentChannel)) {
	case "beta", "prerelease", "pre-release":
		p.AgentChannel = "beta"
	default:
		p.AgentChannel = "stable"
	}
	p.CodexBinaryPath = strings.TrimSpace(p.CodexBinaryPath)

	switch strings.ToLower(strings.TrimSpace(p.AntigravityMode)) {
	case "managed":
		p.AntigravityMode = "managed"
	case "custom":
		p.AntigravityMode = "custom"
	default:
		p.AntigravityMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.AntigravityChannel)) {
	case "beta", "prerelease", "pre-release":
		p.AntigravityChannel = "beta"
	default:
		p.AntigravityChannel = "stable"
	}
	p.AntigravityBinaryPath = strings.TrimSpace(p.AntigravityBinaryPath)
	p.ClaudeBinaryPath = strings.TrimSpace(p.ClaudeBinaryPath)
	p.CursorBinaryPath = strings.TrimSpace(p.CursorBinaryPath)
	p.OpenCodeBinaryPath = strings.TrimSpace(p.OpenCodeBinaryPath)
	p.GrokBinaryPath = strings.TrimSpace(p.GrokBinaryPath)
	p.PiBinaryPath = strings.TrimSpace(p.PiBinaryPath)
	p.KimiBinaryPath = strings.TrimSpace(p.KimiBinaryPath)
}

func (a *app) agentsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	if !a.isDesktopPlatform() && previewSID == localServerID && !a.hasControlBackendFor(localServerID) {
		settingsCard(c, card, func() {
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

	settingsHeading(c, p, tx.AgentsOrchestrationHeading())
	settingsCard(c, card, func() {
		settingsDrillRow(c, "agents-open-profiles", p, tx.SchedProfilesBuiltInHeading(), "", tx.AgentsRoleSlotsCountFmt(4), func() {
			a.settings.navigateSubpage("agent_profiles")
		})
		settingsRule(c, p)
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
	settingsHeading(c, p, tx.CatArchive())
	settingsCard(c, card, func() {
		a.archiveAutoSettledRow(c, p, tx)
		settingsRule(c, p)
		settingsDrillRow(c, "sessions-open-archive", p, tx.SessionsArchiveManageTitle(), "", tx.SessionsArchiveCountFmt(archivedCount), func() {
			a.settings.navigateSubpage("archive")
		})
		settingsRule(c, p)
		settingsDrillRow(c, "sessions-open-import", p, tx.HistoryImportHeading(), tx.SessionsImportHistoryDesc(), "", func() {
			a.settings.navigateSubpage("import_history")
		})
	})

	// Workspace & Behavior drill-down card
	settingsHeading(c, p, tx.SessionsWorkspaceAdvancedHeading())
	settingsCard(c, card, func() {
		settingsDrillRow(c, "sessions-open-worktrees", p, tx.CatWorktrees(), "", "", func() {
			a.settings.navigateSubpage("worktrees")
		})
		if a.targetSupportsResourceProtection(a.effectiveSettingsTarget()) {
			settingsRule(c, p)
			settingsDrillRow(c, "resource-protection-settings", p, tx.ResourceProtectionSettingsTitle(), "", "", func() {
				a.settings.navigateSubpage(resourceProtectionSettingsPage)
			})
		}
		settingsRule(c, p)
		settingsDrillRow(c, "sessions-open-advanced", p, tx.SessionsBehaviorAdvancedHeading(), tx.SessionsBehaviorHint(), "", func() {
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
		settingsCard(c, card, func() {
			a.renderTranslationSettingsMainCard(c, p, card)
		})
		if prefs.Translation.Enabled {
			settingsHeading(c, p, tx.SettingsAdvancedOptions())
			settingsCard(c, card, func() {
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

	settingsHeading(c, p, tx.ExtPluginsHeading(), true)
	settingsCard(c, card, func() {
		if hasRemoteOrDesktop {
			a.extensionBundlesSummaryRows(c, p)
			settingsRule(c, p)
			a.mobileDevicesSummaryRow(c, p)
		} else {
			a.renderTranslationSummaryRow(c, p)
		}
	})

	settingsHeading(c, p, tx.ToolsCLITerminalHeading())
	settingsCard(c, card, func() {
		if hasRemoteOrDesktop {
			if a.kongCLISettingsRow(c, p) {
				settingsRule(c, p)
			}
		}
		settingsDrillRow(c, "tools-open-terminal", p, tx.CatTerminal(), "", a.terminalSummaryText(tx), func() {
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
	settingsHeading(c, p, tx.SessionsBehaviorAdvancedHeading(), first)
	settingsCard(c, card, func() {
		a.switchSetting(c, p, "integrations-auto-continue-restarted-sessions",
			tx.InterfaceAutoContinueRestartedSessions(), tx.InterfaceAutoContinueRestartedSessionsDesc(),
			&f.AutoContinueRestartedSessions)
		settingsRule(c, p)
		a.switchSetting(c, p, "integrations-hide-model-service-tier-warnings",
			tx.InterfaceHideModelServiceTierWarnings(), tx.InterfaceHideModelServiceTierWarningsDesc(),
			&f.HideModelServiceTierWarnings)
		settingsRule(c, p)
		settingsRow(c, p, tx.ExperimentalPromptSuggestionsTitle(), tx.ExperimentalPromptSuggestionsDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-prompt-suggestions"), &a.prefs.Developer.PromptSuggestions).
				Label(tx.ExperimentalPromptSuggestionsTitle()).
				OnChange(func() {
					a.preferencesChanged()
					a.syncAgentExperimentalSettings()
				})
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.ExperimentalMinimalStreamTitle(), tx.ExperimentalMinimalStreamDesc(), func() {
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
			settingsFootnote(c, p, tx.ExperimentalPromptSuggestionsUnsupportedFmt(codexSt.InstalledVersion))
		}
	}
}
