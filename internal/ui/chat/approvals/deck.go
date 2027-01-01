package approvals

import (
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// waveLasts is how long the wave of an approval goes on.
const waveLasts = 320 * time.Millisecond

// DrawSparkBurst has the wave of an approval run over group, the message box of
// blockID with what stands with it.
func (ctrl *Controller) DrawSparkBurst(p kit.Palette, blockID string, group ui.Element) {
	st := ctrl.host.DeckState(blockID)
	st.group = group
	if kit.MotionContextDisabled() {
		return
	}
	mode := kit.MotionContextMode()
	overdrive, scale := mode == kit.MotionOverdrive, max(0.9, kit.HD2DEnergyScale(mode, false)*0.88)
	raw := ui.NewAnimated(1, ui.Animation{Duration: waveLasts, Ease: func(t float32) float32 { return t }})
	ui.Watch(live.Of(func() time.Time { return st.wave.began }), func(began, _ time.Time) {
		if !began.IsZero() {
			raw.Jump(0)
			raw.Set(1)
		}
	})
	ui.Watch(raw.Get, func(_, _ float32) { group.Repaint() })
	if overdrive {
		shake := func() (x, y float32) {
			x, y, _ = kit.HD2DMicroShakeOffset(time.Unix(0, int64(raw.Get()*float32(waveLasts))), time.Unix(0, 0), 1.55, raw.Get() >= 1)
			return x, y
		}
		group.Style(s.X(func() float32 { x, _ := shake(); return x }), s.Y(func() float32 { _, y := shake(); return y }))
	}
	dark := kit.IsDark()
	primary, _, tertiary := kit.PixelAccents(dark, p)
	strength := kit.MapBoolFloat(dark, 0.55, 0.42)
	if overdrive {
		strength = kit.MapBoolFloat(dark, 0.85, 0.65)
	}
	group.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		gone := ui.Untrack(raw.Get)
		if gone >= 1 {
			return
		}
		if beam := gone / 0.75; beam < 1 {
			at, alpha := r.X+beam*r.W, float32(math.Sin(float64(beam)*math.Pi))*strength
			kit.DrawHD2DGlow(pt, at, r.Y+2, 20, tertiary.Mix(primary, 0.30), alpha*0.50)
			if from, to := max(r.X, at-12), min(r.X+r.W, at+12); to > from {
				pt.Fill(ui.Rect{X: from, Y: r.Y + 1, W: to - from, H: 1.5}, tertiary.Mix(s.Hex("#ffffff"), 0.45).Alpha(alpha), 0)
			}
		}
		if overdrive {
			x := st.wave.x
			if x < 0 {
				x = r.W - 44
			}
			kit.DrawHD2DShockwaveBurst(pt, r.X+x, r.Y+r.H-st.wave.up, gone, scale, dark, p)
		}
	})
}

// RenderPendingRequestDeck is what an agent asks to be allowed, in the message
// box. What it asks to know has a card of its own (RenderDockedUserInput).
func (ctrl *Controller) RenderPendingRequestDeck(args DeckRenderArgs) { ctrl.deck(args, false) }

// RenderDockedUserInput is a question of an agent, or the form of an app, over
// the message box, where it stays while the transcript scrolls.
func (ctrl *Controller) RenderDockedUserInput(args DeckRenderArgs) { ctrl.deck(args, true) }

