package markdown

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	md "github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/ui/textmarks"
	"kong/locales"
)

const timeLayout = "2006-01-02 15:04:05 MST"

// markTip is what the card about a mark is drawn with.
type markTip struct {
	p     kit.Palette
	tones Tones
	tx    locales.Messages
	mono  string
	zh    bool
}

// ConfigureRichTokens shows the colors, gradients, times and schedules a text
// mentions as marks: a card about one under the pointer, a press that copies
// it, and a menu that copies it in other forms. What opts does with its other
// links stays, if it is set before.
func (ctl *Controller) ConfigureRichTokens(opts *md.Options) {
	if opts == nil {
		return
	}
	t := kit.Theme()
	if opts.Theme == nil {
		opts.Theme = md.DefaultTheme(t)
	}
	textmarks.Look{Theme: opts.Theme, Surface: t.Background, Dark: t.Dark, Pressable: true}.Set(opts)

	onLink, preview, menu := opts.OnLink, opts.Preview, opts.LinkMenu
	opts.OnLink = func(url string) bool {
		if m, ok := textmarks.Of(url); ok {
			ctl.copyMark(markText(m))
			return true
		}
		return onLink != nil && onLink(url)
	}
	opts.Preview = func(dest string) func(tip ui.Element) {
		if m, ok := textmarks.Of(dest); ok {
			return func(tip ui.Element) { ctl.renderMarkTip(tip, m) }
		}
		if preview != nil {
			return preview(dest)
		}
		return nil
	}
	opts.LinkMenu = func(items *ui.Menu, url string) {
		if m, ok := textmarks.Of(url); ok {
			ctl.markMenu(items, m)
		} else if menu != nil {
			menu(items, url)
		}
	}
}

// markText is what a press on m copies: a time as it is here, all else as the
// text says it.
func markText(m textmarks.Mark) string {
	if m.Kind == textmarks.Time {
		return m.At.In(time.Local).Format(timeLayout)
	}
	return m.Raw
}

func (ctl *Controller) copyMark(value string) {
	if value == "" {
		return
	}
	ui.Current().WriteClipboard(value)
	ctl.host.QueueToast("success", ctl.host.Tx().MdTokenCopied(value), "")
}

func (ctl *Controller) markMenu(items *ui.Menu, m textmarks.Mark) {
	tx := ctl.host.Tx()
	copies := func(label, value string) {
		items.Item(label).OnClick(func() { ctl.copyMark(value) })
	}
	switch m.Kind {
	case textmarks.Color:
		hex, rgb, hsl, oklch := textmarks.Hex(m.Color), textmarks.RGB(m.Color), textmarks.HSL(m.Color), textmarks.OKLCH(m.Color)
		if !strings.EqualFold(m.Raw, hex) {
			copies(tx.MdTokenCopyRaw(m.Raw), m.Raw)
		}
		copies(tx.MdTokenCopyAsHex(hex), hex)
		copies(tx.MdTokenCopyAsRGB(rgb), rgb)
		copies(tx.MdTokenCopyAsHSL(hsl), hsl)
		copies(tx.MdTokenCopyAsOKLCH(oklch), oklch)
	case textmarks.Gradient:
		copies(tx.MdTokenCopyGradient(), m.Raw)
	case textmarks.Time:
		copies(tx.MdTokenCopyLocalTime(), markText(m))
		copies(tx.MdTokenCopyUTCTime(), m.At.UTC().Format(time.RFC3339))
		copies(tx.MdTokenCopyRaw(m.Raw), m.Raw)
	case textmarks.Schedule:
		if cron, ok := textmarks.ParseCron(m.Raw); ok {
			copies(tx.MdTokenCronCopyDesc(), cron.Describe(ctl.chinese()))
		}
		copies(tx.MdTokenCopyRaw(m.Raw), m.Raw)
	}
	items.Separator()
	items.EditItems()
}

// IsChineseLocale reports whether lang is a Chinese locale prefix.
func IsChineseLocale(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
}

// chinese reports whether Kong speaks Chinese: by its own setting, or the
// system's where it follows that.
func (ctl *Controller) chinese() bool {
	if lang := strings.TrimSpace(ctl.host.Language()); lang != "" {
		return IsChineseLocale(lang)
	}
	return IsChineseLocale(ui.Current().Locale())
}

