package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func markAnsweredInputItemSeen(seen map[string]bool, it *agentRenderItem) {
	if seen == nil || it == nil {
		return
	}
	if it.AnsweredInput != nil && it.AnsweredInput.ID != "" {
		seen[it.AnsweredInput.ID] = true
	}
	if trimmed := strings.TrimPrefix(it.ID, "answered-input:"); trimmed != "" && trimmed != it.ID {
		seen[trimmed] = true
	}
}

func maskAgentAnsweredUserInput(questions []agentproto.PendingQuestion, answers map[string][]string) ([]agentproto.PendingQuestion, map[string][]string) {
	qsCopy := make([]agentproto.PendingQuestion, len(questions))
	secretByID := make(map[string]bool, len(questions))
	for i, q := range questions {
		qc := q
		if len(q.Options) > 0 {
			qc.Options = slices.Clone(q.Options)
		}
		qsCopy[i] = qc
		if q.IsSecret {
			secretByID[q.ID] = true
		}
	}
	var masked map[string][]string
	if len(answers) > 0 {
		masked = make(map[string][]string, len(answers))
		for qid, vals := range answers {
			if secretByID[qid] {
				for _, v := range vals {
					if strings.TrimSpace(v) != "" {
						masked[qid] = []string{"••••••"}
						break
					}
				}
				continue
			}
			var clean []string
			for _, v := range vals {
				if s := strings.TrimSpace(v); s != "" {
					clean = append(clean, s)
				}
			}
			if len(clean) > 0 {
				masked[qid] = clean
			}
		}
	}
	return qsCopy, masked
}

func agentRecordAnsweredUserInput(sv *agentSessionView, req agentproto.PendingRequest, answers map[string][]string, now time.Time) {
	if sv == nil {
		return
	}
	turnID := kit.FirstNonEmptyString(req.TurnID, sv.activeTurnID)
	qsCopy, masked := maskAgentAnsweredUserInput(req.Questions, answers)
	if sv.disclosures.answeredUserInputs == nil {
		sv.disclosures.answeredUserInputs = make(map[string]agentAnsweredUserInput)
	}
	sv.disclosures.answeredUserInputs[req.ID] = agentAnsweredUserInput{
		Questions: qsCopy,
		Answers:   masked,
		At:        now,
		TurnID:    turnID,
		ItemID:    req.ItemID,
	}
	if len(sv.disclosures.answeredUserInputs) > 64 {
		oldestID := ""
		var oldest time.Time
		for id, rec := range sv.disclosures.answeredUserInputs {
			if oldestID == "" || rec.At.Before(oldest) {
				oldestID = id
				oldest = rec.At
			}
		}
		delete(sv.disclosures.answeredUserInputs, oldestID)
	}
	if turnID != "" && len(qsCopy) > 0 {
		if itemID := agentproto.AnsweredInputTurnItemID(req.ID); itemID != "" {
			atMs := now.UnixMilli()
			if now.IsZero() || atMs <= 0 {
				atMs = time.Now().UnixMilli()
			}
			startedAtMs := atMs
			if req.CreatedAt > 0 {
				startedAtMs = req.CreatedAt
			}
			recCopy := agentproto.AnsweredInputRecord{
				ID:        req.ID,
				TurnID:    turnID,
				ItemID:    req.ItemID,
				AtMs:      atMs,
				Questions: qsCopy,
				Answers:   masked,
			}
			if existing := sv.lookupRenderItem(turnID, itemID); existing != nil {
				existing.Kind = agentproto.TurnItemKindAnsweredInput
				existing.Status = "completed"
				existing.Completed = true
				existing.CompletedAtMs = atMs
				existing.AnsweredInput = cloneAgentAnsweredInputRecord(&recCopy)
			} else {
				ri := &agentRenderItem{
					ID:            itemID,
					TurnID:        turnID,
					Kind:          agentproto.TurnItemKindAnsweredInput,
					Status:        "completed",
					StartedAtMs:   startedAtMs,
					CompletedAtMs: atMs,
					Completed:     true,
					AnsweredInput: cloneAgentAnsweredInputRecord(&recCopy),
				}
				insIdx := len(sv.items)
				if req.ItemID != "" {
					for i, it := range sv.items {
						if it != nil && it.ID == req.ItemID && (it.TurnID == "" || it.TurnID == turnID) {
							insIdx = i + 1
							break
						}
					}
				}
				sv.items = slices.Insert(sv.items, insIdx, ri)
				sv.indexRenderItem(ri)
			}
		}
	}
	sv.contentSeq++
}

