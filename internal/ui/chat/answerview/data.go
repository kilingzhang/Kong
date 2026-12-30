package answerview

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
)

// noteCut tells Warn that el, a single line of text drawn last frame, is
// narrower than its text, so the text shows cut short.
func (v View) noteCut(c *ui.Context, el ui.Element, what, text string, size float32, weight int) {
	if v.Warn == nil || strings.TrimSpace(text) == "" {
		return
	}
	if w := el.Bounds().W; w > 1 && measure(c, text, size, weight) > w+0.5 {
		v.Warn(fmt.Sprintf("%s %q is cut off at this width; make it shorter.", what, text))
	}
}

// measure is how wide text set at size and weight is, as drawn.
func measure(c *ui.Context, text string, size float32, weight int) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Weight: weight})
	return w
}

// longestWordWidth is how wide the widest word of text is, as drawn.
func longestWordWidth(c *ui.Context, text string, size float32, weight int) float32 {
	w := float32(0)
	for _, word := range strings.Fields(text) {
		w = max(w, measure(c, word, size, weight))
	}
	return w
}

// toneColor is the color of a tone, by any of its names.
func toneColor(t *ui.Theme, p kit.Palette, tone string) ui.Color {
	switch normalizeTone(tone) {
	case "positive":
		if t != nil && t.Dark {
			return ui.RGB(64, 201, 119)
		}
		return ui.RGB(0, 152, 60)
	case "negative":
		if t != nil && t.Dark {
			return ui.RGB(255, 103, 100)
		}
		return ui.RGB(216, 44, 40)
	case "warn":
		if t != nil && t.Dark {
			return ui.RGB(255, 210, 64)
		}
		return ui.RGB(184, 120, 0)
	case "accent":
		return p.Accent
	default:
		return p.Muted
	}
}

func chartSeriesColor(t *ui.Theme, p kit.Palette, tone string, idx int) ui.Color {
	if normalizeTone(tone) != "neutral" {
		return toneColor(t, p, tone)
	}
	switch idx % 6 {
	case 0:
		return p.Accent
	case 1:
		return toneColor(t, p, "positive")
	case 2:
		return toneColor(t, p, "warn")
	case 3:
		if t != nil && t.Dark {
			return ui.RGB(173, 123, 249)
		}
		return ui.RGB(146, 79, 247)
	case 4:
		return toneColor(t, p, "negative")
	default:
		if t != nil && t.Dark {
			return ui.RGB(100, 210, 255)
		}
		return ui.RGB(0, 136, 204)
	}
}

// textWidth estimates how wide text set at fontSize is, counting East
// Asian wide characters as two Latin ones. Blocks size columns and tiles
// with it before layout.
func textWidth(s string, fontSize float32) float32 {
	units := float32(0)
	for _, r := range s {
		switch {
		case r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) ||
			(r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe30 && r <= 0xfe4f) || (r >= 0xff00 && r <= 0xff60) ||
			(r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd)):
			units += 1.0
		case r == ' ':
			units += 0.28
		case r >= '0' && r <= '9':
			units += 0.58
		case strings.ContainsRune("ilj.,:;'|!", r):
			units += 0.3
		case r >= 'A' && r <= 'Z', strings.ContainsRune("mwMW%@", r):
			units += 0.68
		default:
			units += 0.55
		}
	}
	return units * fontSize
}

// gridColumns is how many columns of items at least minW wide fit in
// width, balanced so the last row is not left with a lone item.
func gridColumns(width, minW, gap float32, n int) int {
	if n <= 1 {
		return 1
	}
	cols := int((width + gap) / (minW + gap))
	cols = max(1, min(cols, n))
	rows := (n + cols - 1) / cols
	return (n + rows - 1) / rows
}

// drawBlockTitle shows the title some blocks carry above them.
func drawBlockTitle(c *ui.Context, ctx View, title string) {
	if title = strings.TrimSpace(title); title != "" {
		ui.Text(c, title).FontSize(ctx.fs(kit.FontBody)).FontWeight(kit.WeightStrong).TextColor(ctx.P.Text)
	}
}