func (ctl *Controller) renderMarkTip(tip ui.Element, m textmarks.Mark) {
	dark := kit.IsDark()
	p := ctl.host.ThemePalette(dark, kit.Colors(dark))
	v := markTip{p: p, tones: ctl.host.ChatTones(kit.Theme(), p), tx: ctl.host.Tx(), mono: ctl.host.MonoFontFamily(), zh: ctl.chinese()}
	tip.Style(s.Gap(7), s.MinWidth(210), s.MaxWidth(280), s.Padding(10, 12), s.Radius(10),
		s.Background(v.tones.PopoverBg), s.BorderWidth(1), s.BorderColor(v.tones.PopoverBorder),
		s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, 0.24)}))
	tip.Children(func() {
		switch m.Kind {
		case textmarks.Color:
			v.color(m.Color)
		case textmarks.Gradient:
			v.gradient(m.Stops)
		case textmarks.Time:
			v.time(m.At)
		case textmarks.Schedule:
			v.schedule(m.Raw)
		}
	})
}

// swatch is a bar that fill paints, over a checkerboard where one sees through.
func (v markTip) swatch(height float32, through bool, fill func(pt *ui.Painter, r ui.Rect)) {
	light, shade := s.RGB(238, 240, 244), s.RGB(192, 198, 208)
	if kit.IsDark() {
		light, shade = s.RGB(112, 118, 132), s.RGB(58, 63, 76)
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(height), s.Radius(7)).Draw(func(pt *ui.Painter, r ui.Rect) {
		if through {
			const cell float32 = 7
			pt.Clip(r, 7, func() {
				pt.Fill(r, light, 0)
				for y := r.Y; y < r.Y+r.H; y += cell {
					row := int((y - r.Y) / cell)
					for x := r.X; x < r.X+r.W; x += cell {
						if (row+int((x-r.X)/cell))%2 == 1 {
							pt.Fill(ui.Rect{X: x, Y: y, W: min(cell, r.X+r.W-x), H: min(cell, r.Y+r.H-y)}, shade, 0)
						}
					}
				}
			})
		}
		fill(pt, r)
		pt.Border(r, v.p.Text.Alpha(0.18), 0.75, 7)
	})
}

// hint says that a press copies.
func (v markTip) hint() {
	ui.Text(v.tx.MdTokenClickToCopy()).Style(s.FontSize(kit.FontMicro), s.TextColor(v.tones.Tertiary))
}

func (v markTip) hintRow() {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End)).Children(v.hint)
}

func (v markTip) color(raw s.Color) {
	surface := v.p.Canvas
	if surface.A == 0 {
		surface = kit.Theme().Background
	}
	contrast := textmarks.ContrastRatio(raw.Over(surface), surface)
	grade, gradeColor := "< AA", v.p.Warning
	switch {
	case contrast >= 7:
		grade, gradeColor = "AAA", v.p.Success
	case contrast >= 4.5:
		grade, gradeColor = "AA", v.p.Success
	case contrast >= 3:
		grade, gradeColor = "AA Large", v.p.Info
	}

	v.swatch(42, raw.A < 255, func(pt *ui.Painter, r ui.Rect) { pt.Fill(r, raw, 7) })
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		for _, row := range [][2]string{
			{"HEX", textmarks.Hex(raw)},
			{"RGB", textmarks.RGB(raw)},
			{"HSL", textmarks.HSL(raw)},
			{"OKLCH", textmarks.OKLCH(raw)},
		} {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Font(v.mono)).Children(func() {
				ui.Text(row[0]).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(v.tones.Tertiary), s.Width(42), s.NoShrink(true))
				ui.Text(row[1]).Style(s.FontSize(kit.FontCaption), s.TextColor(v.p.Text), s.FontFeatures("tnum"), s.SingleLine(true))
			})
		}
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(v.p.Border))
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text(v.tx.MdTokenContrastLabel()).Style(s.FontSize(kit.FontCaption), s.TextColor(v.tones.Secondary))
		ui.Text(fmt.Sprintf("%s %.2f:1", grade, contrast)).Style(s.Font(v.mono), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(gradeColor), s.FontFeatures("tnum"))
		ui.Spacer()
		v.hint()
	})
}

