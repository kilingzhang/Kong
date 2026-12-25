package bots

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

func (ctl *Controller) renderVoice(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.voice
	ctl.dialog(c, dialogSpec{key: "bots-voice", open: &st.open, width: 380, close: ctl.closeVoice, body: func(float32) {
		dialogTitle(c, p, tx.BotsVoice(), tx.BotsVoiceDesc(st.bot.Name))
		ui.Column(c.Key("bots-voice-when")).FillWidth().Gap(2).Role(ui.RoleRadioGroup).Label(tx.BotsVoice()).Children(func() {
			for _, when := range agentproto.BotVoiceSettings {
				ctl.voiceChoice(c, p, when)
			}
		})
		ui.Text(c, tx.BotsVoiceNote()).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Tertiary)
		dialogError(c, p, "bots-voice-err", st.err)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-voice-cancel", p, tx.BotsCancel()).Disabled(st.busy).OnClick(ctl.closeVoice),
				kit.SettingsPrimaryButton(c, "bots-voice-ok", p, tx.BotsSave()).Disabled(st.busy).OnClick(ctl.saveVoice))
		})
	}})
}

func (ctl *Controller) voiceChoice(c *ui.Context, p kit.Palette, when string) {
	st := &ctl.voice
	name, more := voiceSetting(ctl.host.Tx(c), when)
	on := st.when == when
	row := ui.ButtonBase(c.Key("bots-voice-"+when)).FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 36)).
		Padding(6, 10).Radius(9).Gap(10).AlignItems(ui.Center).Justify(ui.Start).
		Role(ui.RoleRadio).Checked(on).Label(name).Disabled(st.busy)
	if on {
		row.Background(p.Text.Alpha(.06))
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	kit.BindTouchClick(c, row, func() {
		ctl.host.TouchHapticSelection(c)
		st.when = when
	})
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(kit.FontBody).TextColor(p.Text)
			if more != "" {
				ui.Text(c, more).FontSize(kit.FontLabel).LineHeight(1.35).TextColor(p.Tertiary)
			}
		})
		ui.Box(c).Size(16, 16).Shrink(0).Center().Children(func() {
			if on {
				kit.CheckIcon.StandardView(c, p.Accent)
			}
		})
	})
}
