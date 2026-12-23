package approvals

import (
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type answeredCardStyle struct {
	t           *ui.Theme
	p           kit.Palette
	tones       kit.AgentTones
	tx          locales.Messages
	blockID     string
	reqID       string
	rec         AnsweredUserInput
	transView   reqTranslationView
	dark        bool
	monoFont    string
	qFontSize   float32
	ansFontSize float32
	monoSize    float32
	cardBg      ui.Color
	headerBg    ui.Color
	sepCol      ui.Color
	chipBg      ui.Color
	chipBorder  ui.Color
	badgeBg     ui.Color
	badgeBorder ui.Color
	mutedChipBg ui.Color
}

func (ctrl *Controller) buildAnsweredCardStyle(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string) answeredCardStyle {
	theme := c.Theme()
	dark := theme != nil && theme.Dark
	st := answeredCardStyle{
		t:           theme,
		p:           p,
		tones:       tones,
		tx:          tx,
		blockID:     blockID,
		dark:        dark,
		monoFont:    ctrl.host.MonoFontFamily(),
		qFontSize:   ctrl.host.ScaledDocFont(kit.FontBody),
		ansFontSize: ctrl.host.ScaledDocFont(kit.FontBody),
		monoSize:    ctrl.host.ScaledCardMonoFont(kit.FontLabel),
		sepCol:      tones.CardBorder.Alpha(0.75),
	}
	if dark {
		st.cardBg = p.SurfaceRaised.Alpha(0.56)
		st.headerBg = ui.RGBA(255, 255, 255, 0.025)
		st.chipBg = ui.RGBA(255, 255, 255, 0.065)
		st.chipBorder = ui.RGBA(255, 255, 255, 0.11)
		st.badgeBg = p.Accent.Alpha(0.14)
		st.badgeBorder = p.Accent.Alpha(0.24)
		st.mutedChipBg = ui.RGBA(255, 255, 255, 0.04)
	} else {
		st.cardBg = p.SurfaceRaised.Mix(p.Canvas, 0.58)
		st.headerBg = p.Text.Alpha(0.024)
		st.chipBg = p.SurfaceRaised
		st.chipBorder = p.Text.Alpha(0.11)
		st.badgeBg = p.Accent.Alpha(0.085)
		st.badgeBorder = p.Accent.Alpha(0.18)
		st.mutedChipBg = p.Text.Alpha(0.04)
	}
	return st
}

func answeredRecordHasAnswer(rec AnsweredUserInput) bool {
	for _, q := range rec.Questions {
		if q.IsSecret || len(rec.Answers[q.ID]) > 0 {
			return true
		}
	}
	return false
}

func (ctrl *Controller) renderAnsweredInputHeader(c *ui.Context, st answeredCardStyle, id string, count int, hasAnswer bool) {
	hdr := ui.Row(c.Key("answered-input-hdr-"+id)).FillWidth().
		Padding(7, 13, 7, 13).Gap(6).AlignItems(ui.Center).
		Background(st.headerBg).MinWidth(0)
	hdr.Children(func() {
		if hasAnswer {
			kit.AgentMarkReadIcon.StandardView(c, st.tones.Secondary).Shrink(0)
		} else {
			kit.InfoIcon.StandardView(c, st.tones.Tertiary).Shrink(0)
		}
		ui.Text(c, st.tx.AgentAskedQuestions(count)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
			TextColor(st.tones.Secondary).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		ctrl.renderRequestTranslationStatusPill(c, requestTranslationStatusPillOpts{
			Palette: st.p,
			Tones:   st.tones,
			Tx:      st.tx,
			Key:     "answered-input-trans-" + id,
			View:    st.transView,
			OnRetry: func() {
				if prov, ok := ctrl.host.(requestTranslationProvider); ok && st.rec.SessionID != "" {
					prov.RequestAnsweredInputTranslation(st.rec.SessionID, id, st.rec, true)
				}
			},
		})
		if count > 0 && hasAnswer {
			ui.Box(c).Padding(1.5, 7).Radius(99).Shrink(0).
				Background(st.badgeBg).Border(0.5, st.badgeBorder).Children(func() {
				ui.Text(c, st.tx.AgentReqOutcomeAnswered()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
					TextColor(st.p.Accent).SingleLine()
			})
		}
	})
}

func (ctrl *Controller) renderAnsweredInputAnswers(c *ui.Context, st answeredCardStyle, qIdx int, q agentproto.PendingQuestion, answers []string) {
	switch {
	case q.IsSecret:
		ui.Row(c).AlignSelf(ui.Start).Padding(5, 10, 5, 8).Radius(8).Gap(6).
			AlignItems(ui.Center).Background(st.mutedChipBg).Border(0.5, st.tones.CardBorder).Children(func() {
			ctrl.host.ShieldReadIcon().StandardView(c, st.tones.Secondary).Shrink(0)
			ui.Text(c, "••••••").Font(st.monoFont).FontSize(st.ansFontSize).TextColor(st.tones.Secondary).SingleLine()
		})
	case len(answers) == 0:
		ui.Row(c).AlignSelf(ui.Start).Padding(4, 9).Radius(8).
			AlignItems(ui.Center).Background(st.mutedChipBg).Border(0.5, st.tones.CardBorder).Children(func() {
			ui.Text(c, st.tx.AgentSkipped()).FontSize(st.qFontSize).TextColor(st.tones.Tertiary).SingleLine()
		})
	default:
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).Children(func() {
			for ansIdx, ans := range answers {
				ansPrimary, ansSub, subIsEN := ctrl.resolveAnsweredChipDisplay(st.transView, st.tx, qIdx, q, ans)
				chip := ui.Row(c).MaxWidthPercent(100).MinWidth(0).Padding(5, 11, 5, 8).Radius(8).Gap(6).
					AlignItems(ui.Start).Background(st.chipBg).Border(0.5, st.chipBorder)
				if !st.dark && !kit.UsesTouchControls(c) {
					chip.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.04))
				}
				chip.Children(func() {
					ui.Box(c).Height(18).Center().Shrink(0).Children(func() {
						kit.AgentCheckIcon.StandardView(c, st.p.Accent)
					})
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
						if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
							BlockID: st.blockID, Source: ansPrimary, Style: AgentMarkdownCardStyle,
							Tone: st.p.Text, ToneOverride: true, MaxLines: 4,
						}); ok {
							md.FillWidth().MinWidth(0)
						} else {
							ui.Text(c, ansPrimary).FontSize(st.ansFontSize).FontWeight(kit.WeightMedium).LineHeight(1.4).
								TextColor(st.p.Text).Shrink(1).MinWidth(0).MaxLines(4).Ellipsis("…")
						}
						if ansSub != "" {
							if subIsEN {
								ui.Text(c, ansSub).FontSize(kit.FontLabel).LineHeight(1.42).TextColor(st.tones.Tertiary).
									FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
							} else {
								ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
									Theme:     st.t,
									Palette:   st.p,
									Tones:     st.tones,
									BlockID:   st.blockID,
									Key:       "answered-ans-tr-" + st.reqID + "-" + q.ID + "-" + strconv.Itoa(ansIdx),
									RailZh:    ansSub,
									Style:     AgentMarkdownCardStyle,
									RailStyle: AgentMarkdownCardStyle,
									MaxLines:  4,
								})
							}
						}
					})
				})
			}
		})
		for _, ans := range answers {
			for _, opt := range q.Options {
				if opt.Label == ans && strings.TrimSpace(opt.Preview) != "" {
					ui.Box(c).FillWidth().Padding(6, 10).Margin(2, 0, 0, 0).Radius(8).
						Background(st.p.SurfaceSubtle).Border(0.5, st.tones.CardBorder).Children(func() {
						ui.Text(c, strings.TrimSpace(opt.Preview)).Font(st.monoFont).FontSize(st.monoSize).
							LineHeight(1.42).TextColor(st.tones.Secondary).FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
					})
					break
				}
			}
		}
	}
}

