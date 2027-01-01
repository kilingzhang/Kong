package approvals

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// answered is what an agent asked and the user answered, as a card in the
// timeline.
type answered struct {
	writer
	tx   locales.Messages
	dark bool
	mono string
	size float32 // of the questions and the answers
	rec  AnsweredUserInput
	view func() reqTranslationView
	// line is the color between the parts of the card, and faint the ground of
	// what is no answer.
	line, faint s.Color
}

// AnsweredInputCardOpts describes one card of RenderAnsweredInputCard.
type AnsweredInputCardOpts struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	ID      string
	Record  func() AnsweredUserInput
}

// RenderAnsweredInputCard renders a single resolved user-input Q&A card inline in the timeline.
func (ctrl *Controller) RenderAnsweredInputCard(o AnsweredInputCardOpts) {
	live.Sync(func() { ctrl.askAnsweredTranslation(o.ID, o.Record()) })
	view := live.Of(func() reqTranslationView { return ctrl.answeredTranslation(o.Record()) })
	live.From(func() AnsweredUserInput {
		rec := o.Record()
		rec.ExtensionOverlays = nil
		return rec
	}, func(rec AnsweredUserInput) {
		a := answered{
			writer: writer{ctrl, o.Palette, o.Tones, o.BlockID}, tx: o.Tx, dark: kit.IsDark(), mono: ctrl.host.MonoFontFamily(),
			size: ctrl.host.ScaledDocFont(kit.FontBody), rec: rec, view: view,
			line: o.Tones.CardBorder.Alpha(0.75), faint: o.Palette.Text.Alpha(0.04),
		}
		if a.dark {
			a.faint = s.RGBA(255, 255, 255, 0.04)
		}
		a.card(o.ID)
	})
}

func (a answered) card(id string) {
	p := a.p
	look := s.Of(s.Background(p.SurfaceRaised.Mix(p.Canvas, 0.58)), s.Shadow(
		s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.72), Inset: true}, s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.035)}))
	if a.dark {
		look = s.Of(s.Background(p.SurfaceRaised.Alpha(0.56)), s.Shadow(
			s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.05), Inset: true}, s.BoxShadow{Y: 1, Blur: 4, Color: s.RGBA(0, 0, 0, 0.16)}))
	}
	if kit.UsesTouchControls() {
		look = s.Of(look, s.Shadow(s.BoxShadow{}))
	}
	line := func() { ui.Box().Style(s.Height(0.5), s.Width(s.Fill), s.Background(a.line)) }
	ui.Column().Key("answered-input-"+id).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(13), s.BorderWidth(0.5), s.BorderColor(a.tones.CardBorder), look, s.Overflow(s.Clip)).Children(func() {
			a.head(id)
			for i, q := range a.rec.Questions {
				if i == 0 {
					line()
				} else {
					ui.Box().Style(s.Width(s.Fill), s.Padding(0, 13)).Children(line)
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 13, 11, 13), s.Gap(8), s.MinWidth(0)).Children(func() { a.entry(i, q) })
			}
		})
	})
}

