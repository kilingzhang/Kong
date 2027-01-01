package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// loadIntegrations has a remote device tell about its agents and tools.
func (s *page) loadIntegrations() {
	live.Ask(func() string {
		if s.target == kit.LocalServerID || !s.host.HasControlBackendFor(s.target) {
			return ""
		}
		return s.target
	}, func(sid string) { s.RefreshRemoteDeviceIntegrationsAsync(sid, false) })
}

// nodeConfig is what the page's device keeps in its own settings.
func (s *page) nodeConfig() kongproto.NodeConfig {
	nc, _ := s.host.NodeConfigFor(s.target)
	return nc
}

func (s *page) agentsSettings(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	live.Show(func() bool {
		return !s.host.PlatformDesktop() && s.target == kit.LocalServerID && !s.host.HasControlBackendFor(kit.LocalServerID)
	}, func() {
		kit.SettingsCard(card, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16, 4), style.Gap(10), style.Align(style.Start)).Children(func() {
				ui.Text(tx.SettingsTargetNoRemoteConnected()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted))
				kit.SettingsPrimaryButton("agents-goto-devices", p, tx.CatDevices()).OnClick(func() { s.Navigate(CategoryIndex("devices")) })
			})
		})
	}, func() {
		s.loadIntegrations()
		switch s.at.subpage {
		case "agent_codex":
			s.cliRuntimeCard(p, card, agentproto.EngineCodex)
			s.codexAccountSettingsSection(p, card)
			s.codexHooksSettingsSection(p, card)
			s.codexAccountAdvancedSection(p, card)
		case "agent_claude":
			s.cliRuntimeCard(p, card, agentproto.EngineClaude)
			s.claudeAccountMainSection(p, card)
			s.claudeAccountAdvancedSection(p, card)
		case "agent_antigravity":
			s.cliRuntimeCard(p, card, agentproto.EngineAntigravity)
			s.antigravityAccountSettingsSection(p, card)
			s.antigravityAccountAdvancedSection(p, card)
		case "agent_pi":
			live.Sync(func() { s.ensurePiProviderStatusFor(s.target) })
			s.cliRuntimeCard(p, card, agentproto.EnginePi)
			s.piAccountSettingsSection(p, card)
		case "agent_opencode", "agent_grok", "agent_cursor", "agent_kimi":
			s.cliRuntimeCard(p, card, strings.TrimPrefix(s.at.subpage, agentPagePrefix))
		case "agent_ai_providers":
			s.aiProvidersSubpage(p, card)
		case "agent_systemone":
			s.systemOneSubpage(p, card)
		default:
			s.agentsSection(p, card)
			kit.SettingsHeading(p, tx.AgentsModelServicesHeading())
			kit.SettingsCard(card, func() {
				kit.SettingsDrillRow("agents-open-ai-providers", p, tx.AiProvidersTitle(), tx.AiProvidersDesc(),
					func() string { return aiProvidersSummaryText(tx, s.nodeConfig()) }, func() { s.NavigateSubpage("agent_ai_providers") })
				kit.SettingsRule(p)
				kit.SettingsDrillRow("agents-open-systemone", p, tx.SystemOneTitle(), tx.SystemOneDesc(),
					func() string { return systemOneSummaryText(tx, s.nodeConfig()) }, func() { s.NavigateSubpage("agent_systemone") })
			})
		}
	})
}

func (s *page) sessionsSettings(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	switch s.at.subpage {
	case "archive":
		s.archiveSettingsSubpage(p, card)
		return
	case "import_history":
		s.historyImportSection(p, card)
		return
	case "worktrees":
		s.worktreesAdvancedSection(p, card)
		return
	case "sessions_advanced":
		s.sessionsBehaviorAdvancedSection(p, card)
		return
	}
	protects := func() bool { return s.host.TargetSupportsResourceProtection(s.target) }
	live.Show(func() bool { return s.at.subpage == ResourceProtectionPage && protects() }, func() {
		s.resourceProtectionSettings(p, card)
	}, func() {
		s.followUpBehaviorCard(p, card)

		kit.SettingsHeading(p, tx.CatArchive())
		kit.SettingsCard(card, func() {
			s.archiveAutoSettledRow(p, tx)
			kit.SettingsRule(p)
			kit.SettingsDrillRow("sessions-open-archive", p, tx.SessionsArchiveManageTitle(), "",
				func() string { return tx.SessionsArchiveCountFmt(len(s.archive(s.target).all)) }, func() { s.NavigateSubpage("archive") })
			kit.SettingsRule(p)
			kit.SettingsDrillRow("sessions-open-import", p, tx.HistoryImportHeading(), tx.SessionsImportHistoryDesc(), "", func() { s.NavigateSubpage("import_history") })
		})

		kit.SettingsHeading(p, tx.SessionsWorkspaceAdvancedHeading())
		kit.SettingsCard(card, func() {
			kit.SettingsDrillRow("sessions-open-worktrees", p, tx.CatWorktrees(), "", "", func() { s.NavigateSubpage("worktrees") })
			live.Show(protects, func() {
				kit.SettingsRule(p)
				kit.SettingsDrillRow("resource-protection-settings", p, tx.ResourceProtectionSettingsTitle(), "", "", func() { s.NavigateSubpage(ResourceProtectionPage) })
			})
			kit.SettingsRule(p)
			kit.SettingsDrillRow("sessions-open-advanced", p, tx.SessionsBehaviorAdvancedHeading(), tx.SessionsBehaviorHint(), "", func() { s.NavigateSubpage("sessions_advanced") })
		})
	})
}

