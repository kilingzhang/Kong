package settings

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

func (s *Controller) advancedSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	creationSupported := target == kit.LocalServerID && s.host.TargetSupportsCreationMode(target)
	nc, _ := s.host.NodeConfigFor(target)
	if s.Nav.Subpage == "creative_workshop" {
		if creationSupported && nc.CreationModeEnabled {
			s.host.RenderCreationWorkshopSubpage(c, p, card)
			return
		}
		s.Nav.Subpage = ""
	}
	if s.Nav.Subpage == "system_advanced" {
		s.host.RenderSystemDebugAdvancedSection(c, p, card)
		return
	}

	firstSection := true
	if creationSupported {
		s.host.RenderCreationSettings(c, p, card)
		firstSection = false
	}

	now := c.Now()
	done := !s.ResetConfirm.DoneUntil.IsZero() && now.Before(s.ResetConfirm.DoneUntil) && (s.ResetConfirm.DoneTarget == "" || s.ResetConfirm.DoneTarget == target)
	if done {
		c.After(s.ResetConfirm.DoneUntil.Sub(now))
	}

	kit.SettingsHeading(c, p, tx.SystemLogsAndResetHeading(), firstSection)
	if target == kit.LocalServerID {
		s.host.RenderPendingCrashBanner(c, p)
	}
	custom := prefs.DifferFromDefaults(*s.host.Prefs()) || (creationSupported && nc.CreationModeEnabled)
	kit.SettingsCard(c, card, func() {
		if target == kit.LocalServerID {
			s.host.RenderLogsSummaryRows(c, p)
			kit.SettingsRule(c, p)
		}
		kit.SettingsDrillRow(c, "system-open-advanced", p, tx.SystemDebugRowTitle(), tx.SystemDebugRowHint(), "", func() {
			s.NavigateSubpage("system_advanced")
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AdvancedResetTitle(), tx.AdvancedResetDesc(), func() {
			btn := kit.SettingsDangerButton(c, "advanced-reset-all", p, tx.AdvancedResetAction()).
				Disabled(!custom).
				OnClick(func() {
					s.ResetConfirm.Target = target
					s.ResetConfirm.Open = true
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

func (s *Controller) resetConfirmation(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	cancel := func() {
		s.ResetConfirm.Open = false
		s.ResetConfirm.Target = ""
	}
	kit.DialogBase(c.Key("settings-reset-confirmation"), &s.ResetConfirm.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{
			Key: "settings-reset-confirmation", Sheet: sheet, Open: &s.ResetConfirm.Open, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		btnH := s.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.AdvancedResetConfirmTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.AdvancedResetConfirmDetail()).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "settings-reset-cancel", p, tx.AdvancedResetCancel()).
					Bind(&s.ResetConfirm.Cancel).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "settings-reset-confirm", p, tx.AdvancedResetConfirmAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					target := s.ResetConfirm.Target
					if target == "" {
						target = s.EffectiveSettingsTarget()
					}
					now := c.Now()
					cancel()
					s.host.CancelShortcutRecording()
					s.ResetAllSettingsForTarget(target, now)
				})
			})
		})
	})
}