// drawShowAll shows how many rows of a long table or list the card
// left out, as a button opening the card full screen where they all show.
func drawShowAll(c *ui.Context, ctx View, key, label string) {
	if ctx.OnShowAll == nil {
		return
	}
	btn := ui.ButtonBase(c.Key(key)).FillWidth().Height(ctx.Host.ControlSize(c, 30)).
		Radius(8).Center().Gap(6).Row().Label(label)
	switch {
	case btn.Pressed():
		btn.Background(ctx.P.Text.Alpha(0.08))
	case kit.TouchHover(c, btn):
		btn.Background(ctx.P.Text.Alpha(0.05))
	default:
		btn.Background(ctx.P.Text.Alpha(0.03))
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(ctx.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).TextColor(ctx.P.Accent).SingleLine()
		kit.RDFullScreenIcon.StandardView(c, ctx.P.Accent)
	})
	btn.OnClick(ctx.OnShowAll)
}

// visibleRows is how many of n rows the card shows: all of them full
// screen or when there are few, else the first inlineRows.
func visibleRows(ctx View, n int) int {
	if ctx.Fullscreen || ctx.OnShowAll == nil || n <= inlineRowLimit {
		return n
	}
	return inlineRows
}

func drawMetricsBlock(c *ui.Context, ctx View, keys blockKeys, blk genui.UIBlock) {
	valueSize := ctx.fs(kit.FontTitle)
	if ctx.Fullscreen && !ctx.compact() {
		valueSize = ctx.fs(kit.FontDisplay)
	}
	// A tile is as wide as its widest value needs, so short figures sit
	// three or four abreast on a phone and long ones get room.
	minTile := ctx.fs(96)
	for _, item := range blk.Items {
		// Tabular figures run a little wider than the measured text.
		minTile = max(minTile, measure(c, item.Value, valueSize, kit.WeightStrong)*1.05+26)
	}
	minTile = min(minTile, ctx.fs(220))
	const gap = 8
	cols := gridColumns(ctx.Width, minTile, gap, len(blk.Items))
	tileBg := ctx.P.Text.Alpha(0.035)
	if ctx.T != nil && ctx.T.Dark {
		tileBg = ctx.P.Text.Alpha(0.055)
	}
	grid := ui.Grid(c.Key(keys.el("-metrics"))).FillWidth().MinWidth(0).Columns(cols).Gap(gap)
	grid.Children(func() {
		for idx, item := range blk.Items {
			tile := ui.Column(c.Key(fmt.Sprintf("%s-m-%d", keys.Elem, idx))).MinWidth(0).
				Padding(10, 12).Radius(10).Background(tileBg).Border(0.5, ctx.Tones.CardBorder).Gap(3)
			tile.Children(func() {
				if item.Label != "" {
					ui.Text(c, item.Label).FontSize(ctx.fs(kit.FontLabel)).TextColor(ctx.Tones.Secondary).MaxLines(2)
				}
				value := ui.Text(c, item.Value).FontSize(valueSize).FontWeight(kit.WeightStrong).FontFeatures("tnum").
					TextColor(ctx.P.Text).SingleLine().Ellipsis("…")
				ctx.noteCut(c, value, "The Metric value", item.Value, valueSize, kit.WeightStrong)
				if item.Delta != "" {
					deltaColor := toneColor(ctx.T, ctx.P, item.Tone)
					if normalizeTone(item.Tone) == "neutral" {
						deltaColor = ctx.Tones.Secondary
					}
					ui.Row(c.Key(fmt.Sprintf("%s-d-%d", keys.Elem, idx))).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Padding(1, 6).Radius(5).Background(deltaColor.Alpha(0.12)).Children(func() {
							ui.Text(c, item.Delta).FontSize(ctx.fs(kit.FontCaption)).FontWeight(kit.WeightMedium).FontFeatures("tnum").
								TextColor(deltaColor).SingleLine()
						})
					})
				}
			})
		}
	})
}

// labelValue is one labeled value of a list or a comparison.
type labelValue struct {
	Key, Label, Sub, Value, Tone string
	// Badge and Status are pills before the value.
	Badge, Status string
	FontSize      float32
}

// drawPill shows a word or two on a tint of col.
func drawPill(c *ui.Context, ctx View, text string, col ui.Color) {
	ui.Box(c).Padding(1, 6).Radius(5).Shrink(0).Background(col.Alpha(0.12)).Children(func() {
		ui.Text(c, text).FontSize(ctx.fs(kit.FontCaption)).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
	})
}

