package answerview

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// noteCut tells Warn whether el, a single line of text, is narrower than its
// text, so that the text shows cut short.
func (v View) noteCut(el ui.Element, what, text string, size float32, weight s.Weight) {
	if v.Warn == nil || strings.TrimSpace(text) == "" {
		return
	}
	about := fmt.Sprintf("%s %q is cut off at this width; make it shorter.", what, text)
	room, whole := el.Size(), measure(text, size, weight)
	ui.Watch(func() bool {
		w := room.Get().Width
		return w > 1 && whole > w+0.5
	}, func(cut, _ bool) { v.Warn(about, cut) })
	ui.OnCleanup(func() { v.Warn(about, false) })
}

// measure is how wide text set at size and weight is, as drawn.
func measure(text string, size float32, weight s.Weight) float32 {
	return ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(weight)), 0).Width
}

// longestWordWidth is how wide the widest word of text is, as drawn.
func longestWordWidth(text string, size float32, weight s.Weight) float32 {
	w := float32(0)
	for _, word := range strings.Fields(text) {
		w = max(w, measure(word, size, weight))
	}
	return w
}

// tone is the color of a tone, by any of its names.
func (v View) tone(name string) s.Color {
	pick := func(dark, light s.Color) s.Color {
		if v.T.Dark {
			return dark
		}
		return light
	}
	switch normalizeTone(name) {
	case "positive":
		return pick(s.RGB(64, 201, 119), s.RGB(0, 152, 60))
	case "negative":
		return pick(s.RGB(255, 103, 100), s.RGB(216, 44, 40))
	case "warn":
		return pick(s.RGB(255, 210, 64), s.RGB(184, 120, 0))
	case "accent":
		return v.P.Accent
	}
	return v.P.Muted
}

// toneOr is the color of a tone, other without one.
func (v View) toneOr(name string, other s.Color) s.Color {
	if normalizeTone(name) == "neutral" {
		return other
	}
	return v.tone(name)
}

// textWidth estimates how wide text set at fontSize is, counting East
// Asian wide characters as two Latin ones. Blocks size columns and tiles
// with it before layout.
func textWidth(text string, fontSize float32) float32 {
	units := float32(0)
	for _, r := range text {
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

// blockTitle shows the title some blocks carry above them.
func (v View) blockTitle(title string) {
	if title = strings.TrimSpace(title); title != "" {
		ui.Text(title).Style(s.FontSize(v.fs(kit.FontBody)), s.FontWeight(kit.WeightStrong), s.TextColor(v.P.Text))
	}
}

// showAll shows how many rows of a long table or list the card left out, as a
// button opening the card full screen where they all show.
func (v View) showAll(label string) {
	if v.OnShowAll == nil {
		return
	}
	btn := ui.ButtonBase().Label(label).OnClick(v.OnShowAll)
	btn.Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(30)), s.Radius(8), s.Gap(6), s.Background(v.P.Text.Alpha(0.03)),
		kit.Hovered(s.Background(v.P.Text.Alpha(0.05))), s.Pressed(s.Background(v.P.Text.Alpha(0.08))))
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(v.fs(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.TextColor(v.P.Accent), s.SingleLine(true))
		kit.RDFullScreenIcon.StandardView(v.P.Accent)
	})
}

// visibleRows is how many of n rows the card shows: all of them full
// screen or when there are few, else the first inlineRows.
func (v View) visibleRows(n int) int {
	if v.Fullscreen || v.OnShowAll == nil || n <= inlineRowLimit {
		return n
	}
	return inlineRows
}

// drawMetricRun draws Metric siblings as one row of tiles, as a Metrics with
// their items.
func drawMetricRun(v View, run func() []answerui.Node) {
	live.From(func() (items []genui.UIBlockItem) {
		all := run()
		for i := range all {
			if blk := all[i].Block(); blk != nil {
				items = append(items, blk.Items...)
			}
		}
		return items
	}, func(items []genui.UIBlockItem) { drawMetrics(v, items) })
}

func drawMetrics(v View, items []genui.UIBlockItem) {
	if len(items) == 0 {
		return
	}
	// A tile is as wide as its widest value needs, so short figures sit
	// three or four abreast on a phone and long ones get room.
	tiles := func(size float32) {
		least := v.fs(96)
		for _, item := range items {
			// Tabular figures run a little wider than the measured text.
			least = max(least, measure(item.Value, size, kit.WeightStrong)*1.05+26)
		}
		least = min(least, v.fs(220))
		const gap = 8
		ui.Box().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gap), s.Columns(func() s.TrackList {
			return s.Repeat(gridColumns(v.Width(), least, gap, len(items)), s.Fr(1))
		})).Children(func() {
			for _, item := range items {
				v.metric(item, size)
			}
		})
	}
	if !v.Fullscreen {
		tiles(v.fs(kit.FontTitle))
		return
	}
	ui.DynamicOn(v.compact, func(compact bool) {
		if compact {
			tiles(v.fs(kit.FontTitle))
		} else {
			tiles(v.fs(kit.FontDisplay))
		}
	})
}

