package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (s *page) advancedSettings(p kit.Palette, card style.Color) {
	creation := live.Of(func() bool { return s.target == kit.LocalServerID && s.host.TargetSupportsCreationMode(s.target) })
	workshop := func() bool {
		return s.at.subpage == "creative_workshop" && creation() && s.nodeConfig().CreationModeEnabled
	}
	live.Sync(func() {
		// The workshop goes with the mode it belongs to.
		if s.at.subpage == "creative_workshop" && !workshop() && s.current() {
			s.Nav.Subpage = ""
		}
	})
	live.Show(workshop, func() { s.host.RenderCreationWorkshopSubpage(p, card) }, func() {
		if s.at.subpage == "system_advanced" {
			s.host.RenderSystemDebugAdvancedSection(p, card)
			return
		}
		live.Show(creation, func() { s.host.RenderCreationSettings(p, card) })
		s.logsAndReset(p, card, creation)
	})
}

// logsAndReset are the logs of this device, and the way back to the settings
// Kong came with.
func (s *page) logsAndReset(p kit.Palette, card style.Color, creation func() bool) {
	c, tx := ui.Current(), s.host.Tx()
	reset := &s.ResetConfirm
	done := live.Of(func() bool {
		return !reset.DoneUntil.IsZero() && c.Now().Before(reset.DoneUntil) && (reset.DoneTarget == "" || reset.DoneTarget == s.target)
	})
	live.Sync(func() {
		if done() {
			live.Again(reset.DoneUntil.Sub(c.Now()))
		}
	})

	live.From(creation, func(under bool) { kit.SettingsHeading(p, tx.SystemLogsAndResetHeading(), !under) })
	if s.target == kit.LocalServerID {
		s.host.RenderPendingCrashBanner(p)
	}
	kit.SettingsCard(card, func() {
		if s.target == kit.LocalServerID {
			s.host.RenderLogsSummaryRows(p)
			kit.SettingsRule(p)
		}
		kit.SettingsDrillRow("system-open-advanced", p, tx.SystemDebugRowTitle(), tx.SystemDebugRowHint(), "", func() { s.NavigateSubpage("system_advanced") })
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.AdvancedResetTitle(), tx.AdvancedResetDesc(), func() {
			kit.SettingsDangerButton("advanced-reset-all", p, tx.AdvancedResetAction()).
				Style(style.Disabled(style.Opacity(.225))).
				Disabled(live.Of(func() bool {
					return !prefs.DifferFromDefaults(*s.host.Prefs()) && !(creation() && s.nodeConfig().CreationModeEnabled)
				})).
				OnClick(func() { reset.Target, reset.Open = s.target, true })
		})
	})
	live.Show(done, func() { kit.SettingsFootnote(p, "✓ "+tx.AdvancedResetDone()) })
}

func (s *Controller) resetConfirmation(p kit.Palette) {
	c, tx := ui.Current(), s.host.Tx()
	reset := &s.ResetConfirm
	shut := func() { reset.Open, reset.Target = false, "" }
	question{
		key: "settings-reset-confirmation", open: live.Field(func() *bool { return &reset.Open }), shut: shut,
		words: func() (string, string) { return tx.AdvancedResetConfirmTitle(), tx.AdvancedResetConfirmDetail() },
		answers: func(size style.Attr) {
			kit.SettingsButton("settings-reset-cancel", p, tx.AdvancedResetCancel()).Style(size).OnClick(shut)
			kit.SettingsDangerButton("settings-reset-confirm", p, tx.AdvancedResetConfirmAction()).Style(size).OnClick(func() {
				target := reset.Target
				if target == "" {
					target = s.EffectiveSettingsTarget()
				}
				shut()
				s.host.CancelShortcutRecording()
				s.ResetAllSettingsForTarget(target, c.Now())
			})
		},
	}.show(p)
}
