package bots

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// chooseState lets the user make another of their Bots the main one.
type chooseState struct {
	open   bool
	picked string // page key of the Bot chosen
	busy   bool
	err    string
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

// others are the Bots that can become the main one.
func (ctl *Controller) others() []agentchat.BotEntry {
	return slices.DeleteFunc(slices.Clone(ctl.host.Bots().All()), func(e agentchat.BotEntry) bool { return e.Primary })
}

// chosen is the Bot picked among them.
func (ctl *Controller) chosen() (agentchat.BotEntry, bool) {
	list := ctl.others()
	if i := slices.IndexFunc(list, func(e agentchat.BotEntry) bool { return pageKey(e) == ctl.choose.picked }); i >= 0 {
		return list[i], true
	}
	return agentchat.BotEntry{}, false
}

func (ctl *Controller) renderChoose(p kit.Palette, tx locales.Messages) {
	ctl.dialog(dialogSpec{key: "bots-choose", open: func() *bool { return &ctl.choose.open }, width: 380, close: ctl.closeChoose, body: func(maxH func() float32) {
		live.From(func() string {
			current, _ := ctl.host.Bots().Primary()
			return current.Name
		}, func(current string) {
			title, desc := tx.BotsPrimaryChooseTitle(), ""
			if current != "" {
				title, desc = tx.BotsPrimaryReplaceTitle(), tx.BotsPrimaryReplaceDesc(current)
			}
			dialogTitle(p, title, desc)
		})
		dialogError(p, "bots-choose-err", func() string { return ctl.choose.err })
		ui.ScrollView().Key("bots-choose-list").Style(s.MaxHeight(func() float32 { return min(maxH(), 340) }), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Role(ui.RoleRadioGroup).Label(tx.BotsPrimaryChooseTitle()).Children(func() {
				live.Each(ctl.others, pageKey, func(_ string, now func() agentchat.BotEntry) { ctl.renderChoice(p, tx, now) })
			})
		})
		dialogButtons(func() (no, yes ui.Element) {
			no = kit.SettingsButton("bots-choose-back", p, tx.BotsCancel()).Disabled(live.Of(func() bool { return ctl.choose.busy })).OnClick(ctl.closeChoose)
			yes = kit.SettingsPrimaryButton("bots-choose-ok", p, tx.BotsConfirm()).Disabled(live.Of(func() bool {
				_, ok := ctl.chosen()
				return !ok || ctl.choose.busy
			})).OnClick(func() {
				if e, ok := ctl.chosen(); ok {
					ctl.chooseMain(tx, e)
				}
			})
			return no, yes
		})
	}})
}

func (ctl *Controller) renderChoice(p kit.Palette, tx locales.Messages, now func() agentchat.BotEntry) {
	e := live.Read(now)
	on := live.Of(func() bool { return ctl.choose.picked == pageKey(e) })
	row := ui.ButtonBase().Key("bots-choose-"+pageKey(e)).Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(52)), s.Radius(11),
		s.Padding(6, 10), s.Gap(11), s.Align(s.Center)).Role(ui.RoleRadio).Checked(on).Label(e.Name).Disabled(live.Of(func() bool { return ctl.choose.busy || e.Offline }))
	fills(row, p.Hover, p.Pressed).Style(kit.Holds(on, s.Background(p.Accent.Alpha(.12))), s.When(on, s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.55))))
	row.Children(func() {
		ctl.ShowFace(now, func(f kit.BotFace) { kit.RenderBotPicture(f, 36) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(e.Name).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			if sub := nameDetail(tx, e); sub != "" {
				ui.Text(sub).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
			}
		})
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		ctl.choose.picked = pageKey(e)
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