// renderAgentDockedUserInput docks the active user-input question card or
// MCP elicitation card directly above the composer so it stays anchored and
// interactive without scrolling away in the transcript.
func (a *app) renderAgentDockedUserInput(c *ui.Context, args agentComposerDeckArgs) {
	t, p, tones, tx, blk, pv, sv := args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.sv
	if a == nil || blk == nil || pv == nil {
		return
	}
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	var activeReq agentproto.PendingRequest
	hasUserInput := false
	queueLen := 0
	if sv != nil && len(sv.pendingRequests) > 0 {
		topReq := resolveAgentPendingRequestItemFallback(sv, sv.pendingRequests[0])
		if isDockedInteractiveRequest(topReq) {
			activeReq = topReq
			hasUserInput = true
			queueLen = len(sv.pendingRequests)
		}
	}

	st := getAgentDeckUIState(a, blk.ID, true)
	if st == nil {
		return
	}

	if !hasUserInput {
		if disableMotion || st.uiSnap.ID == "" {
			st.anim.uiSeenClosed = true
			st.uiSnap = agentproto.PendingRequest{}
			st.uiSnapQueueLen = 0
			st.anim.uiAnimatingOut = false
			st.anim.uiOpenPrimed = false
			st.anim.uiLastH = 0
			st.dockedCardBounds = ui.Rect{}
			return
		}
		st.anim.uiAnimatingOut = true
		deck := ui.Column(c.Key("user-input-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		prog := a.agentProgress(deck, "user-input-deck-"+blk.ID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("user-input-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				if st.uiSnap.Kind == agentproto.PendingRequestMcpElicitation {
					a.renderAgentMcpElicitationCard(c, agentMcpCardArgs{
						t: t, p: p, tones: tones, tx: tx,
						blk: blk, pv: pv, st: st,
						req: st.uiSnap, queueLen: st.uiSnapQueueLen, disableMotion: true, closing: true,
					})
					return
				}
				a.renderAgentUserInputCard(c, agentUserInputCardArgs{
					t: t, p: p, tones: tones, tx: tx,
					blk: blk, pv: pv, sv: sv, st: st,
					req: st.uiSnap, disableMotion: true, closing: true,
				})
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.anim.uiLastH
		}
		if prog <= 0.005 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.anim.uiSeenClosed = true
			st.uiSnap = agentproto.PendingRequest{}
			st.uiSnapQueueLen = 0
			st.anim.uiAnimatingOut = false
			st.anim.uiOpenPrimed = false
			st.anim.uiLastH = 0
			st.dockedCardBounds = ui.Rect{}
			st.primaryBtnBounds = ui.Rect{}
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	if pv.reqDeck.reqActiveID != activeReq.ID {
		pv.clearRequestDraft()
		pv.reqDeck.reqActiveID = activeReq.ID
		pv.reqDeck.reqSubmitting = a.agent.reqInFlight != nil && a.agent.reqInFlight[activeReq.ID]
		seedAgentMcpFormDefaults(activeReq, pv)
	}
	st.anim.uiAnimatingOut = false
	st.uiSnap = cloneAgentPendingRequest(activeReq)
	st.uiSnapQueueLen = queueLen

	deck := ui.Column(c.Key("user-input-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	deck.Draw(func(_ *ui.Painter, r ui.Rect) {
		if st != nil {
			st.dockedCardBounds = r
		}
	})
	var prog float32
	if disableMotion {
		st.anim.uiOpenPrimed = true
		prog = deck.Jump("user-input-deck-"+blk.ID, 1)
	} else if st.anim.uiSeenClosed && !st.anim.uiOpenPrimed {
		st.anim.uiOpenPrimed = true
		deck.Jump("user-input-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.anim.uiOpenPrimed = true
		prog = a.agentProgress(deck, "user-input-deck-"+blk.ID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("user-input-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			if activeReq.Kind == agentproto.PendingRequestMcpElicitation {
				a.renderAgentMcpElicitationCard(c, agentMcpCardArgs{
					t: t, p: p, tones: tones, tx: tx,
					blk: blk, pv: pv, st: st,
					req: activeReq, queueLen: queueLen, disableMotion: disableMotion,
				})
				return
			}
			a.renderAgentUserInputCard(c, agentUserInputCardArgs{
				t: t, p: p, tones: tones, tx: tx,
				blk: blk, pv: pv, sv: sv, st: st,
				req: activeReq, disableMotion: disableMotion,
			})
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.anim.uiLastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.anim.uiLastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}
}

type agentUserInputQuestionCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	st            *agentDeckUIState
	req           agentproto.PendingRequest
	q             agentproto.PendingQuestion
	selected      []string
	qIdx          int
	qProg         float32
	qSlideX       float32
	submit        func(skip bool)
	canSubmit     bool
	lastQuestion  bool
	submitting    bool
	disableMotion bool
}

func (a *app) renderUserInputCardHeader(c *ui.Context, qc *agentUserInputQuestionCtx) {
	p, tones, tx, blk, pv, st := qc.p, qc.tones, qc.tx, qc.blk, qc.pv, qc.st
	req, q, qIdx := qc.req, qc.q, qc.qIdx
	submitting, lastQuestion, disableMotion := qc.submitting, qc.lastQuestion, qc.disableMotion
	multi := agentQuestionMultiSelect(pv, q)
	hdr := ui.Row(c.Key("inline-q-hdr-"+req.ID)).FillWidth().MinHeight(32).
		Padding(4, 8, 4, 8).Gap(6).AlignItems(ui.Center).MinWidth(0)
	hdr.Children(func() {
		kit.InfoIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, tx.AgentAskingQuestions(len(req.Questions))).FontSize(14).TextColor(p.Text).
			Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != "" {
			subTitle := firstNonEmptyString(strings.TrimSpace(req.SubagentTitle), tx.AgentSubagentLabel())
			badgeText := tx.AgentSubagentAttributionBadge(subTitle)
			if req.SubagentSessionID != "" {
				btn := ui.ButtonBase(c.Key("inline-q-subagent-"+req.ID)).Height(20).Padding(0, 7).
					Radius(99).Center().Label(badgeText).Tooltip(tx.AgentSubagentOpenHint()).
					Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28))
				if btn.Hovered() {
					btn.Background(p.Accent.Alpha(0.20))
				}
				btn.Children(func() {
					ui.Text(c, badgeText).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
				btn.OnClick(func() {
					a.agentOpenSubagentPane(req.SubagentSessionID, blk.ID)
					c.Services().Invalidate()
				})
			} else {
				kit.AgentReqPillBadge(c, p.Accent.Alpha(0.12), p.Accent.Alpha(0.28), p.Accent, badgeText, false)
			}
		}
		if len(q.Options) > 1 {
			pillH := float32(20)
			if a.useTouchUI(c) {
				pillH = 34
			}
			pill := ui.ButtonBase(c.Key("inline-q-multi-"+req.ID+"-"+q.ID)).Height(pillH).Padding(0, 10).
				Radius(pillH / 2).Center().Label(tx.AgentMultiSelect()).Disabled(submitting)
			if multi {
				pill.Background(p.Accent.Alpha(0.16)).Border(0.5, p.Accent.Alpha(0.42))
			} else if pill.Pressed() {
				pill.Background(p.Pressed)
			} else if kit.TouchHover(c, pill) {
				pill.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, pill, 0.95, disableMotion)
			pill.Children(func() {
				color := tones.Secondary
				if multi {
					color = p.Accent
				}
				ui.Text(c, tx.AgentMultiSelect()).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
			})
			pill.OnClick(func() {
				a.touchHapticSelection(c)
				next := !multi
				if pv.reqDeck.reqMultiSelect == nil {
					pv.reqDeck.reqMultiSelect = make(map[string]bool)
				}
				pv.reqDeck.reqMultiSelect[q.ID] = next
				if !next {
					if sel := pv.reqDeck.reqDraftAnswers[q.ID]; len(sel) > 1 {
						pv.reqDeck.reqDraftAnswers[q.ID] = sel[:1]
					}
				}
				st.cancelAgentQuestionAdvance()
			})
		}
		if len(req.Questions) > 1 {
			navSz := float32(20)
			if a.useTouchUI(c) {
				navSz = 36
			}
			prev := ui.ButtonBase(c.Key("inline-q-prev-"+req.ID)).Size(navSz, navSz).Radius(7).Center().
				Label(tx.AgentReqPrev()).Disabled(submitting || qIdx == 0)
			if prev.Pressed() {
				prev.Background(p.Pressed)
			} else if kit.TouchHover(c, prev) {
				prev.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, prev, 0.92, disableMotion)
			prev.Children(func() {
				kit.RenderDisclosureChevron(c, 12, 1, 180, tones.Secondary)
			})
			prev.OnClick(func() {
				a.touchHapticSelection(c)
				st.cancelAgentQuestionAdvance()
				if pv.reqDeck.reqQuestionIdx > 0 {
					pv.reqDeck.reqQuestionIdx--
				}
			})
			kit.ApplyNumericRollTransition(c, ui.Text(c, tx.AgentReqQueueBadge(qIdx+1, len(req.Questions))).FontSize(12).
				TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0), false)
			next := ui.ButtonBase(c.Key("inline-q-next-"+req.ID)).Size(navSz, navSz).Radius(7).Center().
				Label(tx.AgentReqNext()).Disabled(submitting || lastQuestion)
			if next.Pressed() {
				next.Background(p.Pressed)
			} else if kit.TouchHover(c, next) {
				next.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, next, 0.92, disableMotion)
			next.Children(func() {
				kit.RenderDisclosureChevron(c, 12, 1, 0, tones.Secondary)
			})
			next.OnClick(func() {
				a.touchHapticSelection(c)
				st.cancelAgentQuestionAdvance()
				if pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
					pv.reqDeck.reqQuestionIdx++
				}
			})
		}
	})

}

