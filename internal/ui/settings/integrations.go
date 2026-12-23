package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func (s *Controller) agentsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	previewSID := s.SettingsPreviewServerID()
	if !s.host.PlatformDesktop() && previewSID == kit.LocalServerID && !s.host.HasControlBackendFor(kit.LocalServerID) {
		kit.SettingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx.SettingsTargetNoRemoteConnected()).FontSize(kit.FontBody).TextColor(p.Muted)
				kit.SettingsPrimaryButton(c, "agents-goto-devices", p, tx.CatDevices()).
					OnClick(func() {
						s.Navigate(CategoryIndex("devices"))
						s.host.InvalidateAllWindows()
					})
			})
		})
		return
	}
	if previewSID != kit.LocalServerID {
		s.RefreshRemoteDeviceIntegrationsAsync(previewSID, false)
	}
	switch s.Nav.Subpage {
	case "agent_codex":
		s.cliRuntimeSingleSubpage(c, p, card, agentproto.EngineCodex)
		s.codexAccountSettingsSection(c, p, card)
		s.codexHooksSettingsSection(c, p, card)
		s.codexAccountAdvancedSection(c, p, card)
		return
	case "agent_claude":
		s.cliRuntimeSingleSubpage(c, p, card, agentproto.EngineClaude)
		s.claudeAccountMainSection(c, p, card)
		s.claudeAccountAdvancedSection(c, p, card)
		return
	case "agent_antigravity":
		s.cliRuntimeSingleSubpage(c, p, card, agentproto.EngineAntigravity)
		s.antigravityAccountSettingsSection(c, p, card)
		s.antigravityAccountAdvancedSection(c, p, card)
		return
	case "agent_pi":
		s.ensurePiProviderStatusFor(s.SettingsPreviewServerID())
		s.cliRuntimeSingleSubpage(c, p, card, agentproto.EnginePi)
		s.piAccountSettingsSection(c, p, card)
		return
	case "agent_opencode", "agent_grok", "agent_cursor", "agent_kimi":
		s.cliRuntimeSingleSubpage(c, p, card, strings.TrimPrefix(s.Nav.Subpage, agentPagePrefix))
		return
	case "agent_profiles":
		s.executionProfilesSettingsSection(c, p, card, true)
		return
	case "agent_ai_providers":
		s.aiProvidersSubpage(c, p, card)
		return
	case "agent_systemone":
		s.systemOneSubpage(c, p, card)
		return
	}

	s.agentsSection(c, p, card)

	nc, _ := s.host.NodeConfigFor(previewSID)
	kit.SettingsHeading(c, p, tx.AgentsModelServicesHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "agents-open-ai-providers", p, tx.AiProvidersTitle(), tx.AiProvidersDesc(), aiProvidersSummaryText(tx, nc), func() {
			s.NavigateSubpage("agent_ai_providers")
		})
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "agents-open-systemone", p, tx.SystemOneTitle(), tx.SystemOneDesc(), systemOneSummaryText(tx, nc), func() {
			s.NavigateSubpage("agent_systemone")
		})
	})

	kit.SettingsHeading(c, p, tx.AgentsOrchestrationHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "agents-open-profiles", p, tx.SchedProfilesBuiltInHeading(), "", tx.AgentsRoleSlotsCountFmt(len(agentproto.BuiltInProfileSlotIDs)-1), func() {
			s.NavigateSubpage("agent_profiles")
		})
	})
}

func (s *Controller) sessionsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	switch s.Nav.Subpage {
	case "archive":
		s.archiveSettingsSubpage(c, p, card)
		return
	case "import_history":
		s.historyImportSection(c, p, card, true)
		return
	case "worktrees":
		s.worktreesAdvancedSection(c, p, card)
		return
	case "sessions_advanced":
		s.sessionsBehaviorAdvancedSection(c, p, card, true)
		return
	}
	s.followUpBehaviorCard(c, p, card)

	archivedCount := len(s.archiveSettingsSessions())
	kit.SettingsHeading(c, p, tx.CatArchive())
	kit.SettingsCard(c, card, func() {
		s.archiveAutoSettledRow(c, p, tx)
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "sessions-open-archive", p, tx.SessionsArchiveManageTitle(), "", tx.SessionsArchiveCountFmt(archivedCount), func() {
			s.NavigateSubpage("archive")
		})
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "sessions-open-import", p, tx.HistoryImportHeading(), tx.SessionsImportHistoryDesc(), "", func() {
			s.NavigateSubpage("import_history")
		})
	})

	kit.SettingsHeading(c, p, tx.SessionsWorkspaceAdvancedHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "sessions-open-worktrees", p, tx.CatWorktrees(), "", "", func() {
			s.NavigateSubpage("worktrees")
		})
		if s.host.TargetSupportsResourceProtection(s.EffectiveSettingsTarget()) {
			kit.SettingsRule(c, p)
			kit.SettingsDrillRow(c, "resource-protection-settings", p, tx.ResourceProtectionSettingsTitle(), "", "", func() {
				s.NavigateSubpage(ResourceProtectionPage)
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "sessions-open-advanced", p, tx.SessionsBehaviorAdvancedHeading(), tx.SessionsBehaviorHint(), "", func() {
			s.NavigateSubpage("sessions_advanced")
		})
	})
}

