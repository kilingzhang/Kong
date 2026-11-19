package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/locales"
)

const defaultProseLineHeight = 1.62

func uiFontIncludesCJKFallback(family string) bool {
	lower := strings.ToLower(family)
	for _, sub := range []string{"pingfang", "hiragino", "songti", "heiti", "kaiti", "yuanti", "cjk", "system-ui", "sans-serif"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, tok := range strings.FieldsFunc(lower, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_'
	}) {
		switch tok {
		case "sc", "tc", "jp", "kr":
			return true
		}
	}
	return false
}

func (a *app) uiFontFamily() string {
	raw := strings.TrimSpace(a.prefs.Interface.FontFamily)
	if raw == "" || strings.Contains(raw, ",") || uiFontIncludesCJKFallback(raw) {
		return raw
	}
	// Pair pure Latin single-family selections with PingFang SC so CoreText
	// cascades Chinese glyphs cleanly across weights instead of mixing metrics.
	return raw + ", PingFang SC"
}

func (a *app) monoFontFamily() string {
	m := strings.TrimSpace(a.prefs.Interface.MonoFontFamily)
	if m == "" {
		return agentCardMonoFont
	}
	if strings.Contains(strings.ToLower(m), "monospace") {
		return m
	}
	return m + ", " + agentCardMonoFont
}

func (a *app) contentFontSizeFloat() float64 {
	if a.prefs.Interface.FontSize <= 0 {
		return 14
	}
	return max(12, min(20, a.prefs.Interface.FontSize))
}

func (a *app) contentFontSize() float32 {
	return float32(a.contentFontSizeFloat())
}

func (a *app) contentFontDelta() float32 {
	return a.contentFontSize() - 14
}

func (a *app) proseLineHeight() float32 {
	if a.prefs.Interface.LineHeight <= 0 {
		return defaultProseLineHeight
	}
	return float32(max(1.2, min(2.0, a.prefs.Interface.LineHeight)))
}

func (a *app) resolvedUIZoom() float32 {
	if a.prefs.Interface.UIScale <= 0 {
		return 1
	}
	return float32(max(80.0, min(150.0, a.prefs.Interface.UIScale))) / 100
}

const (
	defaultContentMaxWidth = 840
	minContentMaxWidth     = 640
	maxContentMaxWidth     = 1400 // >= 1400 means Full width (unbounded within pane padding)
	stepContentMaxWidth    = 20
)

func (a *app) contentMaxWidthSetting() float64 {
	v := a.prefs.Interface.ContentMaxWidth
	if v <= 0 {
		switch strings.TrimSpace(a.prefs.Interface.ContentWidth) {
		case "Standard":
			v = 740
		case "Wide":
			v = 1040
		case "Full":
			v = maxContentMaxWidth
		default:
			v = defaultContentMaxWidth
		}
	}
	return max(minContentMaxWidth, min(maxContentMaxWidth, math.Round(v/stepContentMaxWidth)*stepContentMaxWidth))
}

func (a *app) contentWidthDisplay(tx locales.Messages) string {
	w := a.contentMaxWidthSetting()
	if w >= maxContentMaxWidth {
		return tx.ContentWidthFull()
	}
	return fmt.Sprintf("%.0f", w)
}

func (a *app) stepContentWidth(delta float64) {
	a.prefs.Interface.ContentMaxWidth = max(minContentMaxWidth, min(maxContentMaxWidth, a.contentMaxWidthSetting()+delta))
	a.prefs.Interface.ContentWidth = ""
	a.preferencesChanged()
}

func (a *app) agentChatRowMinHeight() float32 {
	return max(float32(26), a.scaledDocFont(12.5)+13)
}

func (a *app) agentChatColumnMaxWidth(_ float32) float32 {
	w := a.contentMaxWidthSetting()
	if w >= maxContentMaxWidth {
		return 4096
	}
	return float32(w)
}