func (a *app) renderUserInputCardOptionsList(c *ui.Context, qc *agentUserInputQuestionCtx) {
	p, tones, tx, pv, st := qc.p, qc.tones, qc.tx, qc.pv, qc.st
	req, q, selected, qIdx := qc.req, qc.q, qc.selected, qc.qIdx
	qProg, qSlideX, submitting, disableMotion := qc.qProg, qc.qSlideX, qc.submitting, qc.disableMotion
	multi := agentQuestionMultiSelect(pv, q)
	otherSelected := pv.reqDeck.reqOtherSelected[q.ID]
	question := strings.TrimSpace(q.Question)
	if question != "" || q.Optional {
		qRow := ui.Row(c.Key("inline-q-question-row-"+req.ID+"-"+q.ID)).FillWidth().
			Padding(2, 8, 2, 8).Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0)
		if qProg < 0.999 {
			qRow.Opacity(qProg).Translate(qSlideX, 0)
		}
		qRow.Children(func() {
			if question != "" {
				ui.Text(c, question).FontSize(14).TextColor(p.Text).Shrink(1).MinWidth(0)
			}
			if q.Optional {
				kit.AgentReqPillBadge(c, p.SurfaceSubtle, tones.CardBorder, tones.Secondary, tx.AgentReqOptionalBadge(), false)
			}
		})
	}

	rowH := a.touchControlSize(c, 28)
	if multi && rowH < 32 {
		rowH = 32
	}
	for i, opt := range q.Options {
		idx := i
		choice := opt
		sel := slices.Contains(selected, choice.Label)
		if !multi {
			sel = sel && !otherSelected
		}
		row := ui.ButtonBase(c.Key("inline-q-opt-"+req.ID+"-"+q.ID+"-"+strconv.Itoa(idx))).
			FillWidth().MinHeight(rowH).Padding(6, 10, 6, 8).Radius(10).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(choice.Label).Disabled(submitting)
		if row.Pressed() {
			row.Background(p.Pressed)
		} else if sel {
			row.Background(p.Hover).Border(0.75, tones.CardBorder)
		} else if kit.TouchHover(c, row) {
			row.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, row, 0.98, disableMotion)
		if qProg < 0.999 {
			row.Opacity(qProg).Translate(qSlideX, 0)
		}
		row.Children(func() {
			if multi {
				box := ui.Box(c).Size(16, 16).Radius(3).Center().Shrink(0)
				if sel {
					box.Background(p.Accent)
					box.Children(func() {
						kit.CheckIcon.StandardView(c, p.AccentOnSolid)
					})
				} else {
					box.Border(1, tones.Tertiary.Alpha(0.55))
				}
			} else {
				badge := ui.Box(c).Size(18, 18).Radius(4).Background(tones.CardBorder).Center().Shrink(0)
				badge.Children(func() {
					ui.Text(c, strconv.Itoa(idx+1)).Font(a.monoFontFamily()).FontSize(11.5).
						TextColor(tones.Secondary).SingleLine()
				})
			}
			labelColor := tones.Secondary
			if sel {
				labelColor = p.Text
			}
			ui.Column(c.Key("inline-q-opt-text-" + req.ID + "-" + q.ID + "-" + strconv.Itoa(idx))).
				Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, choice.Label).FontSize(14).TextColor(labelColor).
					FillWidth().MinWidth(0).MaxLines(3).Ellipsis("…")
				if desc := strings.TrimSpace(choice.Description); desc != "" {
					ui.Text(c, desc).FontSize(12).TextColor(tones.Tertiary).
						FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
				}
				if prev := strings.TrimSpace(choice.Preview); prev != "" {
					ui.Box(c).FillWidth().Padding(4, 7).Margin(2, 0, 0, 0).Radius(6).
						Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Children(func() {
						ui.Text(c, prev).Font(a.monoFontFamily()).FontSize(11).TextColor(tones.Secondary).
							FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
					})
				}
			})
		})
		row.OnClick(func() {
			a.touchHapticSelection(c)
			mods := row.ClickModifiers()
			multiToggle := multi || mods&ui.Cmd != 0
			st.cancelAgentQuestionAdvance()
			if multiToggle {
				if pv.reqDeck.reqMultiSelect == nil {
					pv.reqDeck.reqMultiSelect = make(map[string]bool)
				}
				pv.reqDeck.reqMultiSelect[q.ID] = true
				cur := append([]string(nil), pv.reqDeck.reqDraftAnswers[q.ID]...)
				if slices.Contains(cur, choice.Label) {
					cur = slices.DeleteFunc(cur, func(v string) bool { return v == choice.Label })
				} else {
					cur = append(cur, choice.Label)
				}
				pv.reqDeck.reqDraftAnswers[q.ID] = cur
			} else {
				wasSelected := !otherSelected && slices.Contains(pv.reqDeck.reqDraftAnswers[q.ID], choice.Label)
				pv.reqDeck.reqOtherSelected[q.ID] = false
				if wasSelected && q.Optional {
					pv.reqDeck.reqDraftAnswers[q.ID] = nil
				} else {
					pv.reqDeck.reqDraftAnswers[q.ID] = []string{choice.Label}
					st.scheduleAgentQuestionAdvance(c, pv, req, qIdx, disableMotion)
				}
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
		})
	}

}