// drawItemEnd shows what a list's item has besides its title and subtitle,
// at the end of its row: the badge, the status in col, then the value, by
// draw. They wrap where the row runs short, so that none is left out.
func drawItemEnd(c *ui.Context, ctx View, badge, status string, col ui.Color, draw func()) {
	badge, status = strings.TrimSpace(badge), strings.TrimSpace(status)
	if badge == "" && status == "" {
		if draw != nil {
			draw()
		}
		return
	}
	ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).MaxWidthPercent(62).Children(func() {
		if badge != "" {
			drawPill(c, ctx, badge, ctx.Tones.Secondary)
		}
		if status != "" {
			drawPill(c, ctx, status, col)
		}
		if draw != nil {
			draw()
		}
	})
}

// toneOrAccent is the color of a tone, the accent without one.
func toneOrAccent(ctx View, tone string) ui.Color {
	if normalizeTone(tone) == "neutral" {
		return ctx.P.Accent
	}
	return toneColor(ctx.T, ctx.P, tone)
}

// drawLabelValue shows a label and its value on one row: the label
// takes the room the value leaves, never breaking inside a word, and a long
// value wraps at the end instead of pushing the label out of the card.
func drawLabelValue(c *ui.Context, ctx View, lv labelValue) {
	label, sub, value, tone, fontSize := lv.Label, lv.Sub, lv.Value, lv.Tone, lv.FontSize
	labelMin := min(longestWordWidth(c, label, fontSize, kit.WeightRegular)+1, ctx.fs(120))
	ui.Row(c.Key(lv.Key)).FillWidth().MinWidth(0).Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(labelMin).Gap(1).Children(func() {
			ui.Text(c, label).FontSize(fontSize).TextColor(ctx.Tones.Secondary)
			if sub != "" {
				ui.Text(c, sub).FontSize(kit.Smaller(fontSize)).TextColor(ctx.Tones.Tertiary)
			}
		})
		// Beside pills the value takes the width of the end they share.
		maxWidth := float32(62)
		if lv.Badge != "" || lv.Status != "" {
			maxWidth = 100
		}
		var draw func()
		switch {
		case value == "":
		case normalizeTone(tone) != "neutral" && lv.Status == "":
			draw = func() {
				colr := toneColor(ctx.T, ctx.P, tone)
				ui.Box(c).Padding(2, 7).Radius(5).Background(colr.Alpha(0.12)).Shrink(1).MinWidth(0).
					MaxWidthPercent(maxWidth).Children(func() {
					ui.Text(c, value).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(colr).TextAlign(ui.End)
				})
			}
		default:
			// A status takes the tone, and the value stays plain.
			draw = func() {
				ui.Text(c, value).FontSize(fontSize).FontWeight(kit.WeightMedium).FontFeatures("tnum").
					TextColor(ctx.P.Text).TextAlign(ui.End).Shrink(1).MinWidth(0).MaxWidthPercent(maxWidth)
			}
		}
		drawItemEnd(c, ctx, lv.Badge, lv.Status, toneOrAccent(ctx, tone), draw)
	})
}

// drawItemValue is the value of a timeline's or a checklist's item, nil
// without one.
func drawItemValue(c *ui.Context, ctx View, value string) func() {
	if value = strings.TrimSpace(value); value == "" {
		return nil
	}
	return func() {
		ui.Text(c, value).FontSize(ctx.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).FontFeatures("tnum").
			TextColor(ctx.Tones.Secondary).TextAlign(ui.End).Shrink(1).MinWidth(0)
	}
}

