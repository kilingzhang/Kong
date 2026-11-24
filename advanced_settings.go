package main

import (
	"reflect"
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

// settingsDifferFromDefaults reports whether any page holds a value other
// than its default. Custom themes, the finished welcome guide, update checks,
// and per-project composer memory are not settings, so they are ignored.
func (a *app) settingsDifferFromDefaults() bool {
	p := a.prefs
	p.Themes.Custom = nil
	p.Interface.OnboardingCompleted = false
	p.Updates.SkippedVersion = ""
	p.Updates.LastCheckedAt = ""
	p.Composer.LastProjectID = ""
	p.Composer.Projects = nil
	p.Developer.LastReportedCrashKey = ""
	p.Network.normalize()
	if p.Network.RelaySource == "" {
		// An unset source predates the explicit choice and behaves as off.
		p.Network.RelaySource = relaySourceOff
	}
	want := defaultPreferences()
	want.Themes.Custom = nil
	want.Interface.OnboardingCompleted = false
	want.Composer.LastProjectID = ""
	want.Composer.Projects = nil
	want.Interface.normalize()
	want.Network.normalize()
	want.Network.RelaySource = relaySourceOff
	return !reflect.DeepEqual(p, want)
}

// advancedSettings holds developer tools, diagnostics, experiments, and
// app-wide reset controls.
func (a *app) advancedSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	s := &a.settings
	target := a.effectiveSettingsTarget()
	creationSupported := target == localServerID && a.isDesktopPlatform() && runtime.GOOS == "darwin"
	if creationSupported && a.settings.subpage == "creative_workshop" {
		a.creationWorkshopSubpage(c, p, card)
		return
	}
	if creationSupported {
		a.creationSettings(c, p, card)
	}
	a.labsSettings(c, p, card, !creationSupported)
	a.logsSettings(c, p, card, false)

	now := c.Now()
	done := !s.resetDoneUntil.IsZero() && now.Before(s.resetDoneUntil) && (s.resetDoneTarget == "" || s.resetDoneTarget == target)
	if done {
		c.After(s.resetDoneUntil.Sub(now))
	}
	settingsHeading(c, p, tx.AdvancedResetHeading())
	custom := a.settingsDifferFromDefaults()
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.AdvancedResetTitle(), tx.AdvancedResetDesc(), func() {
			btn := settingsDangerButton(c, "advanced-reset-all", p, tx.AdvancedResetAction()).
				Disabled(!custom).
				OnClick(func() {
					s.resetConfirmTarget = target
					s.resetConfirmOpen = true
				})
			if !custom {
				btn.Opacity(0.45)
			}
		})
	})
	if done {
		settingsFootnote(c, p, "✓ "+tx.AdvancedResetDone())
		return
	}
	settingsFootnote(c, p, tx.AdvancedResetFootnote())
}

// resetAllSettings puts every preferences page back to its defaults and
// applies the result to the running app. Custom themes are the user's own
// content, and the welcome guide and update checks are one-time state rather
// than settings, so they survive the reset.
func (a *app) resetAllSettings(now time.Time) {
	customThemes := a.prefs.Themes.Custom
	onboarded := a.prefs.Interface.OnboardingCompleted
	skippedVersion := a.prefs.Updates.SkippedVersion
	lastCheckedAt := a.prefs.Updates.LastCheckedAt
	lastProjectID := a.prefs.Composer.LastProjectID
	projectSelections := a.prefs.Composer.Projects
	lastReportedCrashKey := a.prefs.Developer.LastReportedCrashKey
	integrationsChanged := a.prefs.Integrations != defaultIntegrationPreferences()

	a.prefs = defaultPreferences()
	a.prefs.Network.RelaySource = relaySourceOff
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
	if a.settings.editingRemotePrefsID == "" {
		a.cancelShortcutRecording()
		a.updateAppIcon()
		a.syncShortcutMenu()
	}
	if remoteSID := a.settings.editingRemotePrefsID; remoteSID != "" {
		if integrationsChanged {
			a.resetRemoteRuntimePolicies(remoteSID)
		}
		a.configureExperimentalPromptSuggestionsForTarget(remoteSID, a.prefs.Developer.PromptSuggestions)
		a.configureArchivePolicyForTarget(remoteSID, a.prefs.Archive.AutoArchiveSettledAfter)
		a.settings.resetDoneTarget = remoteSID
		a.settings.resetDoneUntil = now.Add(2400 * time.Millisecond)
		a.invalidateAllWindows()
		return
	}
	// The running service keeps its own copy of the Codex binary config, and
	// syncs it back into preferences, so a reset has to reach it as well.
	if integrationsChanged && (a.server.connected && a.server.client != nil || a.agent.localSvc != nil) {
		a.configureCodexBinaryConfig(agentsvc.CodexBinaryConfig{
			Mode:               agentsvc.BinaryModeAuto,
			Channel:            agentsvc.BinaryChannelStable,
			UpdatePolicy:       agentsvc.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentsvc.DefaultBinaryCheckIntervalHours,
		})
		a.configureAntigravityBinaryConfig(agentsvc.CodexBinaryConfig{
			Mode:               agentsvc.BinaryModeAuto,
			Channel:            agentsvc.BinaryChannelStable,
			UpdatePolicy:       agentsvc.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentsvc.DefaultBinaryCheckIntervalHours,
		})
		a.configureExternalCLISharedPolicy(agentsvc.BinaryUpdatePolicyCheck, agentsvc.DefaultBinaryCheckIntervalHours)
	}
	a.syncAgentExperimentalSettings()
	a.syncAgentArchivePolicySettings()
	a.syncRelaySelectionIfNeeded()
	if !platformDesktop {
		a.saveDeviceRelayURLAsync("")
	}
	a.settings.resetDoneTarget = localServerID
	a.settings.resetDoneUntil = now.Add(2400 * time.Millisecond)
	a.invalidateAllWindows()
}

func (a *app) settingsResetConfirmation(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	s := &a.settings
	cancel := func() {
		s.resetConfirmOpen = false
		s.resetConfirmTarget = ""
	}
	ui.DialogBase(c.Key("settings-reset-confirmation"), &s.resetConfirmOpen, func(backdrop, panel ui.Element) {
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "settings-reset-confirmation", sheet, &s.resetConfirmOpen, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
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
				settingsButton(c, "settings-reset-cancel", p, tx.AdvancedResetCancel()).
					Bind(&s.resetConfirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel)
				settingsDangerButton(c, "settings-reset-confirm", p, tx.AdvancedResetConfirmAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					target := s.resetConfirmTarget
					if target == "" {
						target = a.effectiveSettingsTarget()
					}
					now := c.Now()
					cancel()
					a.cancelShortcutRecording()
					a.withTargetSettingsAction(target, func() {
						a.resetAllSettings(now)
					})
				})
			})
		})
	})
}
