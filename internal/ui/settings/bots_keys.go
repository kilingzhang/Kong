package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (s *page) renderBotKeys(p kit.Palette, card style.Color) {
	tx, st, b := s.host.Tx(), &s.Bots.Keys, s.host.Bots()
	kit.SettingsHeadingRow(p, tx.BotsKeys(), func() {
		ui.Box().Style(style.Grow(1))
		kit.SettingsHeaderActionButton("bots-key-add", p, tx.BotsKeyAdd()).OnClick(func() { st.form = &botKeyForm{} })
	})
	list := live.Memo(func() []agentproto.BotSecret { return b.Secrets(s.target) })
	kit.SettingsCard(card, func() {
		ruled(p, list, func(x agentproto.BotSecret) string { return x.Name }, func(name string, now func() agentproto.BotSecret) {
			live.Show(func() bool { return st.form != nil && st.form.had && st.form.name == name }, func() { s.renderBotKeyForm(p) }, func() { s.renderBotKey(p, name, now) })
		})
		live.Show(func() bool { return st.form != nil && !st.form.had }, func() {
			live.Show(func() bool { return len(list()) > 0 }, func() { kit.SettingsRule(p) })
			s.renderBotKeyForm(p)
		}, func() {
			live.Show(func() bool { return len(list()) == 0 }, func() { emptyNote(p, tx.BotsKeysEmpty()) })
		})
	})
	kit.SettingsFootnote(p, tx.BotsKeysNote())
}

func (s *page) renderBotKey(p kit.Palette, name string, now func() agentproto.BotSecret) {
	tx, st := s.host.Tx(), &s.Bots.Keys
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(9, 0), style.Gap(10)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(name).Style(style.FontSize(kit.FontBody), style.Font(s.host.MonoFontFamily()), style.TextColor(p.Text), style.SingleLine(true))
			kit.SomeText(func() string { return now().Description }, style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		})
		kit.SettingsButton("bots-key-replace-"+name, p, tx.BotsKeyReplace()).OnClick(func() {
			st.form = &botKeyForm{name: name, description: now().Description, had: true}
		})
		kit.SettingsIconButton("bots-key-remove-"+name, p, tx.BotsKeyRemove()+" "+name, kit.WSTrashIcon).Tooltip(tx.BotsKeyRemove()).OnClick(func() {
			s.host.OpenDeviceConfirmModal(tx.BotsKeyRemoveTitle(name), tx.BotsKeyRemoveNote(), tx.BotsKeyRemove(), func() {
				s.host.Bots().RemoveSecretAsync(s.target, name, func(err error) {
					if err != nil {
						s.host.QueueToast("error", tx.BotsKeys(), s.host.FormatBotError(err))
					}
				})
			})
		})
	})
}

func (s *page) saveBotKey(f *botKeyForm) {
	tx, st := s.host.Tx(), &s.Bots.Keys
	name, err := agentproto.NormalizeSecretName(f.name)
	if err != nil {
		f.err = tx.BotsKeyNameBad()
		return
	}
	if st.busy || strings.TrimSpace(f.value) == "" {
		return
	}
	st.busy, f.err = true, ""
	s.host.Bots().SaveSecretAsync(s.target, agentproto.BotSecretSaveInput{Name: name, Value: &f.value, Description: &f.description}, func(err error) {
		st.busy = false
		if err != nil {
			f.err = s.host.FormatBotError(err)
		} else if st.form == f {
			st.form = nil
		}
	})
}

// renderBotKeyForm is the form that is open.
func (s *page) renderBotKeyForm(p kit.Palette) {
	tx, st, mono := s.host.Tx(), &s.Bots.Keys, s.host.MonoFontFamily()
	f := live.Which(func() *botKeyForm { return st.form })
	if f == nil {
		return
	}
	save := func() { s.saveBotKey(f) }
	field := func(key, label, hint string, text func() *string) *ui.TextInputElement {
		var in *ui.TextInputElement
		labeled(p, label, func() {
			in = kit.SettingsTextField(key, live.Field(text), label, hint, 0)
			in.Style(style.Width(style.Fill))
		})
		return in
	}
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(12, 0), style.Gap(12)).Children(func() {
		if f.had {
			ui.Text(f.name).Style(style.FontSize(kit.FontBody), style.Font(mono), style.TextColor(p.Text))
		} else {
			field("bots-key-name", tx.BotsKeyName(), "LINEAR_API_KEY", func() *string { return &f.name }).OnChange(func() { f.err = "" }).Style(style.Font(mono)).AutoFocus()
		}
		field("bots-key-description", tx.BotsKeyDescription(), "", func() *string { return &f.description })
		value := field("bots-key-value", tx.BotsKeyValue(), "", func() *string { return &f.value }).Password(true).OnSubmit(save)
		if f.had {
			value.AutoFocus()
		}
		formProblem(p, func() string { return f.err })
		ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
			kit.SettingsPrimaryButton("bots-key-save", p, func() string {
				switch {
				case st.busy:
					return tx.BotsKeySaving()
				case f.had:
					return tx.BotsKeyReplaceValue()
				}
				return tx.BotsKeySave()
			}).Disabled(live.Of(func() bool { return st.busy || strings.TrimSpace(f.value) == "" || strings.TrimSpace(f.name) == "" })).OnClick(save)
			kit.SettingsButton("bots-key-cancel", p, tx.BotsKeyCancel()).OnClick(func() { st.form = nil })
		})
	})
}