func drawListBlock(c *ui.Context, ctx View, keys blockKeys, blk genui.UIBlock) {
	shown := visibleRows(ctx, len(blk.Items))
	col := ui.Column(c.Key(keys.el("-list"))).FillWidth().MinWidth(0).Gap(0)
	col.Children(func() {
		drawBlockTitle(c, ctx, blk.Title)
		for idx, item := range blk.Items[:shown] {
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = strings.TrimSpace(item.Label)
			}
			switch blk.Variant {
			case "timeline":
				drawTimelineItem(c, ctx, keys, idx, idx == shown-1, title, item)
			case "checklist":
				drawChecklistItem(c, ctx, keys, idx, title, item)
			default:
				if idx > 0 {
					ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
				}
				ui.Box(c.Key(fmt.Sprintf("%s-kvp-%d", keys.Elem, idx))).FillWidth().MinWidth(0).Padding(8, 2).Children(func() {
					drawLabelValue(c, ctx, labelValue{
						Key: fmt.Sprintf("%s-kv-%d", keys.Elem, idx), Label: title,
						Sub: item.Subtitle, Value: item.Value, Tone: item.Tone, Badge: item.Badge, Status: item.Status,
						FontSize: ctx.fs(kit.FontBody),
					})
				})
			}
		}
		if shown < len(blk.Items) {
			ui.Box(c).Height(6)
			drawShowAll(c, ctx, keys.el("-all"), ctx.Tx.AgentCardShowAllItemsFmt(len(blk.Items)))
		}
	})
}

func drawTimelineItem(c *ui.Context, ctx View, keys blockKeys, idx int, last bool, title string, item genui.UIBlockItem) {
	dotColor := toneOrAccent(ctx, item.Tone)
	status, badge := item.Status, item.Badge
	if strings.TrimSpace(status) == "" {
		// Alone, either takes the color of the item's dot.
		status, badge = badge, ""
	}
	ui.Row(c.Key(fmt.Sprintf("%s-tl-%d", keys.Elem, idx))).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(14).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Height(5)
			ui.Box(c).Size(8, 8).Radius(4).Background(dotColor)
			if !last {
				ui.Box(c).Width(1.5).Grow(1).MinHeight(12).Background(ctx.Tones.CardBorder)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, 12, 0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
				ui.Text(c, title).FontSize(ctx.fs(kit.FontBody)).FontWeight(kit.WeightMedium).TextColor(ctx.P.Text).Grow(1).Basis(0).MinWidth(0)
				drawItemEnd(c, ctx, badge, status, dotColor, drawItemValue(c, ctx, item.Value))
			})
			if item.Subtitle != "" {
				ui.Text(c, item.Subtitle).FontSize(ctx.fs(kit.FontLabel)).TextColor(ctx.Tones.Secondary)
			}
		})
	})
}

func drawChecklistItem(c *ui.Context, ctx View, keys blockKeys, idx int, title string, item genui.UIBlockItem) {
	stateKey := fmt.Sprintf("%s-chk-%d", keys.State, idx)
	checked := ctx.State.isChecked(stateKey, item.Checked)
	padY := float32(6)
	if ctx.Touch {
		padY = 11
	}
	btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-chk-%d", keys.Elem, idx))).FillWidth().MinWidth(0).
		Padding(padY, 4).Radius(7).AlignItems(ui.Center).Label(title).Role(ui.RoleCheckBox).Checked(checked)
	if ctx.Touch {
		btn.MinHeight(kit.MinTouchTarget)
	}
	if btn.Pressed() {
		btn.Background(ctx.P.Text.Alpha(0.06))
	} else if kit.TouchHover(c, btn) {
		btn.Background(ctx.P.Text.Alpha(0.04))
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Start).Children(func() {
			checkBox := ui.Box(c).Size(17, 17).Radius(5).Border(1, ctx.Tones.CardBorder.Alpha(1)).Center().Shrink(0)
			if checked {
				checkBox.Border(1, ctx.P.Accent).Background(ctx.P.Accent)
			}
			checkBox.Children(func() {
				if checked {
					ui.Text(c, "✓").FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ui.RGB(255, 255, 255))
				}
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
				txt := ui.Text(c, title).FontSize(ctx.fs(kit.FontBody))
				if checked {
					txt.TextColor(ctx.Tones.Secondary).Strikethrough()
				} else {
					txt.TextColor(ctx.P.Text)
				}
				if item.Subtitle != "" {
					ui.Text(c, item.Subtitle).FontSize(ctx.fs(kit.FontLabel)).TextColor(ctx.Tones.Secondary)
				}
			})
			drawItemEnd(c, ctx, item.Badge, item.Status, toneOrAccent(ctx, item.Tone), drawItemValue(c, ctx, item.Value))
		})
	})
	btn.OnClick(func() {
		ctx.State.toggleChecked(stateKey, item.Checked)
		ctx.Host.HapticSelection(c)
		ctx.Host.Invalidate()
	})
}

