package bots

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (v *profile) loadLife() {
	e, l := v.bot(), &v.st.life
	want := e.Mood + e.Awake + time.UnixMilli(e.LatestAtMs).String()
	if e.HasLife() {
		want += "life"
	}
	if v.st.sub == subLife {
		want += ui.Current().Now().Truncate(5 * time.Minute).String()
		live.Again(5 * time.Minute)
	}
	if l.loading || l.have == want || e.Offline {
		return
	}
	l.loading = true
	v.ctl.host.Bots().LifeAsync(e.ServerID, e.ID, func(d agentproto.BotLife, err error) {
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

func (v *profile) renderLifePage() {
	p, tx, l := v.p, v.tx, &v.st.life
	live.Sync(v.loadLife)
	live.From(func() string {
		if l.failed {
			return tx.BotsLifeFailed()
		}
		return ""
	}, func(note string) { pageHead(p, "bot-life-title", tx.BotsLife(), note) })
	// What a Bot with a life has more than the others stands above the switch.
	alive := live.Of(func() bool { return v.bot().HasLife() })
	live.From(func() agentproto.BotLife { return l.data }, func(life agentproto.BotLife) {
		live.Show(alive, func() {
			if life.Feeling != nil {
				v.renderFeeling(*life.Feeling, life.Awake)
			}
			if life.Trip != nil {
				v.renderTrip(*life.Trip)
			}
		})
		v.renderLifeSwitch()
		v.renderAlbum(life.Album)
		v.renderPastTrips(life.Trips)
		if len(life.Diary) > 0 {
			pagePart{key: "bot-life-diary", title: tx.BotsDiary(), rows: true}.render(p, func() {
				for _, d := range life.Diary {
					row := memoryRow(p, "bot-diary-"+d.Day, kit.JournalIcon, dayName(tx, d.Day), d.Line, nil).Disabled(live.Of(v.away))
					press(row, func() { v.openFile(d.File) })
				}
			})
		}
		if len(life.Traits) > 0 {
			pagePart{key: "bot-life-traits", title: tx.BotsGrown(), rows: true}.render(p, func() {
				for _, t := range life.Traits {
					row := memoryRow(p, "bot-trait-"+t.Day+t.Text, kit.SproutIcon, "", t.Text, live.Of(func() string { return dayName(tx, t.Day) })).Disabled(live.Of(v.away))
					press(row, func() { v.openFile(agentproto.BotFileSoul) })
				}
			})
		}
	})
}

// dayName names a day of the form YYYY-MM-DD.
func dayName(tx locales.Messages, day string) string {
	now := ui.Current().Now()
	at, err := time.ParseInLocation("2006-01-02", day, now.Location())
	if err != nil {
		return day
	}
	return kit.ChatDay(tx, at, now)
}

// renderFeeling says how the Bot is, and lets the user send it to bed.
func (v *profile) renderFeeling(f agentproto.BotFeeling, awake string) {
	p, tx := v.p, v.tx
	quietCard("bot-life-feeling").Style(s.Padding(cardPad), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Baseline)).Children(func() {
			ui.Text(moodName(tx, f.Mood)).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
			ui.Spacer()
			ui.Text(awakeName(tx, awake)).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
		})
		if f.Why != "" {
			ui.Text(f.Why).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
			if awake == agentproto.BotAsleep {
				v.restButton("wake", tx.BotsLifeWake(), agentproto.BotRestWake)
				return
			}
			v.restButton("sleep", tx.BotsLifeSleep(), agentproto.BotRestSleep)
			if awake != agentproto.BotAwake {
				v.restButton("rest", tx.BotsLifeRest(), agentproto.BotRestFull)
			}
		})
	})
}

// restButton has the Bot sleep, wake up, rest, or come home.
func (v *profile) restButton(key, label, do string) {
	l := &v.st.life
	press(kit.ChatButton("bot-life-"+key, label, false).Disabled(live.Of(func() bool { return v.away() || l.resting })), func() {
		l.resting = true
		e := v.bot()
		v.ctl.host.Bots().RestAsync(e.ServerID, e.ID, do, func(err error) {
			l.resting, l.have = false, ""
			if err != nil {
				v.ctl.toastError(e.Name, err)
			}
		})
	})
}

func (v *profile) renderLifeSwitch() {
	p, tx := v.p, v.tx
	ui.Column().Key("bot-life-switch").Style(s.Width(s.Fill), s.Padding(0, pageInset), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(24), s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Text(tx.BotsLifeSwitch()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			on := live.Copy(func() bool { return v.bot().HasLife() })
			kit.SettingsSwitch(on).Key("bot-life-on").Label(tx.BotsLifeSwitch()).Description(tx.BotsLifeNote()).Disabled(live.Of(v.away)).OnChange(func() {
				e := v.bot()
				v.ctl.host.Bots().SetCompanionAsync(e, on.Peek(), func(err error) { v.ctl.toastError(e.Name, err) })
			})
		})
		ui.Text(tx.BotsLifeNote()).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Tertiary))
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
