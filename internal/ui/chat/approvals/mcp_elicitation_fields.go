package approvals

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// values are what the user has for field f.
func (cd card) values(f agentproto.ElicitationField) []string { return cd.draft().answersFor(f.Name) }

// formField is field f of a form, the at-th.
func (cd card) formField(at int, f agentproto.ElicitationField) {
	title := live.Of(func() said { words, _ := cd.view().field(at, f); return words })
	about := live.Of(func() said { _, words := cd.view().field(at, f); return words })
	ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.MinWidth(0)).Children(func() {
		if f.Type == "boolean" {
			cd.yesOrNo(f, title, about)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.MinWidth(0)).Children(func() {
				cd.fieldTitle(f, title)
				hint := formatMcpRangeFloatHint(cd.tx, f.MinValue, f.MaxValue)
				if hint == "" {
					hint = formatMcpRangeIntHint(cd.tx, f.MinItems, f.MaxItems)
				}
				if hint != "" {
					ui.Text(hint).Style(s.FontSize(kit.FontCaption), s.TextColor(cd.tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
				}
			})
			cd.rail(textLook{Rail: AgentMarkdownCardStyle, Over: 2, Lines: 2}, title)
		})
		cd.fieldAbout(f, about)
		switch {
		case len(f.Options) > 0 && f.Type == "string":
			cd.pickOne(at, f)
		case len(f.Options) > 0 && f.Type == "array":
			cd.pickSeveral(at, f)
		default:
			cd.write(f, title)
		}
	})
}

func (cd card) fieldTitle(f agentproto.ElicitationField, title func() said) {
	cd.oneLine(kit.WeightMedium, title)
	if f.Required {
		p := cd.p
		kit.AgentReqPillBadge(p.Accent.Alpha(0.10), p.Accent.Alpha(0.24), p.Accent, cd.tx.AgentReqRequiredBadge(), false)
	}
}

// oneLine is a name in a form, cut where it does not fit.
func (cd card) oneLine(weight int, what func() said) {
	live.From(func() string { return what().Words }, func(words string) {
		if md, ok := cd.renderAgentMarkdown(AgentMarkdownOpts{
			BlockID: cd.blockID, Source: words, Style: AgentMarkdownPreviewStyle, Tone: cd.p.Text, MaxLines: 1,
		}); ok {
			// As wide as its words: what belongs to the name stands beside it.
			md.Style(s.Width(s.Auto), s.Shrink(1), s.MinWidth(0))
			return
		}
		ui.Text(cleanAgentLabel(words)).Style(s.FontSize(kit.FontBody), s.FontWeight(s.Weight(weight)), s.TextColor(cd.p.Text),
			s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
	})
}

func (cd card) fieldAbout(f agentproto.ElicitationField, about func() said) {
	if strings.TrimSpace(f.Description) != "" {
		cd.text(textLook{Style: AgentMarkdownCardStyle, Rail: AgentMarkdownCardStyle, Tone: cd.tones.Secondary, Size: 11.5}, about)
	}
}

// yesOrNo is a field that is on or off.
func (cd card) yesOrNo(f agentproto.ElicitationField, title, about func() said) {
	p, tones := cd.p, cd.tones
	on := live.Of(func() bool {
		v := cd.values(f)
		return len(v) > 0 && (strings.EqualFold(strings.TrimSpace(v[0]), "true") || v[0] == "1")
	})
	off := func() bool { return !on() }
	state := func() string {
		if on() {
			return cd.tx.AgentReqBoolTrue()
		}
		return cd.tx.AgentReqBoolFalse()
	}
	track := p.Text.Alpha(0.16)
	if cd.dark {
		track = s.RGB(255, 255, 255).Alpha(0.20)
	}
	btn := ui.ButtonBase().Label(func() string { return cleanAgentLabel(title().Words) + ": " + state() }).AccessSelected(on).Disabled(live.Of(cd.busy)).
		OnClick(func() {
			value := "true"
			if on() {
				value = "false"
			}
			cd.draft().setAnswers(f.Name, []string{value})
		}).
		Style(s.Width(s.Fill), s.MinHeight(40), s.Padding(8, 12), s.Radius(8), s.Gap(12), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinWidth(0),
			s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder),
			s.When(on, s.Background(p.Accent.Alpha(0.06)), s.BorderWidth(0.75), s.BorderColor(p.Accent.Alpha(0.32))),
			s.When(off, kit.Hovered(s.Background(cd.surf.RowHover)), s.Pressed(s.Background(p.Pressed))))
	kit.ApplyInteractivePressScale(btn, 0.99, 1, false)
	btn.Children(func() {
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.MinWidth(0)).Children(func() { cd.fieldTitle(f, title) })
				cd.fieldAbout(f, about)
			})
			cd.rail(textLook{Rail: AgentMarkdownCardStyle, Over: 4.5, Lines: 2}, title)
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(state).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.TextColor(tones.Secondary), s.When(on, s.TextColor(p.Accent)))
			ui.Row().Style(s.Width(36), s.Height(18), s.Radius(9), s.Padding(2), s.Align(s.Center), s.NoShrink(true),
				s.Background(track), s.Justify(s.Start), s.When(on, s.Background(p.Accent), s.Justify(s.End))).Children(func() {
				ui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.Background(s.Hex("#ffffff")))
			})
		})
	})
}