func (a *app) agentNewSessionMaxWidth(paneW float32) float32 {
	w := a.contentMaxWidthSetting()
	if w >= maxContentMaxWidth {
		if paneW > 0 {
			return min(1200, max(860, paneW*0.82))
		}
		return 960
	}
	return max(640, min(1120, float32(math.Round(w*0.90))))
}

func (a *app) agentUserBubbleMaxWidth(paneW float32) float32 {
	colW := a.agentChatColumnMaxWidth(paneW)
	if colW >= 4000 {
		if paneW > 0 {
			colW = max(840, paneW-36)
		} else {
			colW = 1180
		}
	}
	return max(480, min(620, colW*0.72))
}

func (a *app) filePreviewMarkdownMaxWidth(paneW float32) float32 {
	return max(740, a.agentChatColumnMaxWidth(paneW))
}

func (a *app) scaledDocFont(base float32) float32 {
	d := a.contentFontDelta()
	if d == 0 {
		return base
	}
	return max(9.5, base+d*0.85)
}

func (a *app) scaledCardMonoFont(base float32) float32 {
	d := a.contentFontDelta()
	if d == 0 {
		return base
	}
	return max(9.5, base+d*0.80)
}

func (a *app) hasCustomTypography() bool {
	f := a.prefs.Interface
	return strings.TrimSpace(f.FontFamily) != "" ||
		strings.TrimSpace(f.MonoFontFamily) != "" ||
		a.contentFontSize() != 14 ||
		math.Abs(float64(a.proseLineHeight()-defaultProseLineHeight)) >= 0.005 ||
		math.Abs(float64(a.resolvedUIZoom()-1)) >= 0.005 ||
		a.contentMaxWidthSetting() != defaultContentMaxWidth ||
		f.SidebarText > 13
}

func (a *app) resetTypography() {
	f := &a.prefs.Interface
	f.FontFamily = ""
	f.MonoFontFamily = ""
	f.FontSize = 14
	f.LineHeight = defaultProseLineHeight
	f.UIScale = 100
	f.ContentMaxWidth = defaultContentMaxWidth
	f.ContentWidth = ""
	f.SidebarText = 13
	a.preferencesChanged()
}

func (a *app) uiFontChoiceValue() string {
	switch strings.TrimSpace(a.prefs.Interface.FontFamily) {
	case "":
		return ""
	case "PingFang SC":
		return "PingFang SC"
	case "Hiragino Sans GB":
		return "Hiragino Sans GB"
	case "Helvetica Neue":
		return "Helvetica Neue"
	case "Avenir Next":
		return "Avenir Next"
	case "Songti SC":
		return "Songti SC"
	default:
		return "__custom__"
	}
}

func (a *app) monoFontChoiceValue() string {
	switch strings.TrimSpace(a.prefs.Interface.MonoFontFamily) {
	case "":
		return ""
	case "SF Mono":
		return "SF Mono"
	case "Menlo":
		return "Menlo"
	case "Monaco":
		return "Monaco"
	case "JetBrains Mono":
		return "JetBrains Mono"
	default:
		return "__custom__"
	}
}