func (v markTip) gradient(stops []s.Color) {
	bands := make([]ui.GradientStop, len(stops))
	through := false
	for i, col := range stops {
		through = through || col.A < 255
		bands[i] = ui.GradientStop{At: float32(i) / float32(len(stops)-1), Color: col}
	}
	v.swatch(36, through, func(pt *ui.Painter, r ui.Rect) {
		pt.FillGradient(r, ui.LinearGradient{Angle: 90, Stops: bands}, 7)
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		for _, col := range stops[:min(6, len(stops))] {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Box().Style(s.Width(10), s.Height(10), s.Radius(2.5), s.Background(col), s.BorderWidth(0.75), s.BorderColor(v.p.Text.Alpha(0.22)), s.NoShrink(true))
				ui.Text(textmarks.Hex(col)).Style(s.Font(v.mono), s.FontSize(kit.FontCaption), s.TextColor(v.p.Text), s.FontFeatures("tnum"))
			})
		}
	})
	v.hintRow()
}

// FormatRelativeTime formats target relative to now using localized Markdown token strings.
func FormatRelativeTime(now, target time.Time, tx locales.Messages) string {
	diff := now.Sub(target)
	past := diff >= 0
	if !past {
		diff = -diff
	}
	secs := int64(diff.Seconds())
	said := func(n int64, ago, in func(string) string) string {
		if past {
			return ago(strconv.FormatInt(n, 10))
		}
		return in(strconv.FormatInt(n, 10))
	}
	switch {
	case secs < 5:
		return tx.MdTokenRelativeNow()
	case secs < 60:
		return said(secs, tx.MdTokenRelativeSecondsAgo, tx.MdTokenRelativeInSeconds)
	case secs < 3600:
		return said(secs/60, tx.MdTokenRelativeMinutesAgo, tx.MdTokenRelativeInMinutes)
	case secs < 86400:
		return said(secs/3600, tx.MdTokenRelativeHoursAgo, tx.MdTokenRelativeInHours)
	default:
		return said(secs/86400, tx.MdTokenRelativeDaysAgo, tx.MdTokenRelativeInDays)
	}
}

func (v markTip) time(at time.Time) {
	now, mono := live.Every(time.Second, nil), s.Font(v.mono)
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		row := func(label string, value func() string, font s.Attr) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(label).Style(s.FontSize(kit.FontCaption), s.TextColor(v.tones.Tertiary), s.Width(54), s.NoShrink(true))
				ui.Text(value).Style(font, s.FontSize(kit.FontCaption), s.TextColor(v.p.Text), s.FontFeatures("tnum"), s.SingleLine(true))
			})
		}
		row(v.tx.MdTokenLocalTime(), live.Just(at.In(time.Local).Format(timeLayout)), mono)
		row(v.tx.MdTokenUTCTime(), live.Just(at.UTC().Format("2006-01-02 15:04:05 UTC")), mono)
		row(v.tx.MdTokenRelativeTime(), func() string { return FormatRelativeTime(now(), at, v.tx) }, s.Of())
		row(v.tx.MdTokenUnixTime(), live.Just(strconv.FormatInt(at.Unix(), 10)), mono)
	})
	v.hintRow()
}

func (v markTip) schedule(raw string) {
	cron, ok := textmarks.ParseCron(raw)
	if !ok {
		return
	}
	ui.Text(cron.Describe(v.zh)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(v.p.Text))
	if runs := cron.NextRuns(ui.Current().Now().In(time.Local), 3); len(runs) > 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(v.p.Border))
		ui.Text(v.tx.MdTokenCronNextRuns()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(v.tones.Tertiary))
		ui.Column().Style(s.Width(s.Fill), s.Gap(2.5)).Children(func() {
			for _, run := range runs {
				ui.Text(run.Format("2006-01-02 15:04 (Mon)")).Style(s.Font(v.mono), s.FontSize(kit.FontCaption), s.TextColor(v.tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true))
			}
		})
	}
	v.hintRow()
}
