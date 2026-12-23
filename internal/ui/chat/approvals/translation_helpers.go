package approvals

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

const translationPluginID = "translation"

type reqTranslationView struct {
	Enabled bool
	Mode    string
	Ov      *agentproto.TurnItemOverlay
}

func (ctrl *Controller) resolveRequestTranslation(sessionID string, req agentproto.PendingRequest, allowTrigger bool) reqTranslationView {
	ov := req.ExtensionOverlays[translationPluginID]
	if ctrl == nil || ctrl.host == nil {
		return reqTranslationView{Ov: ov}
	}
	prov, ok := ctrl.host.(requestTranslationProvider)
	if !ok {
		return reqTranslationView{Ov: ov}
	}
	sid := kit.FirstNonEmptyString(strings.TrimSpace(sessionID), strings.TrimSpace(req.SessionID))
	enabled, mode := prov.TranslationPrefsForSession(sid)
	if allowTrigger && enabled && mode != prefs.TranslationModeEnglish && ov == nil && req.ID != "" && sid != "" {
		prov.RequestPendingRequestTranslation(sid, req, false)
	}
	return reqTranslationView{Enabled: enabled, Mode: mode, Ov: ov}
}

func (ctrl *Controller) resolveAnsweredTranslation(id string, rec AnsweredUserInput) reqTranslationView {
	ov := rec.ExtensionOverlays[translationPluginID]
	if ctrl == nil || ctrl.host == nil {
		return reqTranslationView{Ov: ov}
	}
	prov, ok := ctrl.host.(requestTranslationProvider)
	if !ok {
		return reqTranslationView{Ov: ov}
	}
	enabled, mode := prov.TranslationPrefsForSession(rec.SessionID)
	if enabled && mode != prefs.TranslationModeEnglish && ov == nil && rec.SessionID != "" && id != "" && len(rec.Questions) > 0 {
		prov.RequestAnsweredInputTranslation(rec.SessionID, id, rec, false)
	}
	return reqTranslationView{Enabled: enabled, Mode: mode, Ov: ov}
}

func bilingualTextPair(v reqTranslationView, orig, translated string) (primary, railZh string) {
	o := strings.TrimSpace(orig)
	tr := strings.TrimSpace(translated)
	if !v.Enabled || v.Mode == prefs.TranslationModeEnglish || tr == "" || v.Ov == nil || v.Ov.Status != "ready" {
		return o, ""
	}
	if v.Mode == prefs.TranslationModeChinese {
		return tr, ""
	}
	if tr == o {
		return o, ""
	}
	return o, tr
}

func findQuestionTranslation(ov *agentproto.TurnItemOverlay, qIdx int, qID string) (agentproto.QuestionTranslation, bool) {
	if ov == nil || ov.Status != "ready" || len(ov.Questions) == 0 {
		return agentproto.QuestionTranslation{}, false
	}
	id := strings.TrimSpace(qID)
	if id != "" {
		for _, qt := range ov.Questions {
			if qt.ID == id {
				return qt, true
			}
		}
	}
	if qIdx >= 0 && qIdx < len(ov.Questions) {
		return ov.Questions[qIdx], true
	}
	return agentproto.QuestionTranslation{}, false
}

func findFieldTranslation(ov *agentproto.TurnItemOverlay, fieldIdx int, fieldName string) (agentproto.ElicitationFieldTranslation, bool) {
	if ov == nil || ov.Status != "ready" || len(ov.ElicitationFields) == 0 {
		return agentproto.ElicitationFieldTranslation{}, false
	}
	name := strings.TrimSpace(fieldName)
	if name != "" {
		for _, ft := range ov.ElicitationFields {
			if ft.Name == name {
				return ft, true
			}
		}
	}
	if fieldIdx >= 0 && fieldIdx < len(ov.ElicitationFields) {
		return ov.ElicitationFields[fieldIdx], true
	}
	return agentproto.ElicitationFieldTranslation{}, false
}

func (ctrl *Controller) translatedReasonDisplay(v reqTranslationView, req agentproto.PendingRequest) (primary, railZh string) {
	tr := ""
	if v.Ov != nil {
		tr = v.Ov.Reason
	}
	return bilingualTextPair(v, req.Reason, tr)
}

func (ctrl *Controller) translatedQuestionDisplay(v reqTranslationView, qIdx int, q agentproto.PendingQuestion) (headerPrimary, headerRail, qPrimary, qRail string) {
	qt, ok := findQuestionTranslation(v.Ov, qIdx, q.ID)
	var trHeader, trQ string
	if ok {
		trHeader, trQ = qt.Header, qt.Question
	}
	headerPrimary, headerRail = bilingualTextPair(v, q.Header, trHeader)
	qPrimary, qRail = bilingualTextPair(v, q.Question, trQ)
	return headerPrimary, headerRail, qPrimary, qRail
}