// metric draws one figure, its value set at size.
func (v View) metric(item genui.UIBlockItem, size float32) {
	ui.Column().Style(s.MinWidth(0), s.Padding(10, 12), s.Radius(10), s.Background(v.tile()), s.BorderWidth(0.5), s.BorderColor(v.Tones.CardBorder), s.Gap(3)).Children(func() {
		if item.Label != "" {
			ui.Text(item.Label).Style(s.FontSize(v.fs(kit.FontLabel)), s.TextColor(v.Tones.Secondary), s.MaxLines(2))
		}
		value := ui.Text(item.Value).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(v.P.Text), s.SingleLine(true))
		v.noteCut(value, "The Metric value", item.Value, size, kit.WeightStrong)
		if item.Delta != "" {
			v.pill(item.Delta, v.toneOr(item.Tone, v.Tones.Secondary)).Style(s.FontFeatures("tnum"), s.AlignSelf(s.Start))
		}
	})
}

// labelValue is one labeled value of a list or a comparison.
type labelValue struct {
	Label, Sub, Value, Tone string
	// Badge and Status are pills before the value.
	Badge, Status string
	FontSize      float32
}

// pill shows a word or two on a tint of col.
func (v View) pill(text string, col s.Color) ui.Element {
	return pill(text, v.fs(kit.FontCaption), col, col.Alpha(0.12), 6)
}

// itemEnd shows what a list's item has besides its title and subtitle, at the
// end of its row: the badge, the status in col, then the value, by draw. They
// wrap where the row runs short, so that none is left out.
func (v View) itemEnd(badge, status string, col s.Color, draw func()) {
	badge, status = strings.TrimSpace(badge), strings.TrimSpace(status)
	if badge == "" && status == "" {
		draw()
		return
	}
	ui.Row().Style(s.Wrap(true), s.Gap(6), s.Justify(s.End), s.Shrink(1), s.MinWidth(0), s.MaxWidth(s.Percent(62))).Children(func() {
		if badge != "" {
			v.pill(badge, v.Tones.Secondary)
		}
		if status != "" {
			v.pill(status, col)
		}
		draw()
	})
}

// labelValue shows a label and its value on one row: the label takes the room
// the value leaves, never breaking inside a word, and a long value wraps at the
// end instead of pushing the label out of the card.
func (v View) labelValue(lv labelValue) {
	least := min(longestWordWidth(lv.Label, lv.FontSize, kit.WeightRegular)+1, v.fs(120))
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(12), s.Align(s.Start), s.FontSize(lv.FontSize)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(least), s.Gap(1)).Children(func() {
			ui.Text(lv.Label).Style(s.TextColor(v.Tones.Secondary))
			if lv.Sub != "" {
				ui.Text(lv.Sub).Style(s.FontSize(kit.Smaller(lv.FontSize)), s.TextColor(v.Tones.Tertiary))
			}
		})
		v.itemEnd(lv.Badge, lv.Status, v.toneOr(lv.Tone, v.P.Accent), func() {
			if lv.Value == "" {
				return
			}
			// Beside pills the value takes the width of the end they share.
			widest := s.Percent(62)
			if lv.Badge != "" || lv.Status != "" {
				widest = s.Percent(100)
			}
			value := ui.Text(lv.Value).Style(s.FontWeight(kit.WeightMedium), s.TextAlign(s.End), s.Shrink(1), s.MinWidth(0), s.MaxWidth(widest))
			// A status takes the tone, and the value stays plain.
			if normalizeTone(lv.Tone) != "neutral" && lv.Status == "" {
				col := v.tone(lv.Tone)
				value.Style(s.Padding(2, 7), s.Radius(5), s.Background(col.Alpha(0.12)), s.TextColor(col))
			} else {
				value.Style(s.FontFeatures("tnum"), s.TextColor(v.P.Text))
			}
		})
	})
}