func (a *app) renderUserInputCardOtherField(c *ui.Context, qc *agentUserInputQuestionCtx) {
	p, tones, tx, pv, st := qc.p, qc.tones, qc.tx, qc.pv, qc.st
	req, q, qProg, qSlideX, submit := qc.req, qc.q, qc.qProg, qc.qSlideX, qc.submit
	multi := agentQuestionMultiSelect(pv, q)
	otherSelected := pv.reqDeck.reqOtherSelected[q.ID]
	if q.IsOther || q.IsSecret || len(q.Options) == 0 {
		otherH := float32(28)
		if multi {
			otherH = 32
		}
		otherRow := ui.Row(c.Key("inline-q-other-row-"+req.ID+"-"+q.ID)).FillWidth().MinHeight(otherH).
			Padding(4, 8, 4, 6).Radius(8).Gap(8).AlignItems(ui.Center).MinWidth(0)
		if otherSelected {
			otherRow.Background(p.Hover).Border(0.75, tones.CardBorder)
		} else if otherRow.Hovered() {
			otherRow.Background(p.Hover)
		}
		if qProg < 0.999 {
			otherRow.Opacity(qProg).Translate(qSlideX, 0)
		}
		otherRow.Children(func() {
			if q.IsSecret && len(q.Options) == 0 {
				ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
					agentShieldReadIcon.StandardView(c, tones.Secondary)
				})
			} else {
				ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
					agentSquarePenIcon.StandardView(c, tones.Secondary)
				})
			}
			val := pv.reqDeck.reqOtherText[q.ID]
			placeholder := tx.AgentOtherAnswer()
			if q.IsSecret {
				placeholder = tx.AgentReqSecretPlaceholder()
			}
			in := ui.TextInputBase(c.Key("inline-q-other-"+req.ID+"-"+q.ID), &val).
				Bind(&st.otherInputHandle).Grow(1).MinWidth(0).FontSize(14).TextColor(p.Text).
				Placeholder(placeholder).PlaceholderColor(tones.Tertiary).
				Label(placeholder)
			if q.IsSecret {
				in.Password()
			}
			if st.wantFocusOther {
				st.wantFocusOther = false
				st.otherInputHandle.Focus(c)
			}
			in.OnChange(func() {
				pv.reqDeck.reqOtherText[q.ID] = val
				if strings.TrimSpace(val) != "" {
					pv.reqDeck.reqOtherSelected[q.ID] = true
					if !multi {
						pv.reqDeck.reqDraftAnswers[q.ID] = nil
					}
				}
			})
			in.OnSubmit(func() {
				pv.reqDeck.reqOtherText[q.ID] = val
				if strings.TrimSpace(val) != "" {
					pv.reqDeck.reqOtherSelected[q.ID] = true
					if !multi {
						pv.reqDeck.reqDraftAnswers[q.ID] = nil
					}
				}
				submit(false)
			})
		})
	}
}

