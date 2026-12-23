package approvals

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// DrawSparkBurst paints the HD2D approval confirmation shockwave across the composer group.
func (ctrl *Controller) DrawSparkBurst(
	c *ui.Context, t *ui.Theme, p kit.Palette, blockID string, group ui.Element, disableMotion bool,
) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	st := ctrl.host.DeckState(blockID, false)
	if st == nil {
		return
	}
	burstAt := st.getBurstAt()
	if burstAt.IsZero() {
		return
	}
	if disableMotion {
		st.setBurstAt(time.Time{})
		return
	}
	raw := c.Now().Sub(burstAt).Seconds() / 0.32
	if raw < 0 || raw >= 1 {
		st.setBurstAt(time.Time{})
		return
	}
	primary, _, tertiary := kit.PixelAccents(t.Dark, p)
	overdrive := ctrl.host.OverdriveMotion(c)
	if overdrive {
		if dx, dy, active := kit.HD2DMicroShakeOffset(c.Now(), burstAt, 1.55, disableMotion); active {
			group.Translate(dx, dy)
		}
	}
	dxFromRight := st.burstDXFromRight
	dyFromBottom := st.burstDYFromBottom
	scale := max(float32(0.9), ctrl.host.HD2DEnergyScale(c)*0.88)
	c.AnimationFrame()
	group.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if raw < 0.75 {
			beamProg := float32(raw / 0.75)
			sx := r.X + beamProg*r.W
			sweepAlpha := float32(math.Sin(float64(beamProg)*math.Pi)) * kit.MapBoolFloat(t.Dark, 0.55, 0.42)
			if overdrive {
				sweepAlpha = float32(math.Sin(float64(beamProg)*math.Pi)) * kit.MapBoolFloat(t.Dark, 0.85, 0.65)
			}
			kit.DrawHD2DGlow(pt, sx, r.Y+2, 20, tertiary.Mix(primary, 0.30), sweepAlpha*0.50)
			barStart := max(r.X, sx-12)
			barEnd := min(r.X+r.W, sx+12)
			if barEnd > barStart {
				pt.Fill(ui.Rect{X: barStart, Y: r.Y + 1, W: barEnd - barStart, H: 1.5},
					tertiary.Mix(ui.Hex("#ffffff"), 0.45).Alpha(sweepAlpha), 0)
			}
		}
		if overdrive {
			ox := r.X + r.W - dxFromRight
			oy := r.Y + r.H - dyFromBottom
			kit.DrawHD2DShockwaveBurst(pt, ox, oy, float32(raw), scale, t.Dark, p)
		}
	})
}

