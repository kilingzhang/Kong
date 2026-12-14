package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

const savedNoticeFor = 2 * time.Second

// timeNow is replaced in tests.
var timeNow = time.Now

func (ctl *Controller) syncSettingsDraft(e agentchat.BotEntry, st *PageState) {
	d := &st.Settings
	if d.Saving {
		return
	}
	if !d.Loaded || (d.FromUpdated != e.UpdatedAt && !d.dirty(e)) {
		picker := d.Picker
		*d = draftFromEntry(e)
		d.Picker = picker
	}
}

func settingsSwitchRow(c *ui.Context, p kit.Palette, key, title, desc string, value *bool, disabled bool) {
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text)
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted)
			}
		})
		kit.SettingsSwitchKeyed(c.Key(key), value).Label(title).Disabled(disabled)
	})
}

func infoRow(c *ui.Context, p kit.Palette, title, value string) {
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
		ui.Text(c, value).FontSize(12).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
	})
}

func (ctl *Controller) renderSettingsTab(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	t := c.Theme()
	ctl.syncSettingsDraft(e, st)
	d := &st.Settings
	disabled := d.Saving || e.Offline
	if d.Err != "" {
		ui.Box(c.Key("bot-settings-err")).FillWidth().Padding(8, 10).Radius(8).
			Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
			ui.Text(c, d.Err).FontSize(12).TextColor(p.Danger).Selectable()
		})
	}

	formField(c, p, tx.BotsAvatar(), func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(44, 44).Radius(10).Center().Shrink(0).Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.08)).Children(func() {
				kit.RenderPixelBotAvatar(c, d.AvatarSeed, 30, t.Dark, p, false)
			})
			kit.SettingsButton(c, "bot-settings-randomize", p, tx.BotsRandomize()).Disabled(disabled).OnClick(func() {
				ctl.host.TouchHapticSelection(c)
				d.AvatarSeed = newAvatarSeed()
			})
		})
	})
	formField(c, p, tx.BotsFieldName(), func() {
		kit.SettingsTextField(c, "bot-settings-name", &d.Name, tx.BotsFieldName(), tx.BotsFieldNamePlaceholder(), 0).
			FillWidth().Disabled(disabled)
	})
	formField(c, p, tx.BotsFieldRole(), func() {
		kit.SettingsTextField(c, "bot-settings-role", &d.Role, tx.BotsFieldRole(), tx.BotsFieldRolePlaceholder(), 0).
			FillWidth().Disabled(disabled)
	})
	kit.SettingsRule(c, p)
	ctl.host.RenderModelRuntimeFields(c, p, tx, kit.ModelRuntimeFieldsOpts{
		Key:         "bot-settings-" + e.ID,
		ServerID:    e.ServerID,
		Engine:      &d.Engine,
		Model:       &d.Model,
		Effort:      &d.Effort,
		ServiceTier: &d.ServiceTier,
		RuntimeMode: &d.RuntimeMode,
		Picker:      &d.Picker,
		Disabled:    disabled,
	})
	formField(c, p, tx.BotsFieldProject(), func() {
		kit.SettingsSelect(c.Key("bot-settings-project"), &d.ProjectID, ctl.projectOptions(tx, e.ServerID)).
			Label(tx.BotsFieldProject()).FillWidth().Disabled(disabled)
	})
	formField(c, p, tx.BotsFieldDecidesFor(), func() {
		kit.SettingsSelect(c.Key("bot-settings-decides"), &d.DecidesFor, decidesForOptions(tx)).
			Label(tx.BotsFieldDecidesFor()).FillWidth().Disabled(disabled)
		formNote(c, p, tx.BotsDecidesForDesc())
	})
	kit.SettingsRule(c, p)
	settingsSwitchRow(c, p, "bot-settings-quiet", tx.BotsQuietHours(), tx.BotsQuietHoursDesc(), &d.QuietEnabled, disabled)
	if d.QuietEnabled {
		ui.Row(c.Key("bot-settings-quiet-window")).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				formField(c, p, tx.BotsQuietFrom(), func() {
					kit.SettingsTextField(c, "bot-settings-quiet-start", &d.QuietStart, tx.BotsQuietFrom(), "22:00", 0).
						FillWidth().Disabled(disabled)
				})
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				formField(c, p, tx.BotsQuietUntil(), func() {
					kit.SettingsTextField(c, "bot-settings-quiet-end", &d.QuietEnd, tx.BotsQuietUntil(), "08:00", 0).
						FillWidth().Disabled(disabled)
				})
			})
		})
	}
	settingsSwitchRow(c, p, "bot-settings-enabled", tx.BotsEnabled(), tx.BotsEnabledDesc(), &d.Enabled, disabled)
	kit.SettingsRule(c, p)
	infoRow(c, p, tx.BotsUsage7d(), tx.BotsUsageTokens(kit.FormatCompactTokenCount(e.UsageTokens7d)))
	alerts := tx.BotsPhoneAlertsOff()
	if e.AlertsAvailable {
		alerts = tx.BotsPhoneAlertsOn()
	}
	infoRow(c, p, tx.BotsPhoneAlerts(), alerts)
	kit.SettingsRule(c, p)

	dirty := d.dirty(e)
	ui.Row(c.Key("bot-settings-actions")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		kit.SettingsDangerButton(c, "bot-settings-delete", p, tx.BotsDelete()).Disabled(d.Saving || e.Offline).OnClick(func() {
			ctl.ConfirmDelete(e.ServerID, e.ID)
		})
		ui.Box(c).Grow(1)
		if dirty {
			kit.SettingsButton(c, "bot-settings-revert", p, tx.BotsCancel()).Disabled(d.Saving).OnClick(func() {
				picker := d.Picker
				*d = draftFromEntry(e)
				d.Picker = picker
			})
		}
		label := tx.BotsSave()
		if d.Saving {
			label = tx.BotsSaving()
		}
		kit.SettingsPrimaryButton(c, "bot-settings-save", p, label).
			Disabled(!dirty || disabled || agentproto.NormalizeBotName(d.Name) == "").
			OnClick(func() { ctl.saveSettings(tx, e, st) })
	})
}

func (ctl *Controller) saveSettings(tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	d := &st.Settings
	if agentproto.NormalizeBotName(d.Name) == "" {
		d.Err = tx.BotsNameRequired()
		return
	}
	if _, err := agentproto.ValidateBotQuietHours(agentproto.BotQuietHours{Enabled: d.QuietEnabled, Start: d.QuietStart, End: d.QuietEnd}); err != nil {
		d.Err = ctl.host.FormatError(err)
		return
	}
	d.Err = ""
	d.Saving = true
	ctl.save(e, d.upsertInput(e), func(err error) {
		d.Saving = false
		switch {
		case err == nil:
			d.Loaded = false
		case err == errRaiseCancelled:
		case agentchat.IsNameTaken(err):
			d.Err = tx.BotsNameTaken()
		default:
			d.Err = ctl.host.FormatError(err)
		}
	})
}