func (a *app) typographySettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	f := &a.prefs.Interface
	settingsHeadingRow(c, p, tx.InterfaceTypographyHeading(), func() {
		ui.Box(c).Grow(1)
		resetBtn := settingsButton(c, "typography-reset", p, tx.TypographyRestoreDefault()).
			Disabled(!a.hasCustomTypography())
		if !a.hasCustomTypography() {
			resetBtn.Opacity(0.45)
		}
		resetBtn.OnClick(a.resetTypography)
	}, true)

	a.typographySettingsPreviewCard(c, p, card, tx)

	settingsHeading(c, p, tx.TypographyFontsHeading())
	settingsCard(c, card, func() {
		uiChoice := a.uiFontChoiceValue()
		uiOpts := []selectOption{
			{Value: "", Label: tx.TypographyUIFontSystem()},
			{Value: "PingFang SC", Label: "PingFang SC"},
			{Value: "Hiragino Sans GB", Label: "Hiragino Sans GB"},
			{Value: "Helvetica Neue", Label: "Helvetica Neue"},
			{Value: "Avenir Next", Label: "Avenir Next"},
			{Value: "Songti SC", Label: "Songti SC"},
			{Value: "__custom__", Label: tx.TerminalFontCustom()},
		}
		settingsRow(c, p, tx.TypographyUIFont(), tx.TypographyUIFontDesc(), func() {
			settingsSelect(c.Key("typo-ui-font"), &uiChoice, uiOpts).
				Label(tx.TypographyUIFont()).Width(180).OnChange(func() {
				if uiChoice == "__custom__" {
					if a.uiFontChoiceValue() != "__custom__" {
						f.FontFamily = "PingFang SC, sans-serif"
					}
				} else {
					f.FontFamily = uiChoice
				}
				a.preferencesChanged()
			})
		})
		if uiChoice == "__custom__" {
			settingsRule(c, p)
			settingsRow(c, p, tx.TypographyCustomUIFont(), tx.TerminalCustomFontFamilyDesc(), func() {
				settingsTextField(c, "typo-custom-ui-font", &f.FontFamily, tx.TypographyCustomUIFont(), "PingFang SC, Helvetica Neue", 200).
					OnChange(a.preferencesChanged)
			})
		}

		settingsRule(c, p)

		monoChoice := a.monoFontChoiceValue()
		monoOpts := []selectOption{
			{Value: "", Label: tx.TerminalFontMonospace()},
			{Value: "SF Mono", Label: "SF Mono"},
			{Value: "Menlo", Label: "Menlo"},
			{Value: "Monaco", Label: "Monaco"},
			{Value: "JetBrains Mono", Label: "JetBrains Mono"},
			{Value: "__custom__", Label: tx.TerminalFontCustom()},
		}
		settingsRow(c, p, tx.TypographyMonoFont(), tx.TypographyMonoFontDesc(), func() {
			settingsSelect(c.Key("typo-mono-font"), &monoChoice, monoOpts).
				Label(tx.TypographyMonoFont()).Width(180).OnChange(func() {
				if monoChoice == "__custom__" {
					if a.monoFontChoiceValue() != "__custom__" {
						f.MonoFontFamily = "Fira Code, monospace"
					}
				} else {
					f.MonoFontFamily = monoChoice
				}
				a.preferencesChanged()
			})
		})
		if monoChoice == "__custom__" {
			settingsRule(c, p)
			settingsRow(c, p, tx.TypographyCustomMonoFont(), tx.TerminalCustomFontFamilyDesc(), func() {
				settingsTextField(c, "typo-custom-mono-font", &f.MonoFontFamily, tx.TypographyCustomMonoFont(), "Fira Code, monospace", 200).
					OnChange(a.preferencesChanged)
			})
		}
	})

	settingsHeading(c, p, tx.TypographySizingHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.InterfaceScale(), tx.InterfaceScaleDesc(), func() {
			ui.StepSlider(c.Key("typo-ui-scale"), &f.UIScale, 80, 150, 5).Width(160).Label(tx.InterfaceScale()).OnChange(a.preferencesChanged)
			ui.Text(c, fmt.Sprintf("%.0f%%", a.resolvedUIZoom()*100)).Width(48).TextAlign(ui.End).FontSize(12.5).FontFeatures("tnum").TextColor(p.Muted)
		})
		settingsRule(c, p)
		if f.ContentMaxWidth <= 0 {
			f.ContentMaxWidth = a.contentMaxWidthSetting()
		}
		settingsRow(c, p, tx.InterfaceContentWidth(), tx.InterfaceContentWidthDesc(), func() {
			ui.StepSlider(c.Key("typo-content-width"), &f.ContentMaxWidth, minContentMaxWidth, maxContentMaxWidth, stepContentMaxWidth).
				Width(148).Label(tx.InterfaceContentWidth()).OnChange(a.preferencesChanged)
			ui.Text(c, a.contentWidthDisplay(tx)).Width(44).TextAlign(ui.End).FontSize(12.5).FontFeatures("tnum").TextColor(p.Muted)
			decBtn := settingsButton(c, "typo-width-dec", p, "−").
				Label(tx.ContentWidthNarrower()).
				Disabled(f.ContentMaxWidth <= minContentMaxWidth)
			if f.ContentMaxWidth <= minContentMaxWidth {
				decBtn.Opacity(0.45)
			}
			decBtn.OnClick(func() { a.stepContentWidth(-stepContentMaxWidth) })
			incBtn := settingsButton(c, "typo-width-inc", p, "+").
				Label(tx.ContentWidthWider()).
				Disabled(f.ContentMaxWidth >= maxContentMaxWidth)
			if f.ContentMaxWidth >= maxContentMaxWidth {
				incBtn.Opacity(0.45)
			}
			incBtn.OnClick(func() { a.stepContentWidth(stepContentMaxWidth) })
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.InterfaceTextSize(), tx.InterfaceTextSizeDesc(), func() {
			ui.NumberInput(c.Key("typo-font-size"), &f.FontSize, 12, 20, 1).
				Width(104).Label(tx.InterfaceTextSize()).OnChange(a.preferencesChanged)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.TypographyLineHeight(), tx.TypographyLineHeightDesc(), func() {
			ui.NumberInput(c.Key("typo-line-height"), &f.LineHeight, 1.2, 2.0, 0.05).
				Width(104).Label(tx.TypographyLineHeight()).OnChange(a.preferencesChanged)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.InterfaceSidebarTextSize(), "", func() {
			ui.StepSlider(c.Key("typo-sidebar-text"), &f.SidebarText, 13, 20, 1).Width(160).Label(tx.InterfaceSidebarTextSize()).OnChange(a.preferencesChanged)
			label := tx.SidebarTextSystem()
			if f.SidebarText > 13 {
				label = fmt.Sprintf("%.0f", f.SidebarText)
			}
			ui.Text(c, label).Width(48).TextAlign(ui.End).FontSize(12.5).TextColor(p.Muted)
		})
	})
}