func drawComparisonBlock(c *ui.Context, ctx View, keys blockKeys, blk genui.UIBlock) {
	const gap = 8
	n := len(blk.Compare)
	// Side by side only while each option keeps a readable width: its
	// labels whole and its values on a line or two.
	sideBySide := n > 1 && ctx.Width >= float32(n)*ctx.fs(210)+float32(n-1)*gap
	renderCols := func() {
		for idx, cmp := range blk.Compare {
			borderCol, borderW, bgCol := ctx.Tones.CardBorder, float32(0.5), ctx.P.Text.Alpha(0.03)
			if cmp.Recommended {
				borderCol, borderW, bgCol = ctx.P.Accent.Alpha(0.65), 1, ctx.P.Accent.Alpha(0.05)
			}
			card := ui.Column(c.Key(fmt.Sprintf("%s-cmp-%d", keys.Elem, idx))).Padding(10, 12).Radius(10).
				Border(borderW, borderCol).Background(bgCol).Gap(7).MinWidth(0)
			if sideBySide {
				card.Grow(1).Basis(0)
			} else {
				card.FillWidth()
			}
			card.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
					ui.Text(c, cmp.Title).FontSize(ctx.fs(kit.FontReading)).FontWeight(kit.WeightStrong).TextColor(ctx.P.Text).Grow(1).Basis(0).MinWidth(0)
					if cmp.Badge != "" {
						badgeBg, badgeFg := ctx.P.Text.Alpha(0.08), ctx.Tones.Secondary
						if cmp.Recommended {
							badgeBg, badgeFg = ctx.P.Accent.Alpha(0.14), ctx.P.Accent
						}
						ui.Box(c).Padding(1, 6).Radius(5).Background(badgeBg).Shrink(0).Children(func() {
							ui.Text(c, cmp.Badge).FontSize(ctx.fs(kit.FontCaption)).FontWeight(kit.WeightMedium).TextColor(badgeFg).SingleLine()
						})
					}
				})
				for rIdx, kv := range cmp.Rows {
					ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
					drawLabelValue(c, ctx, labelValue{
						Key:   fmt.Sprintf("%s-cr-%d-%d", keys.Elem, idx, rIdx),
						Label: kv.Label, Value: kv.Value, FontSize: ctx.fs(kit.FontLabel),
					})
				}
			})
		}
	}
	if sideBySide {
		ui.Row(c.Key(keys.el("-cmp-row"))).FillWidth().MinWidth(0).Gap(gap).AlignItems(ui.Stretch).Children(renderCols)
		return
	}
	ui.Column(c.Key(keys.el("-cmp-col"))).FillWidth().MinWidth(0).Gap(gap).Children(renderCols)
}

func drawCalloutBlock(c *ui.Context, ctx View, keys blockKeys, blk genui.UIBlock) {
	tone := toneOrAccent(ctx, blk.Tone)
	ui.Row(c.Key(keys.el("-callout"))).FillWidth().MinWidth(0).Radius(9).
		Background(tone.Alpha(0.08)).Border(0.5, tone.Alpha(0.24)).Clip().
		AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(3).Shrink(0).Background(tone)
		ui.Column(c).Grow(1).MinWidth(0).Padding(10, 12).Gap(3).Children(func() {
			if strings.TrimSpace(blk.Title) != "" {
				ui.Text(c, blk.Title).FontSize(ctx.fs(kit.FontBody)).FontWeight(kit.WeightStrong).TextColor(ctx.P.Text)
			}
			body := strings.TrimSpace(blk.Body)
			if body == "" {
				body = strings.TrimSpace(blk.Text)
			}
			if body != "" {
				drawInline(c, ctx, keys.el("-body"), body, textLook{size: ctx.fs(kit.FontBody), color: ctx.P.Text.Alpha(0.88), lineHeight: 1.45})
			}
		})
	})
}

