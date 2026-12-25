package bots

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The page of a Bot's inner life: how it feels, whether it sleeps, its trips,
// its album, its diary, and how its character grew.

type lifeState struct {
	data    agentproto.BotLife
	loaded  bool
	failed  bool
	have    string // what the data was loaded for
	loading bool
	resting bool // it is being sent to bed, woken, or let rest
}

// loadLife keeps the page up to date. How a Bot feels fades by the minute, so
// an open page looks again now and then.
func (ctl *Controller) loadLife(c *ui.Context, e agentchat.BotEntry, st *pageState) {
	want := e.Mood + e.Awake + time.UnixMilli(e.LatestAtMs).String()
	if e.HasLife() {
		want += "life"
	}
	if st.sub == subLife {
		want += c.Now().Truncate(5 * time.Minute).String()
		c.After(5 * time.Minute)
	}
	l := &st.life
	if l.loading || l.have == want || e.Offline {
		return
	}
	l.loading = true
	ctl.host.Bots().LifeAsync(e.ServerID, e.ID, func(d agentproto.BotLife, err error) {
		l.loading, l.have, l.failed = false, want, err != nil
		if err == nil {
			l.data, l.loaded = d, true
		}
	})
}

// lifeGist is how a Bot is in a few words, and where when it is away.
func lifeGist(tx locales.Messages, e agentchat.BotEntry, trip *agentproto.BotTrip) string {
	if !e.HasLife() {
		return tx.BotsLifeOff()
	}
	out := moodName(tx, e.Mood)
	if e.Awake != "" && e.Awake != agentproto.BotAwake {
		out += " · " + awakeName(tx, e.Awake)
	}
	if trip != nil {
		out += " · " + trip.Destination
	}
	return out
}

func (ctl *Controller) renderLifePage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	ctl.loadLife(c, e, st)
	l := &st.life
	ui.Column(c).FillWidth().Gap(4).Padding(0, 2).Children(func() {
		ui.Text(c.Key("bot-life-title"), tx.BotsLife()).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).LineHeight(1.3).TextColor(p.Text)
		if l.failed {
			ui.Text(c, tx.BotsLifeFailed()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
		}
	})
	if f := l.data.Feeling; f != nil && e.HasLife() {
		ctl.renderFeeling(c, p, tx, e, l, *f)
	}
	phone := kit.IsPhoneWorkspace(c)
	if e.HasLife() && l.data.Trip != nil {
		ctl.renderTrip(c, p, tx, e, l, *l.data.Trip)
	}
	ctl.renderLifeSwitch(c, p, tx, e)
	ctl.renderAlbum(c, p, tx, e, l)
	ctl.renderPastTrips(c, p, tx, e, l.data.Trips)
	if len(l.data.Diary) > 0 {
		ui.Column(c.Key("bot-life-diary")).FillWidth().Gap(1).Children(func() {
			sectionTitle(c, p, tx.BotsDiary(), "")
			for _, d := range l.data.Diary {
				row := ctl.memoryRow(c, p, "bot-diary-"+d.Day, kit.JournalIcon, dayName(c, tx, d.Day), d.Line, "").Disabled(e.Offline)
				kit.BindTouchClick(c, row, func() {
					ctl.host.TouchHapticSelection(c)
					ctl.openBotFile(phone, e, d.File)
				})
			}
		})
	}
	if len(l.data.Traits) > 0 {
		ui.Column(c.Key("bot-life-traits")).FillWidth().Gap(1).Children(func() {
			sectionTitle(c, p, tx.BotsGrown(), "")
			for _, t := range l.data.Traits {
				row := ctl.memoryRow(c, p, "bot-trait-"+t.Day+t.Text, kit.SproutIcon, "", t.Text, dayName(c, tx, t.Day)).Disabled(e.Offline)
				kit.BindTouchClick(c, row, func() {
					ctl.host.TouchHapticSelection(c)
					ctl.openBotFile(phone, e, agentproto.BotFileSoul)
				})
			}
		})
	}
}

// dayName names a day of the form YYYY-MM-DD.
func dayName(c *ui.Context, tx locales.Messages, day string) string {
	at, err := time.ParseInLocation("2006-01-02", day, c.Now().Location())
	if err != nil {
		return day
	}
	return kit.ChatDay(tx, at, c.Now())
}

