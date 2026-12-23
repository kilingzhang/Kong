package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// botKeysState is what the user does with the API keys bots use in commands.
type botKeysState struct {
	form *botKeyForm
	busy bool
}

// botKeyForm is a key being added, or replaced when had is set.
type botKeyForm struct {
	name, description, value string
	had                      bool
	err                      string
}

// renderBotKeys lists the API keys on a computer, by name.
func (s *Controller) renderBotKeys(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, target string) {
	st := &s.Bots.Keys
	b := s.host.Bots()
	kit.SettingsHeadingRow(c, p, tx.BotsKeys(), func() {
		ui.Box(c).Grow(1)
		kit.SettingsHeaderActionButton(c, "bots-key-add", p, tx.BotsKeyAdd()).OnClick(func() { st.form = &botKeyForm{} })
	})
	list := b.Secrets(target)
	kit.SettingsCard(c, card, func() {
		for i, x := range list {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			if st.form != nil && st.form.had && st.form.name == x.Name {
				s.renderBotKeyForm(c, p, tx, target)
				continue
			}
			ui.Row(c.Key("bots-key-"+x.Name)).FillWidth().MinWidth(0).Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, x.Name).FontSize(kit.FontBody).Font(s.host.MonoFontFamily()).TextColor(p.Text).SingleLine().Ellipsis("…")
					if x.Description != "" {
						ui.Text(c, x.Description).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
					}
				})
				kit.SettingsButton(c, "bots-key-replace-"+x.Name, p, tx.BotsKeyReplace()).OnClick(func() {
					st.form = &botKeyForm{name: x.Name, description: x.Description, had: true}
				})
				kit.SettingsIconButton(c, "bots-key-remove-"+x.Name, p, tx.BotsKeyRemove()+" "+x.Name, kit.WSTrashIcon).Tooltip(tx.BotsKeyRemove()).OnClick(func() {
					s.host.OpenDeviceConfirmModal(tx.BotsKeyRemoveTitle(x.Name), tx.BotsKeyRemoveNote(), tx.BotsKeyRemove(), func() {
						b.RemoveSecretAsync(target, x.Name, func(err error) {
							if err != nil {
								s.host.QueueToast("error", tx.BotsKeys(), s.host.FormatBotError(err))
							}
						})
					})
				})
			})
		}
		if st.form != nil && !st.form.had {
			if len(list) > 0 {
				kit.SettingsRule(c, p)
			}
			s.renderBotKeyForm(c, p, tx, target)
		} else if len(list) == 0 {
			ui.Text(c, tx.BotsKeysEmpty()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
		}
	})
	kit.SettingsFootnote(c, p, tx.BotsKeysNote())
}

func (s *Controller) renderBotKeyForm(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Keys
	f := st.form
	save := func() {
		name, err := agentproto.NormalizeSecretName(f.name)
		if err != nil {
			f.err = tx.BotsKeyNameBad()
			return
		}
		if st.busy || strings.TrimSpace(f.value) == "" {
			return
		}
		st.busy, f.err = true, ""
		s.host.Bots().SaveSecretAsync(target, agentproto.BotSecretSaveInput{Name: name, Value: &f.value, Description: &f.description}, func(err error) {
			st.busy = false
			if err != nil {
				f.err = s.host.FormatBotError(err)
			} else if st.form == f {
				st.form = nil
			}
		})
	}
	field := func(label string, content func()) {
		ui.Column(c).FillWidth().MinWidth(0).Gap(6).Children(func() {
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
			content()
		})
	}
	ui.Column(c.Key("bots-key-form")).FillWidth().MinWidth(0).Padding(12, 0).Gap(12).Children(func() {
		if f.had {
			ui.Text(c, f.name).FontSize(kit.FontBody).Font(s.host.MonoFontFamily()).TextColor(p.Text)
		} else {
			field(tx.BotsKeyName(), func() {
				kit.SettingsTextField(c, "bots-key-name", &f.name, tx.BotsKeyName(), "LINEAR_API_KEY", 0).FillWidth().Font(s.host.MonoFontFamily()).AutoFocus().OnChange(func() { f.err = "" })
			})
		}
		field(tx.BotsKeyDescription(), func() {
			kit.SettingsTextField(c, "bots-key-description", &f.description, tx.BotsKeyDescription(), "", 0).FillWidth()
		})
		field(tx.BotsKeyValue(), func() {
			in := kit.SettingsTextField(c, "bots-key-value", &f.value, tx.BotsKeyValue(), "", 0).FillWidth().Password().OnSubmit(save)
			if f.had {
				in.AutoFocus()
			}
		})
		if f.err != "" {
			ui.Text(c, f.err).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Danger)
		}
		label := tx.BotsKeySave()
		switch {
		case st.busy:
			label = tx.BotsKeySaving()
		case f.had:
			label = tx.BotsKeyReplaceValue()
		}
		off := st.busy || strings.TrimSpace(f.value) == "" || strings.TrimSpace(f.name) == ""
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			kit.SettingsPrimaryButton(c, "bots-key-save", p, label).Disabled(off).OnClick(save)
			kit.SettingsButton(c, "bots-key-cancel", p, tx.BotsKeyCancel()).OnClick(func() { st.form = nil })
		})
	})
}