func (ctrl *Controller) renderAnsweredInputEntry(c *ui.Context, st answeredCardStyle, id string, idx int, multiQ bool, q agentproto.PendingQuestion, answers []string) {
	entry := ui.Column(c.Key("answered-input-entry-"+id+"-"+strconv.Itoa(idx))).
		FillWidth().Padding(10, 13, 11, 13).Gap(8).MinWidth(0)
	entry.Children(func() {
		headerPrimary, headerRail, qPrimary, qRail := ctrl.translatedQuestionDisplay(st.transView, idx, q)
		rawHeader := strings.TrimSpace(q.Header)
		rawQ := strings.TrimSpace(q.Question)
		renderQText := func() {
			if headerPrimary != "" && rawHeader != rawQ {
				ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
					Theme:       st.t,
					Palette:     st.p,
					Tones:       st.tones,
					BlockID:     st.blockID,
					Key:         "answered-hdr-" + id + "-" + strconv.Itoa(idx),
					Primary:     headerPrimary,
					RailZh:      headerRail,
					Style:       AgentMarkdownPreviewStyle,
					RailStyle:   AgentMarkdownPreviewStyle,
					PrimaryTone: st.tones.Tertiary,
					PrimarySize: 11,
					PrimaryWt:   600,
					MaxLines:    2,
				})
			}
			if qPrimary != "" {
				ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
					Theme:       st.t,
					Palette:     st.p,
					Tones:       st.tones,
					BlockID:     st.blockID,
					Key:         "answered-q-" + id + "-" + strconv.Itoa(idx),
					Primary:     qPrimary,
					RailZh:      qRail,
					Style:       AgentMarkdownCardStyle,
					RailStyle:   AgentMarkdownCardStyle,
					PrimaryTone: st.tones.Secondary,
					PrimarySize: st.qFontSize,
					MaxLines:    4,
				})
			}
		}
		if multiQ {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Box(c).Size(18, 18).Margin(1, 0, 0, 0).Radius(5).Center().Shrink(0).
					Background(st.mutedChipBg).Border(0.5, st.tones.CardBorder).Children(func() {
					ui.Text(c, strconv.Itoa(idx+1)).Font(st.monoFont).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
						TextColor(st.tones.Secondary).SingleLine()
				})
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(renderQText)
			})
			ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, 26).Gap(6).Children(func() {
				ctrl.renderAnsweredInputAnswers(c, st, idx, q, answers)
			})
		} else {
			if headerPrimary != "" || qPrimary != "" {
				ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(renderQText)
			}
			ctrl.renderAnsweredInputAnswers(c, st, idx, q, answers)
		}
	})
}

