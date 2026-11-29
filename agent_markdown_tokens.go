package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
	"kong/locales"
)

// configureMarkdownRichTokens enables color/gradient swatches, <kbd> keycaps,
// HTTP badges, timestamp & cron hover cards, click-to-copy, and format-aware
// context menus on opts.
func (a *app) configureMarkdownRichTokens(
	opts *markdown.Options,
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
	opts.OnTokenClick = func(c *ui.Context, tok markdown.InlineToken) {
		services := c.Services()
		tx := a.tx(c)
		copyVal := tok.Raw
		if tok.Kind == markdown.TokenTimestamp && tok.UnixNano != 0 {
			copyVal = time.Unix(0, tok.UnixNano).In(time.Local).Format("2006-01-02 15:04:05 MST")
		}
		if copyVal != "" {
			services.WriteClipboard(copyVal)
			a.shell().QueueToast("success", tx.MdTokenCopied(copyVal), "")
		}
	}
	opts.TokenPreview = func(c *ui.Context, tok markdown.InlineToken) func(tip ui.Element) {
		curDark := c.Theme().Dark
		curP := a.themePalette(curDark, kit.Colors(curDark))
		tones := a.agentChatTones(c.Theme(), curP)
		tx := a.tx(c)
		return func(tip ui.Element) {
			a.renderMarkdownTokenTooltip(c, tip, curDark, curP, tones, tx, tok)
		}
	}
	opts.TokenMenu = func(m *ui.Menu, tok markdown.InlineToken) {
		var services ui.Services
		if getServices != nil {
			services = getServices()
		}
		var tx locales.Messages
		if getTx != nil {
			tx = getTx()
		} else {
			tx = a.msg()
		}
		copyItem := func(label, value string) {
			if m.Item(label).Chosen() {
				if getServices != nil {
					services.WriteClipboard(value)
				}
				a.shell().QueueToast("success", tx.MdTokenCopied(value), "")
			}
		}
		switch tok.Kind {
		case markdown.TokenColor:
			hex := markdown.FormatColorHex(tok.Color)
			rgb := markdown.FormatColorRGB(tok.Color)
			hsl := markdown.FormatColorHSL(tok.Color)
			oklch := markdown.FormatColorOKLCH(tok.Color)
			if !strings.EqualFold(tok.Raw, hex) {
				copyItem(tx.MdTokenCopyRaw(tok.Raw), tok.Raw)
			}
			copyItem(tx.MdTokenCopyAsHex(hex), hex)
			copyItem(tx.MdTokenCopyAsRGB(rgb), rgb)
			copyItem(tx.MdTokenCopyAsHSL(hsl), hsl)
			copyItem(tx.MdTokenCopyAsOKLCH(oklch), oklch)
		case markdown.TokenGradient:
			copyItem(tx.MdTokenCopyGradient(), tok.Raw)
		case markdown.TokenTimestamp:
			tm := time.Unix(0, tok.UnixNano)
			localStr := tm.In(time.Local).Format("2006-01-02 15:04:05 MST")
			utcStr := tm.UTC().Format(time.RFC3339)
			copyItem(tx.MdTokenCopyLocalTime(), localStr)
			copyItem(tx.MdTokenCopyUTCTime(), utcStr)
			copyItem(tx.MdTokenCopyRaw(tok.Raw), tok.Raw)
		case markdown.TokenCron:
			if cs, ok := markdown.ParseCron(tok.Raw); ok {
				desc := cs.Describe(isChineseLocale(a.prefs.Interface.Language))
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

func isChineseLocale(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
}

func (a *app) isChineseContext(c *ui.Context) bool {
	if lang := strings.TrimSpace(a.prefs.Interface.Language); lang != "" {
		return isChineseLocale(lang)
	}
	if c != nil {
		return isChineseLocale(c.Locale())
	}
	return false
}

func (a *app) renderMarkdownTokenTooltip(
	c *ui.Context,
	tip ui.Element,
	dark bool,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	tok markdown.InlineToken,
) {
	surf := a.agentSurfaces(c.Theme(), p)
	tip.MaxWidth(280).Padding(10, 12).Radius(10).
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
		Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24))
	tip.Column().Gap(7).MinWidth(210)

	switch tok.Kind {
	case markdown.TokenColor:
		a.renderColorTokenTooltipBody(c, tip, dark, p, tones, tx, tok)
	case markdown.TokenGradient:
		a.renderGradientTokenTooltipBody(c, tip, dark, p, tones, tx, tok)
	case markdown.TokenTimestamp:
		a.renderTimestampTokenTooltipBody(c, tip, p, tones, tx, tok)
	case markdown.TokenCron:
		a.renderCronTokenTooltipBody(c, tip, p, tones, tx, tok)
	}
}

func (a *app) renderColorTokenTooltipBody(
	c *ui.Context,
	tip ui.Element,
	dark bool,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	tok markdown.InlineToken,
) {
	raw := tok.Color
	hex := markdown.FormatColorHex(raw)
	rgb := markdown.FormatColorRGB(raw)
	hsl := markdown.FormatColorHSL(raw)
	oklch := markdown.FormatColorOKLCH(raw)

	surface := p.Canvas
	if surface.A == 0 {
		surface = c.Theme().Background
	}
	vis := raw.Over(surface)
	cr := markdown.ColorContrastRatio(vis, surface)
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
				if dark {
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

		mono := a.monoFontFamily()
		rows := [][2]string{
			{"HEX", hex},
			{"RGB", rgb},
			{"HSL", hsl},
			{"OKLCH", oklch},
		}
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			for _, row := range rows {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, row[0]).Font(mono).FontSize(10).FontWeight(600).TextColor(tones.Tertiary).Width(42).Shrink(0)
					ui.Text(c, row[1]).Font(mono).FontSize(11).TextColor(p.Text).FontFeatures("tnum").SingleLine()
				})
			}
		})

		ui.Box(c).FillWidth().Height(0.5).Background(p.Border)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.MdTokenContrastLabel()).FontSize(10.5).TextColor(tones.Secondary)
			ui.Text(c, fmt.Sprintf("%s %.2f:1", grade, cr)).Font(mono).FontSize(10.5).FontWeight(600).TextColor(gradeColor).FontFeatures("tnum")
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(10).TextColor(tones.Tertiary)
		})
	})
}