func (a *app) renderUserInputCardFooter(c *ui.Context, qc *agentUserInputQuestionCtx, closing bool) {
	t, p, tones, tx, st := qc.t, qc.p, qc.tones, qc.tx, qc.st
	req, submit := qc.req, qc.submit
	submitting, canSubmit, lastQuestion, disableMotion := qc.submitting, qc.canSubmit, qc.lastQuestion, qc.disableMotion
	btnH := a.touchControlSize(c, 28)
	footer := ui.Row(c.Key("inline-q-footer-"+req.ID)).FillWidth().Padding(4, 8, 0, 8).
		Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().MinWidth(0)
	footer.Children(func() {
		skip := ui.ButtonBase(c.Key("inline-q-skip-"+req.ID)).MinHeight(btnH).Padding(0, 12).Radius(8).
			Center().Label(tx.AgentSkip()).Disabled(submitting)
		if submitting {
			skip.Opacity(0.5)
		}
		if skip.Pressed() {
			skip.Background(p.Pressed)
		} else if kit.TouchHover(c, skip) {
			skip.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, skip, 0.95, disableMotion)
		skip.Children(func() {
			ui.Text(c, tx.AgentSkip()).FontSize(14).TextColor(tones.Secondary).SingleLine()
		})
		skip.OnClick(func() {
			a.touchHapticLight(c)
			submit(true)
		})

		primaryLabel := tx.AgentContinue()
		if lastQuestion {
			primaryLabel = tx.AgentSubmit()
		}
		primary := ui.ButtonBase(c.Key("inline-q-submit-"+req.ID)).MinHeight(btnH).Padding(0, 14).Radius(8).
			Gap(5).Center().Label(primaryLabel).Disabled(submitting || !canSubmit)
		if primary.Pressed() && !submitting && canSubmit {
			primary.Background(p.Accent.Alpha(0.84))
		} else {
			primary.Background(p.Accent)
		}
		if submitting || !canSubmit {
			primary.Opacity(0.5)
		} else {
			kit.ApplyTouchPressScale(c, primary, 0.95, disableMotion)
		}
		primary.Draw(func(_ *ui.Painter, r ui.Rect) {
			if st != nil && !closing {
				st.primaryBtnBounds = r
			}
		})
		primary.Children(func() {
			ui.Text(c, primaryLabel).FontSize(14).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			agentRenderKeycap(c, t.Dark, p, tones, "↩", true)
		})
		primary.OnClick(func() {
			a.touchHapticSuccess(c)
			submit(false)
		})
	})
}