func (ctrl *Controller) translatedOptionDisplay(v reqTranslationView, qIdx int, q agentproto.PendingQuestion, optIdx int, opt agentproto.PendingQuestionOption) (labelPrimary, labelRail, descPrimary, descRail string) {
	qt, ok := findQuestionTranslation(v.Ov, qIdx, q.ID)
	var trLabel, trDesc string
	if ok && optIdx >= 0 && optIdx < len(qt.Options) {
		trLabel = qt.Options[optIdx].Label
		trDesc = qt.Options[optIdx].Description
	}
	labelPrimary, labelRail = bilingualTextPair(v, opt.Label, trLabel)
	descPrimary, descRail = bilingualTextPair(v, opt.Description, trDesc)
	return labelPrimary, labelRail, descPrimary, descRail
}

func (ctrl *Controller) translatedFieldDisplay(v reqTranslationView, fieldIdx int, field agentproto.ElicitationField) (titlePrimary, titleRail, descPrimary, descRail string) {
	ft, ok := findFieldTranslation(v.Ov, fieldIdx, field.Name)
	var trTitle, trDesc string
	if ok {
		trTitle, trDesc = ft.Title, ft.Description
	}
	rawTitle := kit.FirstNonEmptyString(strings.TrimSpace(field.Title), field.Name)
	titlePrimary, titleRail = bilingualTextPair(v, rawTitle, trTitle)
	descPrimary, descRail = bilingualTextPair(v, field.Description, trDesc)
	return titlePrimary, titleRail, descPrimary, descRail
}

func (ctrl *Controller) translatedFieldOptionDisplay(v reqTranslationView, fieldIdx int, fieldName string, optIdx int, label string) (primary, railZh string) {
	ft, ok := findFieldTranslation(v.Ov, fieldIdx, fieldName)
	trLabel := ""
	if ok && optIdx >= 0 && optIdx < len(ft.OptionLabels) {
		trLabel = ft.OptionLabels[optIdx]
	}
	return bilingualTextPair(v, label, trLabel)
}

func (ctrl *Controller) resolveAnsweredChipDisplay(v reqTranslationView, tx locales.Messages, qIdx int, q agentproto.PendingQuestion, ans string) (primary, subtext string, subtextIsEnglish bool) {
	if v.Ov != nil && len(v.Ov.AnswerTranslated) > 0 {
		translatedList := v.Ov.AnswerTranslated[q.ID]
		originalList := v.Ov.AnswerOriginals[q.ID]
		for i, trEN := range translatedList {
			if trEN == ans && i < len(originalList) && strings.TrimSpace(originalList[i]) != "" {
				origZh := strings.TrimSpace(originalList[i])
				if v.Enabled && v.Mode == prefs.TranslationModeEnglish {
					return ans, "", false
				}
				if v.Enabled && v.Mode == prefs.TranslationModeChinese {
					return origZh, "", false
				}
				return origZh, tx.ChatTransEnglishPrefix() + " · " + ans, true
			}
		}
	}
	for oi, opt := range q.Options {
		if opt.Label == ans {
			p, rail, _, _ := ctrl.translatedOptionDisplay(v, qIdx, q, oi, opt)
			return p, rail, false
		}
	}
	return ans, "", false
}

type translatedMarkdownBlockOpts struct {
	Theme        *ui.Theme
	Palette      kit.Palette
	Tones        kit.AgentTones
	BlockID      string
	Key          string
	Primary      string
	RailZh       string
	// RailGap is the room over the translation.
	RailGap      float32
	Style        AgentMarkdownStyle
	RailStyle    AgentMarkdownStyle
	PrimaryTone  ui.Color
	PrimarySize  float32
	PrimaryWt    int
	MaxLines     int
	PrimaryGrow  bool
	Streaming    bool
}

func (ctrl *Controller) renderTranslatedTextBlock(c *ui.Context, opts translatedMarkdownBlockOpts) {
	col := ui.Column(c.Key(opts.Key))
	if opts.PrimaryGrow {
		col.Grow(1).Shrink(1)
	} else {
		col.FillWidth()
	}
	if opts.RailGap == 0 {
		opts.RailGap = 2.5
	}
	col.MinWidth(0).Children(func() {
		if strings.TrimSpace(opts.Primary) != "" {
			if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
				BlockID:      opts.BlockID,
				Source:       opts.Primary,
				Style:        opts.Style,
				Tone:         opts.PrimaryTone,
				ToneOverride: opts.PrimaryTone.A > 0,
				MaxLines:     opts.MaxLines,
			}); ok {
				md.FillWidth().MinWidth(0)
			} else {
				sz := opts.PrimarySize
				if sz <= 0 {
					sz = kit.FontReading
				}
				txt := ui.Text(c, cleanAgentLabel(opts.Primary)).FontSize(sz).FillWidth().MinWidth(0)
				if opts.PrimaryTone.A > 0 {
					txt.TextColor(opts.PrimaryTone)
				}
				if opts.PrimaryWt > 0 {
					txt.FontWeight(opts.PrimaryWt)
				}
				if opts.MaxLines > 0 {
					txt.MaxLines(opts.MaxLines).Ellipsis("…")
				}
			}
		}
		ctrl.renderBilingualSubtextRail(c, opts, opts.Key+"-zh")
	})
}