// itemValue is the value of a timeline's or a checklist's item.
func (v View) itemValue(value string) func() {
	return func() {
		if value := strings.TrimSpace(value); value != "" {
			ui.Text(value).Style(s.FontSize(v.fs(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"),
				s.TextColor(v.Tones.Secondary), s.TextAlign(s.End), s.Shrink(1), s.MinWidth(0))
		}
	}
}

func (v View) subtitle(text string) {
	if text != "" {
		ui.Text(text).Style(s.FontSize(v.fs(kit.FontLabel)), s.TextColor(v.Tones.Secondary))
	}
}

func (d part) list(blk genui.UIBlock) {
	shown := d.visibleRows(len(blk.Items))
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		d.blockTitle(blk.Title)
		for i, item := range blk.Items[:shown] {
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = strings.TrimSpace(item.Label)
			}
			switch blk.Variant {
			case "timeline":
				d.timelineItem(title, item, i == shown-1)
			case "checklist":
				d.checklistItem(fmt.Sprintf("%s-chk-%d", d.name, i), title, item)
			default:
				if i > 0 {
					d.hairline()
				}
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8, 2)).Children(func() {
					d.labelValue(labelValue{
						Label: title, Sub: item.Subtitle, Value: item.Value, Tone: item.Tone,
						Badge: item.Badge, Status: item.Status, FontSize: d.fs(kit.FontBody),
					})
				})
			}
		}
		if shown < len(blk.Items) {
			ui.Box().Style(s.Height(6))
			d.showAll(d.Tx.AgentCardShowAllItemsFmt(len(blk.Items)))
		}
	})
}

func (v View) hairline() {
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(v.Tones.CardBorder))
}

func (v View) timelineItem(title string, item genui.UIBlockItem, last bool) {
	col := v.toneOr(item.Tone, v.P.Accent)
	status, badge := item.Status, item.Badge
	if strings.TrimSpace(status) == "" {
		// Alone, either takes the color of the item's dot.
		status, badge = badge, ""
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		ui.Column().Style(s.Width(14), s.NoShrink(true), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Height(5))
			kit.RenderStatusDot(8, col)
			if !last {
				ui.Box().Style(s.Width(1.5), s.Grow(1), s.MinHeight(12), s.Background(v.Tones.CardBorder))
			}
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.PaddingBottom(12), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Start)).Children(func() {
				ui.Text(title).Style(s.FontSize(v.fs(kit.FontBody)), s.FontWeight(kit.WeightMedium), s.TextColor(v.P.Text), s.Grow(1), s.Basis(0), s.MinWidth(0))
				v.itemEnd(badge, status, col, v.itemValue(item.Value))
			})
			v.subtitle(item.Subtitle)
		})
	})
}

func (v View) checklistItem(key, title string, item genui.UIBlockItem) {
	on := valueOf(v.State, key, item.Checked, func() (bool, bool) { return item.Checked, true })
	btn := ui.ButtonBase().Label(title).Role(ui.RoleCheckBox).Checked(on.Get).OnClick(func() {
		on.Set(!on.Peek())
		kit.PlayTouchHapticSelection()
	})
	btn.Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 4), s.Radius(7), s.Gap(10), s.Align(s.Start),
		kit.Hovered(s.Background(v.P.Text.Alpha(0.04))), s.Pressed(s.Background(v.P.Text.Alpha(0.06))))
	if v.Touch {
		btn.Style(s.PaddingY(11), s.MinHeight(kit.MinTouchTarget))
	}
	btn.Children(func() {
		v.checkMark(on.Get, v.Tones.CardBorder.Alpha(1), s.Transparent, func() {
			ui.Text("✓").Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(white))
		})
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(s.FontSize(v.fs(kit.FontBody)), s.TextColor(v.P.Text), s.When(on.Get, s.TextColor(v.Tones.Secondary), s.Strikethrough(true)))
			v.subtitle(item.Subtitle)
		})
		v.itemEnd(item.Badge, item.Status, v.toneOr(item.Tone, v.P.Accent), v.itemValue(item.Value))
	})
}

func drawComparison(v View, blk genui.UIBlock) {
	const gap = 8
	n := float32(len(blk.Compare))
	// Side by side only while each option keeps a readable width: its
	// labels whole and its values on a line or two.
	ui.DynamicOn(func() bool { return n > 1 && v.Width() >= n*v.fs(210)+(n-1)*gap }, func(beside bool) {
		way, cell := s.Vertical, s.Width(s.Fill)
		if beside {
			way, cell = s.Horizontal, s.Of(s.Grow(1), s.Basis(0))
		}
		ui.Box().Style(s.Direction(way), s.Width(s.Fill), s.MinWidth(0), s.Gap(gap)).Children(func() {
			for _, option := range blk.Compare {
				v.compared(option, cell)
			}
		})
	})
}

