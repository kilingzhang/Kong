package chat

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// popup is the list over the box for a word that begins with @, #, $ or /. It is
// worked from the keyboard, and so comes and goes at once.
func (b composer) popup(card ui.Element) {
	open := live.Via(b.pops, func(on bool) {
		if !on {
			b.Pv.TriggerUI.putListAway()
		}
	})
	ui.PopoverBase(card, open, func(panel ui.Element) {
		ground := b.surf().PopoverBg
		ground.A = 255
		panel.Style(s.Direction(s.Vertical), s.Width(440), s.MaxWidth(s.Percent(94)), s.Padding(6, 0), s.Gap(2), s.Radius(12), s.Background(ground),
			kit.CrystalRim(b.T.Dark, kit.HighContrast(), b.P, .24, s.BoxShadow{Y: 6, Blur: 22, Color: s.RGBA(0, 0, 0, .22)}))
		panel.Children(func() {
			live.From(func() string { return b.Pv.TriggerUI.trig.Kind }, b.popupList)
		})
	}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6, EdgeMargin: 8})
}

// popupWords are the title of the list, and what it says when it is empty.
func (b composer) popupWords(kind string) (title, none string) {
	tx := b.Tx
	switch {
	case kind == "#":
		return tx.IssuesTitle(), tx.IssuesNoneOpen()
	case kind == "$":
		return tx.AgentSkillHeader(), tx.AgentSkillEmpty()
	case kind == "/":
		return tx.AgentSlashHeader(), ""
	case b.Bot:
		return tx.BotsMentionHeader(), tx.BotsMentionEmpty()
	}
	return tx.AgentMentionHeader(), tx.AgentMentionEmpty()
}

func (b composer) popupList(kind string) {
	st, tones := &b.Pv.TriggerUI, b.Tones
	title, none := b.popupWords(kind)
	ui.Row().Style(s.Width(s.Fill), s.Padding(3, 12, 4, 12), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(title).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.SingleLine(true))
		if !kit.UsesTouchControls() {
			return
		}
		shut := ui.ButtonBase().Key("composer-trigger-close").KeepFocus().Label(b.Tx.NotifDismiss()).Tooltip(b.Tx.NotifDismiss()).
			Style(s.Width(38), s.Height(38), s.Radius(8), s.NoShrink(true), s.Pressed(s.Background(b.P.Pressed)))
		kit.ApplyTouchPressScale(shut, .92, kit.MotionContextDisabled())
		shut.Children(func() { kit.CloseIcon.StandardView(tones.Secondary) })
		shut.OnClick(func() {
			kit.PlayTouchHapticLight()
			st.putListAway()
		})
	})
	rowH := float32(30)
	if kit.UsesTouchControls() {
		rowH = 44
	}
	most := live.Of(func() float32 {
		vp := b.now.View
		if room := vp.WindowH - vp.SafeTop - vp.SafeBottom - b.Pv.ComposerH - 64; room > 0 {
			return min(240, max(110, room))
		}
		return 220
	})
	// The list keeps its height while files are looked up, however few of those
	// it knows match the letters typed.
	kept := live.Of(func() float32 {
		if kind == "@" && st.files.loading {
			return min(most(), (rowH+1)*float32(st.rows))
		}
		return 0
	})
	live.Show(func() bool { return len(st.items) > 0 }, func() {
		ui.ScrollView().Key("composer-trigger-scroll").Style(s.Width(s.Fill), s.MinHeight(kept), s.MaxHeight(most), s.PaddingX(5)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(1)).Children(func() {
				type line struct {
					at   int
					item AgentComposerPopupItem
				}
				live.Each(func() []line {
					lines := make([]line, len(st.items))
					for i, it := range st.items {
						lines[i] = line{i, it}
					}
					return lines
				}, func(l line) int { return l.at }, func(at int, now func() line) {
					b.popupRow(at, rowH, func() AgentComposerPopupItem { return now().item })
				})
			})
		})
	}, func() {
		loading := func() bool {
			return kind == "@" && st.files.loading ||
				kind == "$" && b.now.Proj.ID != "" && b.paneSkillsLoading(b.Blk, b.Pv, b.now.Proj.ID, b.now.Agent)
		}
		live.Show(loading, func() {
			kit.ShowLoadingLate(ui.Row().Style(s.Width(s.Fill), s.MinHeight(kept), s.Padding(8, 12), s.Justify(s.Center))).Children(func() {
				kit.RenderPixelOrbitSpinner(16, b.T.Dark, b.P, kit.MotionContextDisabled())
			})
		}, func() {
			if none != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12)).Children(func() {
					ui.Text(none).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true))
				})
			}
		})
	})
}

