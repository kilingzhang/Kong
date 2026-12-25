package bots

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// checkInState changes when a Bot checks in on the user.
type checkInState struct {
	open  bool
	busy  bool
	err   string
	bot   agentchat.BotEntry
	on    bool
	times []time.Time // only the time of day counts
}

// OpenCheckIn shows when a Bot checks in.
func (ctl *Controller) OpenCheckIn(e agentchat.BotEntry) {
	st := checkInState{open: true, bot: e, on: !e.CheckIn.Off}
	c := e.CheckIn
	c.Off = false
	for _, at := range c.At() {
		st.times = append(st.times, clockOf(at))
	}
	ctl.checkIn = st
}

func clockOf(at string) time.Time {
	h, m, _ := agentproto.ParseTimeOfDay(at)
	return time.Date(2000, 1, 1, h, m, 0, 0, time.UTC)
}

func (ctl *Controller) closeCheckIn() {
	if !ctl.checkIn.busy {
		ctl.checkIn = checkInState{}
	}
}

// setting is what the dialog makes of the Bot's check-ins. The usual times are
// saved as none, so they follow Kong's own.
func (st *checkInState) setting() agentproto.BotCheckIn {
	c := agentproto.BotCheckIn{Off: !st.on || len(st.times) == 0}
	for _, at := range st.times {
		c.Times = append(c.Times, at.Format("15:04"))
	}
	slices.Sort(c.Times)
	if c.Times = slices.Compact(c.Times); slices.Equal(c.Times, agentproto.DefaultBotCheckInTimes) {
		c.Times = nil
	}
	return c
}

// addTime puts a new time two hours after the last one.
func (st *checkInState) addTime() {
	next := clockOf("09:00")
	if n := len(st.times); n > 0 {
		next = clockOf(st.times[n-1].Add(2 * time.Hour).Format("15:04"))
	}
	st.times = append(st.times, next)
}

func (ctl *Controller) saveCheckIn() {
	st := &ctl.checkIn
	if st.busy {
		return
	}
	st.busy, st.err = true, ""
	next := st.setting()
	ctl.host.Bots().UpsertAsync(st.bot.ServerID, agentproto.BotUpsertInput{ID: st.bot.ID, CheckIn: &next}, func(_ agentproto.BotView, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		ctl.checkIn = checkInState{}
	})
}

func (ctl *Controller) renderCheckIn(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.checkIn
	ctl.dialog(c, dialogSpec{key: "bots-checkin", open: &st.open, width: 380, close: ctl.closeCheckIn, body: func(float32) {
		dialogTitle(c, p, tx.BotsCheckIns(), tx.BotsCheckInsDesc(st.bot.Name))
		ui.Row(c.Key("bots-checkin-on")).FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 32)).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.BotsCheckInsOn()).FontSize(kit.FontBody).TextColor(p.Text).Grow(1).MinWidth(0)
			kit.SettingsSwitchKeyed(c.Key("bots-checkin-switch"), &st.on).Label(tx.BotsCheckInsOn()).Disabled(st.busy)
		})
		if st.on {
			formField(c, p, tx.BotsCheckInsTimes(), func() {
				ui.Row(c.Key("bots-checkin-times")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
					for i := range st.times {
						key := "bots-checkin-" + strconv.Itoa(i)
						ui.Row(c.Key(key)).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
							timeLook(c, p, ui.TimeInput(c.Key(key+"-at"), &st.times[i])).Label(tx.BotsCheckInsTime(i + 1)).Disabled(st.busy)
							if len(st.times) > 1 {
								ctl.quietButton(c, p, key+"-remove", tx.BotsCheckInsRemove(st.times[i].Format("15:04")), kit.CloseIcon).Disabled(st.busy).OnClick(func() { st.times = slices.Delete(slices.Clone(st.times), i, i+1) })
							}
						})
					}
					if len(st.times) < agentproto.MaxBotCheckInTimes {
						kit.SettingsButton(c, "bots-checkin-add", p, tx.BotsCheckInsAdd()).Disabled(st.busy).OnClick(st.addTime)
					}
				})
			})
		}
		dialogError(c, p, "bots-checkin-err", st.err)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-checkin-cancel", p, tx.BotsCancel()).Disabled(st.busy).OnClick(ctl.closeCheckIn),
				kit.SettingsPrimaryButton(c, "bots-checkin-ok", p, tx.BotsSave()).Disabled(st.busy).OnClick(ctl.saveCheckIn))
		})
	}})
}
