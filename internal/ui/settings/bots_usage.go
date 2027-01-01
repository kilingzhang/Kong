package settings

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// botTimeZones are the zones the picker lists, west to east.
var botTimeZones = []string{
	"Pacific/Honolulu", "America/Anchorage", "America/Los_Angeles", "America/Vancouver", "America/Phoenix", "America/Denver",
	"America/Chicago", "America/Mexico_City", "America/New_York", "America/Toronto", "America/Bogota", "America/Lima",
	"America/Santiago", "America/Halifax", "America/Sao_Paulo", "America/Argentina/Buenos_Aires", "Atlantic/Azores", "UTC",
	"Europe/London", "Europe/Lisbon", "Africa/Lagos", "Europe/Paris", "Europe/Berlin", "Europe/Madrid", "Europe/Rome",
	"Europe/Amsterdam", "Europe/Stockholm", "Europe/Warsaw", "Africa/Johannesburg", "Africa/Cairo", "Europe/Athens",
	"Europe/Kyiv", "Asia/Jerusalem", "Europe/Istanbul", "Europe/Moscow", "Asia/Riyadh", "Africa/Nairobi", "Asia/Dubai",
	"Asia/Karachi", "Asia/Kolkata", "Asia/Dhaka", "Asia/Bangkok", "Asia/Jakarta", "Asia/Ho_Chi_Minh", "Asia/Shanghai",
	"Asia/Hong_Kong", "Asia/Taipei", "Asia/Singapore", "Asia/Manila", "Australia/Perth", "Asia/Tokyo", "Asia/Seoul",
	"Australia/Adelaide", "Australia/Brisbane", "Australia/Sydney", "Pacific/Auckland",
}

// botTimeZoneOptions lists Auto-detect, then the zones, with the one in use
// added when the list does not have it.
func botTimeZoneOptions(tx locales.Messages, setting, zone string, now time.Time) []kit.SelectOption {
	auto := tx.BotsTimeZoneAuto(zone)
	if zone == "" {
		auto = tx.BotsTimeZoneAutoUnknown()
	}
	opts := []kit.SelectOption{{Label: auto}}
	names := botTimeZones
	if setting != "" && !slices.Contains(names, setting) {
		names = append([]string{setting}, names...)
	}
	for _, name := range names {
		label := strings.ReplaceAll(name, "_", " ")
		if loc, err := time.LoadLocation(name); err == nil {
			label += now.In(loc).Format(" (UTC-07:00)")
		}
		opts = append(opts, kit.SelectOption{Value: name, Label: label})
	}
	return opts
}

// botsUsageState is the usage chart: what it shows and what was loaded.
type botsUsageState struct {
	BySource int // 0 shows bots, 1 shows sources
	Month    int // 0 shows 7 days, 1 shows 30
	data     agentchat.BotsUsage
	loaded   int // the days data holds
	loading  int
	at       time.Time
	failed   bool
}

// botsUsageFresh is how long loaded usage is shown before it is asked for again.
const botsUsageFresh = time.Minute

func (s *Controller) loadBotsUsage(days int) {
	st := &s.Bots.Usage
	if st.loading == days || st.loaded == days && time.Since(st.at) < botsUsageFresh {
		return
	}
	st.loading = days
	s.host.Bots().UsageAsync(days, func(u agentchat.BotsUsage, err error) {
		if st.loading != days {
			return
		}
		st.loading, st.loaded, st.at, st.failed = 0, days, time.Now(), err != nil
		st.data = u
		s.host.InvalidateSettingsWindow()
	})
}

// botsUsageSeries is one color of the chart: a bot, or a source.
type botsUsageSeries struct {
	name  string
	bot   bool
	face  kit.BotFace // of a bot that is still there, else without a look
	total int64
	days  []int64 // in the order of the days loaded
}

// botsUsageSeriesOf groups the rows by bot, the most used first, or by source.
func (s *Controller) botsUsageSeriesOf(tx locales.Messages, bySource bool) []botsUsageSeries {
	b, data := s.host.Bots(), s.Bots.Usage.data
	byKey := map[string]*botsUsageSeries{}
	for _, r := range data.Rows {
		key := r.Kind
		if !bySource {
			key = r.ServerID + "/" + r.BotID
		}
		sr := byKey[key]
		if sr == nil {
			sr = &botsUsageSeries{days: make([]int64, len(data.Days))}
			if bySource {
				sr.name = tx.BotsUsageSource(r.Kind)
			} else if e, ok := b.Find(r.ServerID, r.BotID); ok {
				sr.name, sr.bot = e.Name, true
				sr.face = kit.BotFace{BotAvatar: e.Avatar, Picture: b.Picture(e), Mood: kit.BotMoodOf(agentproto.BotView{}, e.Offline), Still: true}
			} else {
				sr.name = tx.BotsUsageDeleted()
			}
			byKey[key] = sr
		}
		sr.total += r.Tokens
		if day := slices.Index(data.Days, r.Day); day >= 0 {
			sr.days[day] += r.Tokens
		}
	}
	var out []botsUsageSeries
	if bySource {
		for _, source := range agentproto.BotUsageKinds {
			if sr := byKey[source]; sr != nil {
				out = append(out, *sr)
			}
		}
		return out
	}
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		out = append(out, *byKey[key])
	}
	slices.SortStableFunc(out, func(a, b botsUsageSeries) int {
		return cmp.Or(cmp.Compare(b.total, a.total), cmp.Compare(a.name, b.name))
	})
	return out
}

// botsUsageDay shows a day as "12-15", like the times in the rest of the app.
func botsUsageDay(day string) string {
	if t, err := time.Parse(time.DateOnly, day); err == nil {
		return t.Format("01-02")
	}
	return day
}