// popupRow is the entry at of the list.
func (b composer) popupRow(at int, high float32, now func() AgentComposerPopupItem) {
	p, st := b.P, &b.Pv.TriggerUI
	selected := live.Of(func() bool { return st.at == at })
	row := ui.ButtonBase().KeepFocus().Label(live.Of(func() string { return now().Title })).AccessSelected(selected).
		Style(s.Width(s.Fill), s.MinHeight(high), s.MinWidth(0), s.Padding(5, 10), s.Radius(8), s.Gap(8), s.Justify(s.Start),
			kit.Hovered(s.Background(b.surf().RowHover)), kit.Holds(selected, s.Background(b.surf().RowSelected)), s.Pressed(s.Background(p.Pressed)))
	kit.ApplyTouchPressScale(row, .98, kit.MotionContextDisabled())
	primary, _, tertiary := kit.PixelAccents(b.T.Dark, p)
	row.Draw(func(pt *ui.Painter, r ui.Rect) {
		if ui.Untrack(selected) {
			kit.DrawHD2DGlow(pt, r.X+4, r.Y+r.H*.5, 16, tertiary.Mix(primary, .4), kit.MapBoolFloat(b.T.Dark, .24, .14))
			pt.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 6, W: 2, H: max(4, r.H-12)}, primary, 0)
		}
	})
	type shown struct {
		on  bool
		key string
	}
	ui.Watch(live.Of(func() shown { return shown{selected(), now().Key} }), func(is, _ shown) {
		row.Repaint()
		if is.on {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})
	row.Children(func() {
		live.From(now, func(it AgentComposerPopupItem) { b.popupItem(it, selected) })
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		b.take(ui.Untrack(now), false)
	})
}

// popupItem is what an entry of the list shows.
func (b composer) popupItem(it AgentComposerPopupItem, selected func() bool) {
	p, tones := b.P, b.Tones
	ink := live.Of(func() s.Color {
		if selected() {
			return p.Accent
		}
		return tones.Secondary
	})
	title := func(look ...s.Attr) {
		ui.Text(it.Title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true), s.Of(look...))
	}
	about := func() {
		if it.subtitle != "" {
			ui.Text(it.subtitle).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0))
		}
	}
	badge := func(text string, size float32, weight s.Weight, look ...s.Attr) {
		ui.Box().Style(s.Padding(1, 5), s.NoShrink(true), s.Of(look...)).Children(func() {
			ui.Text(text).Style(s.FontSize(size), s.FontWeight(weight), s.TextColor(p.Accent), s.SingleLine(true))
		})
	}
	switch it.Kind {
	case "@":
		if it.app.ID != "" {
			kit.RenderAppTile(it.app.CatalogID, it.app.Name, 20)
			title()
			about()
			return
		}
		AgentComposerFileIcon(it.fileHit.Path).StandardView(ink).Style(s.NoShrink(true))
		foundPath(p, tones, it.Title, it.indices)
	case "#":
		kit.TaskIcon.StandardView(ink).Style(s.NoShrink(true))
		title(s.NoShrink(false), s.Shrink(1), s.MinWidth(0))
		ui.Text(it.subtitle).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.NoShrink(true))
	case "$":
		badge("$", kit.FontCaption, kit.WeightStrong, s.Radius(5), s.Background(p.Accent.Alpha(.12)))
		title()
		if it.nsBadge != "" && !strings.HasPrefix(strings.ToLower(it.Title), it.nsBadge+":") {
			badge(it.nsBadge, kit.FontMicro, kit.WeightMedium, s.Radius(4), s.Background(p.Accent.Alpha(.10)), s.BorderWidth(.5), s.BorderColor(p.Accent.Alpha(.24)))
		}
		about()
	case "/":
		title(s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent))
		about()
	}
}

// foundPath is the path of a file with the letters that were typed lit.
func foundPath(p kit.Palette, tones kit.AgentTones, path string, letters []int) {
	room := s.Of(s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0))
	if len(letters) == 0 {
		ui.Text(path).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), room)
		return
	}
	hit := s.Of(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent))
	rest := s.Of(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightRegular), s.TextColor(tones.Secondary))
	var spans []ui.Span
	runes := []rune(path)
	for from := 0; from < len(runes); {
		lit, to := slices.Contains(letters, from), from+1
		for to < len(runes) && slices.Contains(letters, to) == lit {
			to++
		}
		look := rest
		if lit {
			look = hit
		}
		spans = append(spans, ui.Span{Text: string(runes[from:to]), Style: look})
		from = to
	}
	ui.Spans(spans).Style(room)
}