func (a *app) typographySettingsPreviewCard(c *ui.Context, p uiPalette, _ ui.Color, tx locales.Messages) {
	t := c.Theme()
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	uiFont := a.uiFontFamily()
	monoFont := a.monoFontFamily()
	bodySize := a.contentFontSize()
	lineH := a.proseLineHeight()
	zoomPct := a.resolvedUIZoom() * 100

	ui.Column(c.Key("typography-settings-preview")).
		FillWidth().Radius(12).Padding(14, 16).Gap(10).
		Background(p.Canvas).Border(1, p.BorderStrong).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tx.TypographyPreviewTitle()).FontSize(11.5).FontWeight(500).TextColor(p.Muted).Grow(1).SingleLine()
			fontTag := uiFont
			if fontTag == "" {
				fontTag = tx.TypographyUIFontSystem()
			}
			ui.Text(c, fontTag).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(0)
		})

		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			bubble := ui.Box(c).MaxWidthPercent(84).Padding(8, 13).Radius(12).Background(surf.UserBubbleBg)
			bubble.Children(func() {
				txt := ui.Text(c, tx.TypographyPreviewUserSample()).FontSize(bodySize).LineHeight(lineH).TextColor(p.Text)
				if uiFont != "" {
					txt.Font(uiFont)
				}
			})
		})

		assistantTxt := ui.Text(c, tx.TypographyPreviewAssistantSample()).FontSize(bodySize).LineHeight(lineH).TextColor(p.Text)
		if uiFont != "" {
			assistantTxt.Font(uiFont)
		}

		ui.Box(c).FillWidth().Padding(6, 10).Radius(6).Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
			widthTag := a.contentWidthDisplay(tx)
			if a.contentMaxWidthSetting() < maxContentMaxWidth {
				widthTag += "pt"
			}
			sample := fmt.Sprintf("font=%dpt · line=%.2f · scale=%.0f%% · width=%s", int(bodySize), lineH, zoomPct, widthTag)
			ui.Text(c, sample).Font(monoFont).FontSize(a.scaledCardMonoFont(12)).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().Ellipsis("…")
		})
	})
}
