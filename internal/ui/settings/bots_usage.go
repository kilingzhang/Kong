package settings

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
	face  *kit.BotFace
	total int64
	byDay map[string]int64
}

// botUsageSources is the order sources are listed in.
var botUsageSources = []string{agentproto.BotUsageChat, agentproto.BotUsageRoutine, agentproto.BotUsageCheckIn, agentproto.BotUsageWork}

// botsUsageSeriesOf groups the rows by bot, the most used first, or by source.
func (s *Controller) botsUsageSeriesOf(tx locales.Messages, bySource bool) []*botsUsageSeries {
	b := s.host.Bots()
	byKey := map[string]*botsUsageSeries{}
	var out []*botsUsageSeries
	for _, r := range s.Bots.Usage.data.Rows {
		key := r.Source
		if !bySource {
			key = r.ServerID + "/" + r.BotID
		}
		sr := byKey[key]
		if sr == nil {
			sr = &botsUsageSeries{byDay: map[string]int64{}}
			if bySource {
				sr.name = tx.BotsUsageSource(r.Source)
			} else if e, ok := b.Find(r.ServerID, r.BotID); ok {
				sr.name = e.Name
				sr.face = &kit.BotFace{BotAvatar: e.Avatar, Picture: b.Picture(e), Mood: kit.BotMoodOf(agentproto.BotView{}, e.Offline), Still: true}
			} else {
				sr.name = tx.BotsUsageDeleted()
			}
			byKey[key] = sr
			out = append(out, sr)
		}
		sr.total += r.Tokens
		sr.byDay[r.Day] += r.Tokens
	}
	if bySource {
		out = out[:0]
		for _, source := range botUsageSources {
			if sr := byKey[source]; sr != nil {
				out = append(out, sr)
			}
		}
		return out
	}
	slices.SortStableFunc(out, func(a, b *botsUsageSeries) int {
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
func botsUsageColor(i int, dark bool) ui.Color {
	light := []string{"#3b6fe0", "#e08a2e", "#2a9d72", "#a255d6", "#d9527a", "#2f9fb3", "#8a7a2c", "#6b7485"}
	night := []string{"#6f9bff", "#f0a650", "#4cc394", "#c084f0", "#f07c9c", "#56c2d6", "#c4b254", "#98a2b5"}
	if dark {
		return ui.Hex(night[i%len(night)])
	}
	return ui.Hex(light[i%len(light)])
}

func (s *Controller) renderBotsUsage(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	st := &s.Bots.Usage
	days := 7
	if st.Month == 1 {
		days = 30
	}
	if s.host.Bots().AnyLoaded() {
		s.loadBotsUsage(days)
	}
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	anim := kit.MotionControlAnim(kit.MotionMode(*mMotion))
	kit.SettingsHeading(c, p, tx.BotsUsage(), false)
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("bots-usage")).FillWidth().Padding(12, 0).Gap(14).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				by := kit.SegmentedControlBase(c, "bots-usage-by", anim, 10, false, &st.BySource, tx.BotsUsageByBot(), tx.BotsUsageBySource()).Label(tx.BotsUsage())
				if !kit.IsPhoneWorkspace(c) {
					ui.Spacer(c)
				}
				span := kit.SegmentedControlBase(c, "bots-usage-days", anim, 10, false, &st.Month, tx.BotsUsageDays(7), tx.BotsUsageDays(30)).Label(tx.BotsUsage())
				if kit.IsPhoneWorkspace(c) {
					// A phone gives both halves the same width, so they need room.
					by.Grow(1)
					span.Grow(1)
				}
			})
			series := s.botsUsageSeriesOf(tx, st.BySource == 1)
			if len(series) == 0 {
				note := tx.BotsUsageEmpty()
				if st.failed {
					note = tx.BotsUsageFailed()
				}
				ui.Column(c.Key("bots-usage-empty")).FillWidth().Height(96).Center().Gap(10).Busy(st.loading != 0).Children(func() {
					if st.loaded != 0 {
						ui.Text(c, note).FontSize(kit.FontBody).TextColor(p.Muted)
					}
					if st.failed {
						kit.SettingsButton(c, "bots-usage-again", p, tx.BotsAppsTryAgain()).Disabled(st.loading != 0).OnClick(func() {
							st.at = time.Time{}
							s.loadBotsUsage(days)
						})
					}
				})
				return
			}
			renderBotsUsageChart(c, p, tx, st.data.Days, series)
			ui.Column(c.Key("bots-usage-legend")).FillWidth().Gap(8).Children(func() {
				for i, sr := range series {
					ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(8, 8).Radius(2.5).Background(botsUsageColor(i, c.Theme().Dark)).Shrink(0)
						if sr.face != nil {
							kit.RenderBotFace(c, *sr.face, 16)
						}
						ui.Text(c, sr.name).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						ui.Text(c, tx.BotsUsageTokens(kit.FormatCompactTokenCount(sr.total))).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
					})
				}
			})
		})
	})
}

// renderBotsUsageChart draws one bar a day, split by series.
func renderBotsUsageChart(c *ui.Context, p kit.Palette, tx locales.Messages, days []string, series []*botsUsageSeries) {
	const chartH = float32(110)
	totals := make([]int64, len(days))
	most := int64(1)
	for i, day := range days {
		for _, sr := range series {
			totals[i] += sr.byDay[day]
		}
		most = max(most, totals[i])
	}
	gap := float32(8)
	if len(days) > 10 {
		gap = 3
	}
	ui.Column(c.Key("bots-usage-chart")).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Height(chartH).Gap(gap).AlignItems(ui.End).Children(func() {
			for i, day := range days {
				label := botsUsageDay(day) + ": " + tx.BotsUsageTokens(kit.FormatCompactTokenCount(totals[i]))
				// The whole height takes the pointer, so a small bar still has its tooltip.
				slot := ui.Column(c.Key("bots-usage-day-" + day)).Grow(1).Basis(0).FillHeight().Justify(ui.End).Label(label).Tooltip(label)
				slot.Children(func() {
					bar := ui.Column(c).FillWidth().Radius(3).Clip()
					if slot.Hovered() {
						bar.Opacity(.8)
					}
					bar.Children(func() {
						if totals[i] == 0 {
							ui.Box(c).FillWidth().Height(2).Background(p.Text.Alpha(.08))
							return
						}
						for n := len(series) - 1; n >= 0; n-- {
							if v := series[n].byDay[day]; v > 0 {
								ui.Box(c).FillWidth().Height(max(1.5, chartH*float32(v)/float32(most))).Background(botsUsageColor(n, c.Theme().Dark))
							}
						}
					})
				})
			}
		})
		if len(days) > 0 {
			ui.Row(c).FillWidth().Children(func() {
				ui.Text(c, botsUsageDay(days[0])).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
				ui.Spacer(c)
				ui.Text(c, botsUsageDay(days[len(days)-1])).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			})
		}
	})
}
