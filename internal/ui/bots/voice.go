package bots

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// voiceState changes when a Bot answers with its voice.
type voiceState struct {
	open bool
	busy bool
	err  string
	bot  agentchat.BotEntry
	when string
}

// OpenVoice shows when a Bot answers with its voice.
func (ctl *Controller) OpenVoice(e agentchat.BotEntry) {
	ctl.voice = voiceState{open: true, bot: e, when: e.Speaks()}
}

func (ctl *Controller) closeVoice() {
	if !ctl.voice.busy {
		ctl.voice = voiceState{}
	}
}

func (ctl *Controller) saveVoice() {
	st := &ctl.voice
	if st.busy {
		return
	}
	if st.when == st.bot.Speaks() {
		ctl.closeVoice()
		return
	}
	st.busy, st.err = true, ""
	when := st.when
	ctl.host.Bots().UpsertAsync(st.bot.ServerID, agentproto.BotUpsertInput{ID: st.bot.ID, Voice: &when}, func(_ agentproto.BotView, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		ctl.voice = voiceState{}
	})
}

// voiceSetting is what a setting is called, and a word more where it needs one.
func voiceSetting(tx locales.Messages, when string) (name, more string) {
	switch when {
	case agentproto.BotVoiceOff:
		return tx.BotsVoiceOff(), ""
	case agentproto.BotVoiceSmart:
		return tx.BotsVoiceSmart(), tx.BotsVoiceSmartNote()
	case agentproto.BotVoiceAlways:
		return tx.BotsVoiceAlways(), ""
	}
	return tx.BotsVoiceInbound(), ""
}

func (ctl *Controller) renderVoice(p kit.Palette, tx locales.Messages) {
	st := &ctl.voice
	busy := live.Of(func() bool { return st.busy })
	ctl.dialog(dialogSpec{key: "bots-voice", open: func() *bool { return &st.open }, width: 380, close: ctl.closeVoice, body: func(func() float32) {
		live.From(func() string { return st.bot.Name }, func(name string) { dialogTitle(p, tx.BotsVoice(), tx.BotsVoiceDesc(name)) })
		ui.Column().Key("bots-voice-when").Role(ui.RoleRadioGroup).Label(tx.BotsVoice()).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for _, when := range agentproto.BotVoiceSettings {
				ctl.voiceChoice(p, tx, when)
			}
		})
		ui.Text(tx.BotsVoiceNote()).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Tertiary))
		dialogError(p, "bots-voice-err", func() string { return st.err })
		dialogButtons(func() (no, yes ui.Element) {
			no = kit.SettingsButton("bots-voice-cancel", p, tx.BotsCancel()).Disabled(busy).OnClick(ctl.closeVoice)
			yes = kit.SettingsPrimaryButton("bots-voice-ok", p, tx.BotsSave()).Disabled(busy).OnClick(ctl.saveVoice)
			return no, yes
		})
	}})
}

func (ctl *Controller) voiceChoice(p kit.Palette, tx locales.Messages, when string) {
	st := &ctl.voice
	name, more := voiceSetting(tx, when)
	on := live.Of(func() bool { return st.when == when })
	row := ui.ButtonBase().Key("bots-voice-"+when).Role(ui.RoleRadio).Checked(on).Label(name).Disabled(live.Of(func() bool { return st.busy })).
		Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(36)), s.Padding(6, 10), s.Radius(9), s.Gap(10), s.Align(s.Center), s.Justify(s.Start),
			kit.Hovered(s.Background(p.Hover)), kit.Holds(on, s.Background(p.Text.Alpha(.06))))
	kit.ApplyHoverColorTransition(row)
	press(row, func() { st.when = when })
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(name).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text))
			if more != "" {
				ui.Text(more).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.35), s.TextColor(p.Tertiary))
			}
		})
		ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			live.Show(on, func() { kit.CheckIcon.StandardView(p.Accent) })
		})
	})
}