// RenderPendingRequestDeck renders the interactive approval deck directly above the composer card.
func (ctrl *Controller) RenderPendingRequestDeck(c *ui.Context, args DeckRenderArgs) {
	if ctrl == nil || ctrl.host == nil || args.BlockID == "" {
		return
	}
	t, p, tones, tx := args.Theme, args.Palette, args.Tones, args.Tx
	disableMotion := args.DisableMotion || ctrl.host.MotionDisabled(c) || c.Instant()
	hasPending := len(args.PendingRequests) > 0
	userInputDocked := false
	if hasPending {
		topReq := ctrl.host.ResolvePendingRequestFallback(args.SessionID, args.PendingRequests[0])
		if IsDockedInteractiveRequest(topReq) {
			// User-input and MCP elicitation requests render in their own docked card
			// above the composer; keep the inner composer deck collapsed without wiping draft answers.
			userInputDocked = true
			hasPending = false
		}
	}

	if !hasPending {
		if args.Draft.activeID() != "" && !userInputDocked {
			args.Draft.Clear()
		}
		st := ctrl.host.DeckState(args.BlockID, true)
		if st == nil {
			return
		}
		if disableMotion || st.snap.ID == "" {
			st.approvalAnim.seenClosed = true
			st.snap = agentproto.PendingRequest{}
			st.approvalAnim.animatingOut = false
			st.approvalAnim.openPrimed = false
			st.approvalAnim.lastH = 0
			st.clearGroupBounds()
			st.primaryBtnBounds = ui.Rect{}
			return
		}
		st.approvalAnim.animatingOut = true
		deck := ui.Column(c.Key("composer-deck-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
		prog := ctrl.host.Progress(deck, "req-deck-"+args.BlockID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("composer-deck-inner-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				ctrl.renderPendingRequestCard(c, reqRenderCtx{
					Theme: t, Palette: p, Tones: tones, Tx: tx,
					BlockID: args.BlockID, Draft: args.Draft, Deck: st, Req: st.snap,
					DisableMotion: true,
				}, st.snapQueueLen, true)
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.approvalAnim.lastH
		}
		if prog <= 0.005 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.approvalAnim.seenClosed = true
			st.snap = agentproto.PendingRequest{}
			st.approvalAnim.animatingOut = false
			st.approvalAnim.openPrimed = false
			st.approvalAnim.lastH = 0
			st.clearGroupBounds()
			st.primaryBtnBounds = ui.Rect{}
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	topReq := ctrl.host.ResolvePendingRequestFallback(args.SessionID, args.PendingRequests[0])
	queueLen := len(args.PendingRequests)
	if args.Draft.activeID() != topReq.ID {
		args.Draft.resetForRequest(topReq.ID, ctrl.host.RequestInFlight(topReq.ID))
		seedMcpFormDefaults(topReq, args.Draft)
	}
	if topReq.Kind == agentproto.PendingRequestUserInput && len(topReq.Questions) > 0 {
		args.Draft.clampQuestionIdx(len(topReq.Questions))
	}

	st := ctrl.host.DeckState(args.BlockID, true)
	if st == nil {
		return
	}
	st.approvalAnim.animatingOut = false
	st.snap = agentproto.ClonePendingRequest(topReq)
	st.snapQueueLen = queueLen

	deck := ui.Column(c.Key("composer-deck-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.approvalAnim.openPrimed = true
		prog = deck.Jump("req-deck-"+args.BlockID, 1)
	} else if st.approvalAnim.seenClosed && !st.approvalAnim.openPrimed {
		st.approvalAnim.openPrimed = true
		deck.Jump("req-deck-"+args.BlockID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.approvalAnim.openPrimed = true
		prog = ctrl.host.Progress(deck, "req-deck-"+args.BlockID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("composer-deck-inner-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			ctrl.renderPendingRequestCard(c, reqRenderCtx{
				Theme: t, Palette: p, Tones: tones, Tx: tx,
				BlockID: args.BlockID, SessionID: args.SessionID,
				Draft: args.Draft, Deck: st, Req: topReq,
				DisableMotion: disableMotion,
			}, queueLen, false)
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.approvalAnim.lastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.approvalAnim.lastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}

	ctrl.bindPendingRequestShortcuts(c, deck, shortcutBindArgs{
		BlockID:   args.BlockID,
		SessionID: args.SessionID,
		Draft:     args.Draft,
		Deck:      st,
		Req:       topReq,
		Closing:   !hasPending,
	})
}

type shortcutBindArgs struct {
	BlockID   string
	SessionID string
	Draft     DraftState
	Deck      *DeckState
	Req       agentproto.PendingRequest
	Closing   bool
}

func (ctrl *Controller) bindPendingRequestShortcuts(c *ui.Context, el ui.Element, args shortcutBindArgs) {
	if args.Closing || !ctrl.host.IsBlockFocused(args.BlockID) {
		return
	}
	submitting := args.Draft.submitting() || ctrl.host.RequestInFlight(args.Req.ID)
	if submitting {
		return
	}
	if ctrl.host.HasBlockingPopover(args.BlockID) || ctrl.host.HasComposerDraftOrTrigger(args.BlockID) {
		return
	}

	sessionID := kit.FirstNonEmptyString(args.Req.SessionID, args.SessionID)
	primaryAction := func() {
		ctrl.performPendingRequestPrimary(c, args.SessionID, args.Draft, args.Deck, args.Req)
	}
	declineAction := func() {
		act := "decline"
		if args.Req.Kind == agentproto.PendingRequestUserInput || (args.Req.Kind == agentproto.PendingRequestMcpElicitation && len(args.Req.ElicitationFields) > 0) {
			act = "cancel"
		}
		ctrl.host.RespondRequest(sessionID, args.Req.ID, agentproto.RequestDecision{
			Action:             act,
			HandlerAttribution: "user",
		})
	}

	// Deck-focused Esc declines/cancels without fighting M1 Esc Turn-Stop in composer-in.
	el.OnShortcut(0, ui.KeyEscape, declineAction)

	// Cmd/Ctrl+Enter confirms the primary action cleanly even while empty composer or custom input has focus.
	c.OnWindowShortcut(ui.Cmd, ui.KeyEnter, primaryAction)

	if c.FocusTakesText() {
		return
	}

	c.OnWindowShortcut(0, ui.KeyEnter, primaryAction)
	ctrl.bindUserInputOptionShortcuts(c, args.Draft, args.Deck, args.Req)
}

// renderReturnKeycap marks the button Return presses. With text in the
// composer, Return sends that text instead, so the mark goes away.
func (ctrl *Controller) renderReturnKeycap(c *ui.Context, rc reqRenderCtx) {
	if ctrl.host.HasComposerDraftOrTrigger(rc.BlockID) {
		return
	}
	kit.AgentRenderKeycap(c, c.Theme().Dark, rc.Palette, rc.Tones, "↩", true)
}

func (ctrl *Controller) performPendingRequestPrimary(c *ui.Context, fallbackSessionID string, draft DraftState, st *DeckState, req agentproto.PendingRequest) {
	tx := ctrl.host.Messages(c)
	disableMotion := ctrl.host.MotionDisabled(c) || c.Instant()
	sessionID := kit.FirstNonEmptyString(req.SessionID, fallbackSessionID)
	switch req.Kind {
	case agentproto.PendingRequestCommandExecution:
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestFileChange:
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestPermissions:
		scope := "turn"
		if draft.scopeSession() {
			scope = "session"
		}
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			GrantScope:         scope,
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestUserInput:
		st.cancelQuestionAdvance()
		if len(req.Questions) > 0 {
			qIdx := max(0, min(draft.questionIdx(), len(req.Questions)-1))
			q := req.Questions[qIdx]
			canAnswer := len(draft.answersFor(q.ID)) > 0 ||
				(draft.otherSelected(q.ID) && strings.TrimSpace(draft.otherText(q.ID)) != "")
			if !canAnswer {
				return
			}
		}
		if len(req.Questions) > 1 && draft.questionIdx() < len(req.Questions)-1 {
			draft.setQuestionIdx(draft.questionIdx() + 1)
			return
		}
		answers := BuildUserInputAnswers(req, draft)
		ctrl.host.RecordAnsweredUserInput(fallbackSessionID, req, answers, c.Now())
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			Answers:            answers,
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestMcpElicitation:
		if len(req.ElicitationFields) > 0 {
			if !isMcpFormValid(tx, req, draft) {
				return
			}
			st.triggerBurst(c, disableMotion)
			ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
				Action:             "accept",
				Answers:            buildMcpFormAnswers(req, draft),
				HandlerAttribution: "user",
			})
			return
		}
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestDynamicToolCall:
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			Answers:            BuildDynamicToolAnswers(draft),
			HandlerAttribution: "user",
		})
	}
}

