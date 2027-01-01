package bots

import (
	"slices"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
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

func (ctl *Controller) renderCheckIn(p kit.Palette, tx locales.Messages) {
	st := &ctl.checkIn
	busy := live.Of(func() bool { return st.busy })
	ctl.dialog(dialogSpec{key: "bots-checkin", open: func() *bool { return &st.open }, width: 380, close: ctl.closeCheckIn, body: func(func() float32) {
		live.From(func() string { return st.bot.Name }, func(name string) { dialogTitle(p, tx.BotsCheckIns(), tx.BotsCheckInsDesc(name)) })
		ui.Row().Key("bots-checkin-on").Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(32)), s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Text(tx.BotsCheckInsOn()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0))
			kit.SettingsSwitch(live.Field(func() *bool { return &st.on })).Key("bots-checkin-switch").Label(tx.BotsCheckInsOn()).Disabled(busy)
		})
		live.Show(func() bool { return st.on }, func() {
			formField(p, tx.BotsCheckInsTimes(), func() {
				ui.Row().Key("bots-checkin-times").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
					live.From(func() int { return len(st.times) }, func(n int) {
						for i := range n {
							ctl.checkInTime(p, tx, i, n > 1)
						}
						if n < agentproto.MaxBotCheckInTimes {
							kit.SettingsButton("bots-checkin-add", p, tx.BotsCheckInsAdd()).Disabled(busy).OnClick(st.addTime)
						}
					})
				})
			})
		})
		dialogError(p, "bots-checkin-err", func() string { return st.err })
		dialogButtons(func() (no, yes ui.Element) {
			no = kit.SettingsButton("bots-checkin-cancel", p, tx.BotsCancel()).Disabled(busy).OnClick(ctl.closeCheckIn)
			yes = kit.SettingsPrimaryButton("bots-checkin-ok", p, tx.BotsSave()).Disabled(busy).OnClick(ctl.saveCheckIn)
			return no, yes
		})
	}})
}

// checkInTime is one time of the day in the dialog, which more than one lets
// the user take out.
func (ctl *Controller) checkInTime(p kit.Palette, tx locales.Messages, i int, more bool) {
	st := &ctl.checkIn
	busy := live.Of(func() bool { return st.busy })
	gone := clockOf("00:00") // for a field on its way out
	at := live.Field(func() *time.Time {
		if i < len(st.times) {
			return &st.times[i]
		}
		return &gone
	})
	key := "bots-checkin-" + strconv.Itoa(i)
	ui.Row().Key(key).Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		timeLook(p, ui.TimeInput(at).Key(key+"-at")).Label(tx.BotsCheckInsTime(i + 1)).Disabled(busy)
		if more {
			live.From(func() string { return at.Get().Format("15:04") }, func(clock string) {
				quietButton(p, key+"-remove", tx.BotsCheckInsRemove(clock), kit.CloseIcon).Disabled(busy).OnClick(func() { st.times = slices.Delete(slices.Clone(st.times), i, i+1) })
			})
		}
	})
}
