package markdown

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	md "github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
	"kong/locales"
)

type tokenTipEnv struct {
	dark  bool
	p     kit.Palette
	tones Tones
	tx    locales.Messages
}

// ConfigureRichTokens enables color/gradient swatches, <kbd> keycaps,
// HTTP badges, timestamp & cron hover cards, click-to-copy, and format-aware
// context menus on opts.
func (ctl *Controller) ConfigureRichTokens(
	opts *md.Options,
	getServices func() ui.Services,
	getTx func() locales.Messages,
	dark bool,
	p kit.Palette,
) {
	if opts == nil {
		return
	}
	opts.ColorLiterals = true
	opts.RichTokens = true
	opts.OnTokenClick = func(c *ui.Context, tok md.InlineToken) {
		services := c.Services()
		tx := ctl.host.Messages(c)
		copyVal := tok.Raw
		if tok.Kind == md.TokenTimestamp && tok.UnixNano != 0 {
			copyVal = time.Unix(0, tok.UnixNano).In(time.Local).Format("2006-01-02 15:04:05 MST")
		}
		if copyVal != "" {
			services.WriteClipboard(copyVal)
			ctl.host.QueueToast("success", tx.MdTokenCopied(copyVal), "")
		}
	}
	opts.TokenPreview = func(c *ui.Context, tok md.InlineToken) func(tip ui.Element) {
		curDark := c.Theme().Dark
		curP := ctl.host.ThemePalette(curDark, kit.Colors(curDark))
		env := tokenTipEnv{
			dark:  curDark,
			p:     curP,
			tones: ctl.host.ChatTones(c.Theme(), curP),
			tx:    ctl.host.Messages(c),
		}
		return func(tip ui.Element) {
			ctl.renderTokenTooltip(c, tip, env, tok)
		}
	}
	opts.TokenMenu = func(m *ui.Menu, tok md.InlineToken) {
		var services ui.Services
		if getServices != nil {
			services = getServices()
		}
		var tx locales.Messages
		if getTx != nil {
			tx = getTx()
		} else {
			tx = ctl.host.Msg()
		}
		copyItem := func(label, value string) {
			if m.Item(label).Chosen() {
				if getServices != nil {
					services.WriteClipboard(value)
				}
				ctl.host.QueueToast("success", tx.MdTokenCopied(value), "")
			}
		}
		switch tok.Kind {
		case md.TokenColor:
			hex := md.FormatColorHex(tok.Color)
			rgb := md.FormatColorRGB(tok.Color)
			hsl := md.FormatColorHSL(tok.Color)
			oklch := md.FormatColorOKLCH(tok.Color)
			if !strings.EqualFold(tok.Raw, hex) {
				copyItem(tx.MdTokenCopyRaw(tok.Raw), tok.Raw)
			}
			copyItem(tx.MdTokenCopyAsHex(hex), hex)
			copyItem(tx.MdTokenCopyAsRGB(rgb), rgb)
			copyItem(tx.MdTokenCopyAsHSL(hsl), hsl)
			copyItem(tx.MdTokenCopyAsOKLCH(oklch), oklch)
		case md.TokenGradient:
			copyItem(tx.MdTokenCopyGradient(), tok.Raw)
		case md.TokenTimestamp:
			tm := time.Unix(0, tok.UnixNano)
			localStr := tm.In(time.Local).Format("2006-01-02 15:04:05 MST")
			utcStr := tm.UTC().Format(time.RFC3339)
			copyItem(tx.MdTokenCopyLocalTime(), localStr)
			copyItem(tx.MdTokenCopyUTCTime(), utcStr)
			copyItem(tx.MdTokenCopyRaw(tok.Raw), tok.Raw)
		case md.TokenCron:
			if cs, ok := md.ParseCron(tok.Raw); ok {
				desc := cs.Describe(IsChineseLocale(ctl.host.Language()))
				copyItem(tx.MdTokenCronCopyDesc(), desc)
			}
			copyItem(tx.MdTokenCopyRaw(tok.Raw), tok.Raw)
		}
		m.Separator()
		m.EditItems()
	}
	_ = dark
	_ = p
}

// IsChineseLocale reports whether lang is a Chinese locale prefix.
func IsChineseLocale(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
}

func (ctl *Controller) isChineseContext(c *ui.Context) bool {
	if lang := strings.TrimSpace(ctl.host.Language()); lang != "" {
		return IsChineseLocale(lang)
	}
	if c != nil {
		return IsChineseLocale(c.Locale())
	}
	return false
}