func (s *Controller) toolsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	previewSID := s.SettingsPreviewServerID()
	hasRemoteOrDesktop := s.host.PlatformDesktop() || previewSID != kit.LocalServerID || s.host.HasControlBackendFor(kit.LocalServerID)

	if previewSID != kit.LocalServerID {
		s.RefreshRemoteDeviceIntegrationsAsync(previewSID, false)
	}
	s.host.EnsureTranslationSettingsDrafts(target)

	switch s.Nav.Subpage {
	case "translation":
		kit.SettingsCard(c, card, func() {
			s.host.RenderTranslationSettingsMainCard(c, p, card)
		})
		if s.host.TranslationPluginEnabled(target) {
			kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
			kit.SettingsCard(c, card, func() {
				s.host.RenderTranslationSettingsAdvancedCard(c, p, card)
			})
		}
		return
	case "mobile_devices":
		if hasRemoteOrDesktop {
			s.host.RenderMobileDevicesMainSection(c, p, card, true)
			s.host.RenderMobileDeviceSourcesSection(c, p, card, false)
			return
		}
	case "terminal":
		s.terminalMainSection(c, p, card, true)
		s.terminalAdvancedSection(c, p, card, false)
		return
	}

	kit.SettingsHeading(c, p, tx.ToolsFeaturesHeading(), true)
	kit.SettingsCard(c, card, func() {
		s.host.RenderTranslationSummaryRow(c, p)
		if hasRemoteOrDesktop {
			kit.SettingsRule(c, p)
			s.host.RenderMobileDevicesSummaryRow(c, p)
		}
	})

	kit.SettingsHeading(c, p, tx.ToolsCLITerminalHeading())
	kit.SettingsCard(c, card, func() {
		if hasRemoteOrDesktop {
			if s.kongCLISettingsRow(c, p) {
				kit.SettingsRule(c, p)
			}
		}
		kit.SettingsDrillRow(c, "tools-open-terminal", p, tx.CatTerminal(), "", s.terminalSummaryText(tx), func() {
			s.NavigateSubpage("terminal")
		})
	})
}

func (s *Controller) sessionsBehaviorAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	prefDoc := s.host.Prefs()
	f := &prefDoc.Interface
	onChange := s.host.PreferencesChanged
	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	kit.SettingsHeading(c, p, tx.SessionsBehaviorAdvancedHeading(), first)
	kit.SettingsCard(c, card, func() {
		s.SwitchSetting(c, p, "integrations-auto-continue-restarted-sessions",
			tx.InterfaceAutoContinueRestartedSessions(), tx.InterfaceAutoContinueRestartedSessionsDesc(),
			&f.AutoContinueRestartedSessions)
		kit.SettingsRule(c, p)
		s.SwitchSetting(c, p, "integrations-hide-model-service-tier-warnings",
			tx.InterfaceHideModelServiceTierWarnings(), tx.InterfaceHideModelServiceTierWarningsDesc(),
			&f.HideModelServiceTierWarnings)
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ExperimentalPromptSuggestionsTitle(), tx.ExperimentalPromptSuggestionsDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-prompt-suggestions"), &prefDoc.Developer.PromptSuggestions).
				Label(tx.ExperimentalPromptSuggestionsTitle()).
				OnChange(func() {
					onChange()
					s.host.SyncAgentExperimentalSettings()
				})
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ExperimentalExpandDetailedStepsTitle(), tx.ExperimentalExpandDetailedStepsDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-expand-detailed-steps"), &prefDoc.Developer.ExpandDetailedSteps).
				Label(tx.ExperimentalExpandDetailedStepsTitle()).
				OnChange(onChange)
		})
	})
	codexSt := s.codexBinaryStateForTarget(target)
	if codexSt.Installed && strings.TrimSpace(codexSt.InstalledVersion) != "" {
		if sv := agentproto.ParseCodexServerVersion("", codexSt.InstalledVersion); sv.Known && !sv.AtLeast(0, 165, 0) {
			kit.SettingsFootnote(c, p, tx.ExperimentalPromptSuggestionsUnsupportedFmt(codexSt.InstalledVersion))
		}
	}
}