func (a *app) renderAgentUserInputCard(c *ui.Context, args agentUserInputCardArgs) {
	t, p, tones, tx, blk, pv, sv, st, req, disableMotion, closing :=
		args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.sv, args.st, args.req, args.disableMotion, args.closing
	if pv.reqDeck.reqQuestionIdx < 0 {
		pv.reqDeck.reqQuestionIdx = 0
	} else if pv.reqDeck.reqQuestionIdx >= len(req.Questions) {
		pv.reqDeck.reqQuestionIdx = len(req.Questions) - 1
	}
	if pv.reqDeck.reqDraftAnswers == nil {
		pv.reqDeck.reqDraftAnswers = make(map[string][]string)
	}
	if pv.reqDeck.reqOtherSelected == nil {
		pv.reqDeck.reqOtherSelected = make(map[string]bool)
	}
	if pv.reqDeck.reqOtherText == nil {
		pv.reqDeck.reqOtherText = make(map[string]string)
	}
	surf := a.agentSurfaces(t, p)
	sessionID := kit.FirstNonEmptyString(req.SessionID, blk.SessionID)
	submitting := closing || pv.reqDeck.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])

	if !closing && !st.qAdvanceAt.IsZero() {
		if st.qAdvanceReqID != req.ID || st.qAdvanceFrom != pv.reqDeck.reqQuestionIdx {
			st.qAdvanceAt = time.Time{}
		} else if !c.Now().Before(st.qAdvanceAt) {
			st.qAdvanceAt = time.Time{}
			if pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqDeck.reqQuestionIdx++
				st.wantFocusOther = false
			}
		} else {
			c.After(st.qAdvanceAt.Sub(c.Now()))
		}
	}

	q := req.Questions[pv.reqDeck.reqQuestionIdx]
	qIdx := pv.reqDeck.reqQuestionIdx
	lastQuestion := qIdx == len(req.Questions)-1
	if st.lastQReqID != req.ID {
		st.lastQReqID = req.ID
		st.lastQIdx = qIdx
		st.qStepDir = 1
		st.qSwitchAt = time.Time{}
	} else if st.lastQIdx != qIdx {
		if qIdx < st.lastQIdx {
			st.qStepDir = -1
		} else {
			st.qStepDir = 1
		}
		st.lastQIdx = qIdx
		if !disableMotion {
			st.qSwitchAt = c.Now()
		} else {
			st.qSwitchAt = time.Time{}
		}
	}
	qProg := float32(1)
	if !disableMotion && !st.qSwitchAt.IsZero() {
		raw := float32(c.Now().Sub(st.qSwitchAt).Seconds() / 0.2)
		if raw >= 1 {
			st.qSwitchAt = time.Time{}
		} else {
			qProg = labelmotion.MorphEase(raw)
			c.AnimationFrame()
		}
	}

	selected := pv.reqDeck.reqDraftAnswers[q.ID]
	otherSelected := pv.reqDeck.reqOtherSelected[q.ID]
	otherText := strings.TrimSpace(pv.reqDeck.reqOtherText[q.ID])
	canSubmit := q.Optional || len(selected) > 0 || (otherSelected && otherText != "")

	submit := func(skip bool) {
		if submitting {
			return
		}
		st.cancelAgentQuestionAdvance()
		if skip {
			a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
				Action:             "cancel",
				HandlerAttribution: "user",
			})
			return
		}
		if !q.IsSecret && pv.reqDeck.reqOtherSelected[q.ID] {
			raw := pv.reqDeck.reqOtherText[q.ID]
			if prompt, sideChat := parseAgentSideChatCommand(raw); sideChat && a.agentSideChatDisabledReason(tx, blk) == "" {
				a.agentStartSideChatInternal(blk.ID, "", prompt, false, func() {
					if pv.reqDeck.reqOtherText[q.ID] == raw {
						delete(pv.reqDeck.reqOtherText, q.ID)
					}
				})
				return
			}
		}
		if !lastQuestion {
			pv.reqDeck.reqQuestionIdx++
			st.wantFocusOther = false
			return
		}
		answers := buildAgentUserInputAnswers(req, pv)
		agentRecordAnsweredUserInput(sv, req, answers, c.Now())
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			Answers:            answers,
			HandlerAttribution: "user",
		})
	}

	qSlideX := float32(10) * (1 - qProg)
	if st.qStepDir < 0 {
		qSlideX = -qSlideX
	}
	qc := &agentUserInputQuestionCtx{
		t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, st: st,
		req: req, q: q, selected: selected, qIdx: qIdx, qProg: qProg, qSlideX: qSlideX,
		submit: submit, canSubmit: canSubmit, lastQuestion: lastQuestion,
		submitting: submitting, disableMotion: disableMotion,
	}
	card := ui.Column(c.Key("inline-user-input-"+req.ID)).FillWidth().MinWidth(0).Gap(2).
		Padding(8, 6, 10, 6).Radius(16).
		Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
		Shadow(0, 4, 18, 0, ui.RGBA(0, 0, 0, .07)).
		Focusable().Role(ui.RoleRegion).Label(tx.AgentAskingQuestions(len(req.Questions)))
	card.Children(func() {
		a.renderUserInputCardHeader(c, qc)
		scrollMaxH := float32(240)
		if a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
			scrollMaxH = 160
			if a.viewport.KeyboardOpen {
				scrollMaxH = 120
			}
		}
		sc := ui.Scroll(c.Key("docked-q-scroll-"+req.ID+"-"+q.ID)).FillWidth().MaxHeight(scrollMaxH).
			TrackScroll(st.scrollForQuestions(req.ID+"-"+q.ID)).ScrollbarAxes(false, true).
			ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
		sc.Children(func() {
			ui.Column(c.Key("docked-q-body-" + req.ID + "-" + q.ID)).FillWidth().MinWidth(0).Gap(3).Children(func() {
				a.renderUserInputCardOptionsList(c, qc)
				a.renderUserInputCardOtherField(c, qc)
			})
		})
		a.renderUserInputCardFooter(c, qc, closing)
	})
	if !closing {
		a.bindAgentPendingRequestShortcuts(c, blk, pv, st, req, card, false)
	}
}