func (ctl *Controller) renderTokenTooltip(c *ui.Context, tip ui.Element, env tokenTipEnv, tok md.InlineToken) {
	tip.MaxWidth(280).Padding(10, 12).Radius(10).
		Background(env.tones.PopoverBg).Border(1, env.tones.PopoverBorder).
		Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24))
	tip.Column().Gap(7).MinWidth(210)

	switch tok.Kind {
	case md.TokenColor:
		ctl.renderColorTokenTooltipBody(c, tip, env, tok)
	case md.TokenGradient:
		ctl.renderGradientTokenTooltipBody(c, tip, env, tok)
	case md.TokenTimestamp:
		ctl.renderTimestampTokenTooltipBody(c, tip, env, tok)
	case md.TokenCron:
		ctl.renderCronTokenTooltipBody(c, tip, env, tok)
	}
}

func (ctl *Controller) renderColorTokenTooltipBody(c *ui.Context, tip ui.Element, env tokenTipEnv, tok md.InlineToken) {
	p, tones, tx := env.p, env.tones, env.tx
	raw := tok.Color
	hex := md.FormatColorHex(raw)
	rgb := md.FormatColorRGB(raw)
	hsl := md.FormatColorHSL(raw)
	oklch := md.FormatColorOKLCH(raw)

	surface := p.Canvas
	if surface.A == 0 {
		surface = c.Theme().Background
	}
	vis := raw.Over(surface)
	cr := md.ColorContrastRatio(vis, surface)
	grade := "< AA"
	gradeColor := p.Warning
	if cr >= 7.0 {
		grade = "AAA"
		gradeColor = p.Success
	} else if cr >= 4.5 {
		grade = "AA"
		gradeColor = p.Success
	} else if cr >= 3.0 {
		grade = "AA Large"
		gradeColor = p.Info
	}

	tip.Children(func() {
		// Top swatch preview bar with crisp checkerboard when translucent.
		ui.Box(c).FillWidth().Height(42).Radius(7).Draw(func(pt *ui.Painter, r ui.Rect) {
			if raw.A < 255 {
				cLight := ui.RGB(238, 240, 244)
				cDark := ui.RGB(192, 198, 208)
				if env.dark {
					cLight = ui.RGB(112, 118, 132)
					cDark = ui.RGB(58, 63, 76)
				}
				const cell float32 = 7
				pt.Clip(r, 7, func() {
					pt.Fill(r, cLight, 0)
					for y := r.Y; y < r.Y+r.H; y += cell {
						row := int((y - r.Y) / cell)
						for x := r.X; x < r.X+r.W; x += cell {
							col := int((x - r.X) / cell)
							if (row+col)%2 == 1 {
								pt.Fill(ui.Rect{X: x, Y: y, W: min(cell, r.X+r.W-x), H: min(cell, r.Y+r.H-y)}, cDark, 0)
							}
						}
					}
				})
			}
			pt.Fill(r, raw, 7)
			pt.Stroke(r, p.Text.Alpha(0.18), 7, 0.75)
		})

		mono := ctl.host.MonoFontFamily()
		rows := [][2]string{
			{"HEX", hex},
			{"RGB", rgb},
			{"HSL", hsl},
			{"OKLCH", oklch},
		}
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			for _, row := range rows {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, row[0]).Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).Width(42).Shrink(0)
					ui.Text(c, row[1]).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text).FontFeatures("tnum").SingleLine()
				})
			}
		})

		ui.Box(c).FillWidth().Height(0.5).Background(p.Border)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.MdTokenContrastLabel()).FontSize(kit.FontCaption).TextColor(tones.Secondary)
			ui.Text(c, fmt.Sprintf("%s %.2f:1", grade, cr)).Font(mono).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(gradeColor).FontFeatures("tnum")
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(kit.FontMicro).TextColor(tones.Tertiary)
		})
	})
}

func (ctl *Controller) renderGradientTokenTooltipBody(c *ui.Context, tip ui.Element, env tokenTipEnv, tok md.InlineToken) {
	p, tones, tx := env.p, env.tones, env.tx
	stops := tok.Gradient
	if len(stops) < 2 {
		return
	}
	gStops := make([]ui.GradientStop, len(stops))
	hasAlpha := false
	for i, col := range stops {
		if col.A < 255 {
			hasAlpha = true
		}
		gStops[i] = ui.GradientStop{At: float32(i) / float32(len(stops)-1), Color: col}
	}
	grad := ui.LinearGradient{Angle: 90, Stops: gStops}
	mono := ctl.host.MonoFontFamily()

	tip.Children(func() {
		ui.Box(c).FillWidth().Height(36).Radius(7).Draw(func(pt *ui.Painter, r ui.Rect) {
			if hasAlpha {
				cLight := ui.RGB(238, 240, 244)
				cDark := ui.RGB(192, 198, 208)
				if env.dark {
					cLight = ui.RGB(112, 118, 132)
					cDark = ui.RGB(58, 63, 76)
				}
				const cell float32 = 7
				pt.Clip(r, 7, func() {
					pt.Fill(r, cLight, 0)
					for y := r.Y; y < r.Y+r.H; y += cell {
						row := int((y - r.Y) / cell)
						for x := r.X; x < r.X+r.W; x += cell {
							col := int((x - r.X) / cell)
							if (row+col)%2 == 1 {
								pt.Fill(ui.Rect{X: x, Y: y, W: min(cell, r.X+r.W-x), H: min(cell, r.Y+r.H-y)}, cDark, 0)
							}
						}
					}
				})
			}
			pt.FillGradient(r, grad, 7)
			pt.Stroke(r, p.Text.Alpha(0.18), 7, 0.75)
		})

		ui.Column(c).FillWidth().Gap(3).Children(func() {
			for i, col := range stops {
				if i >= 6 {
					break
				}
				cCopy := col
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Box(c).Size(10, 10).Radius(2.5).Background(cCopy).Border(0.75, p.Text.Alpha(0.22)).Shrink(0)
					ui.Text(c, md.FormatColorHex(cCopy)).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text).FontFeatures("tnum")
				})
			}
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(kit.FontMicro).TextColor(tones.Tertiary)
		})
	})
}

