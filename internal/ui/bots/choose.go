package bots

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// chooseState lets the user make another of their Bots the main one.
type chooseState struct {
	open   bool
	picked string // page key of the Bot chosen
	busy   bool
	err    string
	scroll ui.ScrollState
}

// OpenChooseMain lists the user's other Bots to take the main Bot's place.
func (ctl *Controller) OpenChooseMain() { ctl.choose = chooseState{open: true} }

func (ctl *Controller) closeChoose() {
	if !ctl.choose.busy {
		ctl.choose = chooseState{}
	}
}

func (ctl *Controller) chooseMain(tx locales.Messages, e agentchat.BotEntry) {
	ctl.choose.busy, ctl.choose.err = true, ""
	ctl.host.Bots().SetPrimaryAsync(e.ServerID, e.ID, func(err error) {
		ctl.choose.busy = false
		if err != nil {
			ctl.choose.err = ctl.botError(tx, err)
			return
		}
		ctl.choose = chooseState{}
		ctl.host.OpenSession(e.ChatSessionID)
	})
}

func (ctl *Controller) renderChoose(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.choose
	title, desc := tx.BotsPrimaryChooseTitle(), ""
	if current, ok := ctl.host.Bots().Primary(); ok {
		title, desc = tx.BotsPrimaryReplaceTitle(), tx.BotsPrimaryReplaceDesc(current.Name)
	}
	ctl.dialog(c, dialogSpec{key: "bots-choose", open: &st.open, width: 380, close: ctl.closeChoose, body: func(maxH float32) {
		dialogTitle(c, p, title, desc)
		dialogError(c, p, "bots-choose-err", st.err)
		var picked *agentchat.BotEntry
		ui.Scroll(c.Key("bots-choose-list")).TrackScroll(&st.scroll).MaxHeight(min(maxH, 340)).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(2).Role(ui.RoleRadioGroup).Label(title).Children(func() {
				for _, e := range ctl.host.Bots().All() {
					if e.Primary {
						continue
					}
					if st.picked == pageKey(e) {
						picked = &e
					}
					ctl.renderChoice(c, p, tx, e)
				}
			})
		})
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-choose-back", p, tx.BotsCancel()).Disabled(st.busy).OnClick(ctl.closeChoose),
				kit.SettingsPrimaryButton(c, "bots-choose-ok", p, tx.BotsConfirm()).Disabled(picked == nil || st.busy).OnClick(func() {
					if picked != nil {
						ctl.chooseMain(tx, *picked)
					}
				}))
		})
	}})
}

func (ctl *Controller) renderChoice(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	st := &ctl.choose
	on := st.picked == pageKey(e)
	row := ui.ButtonBase(c.Key("bots-choose-"+pageKey(e))).FillWidth().MinHeight(ctl.host.TouchControlSize(c, 52)).Radius(11).
		Padding(6, 10).Gap(11).AlignItems(ui.Center).Role(ui.RoleRadio).Checked(on).Label(e.Name).Disabled(st.busy || e.Offline)
	switch {
	case on:
		row.Background(p.Accent.Alpha(.12)).Border(1, p.Accent.Alpha(.55))
	case row.Pressed():
		row.Background(p.Pressed)
	case kit.TouchHover(c, row):
		row.Background(p.Hover)
	}
	row.Children(func() {
		kit.RenderBotPicture(c, ctl.Face(c, e), 36)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, e.Name).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
			if sub := nameDetail(tx, e); sub != "" {
				ui.Text(c, sub).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})
	})
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		st.picked = pageKey(e)
	})
}

// nameDetail is the small line that tells two Bots apart: label and computer.
func nameDetail(tx locales.Messages, e agentchat.BotEntry) string {
	switch {
	case e.Offline:
		return tx.BotsOffline()
	case e.Label != "" && e.HostLabel != "":
		return e.Label + " · " + e.HostLabel
	case e.Label != "":
		return e.Label
	}
	return e.HostLabel
}