func drawActionsBlock(c *ui.Context, ctx View, keys blockKeys, blk genui.UIBlock) {
	now := time.Now()
	btnH := ctx.Host.ControlSize(c, 30)
	fontSize := ctx.fs(kit.FontBody)
	if ctx.Scale > 1 {
		btnH = max(btnH, 30*ctx.Scale)
	}
	ui.Row(c.Key(keys.el("-actions"))).FillWidth().MinWidth(0).Wrap().Gap(8).Children(func() {
		for idx, item := range blk.Items {
			stateKey := fmt.Sprintf("%s-act-%d", keys.State, idx)
			primary := strings.EqualFold(strings.TrimSpace(item.Style), "primary")
			label := item.Label
			if item.Prompt == "" && item.CopyText != "" && ctx.State.isCopied(stateKey, now) {
				label = ctx.Tx.AgentCardCopied()
			}
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-act-%d", keys.Elem, idx))).Height(btnH).Padding(0, 14).
				Radius(min(btnH/2, 9)).Center().MinWidth(0).Label(label)
			switch {
			case ctx.compact() && primary:
				// The main action of a phone card spans its width.
				btn.FillWidth()
			case ctx.compact():
				// The others fill the rows they wrap onto, alone or
				// side by side, rather than leaving ragged gaps.
				btn.Basis(measure(c, label, fontSize, kit.WeightMedium) + 30).Grow(1)
			default:
				btn.Shrink(0)
			}
			fg := ctx.P.Text
			if primary {
				bg := ctx.P.Accent
				if btn.Pressed() {
					bg = ctx.P.Accent.Alpha(0.82)
				}
				btn.Background(bg)
				fg = ui.RGB(255, 255, 255)
			} else {
				btn.Border(0.5, ctx.Tones.CardBorder)
				switch {
				case btn.Pressed():
					btn.Background(ctx.P.Text.Alpha(0.09))
				case kit.TouchHover(c, btn):
					btn.Background(ctx.P.Text.Alpha(0.05))
				default:
					btn.Background(ctx.P.Text.Alpha(0.02))
				}
			}
			btn.Children(func() {
				txt := ui.Text(c, label).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…")
				ctx.noteCut(c, txt, "The action", label, fontSize, kit.WeightMedium)
			})
			prompt, copyText := strings.TrimSpace(item.Prompt), item.CopyText
			btn.OnClick(func() {
				if prompt != "" {
					ctx.Host.FollowUp(prompt)
					return
				}
				if copyText != "" {
					c.Services().WriteClipboard(copyText)
					ctx.State.markCopied(stateKey, time.Now())
					ctx.Host.HapticSuccess(c)
					ctx.Host.Invalidate()
				}
			})
		}
	})
}

// drawMetricRun draws Metric siblings as one row of tiles, as a Metrics with
// their items.
func drawMetricRun(c *ui.Context, ctx View, keys blockKeys, run []answerui.Node) {
	blk := genui.UIBlock{Type: "metrics"}
	for i := range run {
		if b := run[i].Block(); b != nil {
			blk.Items = append(blk.Items, b.Items...)
		}
	}
	if len(blk.Items) > 0 {
		drawMetricsBlock(c, ctx, keys, blk)
	}
}

// drawCallout draws a Callout: its text as the block's body, or, when it
// holds components, those inside its frame.
func drawCallout(c *ui.Context, ctx View, n *answerui.Node, keys blockKeys, blk genui.UIBlock, depth int) {
	rich := false
	for i := range n.Children {
		if !n.Children[i].IsText() {
			rich = true
			break
		}
	}
	if !rich {
		drawCalloutBlock(c, ctx, keys, blk)
		return
	}
	tone := toneOrAccent(ctx, blk.Tone)
	ui.Row(c.Key(keys.el("-callout"))).FillWidth().MinWidth(0).Radius(9).
		Background(tone.Alpha(0.08)).Border(0.5, tone.Alpha(0.24)).Clip().
		AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(3).Shrink(0).Background(tone)
		ui.Column(c).Grow(1).MinWidth(0).Padding(10, 12).Gap(6).Children(func() {
			if strings.TrimSpace(blk.Title) != "" {
				ui.Text(c, blk.Title).FontSize(ctx.fs(kit.FontBody)).FontWeight(kit.WeightStrong).TextColor(ctx.P.Text)
			}
			drawChildren(c, ctx.within(ctx.Width-27), n.Children, keys.State, depth+1)
		})
	})
}
