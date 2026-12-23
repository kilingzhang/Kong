package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// customInput is the app the form describes.
func (f appForm) customInput() agentproto.BotAppAddInput {
	in := agentproto.BotAppAddInput{Name: strings.Join(strings.Fields(f.name), " ")}
	if f.kind == 1 {
		in.Type, in.Command = agentproto.BotAppCommand, strings.TrimSpace(f.command)
		for line := range strings.Lines(f.args) {
			if line = strings.TrimRight(line, "\r\n"); strings.TrimSpace(line) != "" {
				in.Args = append(in.Args, line)
			}
		}
		return in
	}
	in.Type, in.URL = agentproto.BotAppRemote, strings.TrimSpace(f.url)
	in.ClientID, in.ClientSecret = strings.TrimSpace(f.clientID), strings.TrimSpace(f.clientSecret)
	for _, h := range f.headers {
		if name := strings.TrimSpace(h.Name); name != "" {
			in.Headers = append(in.Headers, agentproto.BotAppHeader{Name: name, Value: strings.TrimSpace(h.Value)})
		}
	}
	return in
}

// renderCustomApp is the form for an app no list has.
func (ctl *Controller) renderCustomApp(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.apps
	f := &st.form
	mono := ctl.host.MonoFontFamily()
	ui.Text(c, tx.BotsAppsCustomDesc(ctl.host.ServerLabel(st.serverID))).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
	formField(c, p, tx.BotsAppsName(), func() {
		kit.SettingsTextField(c, "bots-custom-name", &f.name, tx.BotsAppsName(), "", 0).FillWidth().MaxLength(agentproto.MaxBotNameRunes).AutoFocus()
	})
	formField(c, p, tx.BotsAppsType(), func() {
		kit.SettingsSegmented(c, c.Key("bots-custom-type"), kit.MotionMode(ctl.host.Motion()), &f.kind, tx.BotsAppsTypeRemote(), tx.BotsAppsTypeCommand()).Label(tx.BotsAppsType())
	})
	if f.kind == 1 {
		formField(c, p, tx.BotsAppsCommand(), func() {
			kit.SettingsTextField(c, "bots-custom-command", &f.command, tx.BotsAppsCommand(), "npx", 0).FillWidth().Font(mono)
		})
		formField(c, p, tx.BotsAppsArguments(), func() {
			kit.SettingsTextArea(c, "bots-custom-args", &f.args, tx.BotsAppsArguments(), 84, 200).Font(mono)
		})
	} else {
		formField(c, p, tx.BotsAppsServerUrl(), func() {
			kit.SettingsTextField(c, "bots-custom-url", &f.url, tx.BotsAppsServerUrl(), "https://", 0).FillWidth().Font(mono)
		})
		formField(c, p, tx.BotsAppsHeaders(), func() { ctl.renderHeaderFields(c, p, tx) })
		formField(c, p, tx.BotsAppsClientOptional(), func() {
			ui.Column(c).FillWidth().Gap(8).Children(func() { ctl.clientFields(c, tx) })
		})
	}
	in := f.customInput()
	label := tx.BotsAppsAdd()
	if st.busy {
		label = tx.BotsAppsAdding()
	}
	kit.SettingsPrimaryButton(c, "bots-custom-add", p, label).AlignSelf(ui.Start).
		Disabled(st.busy || in.Name == "" || in.URL+in.Command == "").OnClick(func() { ctl.addApp(tx, in) })
}

func (ctl *Controller) renderHeaderFields(c *ui.Context, p kit.Palette, tx locales.Messages) {
	f := &ctl.apps.form
	ui.Column(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
		removed := -1
		for i := range f.headers {
			ui.Row(c.Key(i)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "bots-custom-header", &f.headers[i].Name, tx.BotsAppsHeaderName(), "Authorization", 0).Grow(2).Basis(0).MinWidth(0)
				kit.SettingsTextField(c, "bots-custom-value", &f.headers[i].Value, tx.BotsAppsHeaderValue(), tx.BotsAppsHeaderValue(), 0).Grow(3).Basis(0).MinWidth(0).Password()
				kit.SettingsIconButton(c, "bots-custom-header-remove", p, tx.BotsAppsHeaderRemove(), kit.WSTrashIcon).Tooltip(tx.BotsAppsHeaderRemove()).OnClick(func() { removed = i })
			})
		}
		if removed >= 0 {
			f.headers = append(f.headers[:removed:removed], f.headers[removed+1:]...)
		}
		linkButton(c, p, "bots-custom-header-add", tx.BotsAppsHeaderAdd(), func() { f.headers = append(f.headers, agentproto.BotAppHeader{}) })
	})
}