func (s *page) toolsSettings(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	// A phone that is connected to no computer has no command line and no
	// simulators.
	hasComputer := live.Of(func() bool {
		return s.host.PlatformDesktop() || s.target != kit.LocalServerID || s.host.HasControlBackendFor(kit.LocalServerID)
	})
	s.loadIntegrations()
	live.Sync(func() { s.host.EnsureTranslationSettingsDrafts(s.target) })

	switch s.at.subpage {
	case "translation":
		kit.SettingsCard(card, func() { s.host.RenderTranslationSettingsMainCard(p, card) })
		live.Show(func() bool { return s.host.TranslationPluginEnabled(s.target) }, func() {
			kit.SettingsHeading(p, tx.SettingsAdvancedOptions())
			kit.SettingsCard(card, func() { s.host.RenderTranslationSettingsAdvancedCard(p, card) })
		})
		return
	case "terminal":
		s.terminalMainSection(p, card)
		s.terminalAdvancedSection(p, card)
		return
	}
	live.Show(func() bool { return s.at.subpage == "mobile_devices" && hasComputer() }, func() {
		s.host.RenderMobileDevicesMainSection(p, card, true)
		s.host.RenderMobileDeviceSourcesSection(p, card, false)
	}, func() {
		kit.SettingsHeading(p, tx.ToolsFeaturesHeading(), true)
		kit.SettingsCard(card, func() {
			s.host.RenderTranslationSummaryRow(p)
			live.Show(hasComputer, func() {
				kit.SettingsRule(p)
				s.host.RenderMobileDevicesSummaryRow(p)
			})
		})

		kit.SettingsHeading(p, tx.ToolsCLITerminalHeading())
		kit.SettingsCard(card, func() {
			shows := s.kongCLIShows()
			live.Show(func() bool { return hasComputer() && shows() }, func() {
				s.kongCLISettingsRow(p)
				kit.SettingsRule(p)
			})
			kit.SettingsDrillRow("tools-open-terminal", p, tx.CatTerminal(), "", func() string { return s.terminalSummaryText(tx) }, func() { s.NavigateSubpage("terminal") })
		})
	})
}

func (s *page) sessionsBehaviorAdvancedSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	prefs := s.host.Prefs()
	kit.SettingsHeading(p, tx.SessionsBehaviorAdvancedHeading(), true)
	kit.SettingsCard(card, func() {
		s.SwitchSetting(p, "integrations-auto-continue-restarted-sessions",
			tx.InterfaceAutoContinueRestartedSessions(), tx.InterfaceAutoContinueRestartedSessionsDesc(), &prefs.Interface.AutoContinueRestartedSessions)
		kit.SettingsRule(p)
		s.SwitchSetting(p, "integrations-hide-model-service-tier-warnings",
			tx.InterfaceHideModelServiceTierWarnings(), tx.InterfaceHideModelServiceTierWarningsDesc(), &prefs.Interface.HideModelServiceTierWarnings)
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.ExperimentalPromptSuggestionsTitle(), tx.ExperimentalPromptSuggestionsDesc(), func() {
			kit.SettingsSwitch(live.Field(func() *bool { return &prefs.Developer.PromptSuggestions })).Key("labs-prompt-suggestions").
				Label(tx.ExperimentalPromptSuggestionsTitle()).
				OnChange(func() {
					s.host.PreferencesChanged()
					s.host.SyncAgentExperimentalSettings()
				})
		})
		kit.SettingsRule(p)
		s.SwitchSetting(p, "labs-expand-detailed-steps",
			tx.ExperimentalExpandDetailedStepsTitle(), tx.ExperimentalExpandDetailedStepsDesc(), &prefs.Developer.ExpandDetailedSteps)
	})
	kit.SettingsFootnote(p, func() string {
		st := s.codexBinaryStateForTarget(s.target)
		if !st.Installed || strings.TrimSpace(st.InstalledVersion) == "" {
			return ""
		}
		if v := agentproto.ParseCodexServerVersion("", st.InstalledVersion); !v.Known || v.AtLeast(0, 165, 0) {
			return ""
		}
		return tx.ExperimentalPromptSuggestionsUnsupportedFmt(st.InstalledVersion)
	})
}
