package approvals

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const translationPluginID = "translation"

// reqTranslationView is how the user reads what an agent asks, and what there is
// of its translation.
type reqTranslationView struct {
	Enabled bool
	Mode    string
	Ov      *agentproto.TurnItemOverlay
}

// reads tells that the user reads requests in their own language.
func (v reqTranslationView) reads() bool {
	return v.Enabled && v.Mode != prefs.TranslationModeEnglish
}

func (ctrl *Controller) translator() requestTranslationProvider {
	prov, _ := ctrl.host.(requestTranslationProvider)
	return prov
}

func (ctrl *Controller) translationView(sessionID string, ov *agentproto.TurnItemOverlay) reqTranslationView {
	v := reqTranslationView{Ov: ov}
	if prov := ctrl.translator(); prov != nil {
		v.Enabled, v.Mode = prov.TranslationPrefsForSession(sessionID)
	}
	return v
}

func (ctrl *Controller) requestTranslation(sessionID string, req agentproto.PendingRequest) reqTranslationView {
	return ctrl.translationView(sessionID, req.ExtensionOverlays[translationPluginID])
}

// askTranslation has req translated, once, where the user reads translations.
func (ctrl *Controller) askTranslation(sessionID string, req agentproto.PendingRequest) {
	if v := ctrl.requestTranslation(sessionID, req); v.reads() && v.Ov == nil && req.ID != "" && sessionID != "" {
		ctrl.translator().RequestPendingRequestTranslation(sessionID, req, false)
	}
}

func (ctrl *Controller) answeredTranslation(rec AnsweredUserInput) reqTranslationView {
	return ctrl.translationView(rec.SessionID, rec.ExtensionOverlays[translationPluginID])
}

// askAnsweredTranslation is askTranslation for what was asked and answered.
func (ctrl *Controller) askAnsweredTranslation(id string, rec AnsweredUserInput) {
	if v := ctrl.answeredTranslation(rec); v.reads() && v.Ov == nil && rec.SessionID != "" && id != "" && len(rec.Questions) > 0 {
		ctrl.translator().RequestAnsweredInputTranslation(rec.SessionID, id, rec, false)
	}
}

// said is something an agent wrote, as the user reads it: the words, and their
// translation where both are to be seen.
type said struct{ Words, Rail string }

func (v reqTranslationView) said(orig, translated string) said {
	o, tr := strings.TrimSpace(orig), strings.TrimSpace(translated)
	switch {
	case !v.reads() || tr == "" || tr == o || v.Ov == nil || v.Ov.Status != "ready":
		return said{Words: o}
	case v.Mode == prefs.TranslationModeChinese:
		return said{Words: tr}
	}
	return said{Words: o, Rail: tr}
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

func (v reqTranslationView) reason() string {
	if v.Ov == nil {
		return ""
	}
	return v.Ov.Reason
}

// question is the header of question q, the at-th, and the question itself.
func (v reqTranslationView) question(at int, q agentproto.PendingQuestion) (header, question said) {
	tr, _ := findQuestionTranslation(v.Ov, at, q.ID)
	return v.said(q.Header, tr.Header), v.said(q.Question, tr.Question)
}

// option is an answer to question q, the at-th, and what it means.
func (v reqTranslationView) option(at int, q agentproto.PendingQuestion, i int) (label, about said) {
	tr, _ := findQuestionTranslation(v.Ov, at, q.ID)
	var words agentproto.QuestionOptionTranslation
	if i < len(tr.Options) {
		words = tr.Options[i]
	}
	return v.said(q.Options[i].Label, words.Label), v.said(q.Options[i].Description, words.Description)
}

// field is the name of field f of a form, the at-th, and what it is for.
func (v reqTranslationView) field(at int, f agentproto.ElicitationField) (title, about said) {
	tr, _ := findFieldTranslation(v.Ov, at, f.Name)
	return v.said(kit.FirstNonEmptyString(strings.TrimSpace(f.Title), f.Name), tr.Title), v.said(f.Description, tr.Description)
}

// fieldOption is choice i of field f of a form, the at-th.
func (v reqTranslationView) fieldOption(at int, f agentproto.ElicitationField, i int) said {
	tr, _ := findFieldTranslation(v.Ov, at, f.Name)
	words := ""
	if i < len(tr.OptionLabels) {
		words = tr.OptionLabels[i]
	}
	return v.said(f.Options[i].Label, words)
}

// answer is what the user answered to question q, the at-th. sent tells that
// Rail is the English the agent got rather than a translation.
func (v reqTranslationView) answer(tx locales.Messages, at int, q agentproto.PendingQuestion, ans string) (_ said, sent bool) {
	if v.Ov != nil {
		wrote := v.Ov.AnswerOriginals[q.ID]
		for i, tr := range v.Ov.AnswerTranslated[q.ID] {
			if tr != ans || i >= len(wrote) || strings.TrimSpace(wrote[i]) == "" {
				continue
			}
			own := strings.TrimSpace(wrote[i])
			switch {
			case v.Enabled && v.Mode == prefs.TranslationModeEnglish:
				return said{Words: ans}, false
			case v.Enabled && v.Mode == prefs.TranslationModeChinese:
				return said{Words: own}, false
			}
			return said{Words: own, Rail: tx.ChatTransEnglishPrefix() + " · " + ans}, true
		}
	}
	for i, opt := range q.Options {
		if opt.Label == ans {
			label, _ := v.option(at, q, i)
			return label, false
		}
	}
	return said{Words: ans}, false
}

// writer draws what agents wrote in the cards of a pane.
type writer struct {
	*Controller
	p       kit.Palette
	tones   kit.AgentTones
	blockID string
}

func (cd card) writer() writer { return writer{cd.Controller, cd.p, cd.tones, cd.blockID} }

// textLook is how something an agent wrote looks, and its translation.
type textLook struct {
	Style, Rail AgentMarkdownStyle
	// Tone is the color of the words, unset for the one their style has.
	Tone s.Color
	// Size and Weight are for a host that renders no Markdown.
	Size   float32
	Weight int
	Lines  int
	// Over is the room over the translation.
	Over float32
}

func (cd card) text(look textLook, what func() said) ui.Element { return cd.writer().text(look, what) }
func (cd card) rail(look textLook, what func() said)            { cd.writer().rail(look, what) }

// text shows what an agent wrote, with its translation under it.
func (w writer) text(look textLook, what func() said) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		live.From(func() string { return what().Words }, func(words string) {
			if words != "" {
				w.words(look, words)
			}
		})
		w.rail(look, what)
	})
}