// pickOne is a field with one of its choices for a value.
func (cd card) pickOne(at int, f agentproto.ElicitationField) {
	cd.valueButtons(at, f, func(value string) bool {
		v := cd.values(f)
		return len(v) > 0 && v[0] == value
	}, func(value string, picked bool) {
		if picked && !f.Required {
			cd.draft().deleteAnswers(f.Name)
		} else {
			cd.draft().setAnswers(f.Name, []string{value})
		}
	}, func(picked func() bool) {
		live.Show(picked, func() { kit.CheckIcon.StandardView(cd.p.Accent).Style(s.NoShrink(true)) })
	})
}

// pickSeveral is a field with any number of its choices for a value, kept in the
// order the form has them.
func (cd card) pickSeveral(at int, f agentproto.ElicitationField) {
	cd.valueButtons(at, f, func(value string) bool { return slices.Contains(cd.values(f), value) }, func(value string, picked bool) {
		had := cd.values(f)
		now := make([]string, 0, len(had)+1)
		for _, o := range f.Options {
			if o.Value == value && !picked || o.Value != value && slices.Contains(had, o.Value) {
				now = append(now, o.Value)
			}
		}
		cd.draft().setAnswers(f.Name, now)
	}, func(picked func() bool) {
		ui.Box().Style(s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.When(picked, s.Background(cd.p.Accent)),
			s.When(func() bool { return !picked() }, s.BorderWidth(1), s.BorderColor(cd.tones.Tertiary.Alpha(0.55)))).Children(func() {
			live.Show(picked, func() { kit.CheckIcon.StandardView(cd.p.AccentOnSolid) })
		})
	})
}

// valueButtons are the values field f can have, each a button that begins with mark.
func (cd card) valueButtons(at int, f agentproto.ElicitationField, has func(value string) bool, pick func(value string, picked bool), mark func(picked func() bool)) {
	p, tones := cd.p, cd.tones
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.MinWidth(0)).Children(func() {
		for i, opt := range f.Options {
			label := live.Of(func() said { return cd.view().fieldOption(at, f, i) })
			picked := live.Of(func() bool { return has(opt.Value) })
			btn := ui.ButtonBase().Label(func() string { return cleanAgentLabel(label().Words) }).AccessSelected(picked).Disabled(live.Of(cd.busy)).
				OnClick(func() { pick(opt.Value, picked()) }).
				Style(s.MinHeight(30), s.Padding(5, 12), s.Radius(8), s.Gap(6), s.Align(s.Center),
					s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder),
					s.When(picked, s.Background(p.Accent.Alpha(0.11)), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.56))),
					s.When(func() bool { return !picked() }, kit.Hovered(s.Background(cd.surf.RowHover)), s.Pressed(s.Background(p.Pressed))))
			kit.ApplyInteractivePressScale(btn, 0.96, 1, false)
			btn.Children(func() {
				mark(picked)
				ui.Column().Style(s.MinWidth(0), s.Shrink(1), s.Gap(1)).Children(func() {
					live.From(picked, func(picked bool) {
						weight := kit.WeightMedium
						if picked {
							weight = kit.WeightStrong
						}
						cd.oneLine(weight, label)
					})
					live.Show(func() bool { return label().Rail != "" }, func() {
						ui.Text(func() string { return cleanAgentLabel(label().Rail) }).
							Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true))
					})
				})
			})
		}
	})
}

// write is a field the user writes in, with what is wrong under it.
func (cd card) write(f agentproto.ElicitationField, title func() said) {
	hint := cd.tx.AgentReqFieldPlaceholder()
	if span := formatMcpRangeFloatHint(cd.tx, f.MinValue, f.MaxValue); f.IsSecret {
		hint = cd.tx.AgentReqSecretPlaceholder()
	} else if span != "" {
		hint = span
	} else if format := strings.TrimSpace(f.Format); format != "" {
		hint = format
	}
	wrong := live.Of(func() string { _, why := validateMcpField(cd.tx, f, cd.values(f)); return why })
	cd.field(field{key: f.Name, hint: hint, label: cleanAgentLabel(ui.Untrack(title).Words), secret: f.IsSecret,
		wrong: func() bool { return wrong() != "" }, done: cd.agree})
	live.Show(func() bool { return wrong() != "" }, func() {
		ui.Text(wrong).Style(s.FontSize(kit.FontCaption), s.TextColor(cd.p.Danger), s.Width(s.Fill), s.MinWidth(0)).Selectable()
	})
}