// head tells how many questions there were, and whether the user answered.
func (a answered) head(id string) {
	n := len(a.rec.Questions)
	replied := slices.ContainsFunc(a.rec.Questions, func(q agentproto.PendingQuestion) bool { return q.IsSecret || len(a.rec.Answers[q.ID]) > 0 })
	ground, badge, edge := a.p.Text.Alpha(0.024), a.p.Accent.Alpha(0.085), a.p.Accent.Alpha(0.18)
	if a.dark {
		ground, badge, edge = s.RGBA(255, 255, 255, 0.025), a.p.Accent.Alpha(0.14), a.p.Accent.Alpha(0.24)
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(7, 13), s.Gap(6), s.Align(s.Center), s.Background(ground), s.MinWidth(0)).Children(func() {
		if replied {
			kit.AgentMarkReadIcon.StandardView(a.tones.Secondary).Style(s.NoShrink(true))
		} else {
			kit.InfoIcon.StandardView(a.tones.Tertiary).Style(s.NoShrink(true))
		}
		ui.Text(a.tx.AgentAskedQuestions(n)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(a.tones.Secondary),
			s.Grow(1), s.Shrink(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		a.translationState(a.tx, a.view, func() {
			if a.rec.SessionID != "" {
				a.translator().RequestAnsweredInputTranslation(a.rec.SessionID, id, a.rec, true)
			}
		})
		if replied {
			ui.Box().Style(s.Padding(1.5, 7), s.Radius(99), s.NoShrink(true), s.Background(badge), s.BorderWidth(0.5), s.BorderColor(edge)).Children(func() {
				ui.Text(a.tx.AgentReqOutcomeAnswered()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(a.p.Accent), s.SingleLine(true))
			})
		}
	})
}

// entry is question q, the at-th, with its answers. Several are numbered.
func (a answered) entry(at int, q agentproto.PendingQuestion) {
	question := func() {
		if title := strings.TrimSpace(q.Header); title != "" && title != strings.TrimSpace(q.Question) {
			a.text(textLook{Style: AgentMarkdownPreviewStyle, Rail: AgentMarkdownPreviewStyle, Tone: a.tones.Tertiary, Size: 11, Weight: 600, Lines: 2},
				live.Of(func() said { words, _ := a.view().question(at, q); return words }))
		}
		if strings.TrimSpace(q.Question) != "" {
			a.text(textLook{Style: AgentMarkdownCardStyle, Rail: AgentMarkdownCardStyle, Tone: a.tones.Secondary, Size: a.size, Lines: 4},
				live.Of(func() said { _, words := a.view().question(at, q); return words }))
		}
	}
	if len(a.rec.Questions) == 1 {
		if strings.TrimSpace(q.Header+q.Question) != "" {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(question)
		}
		a.answers(at, q)
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Box().Style(s.Width(18), s.Height(18), s.Margin(1, 0, 0, 0), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Background(a.faint), s.BorderWidth(0.5), s.BorderColor(a.tones.CardBorder)).Children(func() {
			ui.Text(strconv.Itoa(at+1)).Style(s.Font(a.mono), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(a.tones.Secondary), s.SingleLine(true))
		})
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(3)).Children(question)
	})
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, 26), s.Gap(6)).Children(func() { a.answers(at, q) })
}

func (a answered) answers(at int, q agentproto.PendingQuestion) {
	quiet := s.Of(s.AlignSelf(s.Start), s.Radius(8), s.Align(s.Center), s.Background(a.faint), s.BorderWidth(0.5), s.BorderColor(a.tones.CardBorder))
	given := a.rec.Answers[q.ID]
	switch {
	case q.IsSecret:
		ui.Row().Style(quiet, s.Padding(5, 10, 5, 8), s.Gap(6)).Children(func() {
			kit.AgentShieldReadIcon.StandardView(a.tones.Secondary).Style(s.NoShrink(true))
			ui.Text("••••••").Style(s.Font(a.mono), s.FontSize(a.size), s.TextColor(a.tones.Secondary), s.SingleLine(true))
		})
		return
	case len(given) == 0:
		ui.Row().Style(quiet, s.Padding(4, 9)).Children(func() {
			ui.Text(a.tx.AgentSkipped()).Style(s.FontSize(a.size), s.TextColor(a.tones.Tertiary), s.SingleLine(true))
		})
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(6)).Children(func() {
		for _, ans := range given {
			a.chip(at, q, ans)
		}
	})
	for _, ans := range given {
		i := slices.IndexFunc(q.Options, func(o agentproto.PendingQuestionOption) bool {
			return o.Label == ans && strings.TrimSpace(o.Preview) != ""
		})
		if i < 0 {
			continue
		}
		ui.Box().Style(s.Width(s.Fill), s.Padding(6, 10), s.Margin(2, 0, 0, 0), s.Radius(8), s.Background(a.p.SurfaceSubtle),
			s.BorderWidth(0.5), s.BorderColor(a.tones.CardBorder)).Children(func() {
			ui.Text(strings.TrimSpace(q.Options[i].Preview)).Style(s.Font(a.mono), s.FontSize(a.host.ScaledCardMonoFont(kit.FontLabel)), s.LineHeight(1.42),
				s.TextColor(a.tones.Secondary), s.Width(s.Fill), s.MinWidth(0), s.MaxLines(4), s.Ellipsis("…"))
		})
	}
}