func (w writer) words(look textLook, words string) {
	if md, ok := w.renderAgentMarkdown(AgentMarkdownOpts{
		BlockID: w.blockID, Source: words, Style: look.Style, Tone: look.Tone, MaxLines: look.Lines,
	}); ok {
		md.Style(s.Width(s.Fill), s.MinWidth(0))
		return
	}
	size := look.Size
	if size <= 0 {
		size = kit.FontReading
	}
	plain := ui.Text(cleanAgentLabel(words)).Style(s.FontSize(size), s.Width(s.Fill), s.MinWidth(0))
	if look.Tone.A > 0 {
		plain.Style(s.TextColor(look.Tone))
	}
	if look.Weight > 0 {
		plain.Style(s.FontWeight(s.Weight(look.Weight)))
	}
	if look.Lines > 0 {
		plain.Style(s.MaxLines(look.Lines), s.Ellipsis("…"))
	}
}

// rail draws a translation under its original. It has its place before there is
// one as well: it opens softly when it comes, as it moves what a pointer may be
// about to press.
func (w writer) rail(look textLook, what func() said) {
	over := look.Over
	if over == 0 {
		over = 2.5
	}

	kit.Reveal("rail", kit.MotionContextDisabled(), func() bool { return what().Rail != "" }, func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(over, 0, 0, 0)).Children(func() {
			live.From(func() string { return what().Rail }, func(words string) { w.translation(look, words) })
		})
	})
}

func (w writer) translation(look textLook, words string) {
	if prov := w.translator(); prov != nil {
		prov.RenderBilingualRailBlock(BilingualRailBlockOpts{
			Palette: w.p, Secondary: w.tones.Secondary, Tertiary: w.tones.Tertiary,
			BlockID: w.blockID, Key: "translation", ZhMarkdown: words, Style: look.Rail,
		})
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(1.5), s.Radius(1), s.Background(w.p.Accent.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.28, 0.24))), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			w.words(textLook{Style: look.Rail, Tone: w.tones.Secondary, Size: kit.FontLabel, Lines: look.Lines}, words)
		})
	})
}

// translationState tells that a translation is on its way, or that it failed,
// with a button to try again.
func (w writer) translationState(tx locales.Messages, view func() reqTranslationView, again func()) {
	live.From(func() string {
		if v := view(); v.reads() && v.Ov != nil {
			return v.Ov.Status
		}
		return ""
	}, func(status string) {
		switch status {
		case "translating":
			kit.AgentReqPillBadge(w.p.SurfaceSubtle, w.tones.CardBorder, w.tones.Tertiary, tx.ChatTransTranslating(), false)
		case "error":
			ui.ButtonBase().Label(tx.ChatTransRetry()).OnClick(again).
				Style(s.Height(20), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Justify(s.Center),
					s.Background(w.p.Danger.Alpha(0.10)), s.BorderWidth(0.5), s.BorderColor(w.p.Danger.Alpha(0.28)),
					s.Hover(s.Background(w.p.Danger.Alpha(0.18)))).
				Children(func() {
					ui.Text(tx.ChatTransRetry()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(w.p.Danger), s.SingleLine(true))
				})
		}
	})
}

func (cd card) translationState() {
	cd.writer().translationState(cd.tx, cd.view, func() {
		cd.translator().RequestPendingRequestTranslation(cd.session(), cd.req, true)
	})
}

// sendAgain sends an answer whose translation failed once more, or as it is.
func (cd card) sendAgain(asItIs bool) {
	draft := cd.draft()
	d, ok := draft.failedDecisionFor(cd.req.ID)
	if !ok {
		d = agentproto.RequestDecision{Action: "accept", Answers: BuildUserInputAnswers(cd.req, draft)}
	}
	d.SkipTranslation = asItIs
	draft.clearTranslationError(cd.req.ID)
	if len(d.Answers) > 0 {
		cd.host.RecordAnsweredUserInput(cd.session(), cd.req, d.Answers, ui.Current().Now())
	}
	cd.allow(d)
}