// deck opens for the first request that waits, if it is one for this place, and
// closes behind the last one.
func (ctrl *Controller) deck(args DeckRenderArgs, docked bool) {
	live.Sync(func() { ctrl.follow(args) })
	type shown struct {
		req   agentproto.PendingRequest
		queue int
		here  bool
	}
	var last shown
	now := live.Memo(func() shown {
		req, queue := ctrl.first(args)
		last.here = queue > 0 && IsDockedInteractiveRequest(req) == docked
		if last.here {
			last.req, last.queue = req, queue
		}
		return last
	})
	open := live.Of(func() bool { return now().here })
	fold := kit.Progress(open)
	live.Show(func() bool { return open() || fold.Get() > 0.005 }, func() {
		box := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).IgnoreInput(func() bool { return !open() })
		var inner ui.Element
		box.Children(func() {
			inner = ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
				// The words of its translation come later, and do not make the card anew.
				live.From(func() agentproto.PendingRequest {
					req := now().req
					req.ExtensionOverlays = nil
					return req
				}, func(req agentproto.PendingRequest) {
					cd := ctrl.card(args, req)
					cd.open, cd.queue = open, live.Of(func() int { return now().queue })
					cd.view = live.Of(func() reqTranslationView { return ctrl.requestTranslation(cd.session(), now().req) })
					live.Sync(func() {
						if open() {
							ctrl.askTranslation(cd.session(), now().req)
						}
					})
					switch {
					case !docked:
						cd.request()
					case req.Kind == agentproto.PendingRequestMcpElicitation:
						cd.form()
					default:
						cd.questions()
					}
				})
			})
		})
		box.Style(live.Style(func() s.Attr {
			f := fold.Get()
			if f >= 0.999 {
				return s.Of()
			}
			return s.Of(s.Overflow(s.ClipY), s.Height(max(0, f)*inner.Size().Get().Height), s.Opacity(max(0, min(1, f))))
		}))
	})
}

// first is the request that has waited longest, and how many wait.
func (ctrl *Controller) first(args DeckRenderArgs) (agentproto.PendingRequest, int) {
	reqs := args.PendingRequests()
	if len(reqs) == 0 {
		return agentproto.PendingRequest{}, 0
	}
	return ctrl.host.ResolvePendingRequestFallback(args.SessionID(), reqs[0]), len(reqs)
}

// follow has what the user filled in begin anew with each request, and go once
// none waits.
func (ctrl *Controller) follow(args DeckRenderArgs) {
	draft := args.Draft()
	req, queue := ctrl.first(args)
	if queue == 0 {
		if draft.activeID() != "" {
			draft.Clear()
		}
		return
	}
	if draft.activeID() != req.ID {
		draft.resetForRequest(req.ID, ctrl.host.RequestInFlight(req.ID))
	}
	seedMcpFormDefaults(req, draft)
	if n := len(req.Questions); n > 0 {
		draft.clampQuestionIdx(n)
	}
}

// card is one request as its views see it: how the window looks, which stays,
// and the state of the request, which they ask for.
type card struct {
	*Controller
	p       kit.Palette
	tones   kit.AgentTones
	surf    kit.AgentSurfaceSpec
	tx      locales.Messages
	dark    bool
	mono    string
	blockID string
	// pane is the session of the pane, for a request that does not name its own.
	pane  func() string
	draft func() DraftState
	st    *DeckState
	req   agentproto.PendingRequest
	// open tells that the request still waits, and queue how many do.
	open  func() bool
	queue func() int
	view  func() reqTranslationView
}

func (ctrl *Controller) card(args DeckRenderArgs, req agentproto.PendingRequest) card {
	return card{
		Controller: ctrl,
		p:          args.Palette, tones: args.Tones, surf: ctrl.host.Surfaces(kit.Theme(), args.Palette), tx: args.Tx,
		dark: kit.IsDark(), mono: ctrl.host.MonoFontFamily(),
		blockID: args.BlockID, pane: args.SessionID, draft: args.Draft, st: ctrl.host.DeckState(args.BlockID), req: req,
		open: live.Just(true), queue: live.Just(1), view: live.Just(reqTranslationView{}),
	}
}

func (cd card) session() string { return kit.FirstNonEmptyString(cd.req.SessionID, cd.pane()) }

// busy tells that the request is answered, or that the answer is on its way.
func (cd card) busy() bool {
	return !cd.open() || cd.draft().submitting() || cd.host.RequestInFlight(cd.req.ID)
}

// answer tells the agent what the user decided.
func (cd card) answer(d agentproto.RequestDecision) {
	if cd.busy() {
		return
	}
	d.HandlerAttribution = "user"
	cd.host.RespondRequest(cd.session(), cd.req.ID, d)
}

