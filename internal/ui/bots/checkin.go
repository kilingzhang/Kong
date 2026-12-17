package bots

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The paces the lists offer, in minutes. A pace set another way, such as by
// asking the Bot, is listed beside them.
var (
	checkInPaces = []int{15, 30, 60, 120, 240}
	checkInIdles = []int{60, 120, 240, 480}
)

const (
	checkInNever  = "off"
	checkInAlways = "" // no sleeping: it wakes at every look
)

// checkInState changes how often a Bot wakes on its own.
type checkInState struct {
	open bool
	busy bool
	err  string
	bot  agentchat.BotEntry
	// What the two lists hold: minutes, or one of the words above. Only the
	// main Bot hears what happens in sessions, so only it has the second.
	every, idle string
}

// OpenCheckIn shows how often a Bot wakes on its own.
func (ctl *Controller) OpenCheckIn(e agentchat.BotEntry) {
	c := e.CheckIn
	pace := c.Every()
	if !e.Primary {
		pace = c.Idle() // nothing happening wakes it early
	}
	st := checkInState{open: true, bot: e, every: strconv.Itoa(int(pace / time.Minute)), idle: checkInAlways}
	if c.Off {
		st.every = checkInNever
	}
	if e.Primary && c.Idle() > c.Every() {
		st.idle = strconv.Itoa(int(c.Idle() / time.Minute))
	}
	ctl.checkIn = st
}

func (ctl *Controller) closeCheckIn() {
	if !ctl.checkIn.busy {
		ctl.checkIn = checkInState{}
	}
}

// setting is what the lists make of the Bot's pace.
func (st *checkInState) setting() agentproto.BotCheckIn {
	next := st.bot.CheckIn
	next.Off = st.every == checkInNever
	if n, err := strconv.Atoi(st.every); err == nil {
		next.EveryMinutes = n
	}
	next.IdleMinutes = agentproto.MinBotCheckInMinutes // never longer than the pace itself
	if n, err := strconv.Atoi(st.idle); err == nil {
		next.IdleMinutes = n
	}
	if !st.bot.Primary && !next.Off {
		next.IdleMinutes = next.EveryMinutes
	}
	return next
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

// paceOptions lists the paces over least, and the chosen one when it is another.
func paceOptions(tx locales.Messages, paces []int, chosen string, least int) []kit.SelectOption {
	if n, err := strconv.Atoi(chosen); err == nil && n > least && !slices.Contains(paces, n) {
		paces = append(slices.Clone(paces), n)
		slices.Sort(paces)
	}
	var out []kit.SelectOption
	for _, n := range paces {
		if n <= least {
			continue
		}
		label := tx.BotsEveryMinutes(n)
		if n%60 == 0 {
			label = tx.BotsEveryHours(n / 60)
		}
		out = append(out, kit.SelectOption{Value: strconv.Itoa(n), Label: label})
	}
	return out
}

func (ctl *Controller) renderCheckIn(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.checkIn
	ctl.dialog(c, dialogSpec{key: "bots-checkin", open: &st.open, width: 380, close: ctl.closeCheckIn, body: func(float32) {
		dialogTitle(c, p, tx.BotsCheckIns(), tx.BotsCheckInsDesc(st.bot.Name))
		formField(c, p, tx.BotsCheckInsEvery(), func() {
			options := append(paceOptions(tx, checkInPaces, st.every, 0), kit.SelectOption{Value: checkInNever, Label: tx.BotsCheckInsNever()})
			kit.SettingsSelect(c.Key("bots-checkin-every"), &st.every, options).Label(tx.BotsCheckInsEvery())
		})
		if every, err := strconv.Atoi(st.every); err == nil && st.bot.Primary {
			// A sleep no longer than the pace is no sleep at all.
			if idle, err := strconv.Atoi(st.idle); err == nil && idle <= every {
				st.idle = checkInAlways
			}
			formField(c, p, tx.BotsCheckInsIdle(), func() {
				options := append([]kit.SelectOption{{Value: checkInAlways, Label: tx.BotsCheckInsIdleAlways()}}, paceOptions(tx, checkInIdles, st.idle, every)...)
				kit.SettingsSelect(c.Key("bots-checkin-idle"), &st.idle, options).Label(tx.BotsCheckInsIdle())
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
