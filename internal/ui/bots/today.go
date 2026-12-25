package bots

import (
	"fmt"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The Today page: what waits for the user, and what came of everything the Bot
// did on its own, by time of day. The profile shows its gist and opens it.

// todayState is what a Bot's page knows of its day.
type todayState struct {
	quiet   bool // what had nothing to report is unfolded
	data    agentproto.BotTodayResult
	loaded  bool
	failed  bool
	have    string // what the data was loaded for
	loading bool
	asked   time.Time // when the user last had the Bot check in
}

// loadToday keeps the page up to date with the Bot.
func (ctl *Controller) loadToday(c *ui.Context, e agentchat.BotEntry, st *pageState) {
	want := fmt.Sprint(c.Now().Format("2006-01-02"), e.State, e.LatestAtMs, e.CheckedInAtMs, e.AttentionCount, e.UnreadCount)
	for _, r := range e.Routines {
		if r.LastRun != nil {
			want += r.LastRun.ID + r.LastRun.Status
		}
	}
	t := &st.today
	if t.loading || t.have == want || e.Offline {
		return
	}
	t.loading = true
	ctl.host.Bots().TodayAsync(e.ServerID, e.ID, func(d agentproto.BotTodayResult, err error) {
		t.loading, t.have, t.failed = false, want, err != nil
		if err == nil {
			t.data, t.loaded = d, true
		}
	})
}

// checkInNow has the Bot look after the user now.
func (ctl *Controller) checkInNow(tx locales.Messages, e agentchat.BotEntry) {
	ctl.host.Bots().CheckInNowAsync(e.ServerID, e.ID, func(err error) {
		if err != nil {
			ctl.host.QueueToast("error", tx.BotsCheckInNowFailed(e.Name), ctl.host.FormatError(err))
		}
	})
}

// todayGist is the day in a few words.
func todayGist(tx locales.Messages, d agentproto.BotTodayResult) string {
	switch {
	case len(d.Waiting) > 0:
		return tx.BotsTodayWaiting(len(d.Waiting))
	case len(d.Done) > 0:
		return tx.BotsTodayDone(len(d.Done))
	case d.Running > 0:
		return tx.BotsTodayRunning(d.Running)
	case len(d.Quiet) > 0:
		return tx.BotsTodayAllQuiet()
	}
	return tx.BotsTodayNothing()
}

// renderTodayPage is the whole page.
func (ctl *Controller) renderTodayPage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	ctl.loadToday(c, e, st)
	t := &st.today
	d := t.data
	section := func(key, title string, rows []agentproto.BotTodayRow) {
		if len(rows) == 0 {
			return
		}
		ui.Column(c.Key("bot-today-" + key)).FillWidth().Gap(3).Children(func() {
			sectionTitle(c, p, title, "")
			for i, row := range rows {
				ctl.renderTodayEntry(c, p, tx, e, st, key+strconv.Itoa(i), row)
			}
		})
	}
	ui.Column(c).FillWidth().Gap(4).Padding(0, 2).Children(func() {
		ui.Text(c.Key("bot-today-title"), tx.BotsToday()).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).LineHeight(1.3).TextColor(p.Text)
		note := todayGist(tx, d)
		if t.failed {
			note = tx.BotsTodayFailed()
		} else if d.Running > 0 && len(d.Waiting)+len(d.Done) > 0 {
			note += " · " + tx.BotsTodayRunning(d.Running)
		}
		ui.Text(c, note).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted)
	})
	justAsked := c.Now().Sub(t.asked) < 20*time.Second
	kit.ChatButton(c, "bot-today-check-in", tx.BotsCheckInNow(), false).FillWidth().Disabled(e.Offline || justAsked).OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		t.asked = c.Now()
		ctl.checkInNow(tx, e)
	})
	section("waiting", tx.BotsTodayWaitingTitle(), d.Waiting)
	parts := []struct {
		key, title string
		before     int // hour
	}{{"evening", tx.BotsTodayEvening(), 24}, {"afternoon", tx.BotsTodayAfternoon(), 18}, {"morning", tx.BotsTodayMorning(), 12}}
	for i, part := range parts {
		from := 0
		if i+1 < len(parts) {
			from = parts[i+1].before
		}
		var rows []agentproto.BotTodayRow
		for _, row := range d.Done {
			if h := time.UnixMilli(row.AtMs).Local().Hour(); h >= from && h < part.before {
				rows = append(rows, row)
			}
		}
		section(part.key, part.title, rows)
	}
	if n := len(d.Quiet); n > 0 {
		fold := ui.ButtonBase(c.Key("bot-today-fold")).Row().AlignSelf(ui.Start).MinHeight(ctl.host.TouchControlSize(c, 28)).Padding(0, 6, 0, 2).Gap(6).Radius(8).AlignItems(ui.Center).
			Label(tx.BotsTodayQuiet(n)).Expanded(t.quiet)
		icon := kit.ChevronRightIcon
		if t.quiet {
			icon = kit.WSChevronDownIcon
		}
		if fold.Pressed() || kit.TouchHover(c, fold) {
			fold.Background(p.Hover)
		}
		fold.Children(func() {
			ui.Text(c, tx.BotsTodayQuiet(n)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
			icon.DrawView(c, 10, p.Tertiary, 0, true)
		})
		fold.OnClick(func() { t.quiet = !t.quiet })
		if t.quiet {
			section("quiet", "", d.Quiet)
		}
	}
}