// renderBilingualSubtextRail draws a translation under its original. Build it
// before there is one as well: it opens softly when it comes, as it moves what
// a pointer may be about to press.
func (ctrl *Controller) renderBilingualSubtextRail(c *ui.Context, opts translatedMarkdownBlockOpts, key string) {
	var content func()
	if strings.TrimSpace(opts.RailZh) != "" {
		content = func() {
			ui.Column(c.Key("rail")).FillWidth().MinWidth(0).Padding(opts.RailGap, 0, 0, 0).Children(func() {
				ctrl.renderBilingualSubtext(c, opts, key)
			})
		}
	}
	kit.Reveal(c, key, kit.MotionContextDisabled(c), content)
}

func (ctrl *Controller) renderBilingualSubtext(c *ui.Context, opts translatedMarkdownBlockOpts, key string) {
	if prov, ok := ctrl.host.(requestTranslationProvider); ok && opts.Theme != nil {
		prov.RenderBilingualRailBlock(c, BilingualRailBlockOpts{
			Theme:      opts.Theme,
			Palette:    opts.Palette,
			Secondary:  opts.Tones.Secondary,
			Tertiary:   opts.Tones.Tertiary,
			CardBg:     opts.Palette.SurfaceRaised,
			CardBorder: opts.Tones.CardBorder,
			BlockID:    opts.BlockID,
			Key:        key,
			ZhMarkdown: opts.RailZh,
			Streaming:  opts.Streaming,
			Style:      opts.RailStyle,
		})
		return
	}
	dark := opts.Theme != nil && opts.Theme.Dark
	railAlpha := kit.MapBoolFloat(dark, 0.28, 0.24)
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(1.5).Radius(1).Background(opts.Palette.Accent.Alpha(railAlpha)).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
				BlockID:      opts.BlockID,
				Source:       opts.RailZh,
				Style:        opts.RailStyle,
				Tone:         opts.Tones.Secondary,
				ToneOverride: true,
				MaxLines:     opts.MaxLines,
			}); ok {
				md.FillWidth().MinWidth(0)
			} else {
				txt := ui.Text(c, cleanAgentLabel(opts.RailZh)).FontSize(kit.FontLabel).TextColor(opts.Tones.Secondary).FillWidth().MinWidth(0)
				if opts.MaxLines > 0 {
					txt.MaxLines(opts.MaxLines).Ellipsis("…")
				}
			}
		})
	})
}

type requestTranslationStatusPillOpts struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	Key       string
	View      reqTranslationView
	OnRetry   func()
}

func (ctrl *Controller) renderRequestTranslationStatusPill(c *ui.Context, opts requestTranslationStatusPillOpts) {
	v := opts.View
	if !v.Enabled || v.Mode == prefs.TranslationModeEnglish || v.Ov == nil {
		return
	}
	switch v.Ov.Status {
	case "translating":
		kit.AgentReqPillBadge(c, opts.Palette.SurfaceSubtle, opts.Tones.CardBorder, opts.Tones.Tertiary, opts.Tx.ChatTransTranslating(), false)
	case "error":
		btn := ui.ButtonBase(c.Key(opts.Key)).Height(20).Padding(0, 8).Radius(99).Center().
			Background(opts.Palette.Danger.Alpha(0.10)).Border(0.5, opts.Palette.Danger.Alpha(0.28)).
			Label(opts.Tx.ChatTransRetry())
		if btn.Hovered() {
			btn.Background(opts.Palette.Danger.Alpha(0.18))
		}
		btn.Children(func() {
			ui.Text(c, opts.Tx.ChatTransRetry()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(opts.Palette.Danger).SingleLine()
		})
		btn.OnClick(func() {
			if opts.OnRetry != nil {
				opts.OnRetry()
			}
		})
	}
}

func (ctrl *Controller) retryOrSkipRequestDecision(
	c *ui.Context,
	sessionID string,
	req agentproto.PendingRequest,
	draft DraftState,
	st *DeckState,
	skipTranslation bool,
) {
	if ctrl == nil || ctrl.host == nil || req.ID == "" {
		return
	}
	dec, ok := draft.failedDecisionFor(req.ID)
	if !ok {
		dec = agentproto.RequestDecision{
			Action:             "accept",
			Answers:            BuildUserInputAnswers(req, draft),
			HandlerAttribution: "user",
		}
	}
	dec.SkipTranslation = skipTranslation
	draft.clearTranslationError(req.ID)
	if len(dec.Answers) > 0 {
		ctrl.host.RecordAnsweredUserInput(sessionID, req, dec.Answers, c.Now())
	}
	if st != nil {
		st.triggerBurst(c, ctrl.host.MotionDisabled(c))
	}
	ctrl.host.RespondRequest(sessionID, req.ID, dec)
}