// renderFeeling says how the Bot is, and lets the user send it to bed.
func (ctl *Controller) renderFeeling(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, l *lifeState, f agentproto.BotFeeling) {
	card := ui.Column(c.Key("bot-life-feeling")).FillWidth().Radius(13).Background(p.Text.Alpha(.03)).Border(1, p.Text.Alpha(.07)).Padding(12, 14).Gap(10)
	card.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Baseline).Children(func() {
			ui.Text(c, moodName(tx, f.Mood)).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
			ui.Spacer(c)
			ui.Text(c, awakeName(tx, l.data.Awake)).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine().Shrink(0)
		})
		if f.Why != "" {
			ui.Text(c, f.Why).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
		}
		ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
			button := func(key, label, do string) { ctl.restButton(c, e, l, key, label, do) }
			if l.data.Awake == agentproto.BotAsleep {
				button("wake", tx.BotsLifeWake(), agentproto.BotRestWake)
				return
			}
			button("sleep", tx.BotsLifeSleep(), agentproto.BotRestSleep)
			if l.data.Awake != agentproto.BotAwake {
				button("rest", tx.BotsLifeRest(), agentproto.BotRestFull)
			}
		})
	})
}

// restButton has the Bot sleep, wake up, rest, or come home.
func (ctl *Controller) restButton(c *ui.Context, e agentchat.BotEntry, l *lifeState, key, label, do string) {
	kit.ChatButton(c, "bot-life-"+key, label, false).Disabled(e.Offline || l.resting).OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		l.resting = true
		ctl.host.Bots().RestAsync(e.ServerID, e.ID, do, func(err error) {
			l.resting, l.have = false, ""
			if err != nil {
				ctl.toastError(e.Name, err)
			}
		})
	})
}

func (ctl *Controller) renderLifeSwitch(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	ui.Column(c.Key("bot-life-switch")).FillWidth().Padding(0, 2).Gap(4).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).MinHeight(32).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.BotsLifeSwitch()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
			on := e.HasLife()
			kit.SettingsSwitchKeyed(c.Key("bot-life-on"), &on).Label(tx.BotsLifeSwitch()).Description(tx.BotsLifeNote()).Disabled(e.Offline).OnChange(func() {
				ctl.host.TouchHapticSelection(c)
				ctl.host.Bots().SetCompanionAsync(e, on, func(err error) { ctl.toastError(e.Name, err) })
			})
		})
		ui.Text(c, tx.BotsLifeNote()).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Tertiary)
	})
}

func awakeName(tx locales.Messages, level string) string {
	switch level {
	case agentproto.BotAsleep:
		return tx.BotsAsleep()
	case agentproto.BotSleepy:
		return tx.BotsSleepy()
	case agentproto.BotTired:
		return tx.BotsTired()
	}
	return tx.BotsAwake()
}

// moodName is the user's word for a mood.
func moodName(tx locales.Messages, mood string) string {
	if name := moodNames[strings.TrimSpace(mood)]; name != nil {
		return name(tx)
	}
	return tx.BotsMoodCheerful()
}

var moodNames = map[string]func(locales.Messages) string{
	"cheerful":    locales.Messages.BotsMoodCheerful,
	"happy":       locales.Messages.BotsMoodHappy,
	"excited":     locales.Messages.BotsMoodExcited,
	"playful":     locales.Messages.BotsMoodPlayful,
	"proud":       locales.Messages.BotsMoodProud,
	"curious":     locales.Messages.BotsMoodCurious,
	"relaxed":     locales.Messages.BotsMoodRelaxed,
	"calm":        locales.Messages.BotsMoodCalm,
	"fond":        locales.Messages.BotsMoodFond,
	"smitten":     locales.Messages.BotsMoodSmitten,
	"loving":      locales.Messages.BotsMoodLoving,
	"shy":         locales.Messages.BotsMoodShy,
	"embarrassed": locales.Messages.BotsMoodEmbarrassed,
	"bored":       locales.Messages.BotsMoodBored,
	"tired":       locales.Messages.BotsMoodTired,
	"nervous":     locales.Messages.BotsMoodNervous,
	"worried":     locales.Messages.BotsMoodWorried,
	"scared":      locales.Messages.BotsMoodScared,
	"sad":         locales.Messages.BotsMoodSad,
	"hurt":        locales.Messages.BotsMoodHurt,
	"wronged":     locales.Messages.BotsMoodWronged,
	"annoyed":     locales.Messages.BotsMoodAnnoyed,
	"angry":       locales.Messages.BotsMoodAngry,
}
