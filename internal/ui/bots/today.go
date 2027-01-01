package bots

import (
	"fmt"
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

// askedFor is how long the button to check in rests after a press.
const askedFor = 20 * time.Second

// loadToday keeps the page up to date with the Bot.
func (v *profile) loadToday() {
	e, t := v.bot(), &v.st.today
	want := fmt.Sprint(ui.Current().Now().Format("2006-01-02"), e.State, e.LatestAtMs, e.CheckedInAtMs, e.AttentionCount, e.UnreadCount)
	for _, r := range e.Routines {
		if r.LastRun != nil {
			want += r.LastRun.ID + r.LastRun.Status
		}
	}
	if t.loading || t.have == want || e.Offline {
		return
	}
	t.loading = true
	v.ctl.host.Bots().TodayAsync(e.ServerID, e.ID, func(d agentproto.BotTodayResult, err error) {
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
func (v *profile) renderTodayPage() {
	c, ctl, p, tx, t := ui.Current(), v.ctl, v.p, v.tx, &v.st.today
	rests := func() time.Duration { return askedFor - c.Now().Sub(t.asked) }
	live.Sync(func() {
		v.loadToday()
		if left := rests(); left > 0 {
			live.Again(left)
		}
	})
	live.From(func() string {
		d := t.data
		note := todayGist(tx, d)
		if t.failed {
			note = tx.BotsTodayFailed()
		} else if d.Running > 0 && len(d.Waiting)+len(d.Done) > 0 {
			note += " · " + tx.BotsTodayRunning(d.Running)
		}
		return note
	}, func(note string) { pageHead(p, "bot-today-title", tx.BotsToday(), note) })
	press(kit.ChatButton("bot-today-check-in", tx.BotsCheckInNow(), false).Style(s.Width(s.Fill)).Disabled(live.Of(func() bool { return v.away() || rests() > 0 })), func() {
		t.asked = c.Now()
		ctl.checkInNow(tx, v.bot())
	})
	live.From(func() agentproto.BotTodayResult { return t.data }, func(d agentproto.BotTodayResult) {
		section := func(key, title string, rows []agentproto.BotTodayRow) {
			if len(rows) == 0 {
				return
			}
			pagePart{key: "bot-today-" + key, title: title, rows: true}.render(p, func() {
				for i, row := range rows {
					v.renderTodayEntry(key+strconv.Itoa(i), row)
				}
			})
		}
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
		if len(d.Quiet) > 0 {
			v.renderTodayQuiet(d.Quiet)
		}
	})
}

// renderTodayQuiet folds what had nothing to report below a line that says how
// much it is.
func (v *profile) renderTodayQuiet(rows []agentproto.BotTodayRow) {
	p, t := v.p, &v.st.today
	label := v.tx.BotsTodayQuiet(len(rows))
	ui.Column().Key("bot-today-quiet").Style(s.Width(s.Fill), s.Gap(1), s.Margin(-rowPad, 0)).Children(func() {
		fold := ui.ButtonBase().Key("bot-today-fold").Label(label).Expanded(live.Of(func() bool { return t.quiet })).
			Style(s.AlignSelf(s.Start), s.MinHeight(kit.WorkspaceControlSize(28)), s.Padding(0, pageInset), s.Gap(6), s.Radius(9), s.Align(s.Center))
		fills(fold, p.Hover, p.Hover)
		fold.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.SingleLine(true))
			live.From(func() bool { return t.quiet }, func(open bool) {
				icon := kit.ChevronRightIcon
				if open {
					icon = kit.WSChevronDownIcon
				}
				icon.DrawView(10, p.Tertiary, 0, true)
			})
		})
		fold.OnClick(func() { t.quiet = !t.quiet })
		live.Show(func() bool { return t.quiet }, func() {
			for i, row := range rows {
				v.renderTodayEntry("quiet"+strconv.Itoa(i), row)
			}
		})
	})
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

func (v *profile) renderTodayEntry(key string, row agentproto.BotTodayRow) {
	p := v.p
	title := todayTitle(v.tx, row)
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
	el := quietRow(p, "bot-today-row-"+key, icon, tone, func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			lineOf(rowLine, func() {
				ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				if row.AtMs > 0 {
					ui.Text(time.UnixMilli(row.AtMs).Local().Format("15:04")).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Tertiary), s.SingleLine(true), s.NoShrink(true))
				}
			})
			if row.Text != "" && row.Status != agentproto.BotReportQuiet {
				ui.Text(row.Text).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted), s.MaxLines(3), s.Ellipsis("…"))
			}
		})
	}).Label(title).Description(row.Text).Disabled(live.Of(v.away))
	press(el, func() { v.openTodayRow(row) })
}

// openTodayRow shows what a row is about: a routine's page, the user's session,
// or the chat where it was said.
func (v *profile) openTodayRow(row agentproto.BotTodayRow) {
	// Of a routine that is gone, the chat still has what it said.
	if row.RoutineID != "" && findRoutine(v.bot(), row.RoutineID) >= 0 {
		v.st.showRoutine(row.RoutineID)
		return
	}
	if row.SessionID != "" {
		v.ctl.openChatAnywhere(row.SessionID)
	} else if v.phone {
		v.ctl.SetProfileOpen(false) // it covers the chat
	}
}