// allow is answer for a yes, with the wave going out from the button.
func (cd card) allow(d agentproto.RequestDecision) {
	if cd.busy() {
		return
	}
	cd.st.startWave()
	cd.answer(d)
}

// isPrimary has the wave go out from btn, the button that says yes.
func (cd card) isPrimary(btn ui.Element) { cd.st.primary = btn }

// keys has the keyboard answer the request: Return says yes and Escape no, with
// el the card. Text the user writes in the message box takes them back.
func (cd card) keys(el ui.Element, yes, no func()) {
	ready := live.Of(func() bool {
		return cd.host.IsBlockFocused(cd.blockID) && !cd.busy() &&
			!cd.host.HasBlockingPopover(cd.blockID) && !cd.host.HasComposerDraftOrTrigger(cd.blockID)
	})
	el.OnKey(func(k ui.KeyEvent) bool {
		if k.Mods != 0 || k.Key != ui.KeyEscape || !ready() {
			return false
		}
		no()
		return true
	})
	live.Show(ready, func() {
		ui.Shortcut(ui.Cmd, ui.KeyEnter, yes)
		whileNotTyping(ui.KeyEnter, yes)
		if len(cd.req.Questions) > 0 {
			cd.questionKeys()
		}
	})
}

// whileNotTyping is ui.Shortcut for a key that a text field has a use for.
func whileNotTyping(key ui.Key, do func()) {
	ui.Shortcut(0, key, func() {
		if !ui.Current().FocusTakesText() {
			do()
		}
	})
}

// questionKeys has the digits and the arrows pick an answer, and go from one
// question to another.
func (cd card) questionKeys() {
	question := func() (agentproto.PendingQuestion, int) {
		i := max(0, min(cd.draft().questionIdx(), len(cd.req.Questions)-1))
		return cd.req.Questions[i], i
	}
	pick := func(i int) {
		q, at := question()
		if i >= 0 && i < choices(q) {
			cd.pick(q, at, i, false)
		}
	}
	for i := range 9 {
		whileNotTyping(ui.Key1+ui.Key(i), func() { pick(i) })
	}
	along := func(by int) {
		q, _ := question()
		if QuestionMultiSelect(cd.draft(), q) {
			return
		}
		if at := QuestionSelectedIndex(cd.draft(), q); at < 0 {
			pick(0)
		} else {
			pick(at + by)
		}
	}
	whileNotTyping(ui.KeyDown, func() { along(1) })
	whileNotTyping(ui.KeyUp, func() { along(-1) })
	if len(cd.req.Questions) > 1 {
		whileNotTyping(ui.KeyLeft, func() { cd.turnTo(-1) })
		whileNotTyping(ui.KeyRight, func() { cd.turnTo(1) })
	}
}

// choices is how many answers a question has, with the one the user writes.
func choices(q agentproto.PendingQuestion) int {
	if q.AllowsTypedAnswer() {
		return len(q.Options) + 1
	}
	return len(q.Options)
}

// turnTo goes by questions on, or back.
func (cd card) turnTo(by int) {
	cd.st.keepQuestion()
	cd.st.turned = by
	d := cd.draft()
	d.setQuestionIdx(max(0, min(d.questionIdx()+by, len(cd.req.Questions)-1)))
}

// pick is answer i of question q, the at-th, chosen or taken back. The answer
// after the options is what the user writes. more keeps what else is chosen.
func (cd card) pick(q agentproto.PendingQuestion, at, i int, more bool) {
	d := cd.draft()
	cd.st.keepQuestion()
	multi := QuestionMultiSelect(d, q)
	if i == len(q.Options) {
		d.setOtherSelected(q.ID, true)
		if !multi {
			d.setAnswers(q.ID, nil)
		}
		cd.st.other.Focus()
		return
	}
	label := q.Options[i].Label
	had := slices.Contains(d.answersFor(q.ID), label)
	switch {
	case multi || more:
		d.setMultiSelect(q.ID, true)
		now := slices.Clone(d.answersFor(q.ID))
		if had {
			now = slices.DeleteFunc(now, func(v string) bool { return v == label })
		} else {
			now = append(now, label)
		}
		d.setAnswers(q.ID, now)
	case had && !d.otherSelected(q.ID) && q.Optional:
		d.setAnswers(q.ID, nil)
	default:
		d.setOtherSelected(q.ID, false)
		d.setAnswers(q.ID, []string{label})
		cd.goOn(at)
	}
}

