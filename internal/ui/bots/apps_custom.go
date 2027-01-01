package bots

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (v *appsView) renderCustomApp() {
	ctl, p, tx, f := v.ctl, v.p, v.tx, &v.ctl.apps.form
	mono := ctl.host.MonoFontFamily()
	field := func(key string, value func() *string, label, placeholder string) *ui.TextInputElement {
		in := kit.SettingsTextField(key, live.Field(value), label, placeholder, 0)
		in.Style(s.Width(s.Fill))
		return in
	}
	ui.Text(tx.BotsAppsCustomDesc(ctl.host.ServerLabel(ctl.apps.serverID))).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted))
	formField(p, tx.BotsAppsName(), func() {
		field("bots-custom-name", func() *string { return &f.name }, tx.BotsAppsName(), "").MaxLength(agentproto.MaxBotNameRunes).AutoFocus()
	})
	formField(p, tx.BotsAppsType(), func() {
		kit.SettingsSegmented("bots-custom-type", live.Field(func() *int { return &f.kind }), tx.BotsAppsTypeRemote(), tx.BotsAppsTypeCommand()).Label(tx.BotsAppsType())
	})
	live.From(func() bool { return f.kind == 1 }, func(command bool) {
		if command {
			formField(p, tx.BotsAppsCommand(), func() {
				field("bots-custom-command", func() *string { return &f.command }, tx.BotsAppsCommand(), "npx").Style(s.Font(mono))
			})
			formField(p, tx.BotsAppsArguments(), func() {
				kit.SettingsTextArea("bots-custom-args", live.Field(func() *string { return &f.args }), tx.BotsAppsArguments(), 84, 200).Style(s.Font(mono))
			})
			return
		}
		formField(p, tx.BotsAppsServerUrl(), func() {
			field("bots-custom-url", func() *string { return &f.url }, tx.BotsAppsServerUrl(), "https://").Style(s.Font(mono))
		})
		formField(p, tx.BotsAppsHeaders(), v.renderHeaderFields)
		formField(p, tx.BotsAppsClientOptional(), func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(v.renderClientFields)
		})
	})
	ready := func() bool {
		in := f.customInput()
		return in.Name != "" && in.URL+in.Command != ""
	}
	v.renderDo("bots-custom-add", tx.BotsAppsAdd(), tx.BotsAppsAdding(), ready, func() { ctl.addApp(tx, f.customInput()) })
}

func (v *appsView) renderHeaderFields() {
	p, tx, f := v.p, v.tx, &v.ctl.apps.form
	ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
		live.From(func() int { return len(f.headers) }, func(n int) {
			for i := range n {
				// One that is just removed has no place any more.
				header := func() *agentproto.BotAppHeader {
					if i < len(f.headers) {
						return &f.headers[i]
					}
					return new(agentproto.BotAppHeader)
				}
				ui.Row().Key(i).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
					kit.SettingsTextField("bots-custom-header", live.Field(func() *string { return &header().Name }), tx.BotsAppsHeaderName(), "Authorization", 0).
						Style(s.Grow(2), s.Basis(0), s.MinWidth(0))
					kit.SettingsTextField("bots-custom-value", live.Field(func() *string { return &header().Value }), tx.BotsAppsHeaderValue(), tx.BotsAppsHeaderValue(), 0).Password(true).
						Style(s.Grow(3), s.Basis(0), s.MinWidth(0))
					kit.SettingsIconButton("bots-custom-header-remove", p, tx.BotsAppsHeaderRemove(), kit.WSTrashIcon).Tooltip(tx.BotsAppsHeaderRemove()).
						OnClick(func() { f.headers = slices.Delete(slices.Clone(f.headers), i, i+1) })
				})
			}
		})
		linkButton(p, "bots-custom-header-add", tx.BotsAppsHeaderAdd(), func() { f.headers = append(f.headers, agentproto.BotAppHeader{}) })
	})
}