// RenderAnsweredInputCard renders a single resolved user-input Q&A card inline in the timeline.
func (ctrl *Controller) RenderAnsweredInputCard(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID, id string, rec AnsweredUserInput) {
	st := ctrl.buildAnsweredCardStyle(c, p, tones, tx, blockID)
	st.reqID = id
	st.rec = rec
	st.transView = ctrl.resolveAnsweredTranslation(id, rec)
	hasAnswer := answeredRecordHasAnswer(rec)
	multiQ := len(rec.Questions) > 1
	ui.Column(c.Key("answered-input-"+id)).FillWidth().MinWidth(0).Padding(4, 0, 4, 0).Children(func() {
		card := ui.Column(c).FillWidth().MinWidth(0).Radius(13).
			Border(0.5, tones.CardBorder).Background(st.cardBg).Clip()
		if !kit.UsesTouchControls(c) {
			if st.dark {
				card.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.05)).
					Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.16))
			} else {
				card.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.72)).
					Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.035))
			}
		}
		card.Children(func() {
			ctrl.renderAnsweredInputHeader(c, st, id, len(rec.Questions), hasAnswer)
			if len(rec.Questions) > 0 {
				ui.Box(c).Height(0.5).FillWidth().Background(st.sepCol)
			}
			for i, q := range rec.Questions {
				if i > 0 {
					ui.Box(c).FillWidth().Padding(0, 13).Children(func() {
						ui.Box(c).Height(0.5).FillWidth().Background(st.sepCol)
					})
				}
				ctrl.renderAnsweredInputEntry(c, st, id, i, multiQ, q, rec.Answers[q.ID])
			}
		})
	})
}

// RenderAnsweredUserInputs renders answered question cards scoped to turnID (or
// unscoped records with an empty TurnID when turnID is "") that were not already
// rendered inline inside a turn segment. Records scoped to another unloaded or
// truncated turn are skipped so they never stick to the bottom of the timeline.
type AnsweredUserInputsRenderOpts struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	BlockID   string
	SessionID string
	Answered  map[string]AnsweredUserInput
	TurnID    string
	Seen      map[string]bool
}

func (ctrl *Controller) RenderAnsweredUserInputs(c *ui.Context, opts AnsweredUserInputsRenderOpts) {
	p, tones, tx, blockID, answered, turnID, seen := opts.Palette, opts.Tones, opts.Tx, opts.BlockID, opts.Answered, opts.TurnID, opts.Seen
	if len(answered) == 0 {
		return
	}
	type record struct {
		id  string
		rec AnsweredUserInput
	}
	var records []record
	for id, rec := range answered {
		if seen[id] {
			continue
		}
		if rec.TurnID != turnID {
			continue
		}
		if rec.SessionID == "" && opts.SessionID != "" {
			rec.SessionID = opts.SessionID
		}
		records = append(records, record{id: id, rec: rec})
	}
	if len(records) == 0 {
		return
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].rec.At.Before(records[j].rec.At)
	})
	for _, item := range records {
		seen[item.id] = true
		ctrl.RenderAnsweredInputCard(c, p, tones, tx, blockID, item.id, item.rec)
	}
}