// chip is one answer the user gave.
func (a answered) chip(at int, q agentproto.PendingQuestion, ans string) {
	ground, edge := a.p.SurfaceRaised, a.p.Text.Alpha(0.11)
	if a.dark {
		ground, edge = s.RGBA(255, 255, 255, 0.065), s.RGBA(255, 255, 255, 0.11)
	}
	box := ui.Row().Style(s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Padding(5, 11, 5, 8), s.Radius(8), s.Gap(6), s.Align(s.Start),
		s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge))
	if !a.dark && !kit.UsesTouchControls() {
		box.Style(s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.04)}))
	}
	type reply struct {
		said
		sent bool // Rail is what the agent got
	}
	now := live.Of(func() reply {
		words, sent := a.view().answer(a.tx, at, q, ans)
		return reply{words, sent}
	})
	box.Children(func() {
		ui.Box().Style(s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { kit.AgentCheckIcon.StandardView(a.p.Accent) })
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
			live.From(func() string { return now().Words }, func(words string) {
				if md, ok := a.renderAgentMarkdown(AgentMarkdownOpts{BlockID: a.blockID, Source: words, Style: AgentMarkdownCardStyle, Tone: a.p.Text, MaxLines: 4}); ok {
					md.Style(s.Width(s.Fill), s.MinWidth(0))
					return
				}
				ui.Text(words).Style(s.FontSize(a.size), s.FontWeight(kit.WeightMedium), s.LineHeight(1.4), s.TextColor(a.p.Text),
					s.Shrink(1), s.MinWidth(0), s.MaxLines(4), s.Ellipsis("…"))
			})
			live.Show(func() bool { return now().sent }, func() {
				ui.Text(func() string { return now().Rail }).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.42), s.TextColor(a.tones.Tertiary),
					s.Margin(2, 0, 0, 0), s.Width(s.Fill), s.MinWidth(0), s.MaxLines(4), s.Ellipsis("…"))
			}, func() {
				a.rail(textLook{Rail: AgentMarkdownCardStyle, Over: 4.5, Lines: 4}, func() said { return now().said })
			})
		})
	})
}

// AnsweredUserInputsRenderOpts asks for the answered questions that go to
// TurnID, or to no turn where it is empty, but for those Seen has, which the
// timeline shows in the turn. Those of a turn that is not loaded, or cut off,
// do not show, so that they never stick to the end of the timeline.
type AnsweredUserInputsRenderOpts struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	BlockID   string
	SessionID string
	TurnID    string
	Answered  func() map[string]AnsweredUserInput
	Seen      func(id string) bool
}

// RenderAnsweredUserInputs renders the answered questions o asks for, oldest
// first.
func (ctrl *Controller) RenderAnsweredUserInputs(o AnsweredUserInputsRenderOpts) {
	type record struct {
		id  string
		rec AnsweredUserInput
	}
	live.Each(func() []record {
		var out []record
		for id, rec := range o.Answered() {
			if rec.TurnID != o.TurnID || o.Seen(id) {
				continue
			}
			if rec.SessionID == "" {
				rec.SessionID = o.SessionID
			}
			out = append(out, record{id, rec})
		}
		slices.SortFunc(out, func(a, b record) int {
			if c := a.rec.At.Compare(b.rec.At); c != 0 {
				return c
			}
			return strings.Compare(a.id, b.id)
		})
		return out
	}, func(r record) string { return r.id }, func(id string, r func() record) {
		ctrl.RenderAnsweredInputCard(AnsweredInputCardOpts{
			Palette: o.Palette, Tones: o.Tones, Tx: o.Tx, BlockID: o.BlockID, ID: id,
			Record: func() AnsweredUserInput { return r().rec },
		})
	})
}