func (v View) compared(option genui.UICompareColumn, cell s.Attr) {
	edge, line, fill := v.Tones.CardBorder, float32(0.5), v.P.Text.Alpha(0.03)
	badge, tint := v.Tones.Secondary, v.P.Text.Alpha(0.08)
	if option.Recommended {
		edge, line, fill = v.P.Accent.Alpha(0.65), 1, v.P.Accent.Alpha(0.05)
		badge, tint = v.P.Accent, v.P.Accent.Alpha(0.14)
	}
	ui.Column().Style(cell, s.MinWidth(0), s.Padding(10, 12), s.Radius(10), s.BorderWidth(line), s.BorderColor(edge), s.Background(fill), s.Gap(7)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Start)).Children(func() {
			ui.Text(option.Title).Style(s.FontSize(v.fs(kit.FontReading)), s.FontWeight(kit.WeightStrong), s.TextColor(v.P.Text), s.Grow(1), s.Basis(0), s.MinWidth(0))
			if option.Badge != "" {
				pill(option.Badge, v.fs(kit.FontCaption), badge, tint, 6)
			}
		})
		for _, kv := range option.Rows {
			v.hairline()
			v.labelValue(labelValue{Label: kv.Label, Value: kv.Value, FontSize: v.fs(kit.FontLabel)})
		}
	})
}

// callout draws a Callout: its text as the block's body, or, when it holds
// components, those inside its frame.
func (d part) callout(blk genui.UIBlock) {
	const line, bar, pad = 0.5, 3, 12
	tone := d.toneOr(blk.Tone, d.P.Accent)
	rich := live.Of(func() bool {
		all := d.children()
		for i := range all {
			if !all[i].IsText() {
				return true
			}
		}
		return false
	})
	words := func() string {
		blk := d.now().Block()
		if blk == nil {
			return ""
		}
		if body := strings.TrimSpace(blk.Body); body != "" {
			return body
		}
		return strings.TrimSpace(blk.Text)
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(9), s.Background(tone.Alpha(0.08)), s.BorderWidth(line), s.BorderColor(tone.Alpha(0.24)),
		s.Overflow(s.Clip), s.Align(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(bar), s.NoShrink(true), s.Background(tone))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(10, pad), s.Gap(3), s.When(rich, s.Gap(6))).Children(func() {
			d.blockTitle(blk.Title)
			ui.Show(rich, func() {
				drawChildren(d.within(func() float32 { return d.Width() - bar - 2*(pad+line) }), d.children, d.name, d.depth+1)
			}, func() {
				live.From(words, func(body string) {
					if body != "" {
						drawInline(d.within(d.Width), body, textLook{size: d.fs(kit.FontBody), color: d.P.Text.Alpha(0.88), lineHeight: 1.45})
					}
				})
			})
		})
	})
}

func drawActions(v View, blk genui.UIBlock) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(8)).Children(func() {
		for _, item := range blk.Items {
			v.action(item)
		}
	})
}

// action is a button that fills the composer, or copies.
func (v View) action(item genui.UIBlockItem) {
	h, size := v.buttonHeight(30), v.fs(kit.FontBody)
	primary := strings.EqualFold(strings.TrimSpace(item.Style), "primary")
	variant := ""
	if primary {
		variant = "primary"
	}
	look, fg := v.buttonLook(variant)
	copied, copy := kit.CopySays()
	label := func() string {
		if copied() {
			return v.Tx.AgentCardCopied()
		}
		return item.Label
	}
	btn := ui.ButtonBase().Label(label).OnClick(func() {
		if prompt := strings.TrimSpace(item.Prompt); prompt != "" {
			v.Host.FollowUp(prompt)
			return
		}
		if item.CopyText != "" {
			copy(item.CopyText)
		}
	})
	btn.Style(s.Height(h), s.Padding(0, 14), s.Radius(min(h/2, 9)), s.MinWidth(0), look, live.Style(func() s.Attr {
		switch {
		case !v.compact():
			return s.NoShrink(true)
		case primary:
			// The main action of a phone card spans its width.
			return s.Width(s.Fill)
		}
		// The others fill the rows they wrap onto, alone or side by side,
		// rather than leaving ragged gaps.
		return s.Of(s.Basis(measure(label(), size, kit.WeightMedium)+30), s.Grow(1))
	}))
	btn.Children(func() {
		ui.DynamicOn(label, func(label string) { v.buttonWord("The action", label, size, fg) })
	})
}