func (a *app) renderGradientTokenTooltipBody(
	c *ui.Context,
	tip ui.Element,
	dark bool,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	tok markdown.InlineToken,
) {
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
	mono := a.monoFontFamily()

	tip.Children(func() {
		ui.Box(c).FillWidth().Height(36).Radius(7).Draw(func(pt *ui.Painter, r ui.Rect) {
			if hasAlpha {
				cLight := ui.RGB(238, 240, 244)
				cDark := ui.RGB(192, 198, 208)
				if dark {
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
					ui.Text(c, markdown.FormatColorHex(cCopy)).Font(mono).FontSize(11).TextColor(p.Text).FontFeatures("tnum")
				})
			}
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(10).TextColor(tones.Tertiary)
		})
	})
}

func formatMarkdownRelativeTime(now, target time.Time, tx locales.Messages) string {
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

func (a *app) renderTimestampTokenTooltipBody(
	c *ui.Context,
	tip ui.Element,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	tok markdown.InlineToken,
) {
	tm := time.Unix(0, tok.UnixNano)
	localStr := tm.In(time.Local).Format("2006-01-02 15:04:05 MST")
	utcStr := tm.UTC().Format("2006-01-02 15:04:05 UTC")
	relStr := formatMarkdownRelativeTime(time.Now(), tm, tx)
	unixStr := strconv.FormatInt(tm.Unix(), 10)
	mono := a.monoFontFamily()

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
					ui.Text(c, row[0]).FontSize(10.5).TextColor(tones.Tertiary).Width(54).Shrink(0)
					el := ui.Text(c, row[1]).FontSize(11).TextColor(p.Text).FontFeatures("tnum").SingleLine()
					if i != 2 {
						el.Font(mono)
					}
				})
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(10).TextColor(tones.Tertiary)
		})
	})
}

func (a *app) renderCronTokenTooltipBody(
	c *ui.Context,
	tip ui.Element,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	tok markdown.InlineToken,
) {
	cs, ok := markdown.ParseCron(tok.Raw)
	if !ok {
		return
	}
	desc := cs.Describe(a.isChineseContext(c))
	runs := cs.NextRuns(time.Now().In(time.Local), 3)
	mono := a.monoFontFamily()

	tip.Children(func() {
		ui.Text(c, desc).FontSize(12).FontWeight(600).TextColor(p.Text)
		if len(runs) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Background(p.Border)
			ui.Text(c, tx.MdTokenCronNextRuns()).FontSize(10).FontWeight(600).TextColor(tones.Tertiary)
			ui.Column(c).FillWidth().Gap(2.5).Children(func() {
				for _, run := range runs {
					ui.Text(c, run.Format("2006-01-02 15:04 (Mon)")).Font(mono).FontSize(11).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine()
				}
			})
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			ui.Text(c, tx.MdTokenClickToCopy()).FontSize(10).TextColor(tones.Tertiary)
		})
	})
}