// goOn turns to the next question in a moment, long enough to see what was
// picked for this one, the at-th.
func (cd card) goOn(at int) {
	if at >= len(cd.req.Questions)-1 {
		return
	}
	if kit.MotionContextDisabled() {
		cd.turnTo(1)
		return
	}
	cd.st.advance = ui.Current().After(200*time.Millisecond, func() {
		cd.st.advance = nil
		if d := cd.draft(); cd.open() && d.activeID() == cd.req.ID && d.questionIdx() == at {
			cd.turnTo(1)
		}
	})
}

// returnKey marks the button Return presses, with the Command key while the
// cursor is in the message box, where Return alone does nothing. With text in
// the message box both send that instead, so the mark goes away.
func (cd card) returnKey() {
	live.Show(func() bool { return !cd.host.HasComposerDraftOrTrigger(cd.blockID) }, func() {
		live.Show(func() bool { return cd.host.ComposerFocused(cd.blockID) }, func() {
			kit.AgentRenderKeycap(cd.dark, cd.p, cd.tones, ui.ShortcutText(ui.Cmd, ui.KeyEnter), true)
		}, func() {
			kit.AgentRenderReturnKeycap(cd.dark, cd.p, cd.tones, true)
		})
	})
}

// count tells how many requests wait, once it is more than this one.
func (cd card) count() {
	live.From(cd.queue, func(n int) {
		if n > 1 {
			kit.AgentReqPillBadge(cd.surf.SegmentTrackBg, cd.tones.CardBorder, cd.tones.Secondary, cd.tx.AgentReqQueueBadge(1, n), true)
		}
	})
}

// helper names the helper a request comes from, and opens it. A stored title
// can be a placeholder made from a prompt, so it is cleaned up as any other
// excerpt of one.
func (cd card) helper() {
	if !cd.fromHelper() {
		return
	}
	words := subagentAttributionBadge(cd.tx, cd.req.SubagentTitle)
	look := s.Of(s.NoShrink(true), s.Background(cd.p.Accent.Alpha(0.12)), s.BorderWidth(0.5), s.BorderColor(cd.p.Accent.Alpha(0.28)))
	if cd.req.SubagentSessionID == "" {
		cd.badge(words, cd.p.Accent, look)
		return
	}
	ui.ButtonBase().Label(cleanAgentLabel(words)).Tooltip(cd.tx.AgentSubagentOpenHint()).
		OnClick(func() { cd.host.OpenSubagentPane(cd.req.SubagentSessionID, cd.blockID) }).
		Style(look, s.Height(20), s.Padding(0, 7), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(cd.p.Accent.Alpha(0.20)))).
		Children(func() { cd.badgeWords(words, cd.p.Accent) })
}

func (cd card) fromHelper() bool {
	return cd.req.SubagentSessionID != "" || strings.TrimSpace(cd.req.SubagentTitle) != ""
}

// badge is a small label with words an agent wrote.
func (cd card) badge(words string, col s.Color, look s.Attr) {
	ui.Box().Style(look, s.Padding(2, 7), s.Radius(5)).Children(func() { cd.badgeWords(words, col) })
}

func (cd card) badgeWords(words string, col s.Color) {
	if md, ok := cd.renderAgentMarkdown(AgentMarkdownOpts{
		BlockID: cd.blockID, Source: words, Style: AgentMarkdownPreviewStyle, Tone: col, MaxLines: 1,
	}); ok {
		md.Style(s.Shrink(1), s.MinWidth(0))
		return
	}
	ui.Text(cleanAgentLabel(words)).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(col), s.SingleLine(true))
}

// touchSize is size, or what a finger needs.
func touchSize(size float32) float32 {
	if kit.UsesTouchControls() {
		return max(size, kit.MinTouchTarget)
	}
	return size
}