func (a *app) renderAgentAnsweredInputCard(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, id string, rec agentAnsweredUserInput) {
	ui.Column(c.Key("answered-input-"+id)).FillWidth().MinWidth(0).Padding(2, 0, 2, 0).Children(func() {
		card := ui.Column(c).FillWidth().MinWidth(0).Radius(12).
			Border(0.75, tones.CardBorder).Background(tones.CardBg).Clip()
		card.Children(func() {
			hdr := ui.Row(c.Key("answered-input-hdr-"+id)).FillWidth().
				Padding(6, 10, 6, 10).Gap(6).AlignItems(ui.Center).MinWidth(0)
			hdr.Children(func() {
				kit.InfoIcon.StandardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, tx.AgentAskedQuestions(len(rec.Questions))).FontSize(12).
					TextColor(tones.Secondary).SingleLine()
			})
			for i, q := range rec.Questions {
				if i > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
				}
				entry := ui.Column(c.Key("answered-input-entry-"+id+"-"+strconv.Itoa(i))).
					FillWidth().Padding(6, 10, 6, 10).Gap(3).MinWidth(0)
				entry.Children(func() {
					if question := strings.TrimSpace(q.Question); question != "" {
						ui.Text(c, question).FontSize(12).TextColor(tones.Secondary).
							FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
					}
					answers := rec.Answers[q.ID]
					switch {
					case q.IsSecret:
						ui.Text(c, "••••••").FontSize(14).TextColor(p.Text).SingleLine()
					case len(answers) == 0:
						ui.Text(c, tx.AgentSkipped()).FontSize(14).TextColor(tones.Tertiary).SingleLine()
					default:
						ui.Text(c, strings.Join(answers, ", ")).FontSize(14).TextColor(p.Text).
							FillWidth().MinWidth(0).MaxLines(3).Ellipsis("…")
						for _, ans := range answers {
							for _, opt := range q.Options {
								if opt.Label == ans && strings.TrimSpace(opt.Preview) != "" {
									ui.Box(c).FillWidth().Padding(4, 7).Margin(2, 0, 0, 0).Radius(6).
										Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Children(func() {
										ui.Text(c, strings.TrimSpace(opt.Preview)).Font(a.monoFontFamily()).FontSize(11).TextColor(tones.Secondary).
											FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
									})
									break
								}
							}
						}
					}
				})
			}
		})
	})
}

// renderAgentAnsweredUserInputs renders any remaining answered question cards
// that were not attached to a visible turn segment.
func (a *app) renderAgentAnsweredUserInputs(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, sv *agentSessionView, turnID string, seen map[string]bool) {
	if sv == nil || len(sv.disclosures.answeredUserInputs) == 0 {
		return
	}
	type record struct {
		id  string
		rec agentAnsweredUserInput
	}
	var records []record
	for id, rec := range sv.disclosures.answeredUserInputs {
		if seen[id] {
			continue
		}
		if turnID != "" && rec.TurnID != turnID {
			continue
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
		a.renderAgentAnsweredInputCard(c, p, tones, tx, item.id, item.rec)
	}
}