// todayTitle says what a row is about when nothing names it.
func todayTitle(tx locales.Messages, row agentproto.BotTodayRow) string {
	switch {
	case row.Title != "":
		return row.Title
	case row.Kind == agentproto.BotTodayCheckIn:
		return tx.BotsTodayCheckIn()
	case row.Kind == agentproto.BotTodayCard:
		return tx.BotsTodayCard()
	}
	return tx.BotsTodayWork()
}

func (ctl *Controller) renderTodayEntry(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, key string, row agentproto.BotTodayRow) {
	title := todayTitle(tx, row)
	icon, tone := kit.MessageIcon, p.Tertiary
	switch row.Kind {
	case agentproto.BotTodayRoutine:
		icon = kit.ClockIcon
	case agentproto.BotTodayCheckIn:
		icon = kit.EyeIcon
	case agentproto.BotTodaySession:
		icon = kit.TerminalIcon
	}
	switch row.Status {
	case agentproto.BotTodayFailed:
		icon, tone = kit.StatusErrorIcon, p.Danger
	case agentproto.BotReportNeedsYou:
		tone = p.Accent
	}
	el := ui.ButtonBase(c.Key("bot-today-row-"+key)).Row().FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 34)).Radius(10).Padding(7, 6, 7, 4).Gap(10).
		AlignItems(ui.Start).Label(title).Description(row.Text).Disabled(e.Offline)
	if el.Pressed() {
		el.Background(p.Pressed)
	} else if kit.TouchHover(c, el) {
		el.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, el)
	el.Children(func() {
		ui.Box(c).Size(15, 18).Center().Shrink(0).Children(func() { icon.DrawView(c, 14, tone, 0, true) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if row.AtMs > 0 {
					ui.Text(c, time.UnixMilli(row.AtMs).Local().Format("15:04")).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Tertiary).SingleLine().Shrink(0)
				}
			})
			if row.Text != "" && row.Status != agentproto.BotReportQuiet {
				ui.Text(c, row.Text).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted).MaxLines(3).Ellipsis("…")
			}
		})
	})
	kit.BindTouchClick(c, el, func() {
		ctl.host.TouchHapticSelection(c)
		ctl.openTodayRow(c, e, st, row)
	})
}

// openTodayRow shows what a row is about: a routine's page, the user's session,
// or the chat where it was said.
func (ctl *Controller) openTodayRow(c *ui.Context, e agentchat.BotEntry, st *pageState, row agentproto.BotTodayRow) {
	if row.RoutineID != "" {
		st.showRoutine(row.RoutineID)
		if st.openRoutine(e) >= 0 {
			return
		}
		st.showRoutine("") // it is gone; the chat still has what it said
	}
	if kit.IsPhoneWorkspace(c) {
		ctl.SetProfileOpen(false) // it covers the chat
	}
	if row.SessionID != "" {
		ctl.host.OpenSessionAnywhere(row.SessionID)
	}
}