func (ctrl *Controller) bindUserInputOptionShortcuts(c *ui.Context, draft DraftState, st *DeckState, req agentproto.PendingRequest) {
	if req.Kind != agentproto.PendingRequestUserInput || len(req.Questions) == 0 {
		return
	}
	q := req.Questions[draft.questionIdx()]
	multi := QuestionMultiSelect(draft, q)
	motionOff := ctrl.host.MotionDisabled(c)
	selectOption := func(idx int) {
		if idx < 0 {
			return
		}
		if idx < len(q.Options) {
			label := q.Options[idx].Label
			if multi {
				draft.setMultiSelect(q.ID, true)
				cur := append([]string(nil), draft.answersFor(q.ID)...)
				if slices.Contains(cur, label) {
					cur = slices.DeleteFunc(cur, func(v string) bool { return v == label })
				} else {
					cur = append(cur, label)
				}
				draft.setAnswers(q.ID, cur)
			} else {
				draft.setOtherSelected(q.ID, false)
				draft.setAnswers(q.ID, []string{label})
				st.scheduleQuestionAdvance(c, draft, req, draft.questionIdx(), motionOff)
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			return
		}
		if idx == len(q.Options) && q.AllowsTypedAnswer() {
			draft.setOtherSelected(q.ID, true)
			if !multi {
				draft.setAnswers(q.ID, nil)
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			st.wantFocusOther = true
		}
	}

	totalChoices := len(q.Options)
	if q.AllowsTypedAnswer() {
		totalChoices++
	}
	focusOption := func(idx int) {
		if idx < 0 || idx >= totalChoices {
			return
		}
		st.qFocusReqID = req.ID
		st.qFocusIdx = idx
	}
	maxDigits := min(9, totalChoices)
	for i := 0; i < maxDigits; i++ {
		idx := i
		c.OnWindowShortcut(0, ui.Key1+ui.Key(idx), func() {
			selectOption(idx)
		})
	}
	if totalChoices > 0 {
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if multi {
				cur := st.qFocusIdx
				if st.qFocusReqID != req.ID {
					cur = -1
				}
				focusOption(cur + 1)
				return
			}
			cur := QuestionSelectedIndex(draft, q)
			if cur < 0 {
				selectOption(0)
			} else if cur+1 < totalChoices {
				selectOption(cur + 1)
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if multi {
				cur := st.qFocusIdx
				if st.qFocusReqID != req.ID || cur <= 0 {
					cur = 1
				}
				focusOption(cur - 1)
				return
			}
			cur := QuestionSelectedIndex(draft, q)
			if cur <= 0 {
				selectOption(0)
			} else {
				selectOption(cur - 1)
			}
		})
	}
	if len(req.Questions) > 1 {
		c.OnWindowShortcut(0, ui.KeyLeft, func() {
			st.cancelQuestionAdvance()
			if draft.questionIdx() > 0 {
				draft.setQuestionIdx(draft.questionIdx() - 1)
			}
		})
		c.OnWindowShortcut(0, ui.KeyRight, func() {
			st.cancelQuestionAdvance()
			if draft.questionIdx() < len(req.Questions)-1 {
				draft.setQuestionIdx(draft.questionIdx() + 1)
			}
		})
	}
}