// botsUsageColor is the color of the chart's i-th series.
func botsUsageColor(i int, dark bool) style.Color {
	light := []string{"#3b6fe0", "#e08a2e", "#2a9d72", "#a255d6", "#d9527a", "#2f9fb3", "#8a7a2c", "#6b7485"}
	night := []string{"#6f9bff", "#f0a650", "#4cc394", "#c084f0", "#f07c9c", "#56c2d6", "#c4b254", "#98a2b5"}
	if dark {
		return style.Hex(night[i%len(night)])
	}
	return style.Hex(light[i%len(light)])
}

func (s *page) renderBotsUsage(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Usage
	days := func() int {
		if st.Month == 1 {
			return 30
		}
		return 7
	}
	live.Sync(func() {
		if s.host.Bots().AnyLoaded() {
			s.loadBotsUsage(days())
		}
	})
	kit.SettingsHeading(p, tx.BotsUsage(), false)
	kit.SettingsCard(card, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 0), style.Gap(14)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true)).Children(func() {
				choice := func(key string, at func() *int, labels ...string) {
					seg := kit.SegmentedControlBase(key, kit.MotionControlAnim(kit.MotionContextMode()), 10, false, live.Field(at), labels...).Label(tx.BotsUsage())
					if kit.IsPhoneWorkspace() {
						// A phone gives both halves the same width, so they need room.
						seg.Style(style.Grow(1))
					}
				}
				choice("bots-usage-by", func() *int { return &st.BySource }, tx.BotsUsageByBot(), tx.BotsUsageBySource())
				if !kit.IsPhoneWorkspace() {
					ui.Spacer()
				}
				choice("bots-usage-days", func() *int { return &st.Month }, tx.BotsUsageDays(7), tx.BotsUsageDays(30))
			})
			type shown struct {
				days   []string
				series []botsUsageSeries
			}
			live.From(func() shown { return shown{st.data.Days, s.botsUsageSeriesOf(tx, st.BySource == 1)} }, func(v shown) {
				if len(v.series) == 0 {
					s.renderBotsUsageEmpty(p, func() {
						st.at = time.Time{}
						s.loadBotsUsage(days())
					})
					return
				}
				renderBotsUsageChart(p, tx, v.days, v.series)
				renderBotsUsageLegend(p, tx, v.series)
			})
		})
	})
}

// renderBotsUsageEmpty stands where the chart goes while there is nothing to
// draw.
func (s *page) renderBotsUsageEmpty(p kit.Palette, again func()) {
	tx, st := s.host.Tx(), &s.Bots.Usage
	loading := live.Of(func() bool { return st.loading != 0 })
	ui.Column().Style(style.Width(style.Fill), style.Height(120), style.Align(style.Center), style.Justify(style.Center), style.Gap(10)).Busy(loading).Children(func() {
		live.Show(func() bool { return st.failed }, func() {
			ui.Text(tx.BotsUsageFailed()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted))
			kit.SettingsButton("bots-usage-again", p, tx.BotsAppsTryAgain()).Disabled(loading).OnClick(again)
		}, func() {
			live.Show(func() bool { return st.loaded != 0 }, func() {
				kit.RenderEmptyMark(p)
				ui.Text(tx.BotsUsageEmpty()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted))
			})
		})
	})
}

func renderBotsUsageLegend(p kit.Palette, tx locales.Messages, series []botsUsageSeries) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		for i, sr := range series {
			ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8)).Children(func() {
				ui.Box().Style(style.Width(8), style.Height(8), style.Radius(2.5), style.Background(botsUsageColor(i, kit.IsDark())), style.NoShrink(true))
				if sr.bot {
					kit.RenderBotFace(sr.face, 16)
				}
				ui.Text(sr.name).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
				ui.Text(tx.BotsUsageTokens(kit.FormatCompactTokenCount(sr.total))).Style(style.FontSize(kit.FontLabel), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
			})
		}
	})
}

// renderBotsUsageChart draws one bar a day, split by series.
func renderBotsUsageChart(p kit.Palette, tx locales.Messages, days []string, series []botsUsageSeries) {
	const chartH = float32(110)
	totals, most := make([]int64, len(days)), int64(1)
	for i := range days {
		for _, sr := range series {
			totals[i] += sr.days[i]
		}
		most = max(most, totals[i])
	}
	gap := float32(8)
	if len(days) > 10 {
		gap = 3
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(chartH), style.Gap(gap), style.Align(style.End)).Children(func() {
			for i, day := range days {
				label := botsUsageDay(day) + ": " + tx.BotsUsageTokens(kit.FormatCompactTokenCount(totals[i]))
				// The whole height takes the pointer, so a small bar still has its tooltip.
				ui.Column().Key("bots-usage-day-"+day).Group().Style(style.Grow(1), style.Basis(0), style.Height(style.Fill), style.Justify(style.End)).Label(label).Tooltip(label).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Radius(3), style.Overflow(style.Clip), style.GroupHover(style.Opacity(.8))).Children(func() {
						part := func(height float32, color style.Color) {
							ui.Box().Style(style.Width(style.Fill), style.Height(height), style.Background(color))
						}
						if totals[i] == 0 {
							part(2, p.Text.Alpha(.08))
						}
						for n := len(series) - 1; n >= 0; n-- {
							if v := series[n].days[i]; v > 0 {
								part(max(1.5, chartH*float32(v)/float32(most)), botsUsageColor(n, kit.IsDark()))
							}
						}
					})
				})
			}
		})
		if len(days) > 0 {
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween)).Children(func() {
				for _, day := range []string{days[0], days[len(days)-1]} {
					ui.Text(botsUsageDay(day)).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.SingleLine(true))
				}
			})
		}
	})
}