// FormatRelativeTime formats target relative to now using localized Markdown token strings.
func FormatRelativeTime(now, target time.Time, tx locales.Messages) string {
	diff := now.Sub(target)
	past := diff >= 0
	if !past {
		diff = -diff
	}
	secs := int64(diff.Seconds())
	switch {
	case secs < 5:
		return tx.MdTokenRelativeNow()
	case secs < 60:
		s := strconv.FormatInt(secs, 10)
		if past {
			return tx.MdTokenRelativeSecondsAgo(s)
		}
		return tx.MdTokenRelativeInSeconds(s)
	case secs < 3600:
		m := strconv.FormatInt(secs/60, 10)
		if past {
			return tx.MdTokenRelativeMinutesAgo(m)
		}
		return tx.MdTokenRelativeInMinutes(m)
	case secs < 86400:
		h := strconv.FormatInt(secs/3600, 10)
		if past {
			return tx.MdTokenRelativeHoursAgo(h)
		}
		return tx.MdTokenRelativeInHours(h)
	default:
		d := strconv.FormatInt(secs/86400, 10)
		if past {
			return tx.MdTokenRelativeDaysAgo(d)
		}
		return tx.MdTokenRelativeInDays(d)
	}
}

func (ctl *Controller) renderTimestampTokenTooltipBody(c *ui.Context, tip ui.Element, env tokenTipEnv, tok md.InlineToken) {
	p, tones, tx := env.p, env.tones, env.tx
	tm := time.Unix(0, tok.UnixNano)
	localStr := tm.In(time.Local).Format("2006-01-02 15:04:05 MST")
	utcStr := tm.UTC().Format("2006-01-02 15:04:05 UTC")
	relStr := FormatRelativeTime(time.Now(), tm, tx)
	unixStr := strconv.FormatInt(tm.Unix(), 10)
	mono := ctl.host.MonoFontFamily()

	tip.Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			rows := [][2]string{
				{tx.MdTokenLocalTime(), localStr},
				{tx.MdTokenUTCTime(), utcStr},
				{tx.MdTokenRelativeTime(), relStr},
				{tx.MdTokenUnixTime(), unixStr},
			}
			for i, row := range rows {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, row[0]).FontSize(kit.FontCaption).TextColor(tones.Tertiary).Width(54).Shrink(0)
					el := ui.Text(c, row[1]).FontSize(kit.FontCaption).TextColor(p.Text).FontFeatures("tnum").SingleLine()
					if i != 2 {
						el.Font(mono)
					}
				})
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(kit.FontMicro).TextColor(tones.Tertiary)
		})
	})
}

func (ctl *Controller) renderCronTokenTooltipBody(c *ui.Context, tip ui.Element, env tokenTipEnv, tok md.InlineToken) {
	p, tones, tx := env.p, env.tones, env.tx
	cs, ok := md.ParseCron(tok.Raw)
	if !ok {
		return
	}
	desc := cs.Describe(ctl.isChineseContext(c))
	runs := cs.NextRuns(time.Now().In(time.Local), 3)
	mono := ctl.host.MonoFontFamily()

	tip.Children(func() {
		ui.Text(c, desc).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text)
		if len(runs) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Background(p.Border)
			ui.Text(c, tx.MdTokenCronNextRuns()).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary)
			ui.Column(c).FillWidth().Gap(2.5).Children(func() {
				for _, run := range runs {
					ui.Text(c, run.Format("2006-01-02 15:04 (Mon)")).Font(mono).FontSize(kit.FontCaption).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine()
				}
			})
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(kit.FontMicro).TextColor(tones.Tertiary)
		})
	})
}
