package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// settingsDifferFromDefaults reports whether any page holds a value other
// than its default. Custom themes, the finished welcome guide, update checks,
// and per-project composer memory are not settings, so they are ignored.
func (a *app) settingsDifferFromDefaults() bool {
	return prefs.DifferFromDefaults(a.prefs)
}

// advancedSettings holds Creation Mode, local logs/reset, and drill-down
// subpages for Creative Workshop and Developer & debug tools.
func (a *app) advancedSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	s := &a.settings
	target := a.effectiveSettingsTarget()
	creationSupported := target == localServerID && a.targetSupportsCreationMode(target)
	if creationSupported && a.settings.subpage == "creative_workshop" {
		a.creationWorkshopSubpage(c, p, card)
		return
	}
	if a.settings.subpage == "system_advanced" {
		a.systemDebugAdvancedSection(c, p, card)
		return
	}

	firstSection := true
	if creationSupported {
		a.creationSettings(c, p, card)
		firstSection = false
	}

	now := c.Now()
	done := !s.resetConfirm.resetDoneUntil.IsZero() && now.Before(s.resetConfirm.resetDoneUntil) && (s.resetConfirm.resetDoneTarget == "" || s.resetConfirm.resetDoneTarget == target)
	if done {
		c.After(s.resetConfirm.resetDoneUntil.Sub(now))
	}

	kit.SettingsHeading(c, p, tx.SystemLogsAndResetHeading(), firstSection)
	if target == localServerID {
		a.renderPendingCrashBanner(c, p)
	}
	custom := a.settingsDifferFromDefaults()
	kit.SettingsCard(c, card, func() {
		if target == localServerID {
			a.logsSummaryRows(c, p)
			kit.SettingsRule(c, p)
		}
		kit.SettingsDrillRow(c, "system-open-advanced", p, tx.SystemDebugRowTitle(), tx.SystemDebugRowHint(), "", func() {
			a.settings.navigateSubpage("system_advanced")
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AdvancedResetTitle(), tx.AdvancedResetDesc(), func() {
			btn := kit.SettingsDangerButton(c, "advanced-reset-all", p, tx.AdvancedResetAction()).
				Disabled(!custom).
				OnClick(func() {
					s.resetConfirm.resetConfirmTarget = target
					s.resetConfirm.resetConfirmOpen = true
				})
			if !custom {
				btn.Opacity(0.45)
			}
		})
	})
	if done {
		kit.SettingsFootnote(c, p, "✓ "+tx.AdvancedResetDone())
	}
}

func (a *app) resetAllSettingsForTarget(target string, now time.Time) {
	target = normalizeServerID(target)
	customThemes := a.prefs.Themes.Custom
	onboarded := a.prefs.Interface.OnboardingCompleted
	skippedVersion := a.prefs.Updates.SkippedVersion
	lastCheckedAt := a.prefs.Updates.LastCheckedAt
	lastProjectID := a.prefs.Composer.LastProjectID
	projectSelections := a.prefs.Composer.Projects
	lastReportedCrashKey := a.prefs.Developer.LastReportedCrashKey
	integrationsChanged := a.prefs.Integrations != prefs.DefaultIntegrationPreferences()

	a.prefs = prefs.Default()
	a.prefs.Network.RelaySource = prefs.RelaySourceOff
	a.prefs.Network.RelayURL = ""
	a.prefs.Themes.Custom = customThemes
	a.prefs.Interface.OnboardingCompleted = onboarded
	a.prefs.Updates.SkippedVersion = skippedVersion
	a.prefs.Updates.LastCheckedAt = lastCheckedAt
	a.prefs.Composer.LastProjectID = lastProjectID
	a.prefs.Composer.Projects = projectSelections
	a.prefs.Developer.LastReportedCrashKey = lastReportedCrashKey

	// preferencesChanged writes these mirrors back into the preferences, so
	// they have to carry the new defaults before it runs.
	a.material = a.prefs.Interface.Material
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.sidebarWidth = a.prefs.Interface.SidebarWidth

	a.setLanguage(a.prefs.Interface.Language)
	a.cancelShortcutRecording()
	a.updateAppIcon()
	a.syncShortcutMenu()
	if target != localServerID {
		a.resetRemoteRuntimePolicies(target)
		a.settings.resetConfirm.resetDoneTarget = target
		a.settings.resetConfirm.resetDoneUntil = now.Add(2400 * time.Millisecond)
		a.invalidateAllWindows()
		return
	}
	if nc, hasNC := a.nodeConfigFor(localServerID); hasNC && len(nc.Integrations.FavoriteModels) > 0 {
		nc.Integrations.FavoriteModels = nil
		a.storeNodeConfig(localServerID, nc)
		if a.persistSettings && a.gateway() != nil {
			a.pushNodeConfigToGatewayAsync(localServerID, nc, nil, false, nil)
		}
	}
	// The running service keeps its own copy of the Codex binary config, and
	// syncs it back into preferences, so a reset has to reach it as well.
	if integrationsChanged && a.hasControlBackendFor(localServerID) {
		a.configureCodexBinaryConfig(agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
		})
		a.configureAntigravityBinaryConfig(agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
		})
		a.configureExternalCLISharedPolicy(agentproto.BinaryUpdatePolicyCheck, agentproto.DefaultBinaryCheckIntervalHours)
	}
	a.syncAgentExperimentalSettings()
	a.syncAgentArchivePolicySettings()
	a.syncRelaySelectionIfNeeded()
	a.settings.resetConfirm.resetDoneTarget = localServerID
	a.settings.resetConfirm.resetDoneUntil = now.Add(2400 * time.Millisecond)
	a.invalidateAllWindows()
}

func (a *app) settingsResetConfirmation(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	s := &a.settings
	cancel := func() {
		s.resetConfirm.resetConfirmOpen = false
		s.resetConfirm.resetConfirmTarget = ""
	}
	ui.DialogBase(c.Key("settings-reset-confirmation"), &s.resetConfirm.resetConfirmOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "settings-reset-confirmation", sheet: sheet, open: &s.resetConfirm.resetConfirmOpen, onDismiss: cancel, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.AdvancedResetConfirmTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.AdvancedResetConfirmDetail()).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "settings-reset-cancel", p, tx.AdvancedResetCancel()).
					Bind(&s.resetConfirm.resetConfirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "settings-reset-confirm", p, tx.AdvancedResetConfirmAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					target := s.resetConfirm.resetConfirmTarget
					if target == "" {
						target = a.effectiveSettingsTarget()
					}
					now := c.Now()
					cancel()
					a.cancelShortcutRecording()
					a.resetAllSettingsForTarget(target, now)
				})
			})
		})
	})
}
